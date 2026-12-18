package gate

import (
	"os"
	"path/filepath"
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
