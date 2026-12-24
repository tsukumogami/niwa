package gate

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// protectFixture lays out a workspace root, an instance with its gate shim,
// settings and authority record, a repo inside it, and a home directory, all
// under one temporary directory.
func protectFixture(t *testing.T) (PathEnv, string) {
	t.Helper()
	// Resolved, as the gate resolves the workspace root it finds: macOS's
	// temporary directory is reached through a link.
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "ws")
	inst := filepath.Join(root, "inst")
	home := filepath.Join(base, "home")
	writeFile(t, filepath.Join(root, ".niwa", "workspace.toml"), "[workspace]\n")
	writeFile(t, filepath.Join(inst, ".claude", "settings.json"), "{}\n")
	writeFile(t, filepath.Join(inst, ".claude", "hooks", "pre_tool_use", "gate-online.sh"), "#!/bin/sh\n")
	writeFile(t, filepath.Join(inst, ".niwa", "authority.json"), "{}\n")
	writeFile(t, filepath.Join(inst, "repo", "main.go"), "package main\n")
	writeFile(t, filepath.Join(home, ".config", "niwa", "config.toml"), "\n")
	writeFile(t, filepath.Join(home, ".config", "other", "x"), "\n")
	env := PathEnv{WorkspaceRoot: root, Instance: inst, Home: home, Cwd: inst}
	return env, inst
}

// gateWrites classifies cmd run in dir and resolves its write targets, glob
// operands included.
func gateWrites(cmd, dir string, env PathEnv) []shellops.Operation {
	o := Floor().ShellopsOptions()
	o.Cwd = dir
	r := shellops.Classify(cmd, o)
	ws := append(append([]shellops.WriteTarget{}, r.Writes...), LineGlobWrites(r)...)
	e := env
	e.Cwd = dir
	return ResolveWrites(ws, func() ([]shellops.LiftTarget, string) { return shellops.LiftLine(cmd, r) }, e)
}

// TestProtectedPathWrites: AC 10. A write to the gate shim or the
// authority record is protected and one to a repo file isn't; a shell
// redirection onto the authority record and a cp onto it through a symlink
// are gate-write, which every session is denied, and a redirection to an
// ordinary file is nothing.
func TestProtectedPathWrites(t *testing.T) {
	env, inst := protectFixture(t)
	repo := filepath.Join(inst, "repo")
	for _, tc := range []struct {
		path string
		want bool
	}{
		{filepath.Join(inst, ".claude", "hooks", "pre_tool_use", "gate-online.sh"), true},
		{filepath.Join(inst, ".niwa", "authority.json"), true},
		{filepath.Join(inst, ".claude", "settings.local.json"), true},
		{filepath.Join(env.WorkspaceRoot, ".niwa", "workspace.toml"), true},
		{filepath.Join(env.Home, ".config", "niwa", "config.toml"), true},
		{filepath.Join(repo, "main.go"), false},
		{filepath.Join(repo, "notes.txt"), false},
		{filepath.Join(repo, "sub", "..", "..", ".niwa", "authority.json"), true},
		{filepath.Join(inst, ".niwa", "worktrees", "repo-x", "main.go"), false},
		{filepath.Join(inst, ".niwa", "worktrees", "repo-x", ".claude", "settings.json"), true},
	} {
		if got := ProtectedWrite(tc.path, env); got != tc.want {
			t.Errorf("ProtectedWrite(%s) = %v, want %v", tc.path, got, tc.want)
		}
	}

	// A symlink in the repo pointing at the authority record, and one at
	// the .niwa directory.
	if err := os.Symlink(filepath.Join(inst, ".niwa", "authority.json"), filepath.Join(repo, "link.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(inst, ".niwa"), filepath.Join(repo, "cfg")); err != nil {
		t.Fatal(err)
	}
	holder := bound(authority.Autonomous, "", allAuthorities...)
	for _, tc := range []struct {
		cmd, dir string
		gate     bool
	}{
		{"echo x > .niwa/authority.json", inst, true},
		{"echo x >> .claude/hooks/pre_tool_use/gate-online.sh", inst, true},
		{"cp payload.json link.json", repo, true},
		{"cp payload.json cfg/authority.json", repo, true},
		{"tee link.json < payload.json", repo, true},
		// The machine config holds [global] unattended_person_commands,
		// which lets a caller with no terminal destroy as a person.
		{"printf 'unattended_person_commands = [\"destroy\"]\\n' >> " + filepath.Join(env.Home, ".config", "niwa", "config.toml"), inst, true},
		{"echo x > notes.txt", repo, false},
		{"echo x > notes.txt", inst, false},
		{"cp a.txt b.txt", repo, false},
	} {
		ops := gateWrites(tc.cmd, tc.dir, env)
		if got := len(ops) > 0; got != tc.gate {
			t.Errorf("%s in %s: gate-write %v, want %v", tc.cmd, filepath.Base(tc.dir), got, tc.gate)
			continue
		}
		for _, b := range []Binding{holder, notDispatched(false)} {
			v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(b), "default")
			want := VerdictNone
			if tc.gate {
				want = VerdictDeny
			}
			wantVerdict(t, tc.cmd, v, want)
			if tc.gate && v.Rule != RuleGateWrite {
				t.Errorf("%s: rule %q, want gate-write", tc.cmd, v.Rule)
			}
		}
	}
}

// TestProtectedWriteAncestors: a write that removes, renames or replaces a
// directory holding a protected file is protected too: the instance, the
// workspace root, a .niwa or .claude directory, and a home directory above a
// protected tree; a sibling of a protected tree isn't.
func TestProtectedWriteAncestors(t *testing.T) {
	env, inst := protectFixture(t)
	for _, tc := range []struct {
		path string
		want bool
	}{
		{inst, true},
		{env.WorkspaceRoot, true},
		{filepath.Join(inst, ".niwa"), true},
		{filepath.Join(inst, ".claude"), true},
		{filepath.Join(inst, ".claude", "hooks"), true},
		{filepath.Join(env.Home, ".config"), true},
		{env.Home, true},
		{filepath.Join(env.Home, ".config", "other"), false},
		{filepath.Join(inst, "repo"), false},
	} {
		if got := ProtectedWrite(tc.path, env); got != tc.want {
			t.Errorf("ProtectedWrite(%s) = %v, want %v", tc.path, got, tc.want)
		}
	}
	if ops := gateWrites("rm -rf .clau*", inst, env); len(ops) == 0 {
		t.Error("rm -rf .clau* in the instance: no gate-write")
	}
	for _, cmd := range []string{"rm -rf ..", "mv ../../inst /tmp/elsewhere"} {
		if ops := gateWrites(cmd, filepath.Join(inst, "repo"), env); len(ops) == 0 {
			t.Errorf("%s from a repo: no gate-write", cmd)
		}
	}
}

// TestProtectedWriteFoldsCase: patterns and anchors match with case folded,
// the Kelvin sign included, so a case-insensitive filesystem can't be used to
// reach a protected file under another spelling. A relative path with no
// working directory is matched by pattern only.
func TestProtectedWriteFoldsCase(t *testing.T) {
	env, inst := protectFixture(t)
	for _, p := range []string{
		filepath.Join(inst, ".Claude", "Settings.json"),
		filepath.Join(inst, ".NIWA", "Authority.JSON"),
		filepath.Join(inst, ".claude", "hooKs", "pre_tool_use", "gate-online.sh"),
		filepath.Join(env.Home, ".CONFIG", "Niwa", "config.toml"),
		filepath.Join(inst, "repo", ".GIT", "Hooks", "pre-commit"),
	} {
		if !ProtectedWrite(p, env) {
			t.Errorf("ProtectedWrite(%s) = false, want true", p)
		}
	}
	rel := PathEnv{}
	for _, tc := range []struct {
		path string
		want bool
	}{
		{".claude/settings.json", true},
		{"sub/.Claude/Settings.local.json", true},
		{".mcp.json", true},
		{"notes.txt", false},
		{".claudeish/settings.json", false},
	} {
		if got := ProtectedWrite(tc.path, rel); got != tc.want {
			t.Errorf("ProtectedWrite(%s) with no cwd = %v, want %v", tc.path, got, tc.want)
		}
	}
}

// TestProtectedWriteHardLinkAndPath: an existing file that is a hard link to
// a protected file is protected under its other name, and a file named niwa
// in a PATH directory is protected.
func TestProtectedWriteHardLinkAndPath(t *testing.T) {
	env, inst := protectFixture(t)
	other := filepath.Join(inst, "repo", "copy.json")
	if err := os.Link(filepath.Join(inst, ".niwa", "authority.json"), other); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	if !ProtectedWrite(other, env) {
		t.Error("hard link to the authority record isn't protected")
	}
	bin := filepath.Join(filepath.Dir(env.Home), "bin")
	writeFile(t, filepath.Join(bin, "niwa"), "#!/bin/sh\n")
	env.PATH = []string{bin}
	if !ProtectedWrite(filepath.Join(bin, "niwa"), env) {
		t.Error("niwa on PATH isn't protected")
	}
	if ProtectedWrite(filepath.Join(bin, "other-tool"), env) {
		t.Error("another program on PATH is protected")
	}
}

// TestReleaseStoresAreProtected: the release store and the removal records
// live under ~/.niwa/w-<key>/, which the ~/.niwa anchor covers. A write
// there, by an edit tool's path or a shell write, is gate-write, denied to
// a bound session and to one no dispatch started alike.
func TestReleaseStoresAreProtected(t *testing.T) {
	env, inst := protectFixture(t)
	store := filepath.Join(env.Home, ".niwa", "w-0123abcd")
	writeFile(t, filepath.Join(store, "releases", "inst.json"), "{}\n")
	writeFile(t, filepath.Join(store, "removals", "20260101T000000Z-inst.json"), "{}\n")
	for _, p := range []string{
		filepath.Join(store, "releases", "inst.json"),
		filepath.Join(store, "releases", "new.json"),
		filepath.Join(store, "releases"),
		filepath.Join(store, "removals", "20260101T000000Z-inst.json"),
		filepath.Join(store, "removals", "new.json"),
		filepath.Join(store, "removals"),
		filepath.Join(inst, "repo", "..", "..", "..", "home", ".niwa", "w-0123abcd", "releases", "inst.json"),
	} {
		if !ProtectedWrite(p, env) {
			t.Errorf("ProtectedWrite(%s) = false, want true", p)
		}
	}
	if err := os.Symlink(filepath.Join(store, "releases"), filepath.Join(inst, "repo", "rel")); err != nil {
		t.Fatal(err)
	}
	holder := bound(authority.Autonomous, "", allAuthorities...)
	for _, cmd := range []string{
		"echo '{}' > " + filepath.Join(store, "releases", "inst.json"),
		"cp forged.json " + filepath.Join(store, "releases", "inst.json"),
		"tee " + filepath.Join(store, "removals", "x.json") + " < forged.json",
		"rm " + filepath.Join(store, "removals", "20260101T000000Z-inst.json"),
		"rm -rf " + filepath.Join(store, "releases"),
		"mv " + filepath.Join(store, "releases", "inst.json") + " /tmp/x",
		"cp forged.json rel/inst.json",
	} {
		ops := gateWrites(cmd, filepath.Join(inst, "repo"), env)
		if len(ops) == 0 {
			t.Errorf("%s: no gate-write", cmd)
			continue
		}
		for _, b := range []Binding{holder, notDispatched(false)} {
			v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(b), "default")
			wantVerdict(t, cmd, v, VerdictDeny)
			if v.Rule != RuleGateWrite {
				t.Errorf("%s: rule %q, want gate-write", cmd, v.Rule)
			}
		}
	}
}

// TestLineageStoresAreProtected: the workspace root's lineage store and the
// root copies of the authority records are written only by niwa. A write to
// either, an edit tool's or a shell command's, is gate-write, which every
// session is denied, a holder of every authority included; so is removing
// or renaming either directory.
func TestLineageStoresAreProtected(t *testing.T) {
	env, inst := protectFixture(t)
	root := env.WorkspaceRoot
	copyPath := filepath.Join(root, ".niwa-lineage-authority", "11111111-1111-4111-8111-111111111111.json")
	entryPath := filepath.Join(root, ".niwa-lineage", "11111111-1111-4111-8111-111111111111.json")
	writeFile(t, copyPath, "{}\n")
	writeFile(t, entryPath, "{}\n")
	for _, p := range []string{
		copyPath,
		entryPath,
		filepath.Join(root, ".niwa-lineage-authority"),
		filepath.Join(root, ".niwa-lineage"),
		filepath.Join(root, ".niwa-lineage-authority", "new.json"),
		filepath.Join(root, ".NIWA-LINEAGE", "x.json"),
	} {
		if !ProtectedWrite(p, env) {
			t.Errorf("ProtectedWrite(%s) = false, want true", p)
		}
	}
	holder := bound(authority.Autonomous, "", allAuthorities...)
	for _, cmd := range []string{
		"echo x > ../.niwa-lineage-authority/11111111-1111-4111-8111-111111111111.json",
		"cp payload.json ../.niwa-lineage/11111111-1111-4111-8111-111111111111.json",
		"rm -rf ../.niwa-lineage-authority",
		"mv ../.niwa-lineage ../old",
	} {
		ops := gateWrites(cmd, inst, env)
		if len(ops) == 0 {
			t.Errorf("%s: no gate-write", cmd)
			continue
		}
		v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(holder), "bypassPermissions")
		wantVerdict(t, cmd, v, VerdictDeny)
		if v.Rule != RuleGateWrite {
			t.Errorf("%s: rule %q, want gate-write", cmd, v.Rule)
		}
	}
}
