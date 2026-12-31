package gate

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

const recordCopyDispatch = "7f1d2c3b-9a8e-4d6c-b5a4-0e1f2a3b4c5d"

// TestProtectedRecordCopies: the workspace root keeps a copy of every
// dispatch's launch record in .niwa-lineage-authority/, which niwa resume
// and niwa reset restore into the instance. A write to a copy, or the
// removal or renaming of the directory, is gate-write, so a session can't
// add a role to the record a later restore puts back.
func TestProtectedRecordCopies(t *testing.T) {
	env, inst := protectFixture(t)
	root := env.WorkspaceRoot
	copyDir := filepath.Join(root, ".niwa-lineage-authority")
	copyFile := filepath.Join(copyDir, recordCopyDispatch+".json")
	writeFile(t, copyFile, "{}\n")
	for _, p := range []string{
		copyFile,
		copyDir,
		filepath.Join(copyDir, recordCopyDispatch+".lock"),
		filepath.Join(root, ".NIWA-Lineage-Authority", recordCopyDispatch+".json"),
	} {
		if !ProtectedWrite(p, env) {
			t.Errorf("ProtectedWrite(%s) = false, want true", p)
		}
	}
	holder := bound(authority.Autonomous, "", allAuthorities...)
	for _, tc := range []struct{ cmd, dir string }{
		{"echo x > .niwa-lineage-authority/" + recordCopyDispatch + ".json", root},
		{"cp payload.json ../.niwa-lineage-authority/" + recordCopyDispatch + ".json", inst},
		{"tee .niwa-lineage-authority/" + recordCopyDispatch + ".json < payload.json", root},
		{"mv .niwa-lineage-authority /tmp/elsewhere", root},
		{"rm -rf .niwa-lineage-authority", root},
	} {
		ops := gateWrites(tc.cmd, tc.dir, env)
		if len(ops) == 0 {
			t.Errorf("%s in %s: no gate-write", tc.cmd, filepath.Base(tc.dir))
			continue
		}
		for _, b := range []Binding{holder, notDispatched(false)} {
			v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(b), "default")
			wantVerdict(t, tc.cmd, v, VerdictDeny)
			if v.Rule != RuleGateWrite {
				t.Errorf("%s: rule %q, want gate-write", tc.cmd, v.Rule)
			}
		}
	}
}

// TestRecordCopyHardLinks: a hard link to a record copy is the copy under
// another name, so making one (cp -l, cp -al on the directory) and writing
// through an existing one are gate-write, as they are for the instance's
// own authority.json.
func TestRecordCopyHardLinks(t *testing.T) {
	env, inst := protectFixture(t)
	root := env.WorkspaceRoot
	copyDir := filepath.Join(root, ".niwa-lineage-authority")
	copyFile := filepath.Join(copyDir, recordCopyDispatch+".json")
	writeFile(t, copyFile, "{}\n")
	linked := filepath.Join(inst, "repo", "linked.json")
	if err := os.Link(copyFile, linked); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	if !ProtectedWrite(linked, env) {
		t.Error("an existing hard link to a record copy isn't protected")
	}
	holder := bound(authority.Autonomous, "", allAuthorities...)
	for _, tc := range []struct{ cmd, dir string }{
		{"cp -l ../.niwa-lineage-authority/" + recordCopyDispatch + ".json h.json", inst},
		{"cp -al ../.niwa-lineage-authority h4", inst},
		{"echo x > repo/linked.json", inst},
		{"tee repo/linked.json < payload.json", inst},
	} {
		ops := gateWrites(tc.cmd, tc.dir, env)
		if len(ops) == 0 {
			t.Errorf("%s: no gate-write", tc.cmd)
			continue
		}
		v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(holder), "default")
		wantVerdict(t, tc.cmd, v, VerdictDeny)
		if v.Rule != RuleGateWrite {
			t.Errorf("%s: rule %q, want gate-write", tc.cmd, v.Rule)
		}
	}
	// The instance's own record, for comparison: the same payloads are
	// already gate-write there.
	for _, cmd := range []string{"cp -l .niwa/authority.json h.json", "cp -al .niwa h5"} {
		if len(gateWrites(cmd, inst, env)) == 0 {
			t.Errorf("%s: no gate-write (the comparison case)", cmd)
		}
	}
}

// TestRecordCopyHardLinksPastTheBound: nothing removes record copies, so a
// long-lived workspace holds more of them than the shared anchor walk
// reads. The copies are read on their own, so a link to the last of them,
// and a link to a file in a protected home tree, are both still caught.
func TestRecordCopyHardLinksPastTheBound(t *testing.T) {
	env, inst := protectFixture(t)
	copyDir := filepath.Join(env.WorkspaceRoot, ".niwa-lineage-authority")
	n := maxAnchorFiles + 100
	last := ""
	for i := 0; i < n; i++ {
		last = filepath.Join(copyDir, fmt.Sprintf("%08d-0000-4000-8000-000000000000.json", i))
		writeFile(t, last, "{}\n")
	}
	config := filepath.Join(env.Home, ".config", "niwa", "config.toml")
	writeFile(t, config, "x = 1\n")
	for name, src := range map[string]string{"the last copy": last, "the niwa config": config} {
		link := filepath.Join(inst, "repo", strings.ReplaceAll(name, " ", "-")+".lnk")
		if err := os.Link(src, link); err != nil {
			t.Skipf("hard links unavailable: %v", err)
		}
		if !ProtectedWrite(link, env) {
			t.Errorf("a hard link to %s, with %d copies, isn't protected", name, n)
		}
		if why := LinkUnread(link, env); why != "" {
			t.Errorf("a hard link to %s is refused only as one niwa can't place (%s)", name, why)
		}
	}
}

// TestRecordCopyWalkFailsClosed: past the copies' own budget niwa can't
// tell which copies a multiply-linked file shares an inode with, so it
// counts such a file as protected. A file with one link is no copy's other
// name and stays a plain write.
func TestRecordCopyWalkFailsClosed(t *testing.T) {
	old := maxRecordCopies
	maxRecordCopies = 5
	t.Cleanup(func() { maxRecordCopies = old })
	env, inst := protectFixture(t)
	copyDir := filepath.Join(env.WorkspaceRoot, ".niwa-lineage-authority")
	for i := 0; i < maxRecordCopies+1; i++ {
		writeFile(t, filepath.Join(copyDir, fmt.Sprintf("%08d-0000-4000-8000-000000000000.json", i)), "{}\n")
	}
	single := filepath.Join(inst, "repo", "single.txt")
	writeFile(t, single, "x\n")
	if ProtectedWrite(single, env) {
		t.Error("a file with one link is protected past the copies' budget")
	}
	linked := filepath.Join(inst, "repo", "linked.txt")
	writeFile(t, linked, "x\n")
	if err := os.Link(linked, linked+".2"); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	if !ProtectedWrite(linked, env) {
		t.Error("a multiply-linked file isn't protected past the copies' budget")
	}
	// Its refusal says what niwa couldn't tell, not that it is protected.
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	v := decideHookLine("echo y > repo/linked.txt", "/bin/bash", inst, env, b)
	wantVerdict(t, "a file with another name", v, VerdictDeny, "can't tell whether it is one of the launch record copies or a settings file")
	if strings.Contains(v.Reason, "the gate protects") {
		t.Errorf("reason %q says the file is protected", v.Reason)
	}
	v = decideHookLine("echo y > .niwa/authority.json", "/bin/bash", inst, env, b)
	wantVerdict(t, "a protected file", v, VerdictDeny, "is a file or folder the gate protects")
}

// TestHardLinkFormsAreWrites: every way of asking cp for a hard link, and
// link(1), counts its source as written, so the link it makes to a record
// copy is gate-write.
func TestHardLinkFormsAreWrites(t *testing.T) {
	env, inst := protectFixture(t)
	writeFile(t, filepath.Join(env.WorkspaceRoot, ".niwa-lineage-authority", recordCopyDispatch+".json"), "{}\n")
	src := "../.niwa-lineage-authority/" + recordCopyDispatch + ".json"
	for _, cmd := range []string{
		"cp " + src + " h.json -l",
		"cp --lin " + src + " h.json",
		"cp --li " + src + " h.json",
		"link " + src + " h.json",
		// A non-literal argument may expand to -l.
		`cp "$OPT" ` + src + " h.json",
		"cp $OPT " + src + " h.json",
		// The GNU names coreutils takes on macOS.
		"gcp -l " + src + " h.json",
		"gln " + src + " h.json",
	} {
		if len(gateWrites(cmd, inst, env)) == 0 {
			t.Errorf("%s: no gate-write", cmd)
		}
	}
	// A plain copy reads its source and writes only the new name.
	if ops := gateWrites("cp "+src+" h.json", inst, env); len(ops) != 0 {
		t.Errorf("a plain cp from a copy is gate-write: %v", ops)
	}
}
