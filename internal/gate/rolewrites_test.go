package gate

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// roleWritesFixture is protectFixture with two repository checkouts,
// public/dot-niwa and public/niwa, each with a .niwa directory of its own;
// a niwa worktree of each, which the worktree record maps to its repository;
// and a directory dropped by hand into .niwa/worktrees, which no record
// names.
func roleWritesFixture(t *testing.T) (PathEnv, string) {
	t.Helper()
	env, inst := protectFixture(t)
	for _, repo := range []string{"dot-niwa", "niwa"} {
		writeFile(t, filepath.Join(inst, "public", repo, ".git", "HEAD"), "ref: refs/heads/main\n")
		writeFile(t, filepath.Join(inst, "public", repo, ".niwa", "hooks", "pre.sh"), "#!/bin/sh\n")
		writeFile(t, filepath.Join(inst, "public", repo, ".niwa", "workspace.toml"), "[workspace]\n")
	}
	for _, d := range []string{"dot-niwa-aaaa1111", "niwa-bbbb2222", "handmade"} {
		writeFile(t, filepath.Join(inst, ".niwa", "worktrees", d, ".git"), "gitdir: x\n")
		writeFile(t, filepath.Join(inst, ".niwa", "worktrees", d, ".niwa", "hooks", "pre.sh"), "#!/bin/sh\n")
	}
	records := map[string]string{"dot-niwa-aaaa1111": "public/dot-niwa", "niwa-bbbb2222": "public/niwa"}
	env.WorktreeRepo = func(name string) (string, bool) {
		r, ok := records[name]
		return r, ok
	}
	return env, inst
}

// holding is a bound session holding a role whose writes are patterns, with
// declared listing every role's writes the config declares.
func holding(role string, patterns []string, declared ...authority.RoleWrite) Binding {
	b := bound(authority.Autonomous, "")
	for _, p := range patterns {
		w := authority.RoleWrite{Role: role, Pattern: p, Source: authority.SourceLaunchRecord}
		b.RoleWrites = append(b.RoleWrites, w)
		b.DeclaredWrites = append(b.DeclaredWrites, w)
	}
	b.DeclaredWrites = append(b.DeclaredWrites, declared...)
	return b
}

func decideWrite(t *testing.T, cmd, dir string, env PathEnv, b Binding) Verdict {
	t.Helper()
	ops := gateWrites(cmd, dir, env)
	return Decide(Input{Operations: ops, Instance: env.Instance}, Floor(), binder(b), "default")
}

// A session holding a role whose writes entry names a repository's .niwa
// path writes it, as written, through cd, in any case, and in that
// repository's niwa worktree; the verdict names the role and the entry.
func TestRoleWritesLift(t *testing.T) {
	env, inst := roleWritesFixture(t)
	writeFile(t, filepath.Join(inst, "public", "dot-niwa", ".niwa", "hooks", "clean", "a.sh"), "#!/bin/sh\n")
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/hooks/**"})
	for _, cmd := range []string{
		"rm -rf public/dot-niwa/.niwa/hooks/clean",
		"echo x > public/dot-niwa/.niwa/hooks/pre.sh",
		"echo x > PUBLIC/DOT-NIWA/.NIWA/HOOKS/pre.sh",
		"cp a public/dot-niwa/.niwa/hooks/sub/new.sh",
		"cd public/dot-niwa && echo x > .niwa/hooks/pre.sh",
		"rm public/dot-niwa/.niwa/hooks/pre.sh",
		"echo x > .niwa/worktrees/dot-niwa-aaaa1111/.niwa/hooks/pre.sh",
		"echo x > " + filepath.Join(inst, "public", "dot-niwa", ".niwa", "hooks", "pre.sh"),
	} {
		v := decideWrite(t, cmd, inst, env, b)
		wantVerdict(t, cmd, v, VerdictNone)
		if v.Rule != "role:upkeep" || !strings.Contains(v.Reason, "public/dot-niwa/.niwa/hooks/**") {
			t.Errorf("%s: rule %q reason %q, want role:upkeep naming the entry", cmd, v.Rule, v.Reason)
		}
	}

	// A workspace's configuration repository cloned in the instance is source,
	// not the configuration niwa reads (#1216): a role naming its .niwa edits
	// its workspace.toml and adds files beside it, while the instance's own
	// workspace.toml stays gate-write.
	cfg := holding("config-edit", []string{"public/dot-niwa/.niwa/**"})
	for _, cmd := range []string{
		"echo x > public/dot-niwa/.niwa/workspace.toml",
		"cp workspace.toml public/dot-niwa/.niwa/workspace.toml",
		"touch public/dot-niwa/.niwa/new.toml",
		"echo x > .niwa/worktrees/dot-niwa-aaaa1111/.niwa/workspace.toml",
	} {
		v := decideWrite(t, cmd, inst, env, cfg)
		wantVerdict(t, cmd, v, VerdictNone)
		if v.Rule != "role:config-edit" {
			t.Errorf("%s: rule %q, want role:config-edit", cmd, v.Rule)
		}
	}
	wantVerdict(t, "the instance's own workspace.toml", decideWrite(t, "echo x > .niwa/workspace.toml", inst, env, cfg), VerdictDeny, "no role lifts")
}

// A write the held entry doesn't name, one in another repository's worktree
// or in a directory no worktree record names, and one by a session that
// doesn't hold the role, is denied; the reason names the role and entry
// that would lift it, or says a base role's writes entry would, or that no
// role lifts it.
func TestRoleWritesNotLifted(t *testing.T) {
	env, inst := roleWritesFixture(t)
	other := authority.RoleWrite{Role: "config-edit", Pattern: "public/niwa/.niwa/**", Source: "declared"}
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/hooks/**"}, other)
	for _, tc := range []struct {
		cmd  string
		b    Binding
		want string
	}{
		{"echo x > public/dot-niwa/.niwa/workspace.toml", b, "[authority.roles.<name>] writes"},
		{"echo x > public/niwa/.niwa/hooks/pre.sh", b, `role config-edit's writes entry "public/niwa/.niwa/**" lifts it`},
		{"echo x > .niwa/worktrees/niwa-bbbb2222/.niwa/hooks/pre.sh", b, `role config-edit's writes entry "public/niwa/.niwa/**" lifts it`},
		{"echo x > .niwa/worktrees/handmade/.niwa/hooks/pre.sh", b, "no role lifts"},
		{"echo x > public/dot-niwa/.niwa/hooks/pre.sh", holding("other", nil, b.DeclaredWrites...), `role upkeep's writes entry "public/dot-niwa/.niwa/hooks/**" lifts it`},
		{"echo x > public/dot-niwa/.niwa/hooks/pre.sh", notDispatched(false), "[authority.roles.<name>] writes"},
	} {
		v := decideWrite(t, tc.cmd, inst, env, tc.b)
		wantVerdict(t, tc.cmd, v, VerdictDeny, tc.want)
		if v.Rule != RuleGateWrite {
			t.Errorf("%s: rule %q, want gate-write", tc.cmd, v.Rule)
		}
	}

	// A session judged record-unusable never gets the lift.
	u := unusable("bad record")
	u.RoleWrites = b.RoleWrites
	wantVerdict(t, "unusable", decideWrite(t, "echo x > public/dot-niwa/.niwa/hooks/pre.sh", inst, env, u), VerdictDeny)
}

// Nothing an anchor covers, nothing on the never-list, no directory holding
// a protected path, no hard link to a protected file, no symlink whose
// target leaves the entry, no wake file and no glob past its bounds is
// lifted, even by an entry naming the whole .niwa directory; each says no
// role lifts it.
func TestRoleWritesNeverLifted(t *testing.T) {
	env, inst := roleWritesFixture(t)
	hooks := filepath.Join(inst, "public", "dot-niwa", ".niwa", "hooks")
	writeFile(t, filepath.Join(hooks, "held", ".claude", "settings.json"), "{}\n")
	if err := os.Link(filepath.Join(inst, ".niwa", "authority.json"), filepath.Join(hooks, "linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(inst, ".niwa"), filepath.Join(hooks, "to-anchor")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(inst, "public", "niwa", ".niwa", "hooks"), filepath.Join(hooks, "to-other")); err != nil {
		t.Fatal(err)
	}
	// A link whose target is a .niwa directory nested under the entry's own:
	// as written the path has one .niwa, resolved it has two.
	writeFile(t, filepath.Join(inst, "public", "dot-niwa", ".niwa", "inner", ".niwa", "sub", "f"), "")
	if err := os.Symlink(filepath.Join(inst, "public", "dot-niwa", ".niwa", "inner", ".niwa", "sub"), filepath.Join(hooks, "to-nested")); err != nil {
		t.Fatal(err)
	}
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/**"})
	for _, cmd := range []string{
		"echo x > .niwa/authority.json",
		"echo x > public/dot-niwa/.niwa/.claude/settings.json",
		"echo x > public/dot-niwa/.niwa/hooks/.claude/hooks/x",
		"echo x > public/dot-niwa/.niwa/x/.git/config",
		"echo x > public/dot-niwa/.niwa/x/.git/hooks/pre-commit",
		"echo x > public/dot-niwa/.niwa/x/.mcp.json",
		"echo x > public/dot-niwa/.niwa/x/.niwa-launch/y",
		"echo x > public/dot-niwa/.niwa/x/.niwa-lineage/y",
		"echo x > public/dot-niwa/.niwa/x/.niwa-lineage-authority/y",
		"echo x > public/dot-niwa/.niwa/wake/on",
		"echo x > public/dot-niwa/.niwa/sessions/x.json",
		"echo x > public/dot-niwa/.niwa/attach.state",
		"echo x > public/dot-niwa/.niwa/attach.lock",
		"echo x > .niwa/worktrees/dot-niwa-aaaa1111/.niwa/attach.lock",
		// A .niwa nested under the entry's own, as written or resolved.
		"echo x > public/dot-niwa/.niwa/hooks/d/li/.niwa/authority.json",
		"echo x > public/dot-niwa/.niwa/hooks/d/li/.niwa/workspace.toml",
		"echo x > public/dot-niwa/.niwa/.NIWA/x",
		"echo x > .niwa/worktrees/dot-niwa-aaaa1111/.niwa/d/.niwa/authority.json",
		"echo x > public/dot-niwa/.niwa/hooks/to-nested/x",
		// A link made on the line, straight to the instance's .niwa: the path
		// as written has one .niwa and a component that doesn't exist yet.
		"ln -s " + filepath.Join(inst, ".niwa") + " public/dot-niwa/.niwa/hooks/li && echo x > public/dot-niwa/.niwa/hooks/li/authority.json",
		"rm -rf public/dot-niwa/.niwa/hooks/held",
		"rm -rf public/dot-niwa/.niwa/hooks",
		"echo x > public/dot-niwa/.niwa/hooks/linked",
		"echo x > public/dot-niwa/.niwa/hooks/to-anchor/authority.json",
		"rm -rf public/dot-niwa/.niwa",
	} {
		v := decideWrite(t, cmd, inst, env, b)
		wantVerdict(t, cmd, v, VerdictDeny, "no role lifts")
	}
	// A copy into a directory holding one, which names the file instead.
	for _, cmd := range []string{"cp -r src public/dot-niwa/.niwa/hooks", "cp a.sh public/dot-niwa/.niwa/hooks/held"} {
		wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny, "write the destination file in full")
	}
	// The same nested path after a copy or move that could put a link on its
	// way: the line is refused before the path is.
	for _, cmd := range []string{
		"cp -R scratch public/dot-niwa/.niwa/hooks/d && echo x > public/dot-niwa/.niwa/hooks/d/li/.niwa/authority.json",
		"mv scratch public/dot-niwa/.niwa/hooks/d && echo x > public/dot-niwa/.niwa/hooks/d/li/.niwa/workspace.toml",
	} {
		wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny, "gate-write")
	}
	// A symlink whose target leaves the entry: the resolved path is another
	// repository's, which the held entry doesn't name.
	wantVerdict(t, "to-other", decideWrite(t, "echo x > public/dot-niwa/.niwa/hooks/to-other/pre.sh", inst, env, b), VerdictDeny)

	// A glob past its bounds.
	many := filepath.Join(inst, "public", "dot-niwa", ".niwa", "many")
	for i := 0; i <= MaxGlobMatches; i++ {
		writeFile(t, filepath.Join(many, fmt.Sprintf("f%04d", i)), "")
	}
	wantVerdict(t, "glob overflow", decideWrite(t, "rm public/dot-niwa/.niwa/many/*", inst, env, b), VerdictDeny, "no role lifts")
}

// A write whose directory the gate can't place is never lifted.
func TestRoleWritesUnplaced(t *testing.T) {
	env, inst := roleWritesFixture(t)
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/**"})
	for _, cmd := range []string{
		`cd "$X" && echo x > .niwa/hooks/pre.sh`,
	} {
		if v := decideWrite(t, cmd, inst, env, b); v.Verdict == VerdictNone {
			t.Errorf("%s: verdict none (rule %q), want it gated", cmd, v.Rule)
		}
	}
	// With no instance root, nothing is relative to one.
	e := env
	e.Instance = ""
	wantVerdict(t, "no instance", decideWrite(t, "echo x > public/dot-niwa/.niwa/hooks/pre.sh", inst, e, b), VerdictDeny)
}

// The wake and encloses reasons, and the plain gate-write one, say no role
// lifts them.
func TestGateWriteReasonsSayNoRoleLifts(t *testing.T) {
	for _, r := range []string{reasonGateWrite, reasonWakeWrite, reasonGateWriteEncloses} {
		if !strings.Contains(r, "no role lifts") {
			t.Errorf("reason %q does not say no role lifts it", r)
		}
	}
}
