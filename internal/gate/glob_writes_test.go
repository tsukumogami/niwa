package gate

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// overTree fills dir with more directory entries than MaxGlobEntries: 110
// directories of 92 files each, so a glob reading every directory goes over.
// Each directory holds a cache directory too, and the first holds a .bin
// directory of links into the others, as an npm tree does.
func overTree(t *testing.T, dir string) {
	t.Helper()
	for i := 0; i < 110; i++ {
		d := filepath.Join(dir, fmt.Sprintf("d%03d", i))
		for j := 0; j < 92; j++ {
			writeFile(t, filepath.Join(d, fmt.Sprintf("f%02d.x", j)), "")
		}
		writeFile(t, filepath.Join(d, "cache", "c"), "")
	}
	if err := os.MkdirAll(filepath.Join(dir, ".bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../d000/f00.x", filepath.Join(dir, ".bin", "tool")); err != nil {
		t.Fatal(err)
	}
}

// globWritesFixture is roleWritesFixture with an over-budget node_modules
// tree in public/niwa and in its niwa worktree, and public/dot-niwa's
// node_modules a link to public/niwa's.
func globWritesFixture(t *testing.T) (PathEnv, string) {
	t.Helper()
	env, inst := roleWritesFixture(t)
	overTree(t, filepath.Join(inst, "public", "niwa", "node_modules"))
	overTree(t, filepath.Join(inst, ".niwa", "worktrees", "niwa-bbbb2222", "node_modules"))
	if err := os.Symlink(filepath.Join(inst, "public", "niwa", "node_modules"), filepath.Join(inst, "public", "dot-niwa", "node_modules")); err != nil {
		t.Fatal(err)
	}
	return env, inst
}

// holdingGlob is a bound session holding a role whose glob_writes are
// patterns, with declared listing every role's glob_writes the config
// declares.
func holdingGlob(role string, patterns []string, declared ...authority.RoleWrite) Binding {
	b := bound(authority.Autonomous, "")
	for _, p := range patterns {
		w := authority.RoleWrite{Role: role, Pattern: p, Source: authority.SourceLaunchRecord}
		b.RoleGlobWrites = append(b.RoleGlobWrites, w)
		b.DeclaredGlobWrites = append(b.DeclaredGlobWrites, w)
	}
	b.DeclaredGlobWrites = append(b.DeclaredGlobWrites, declared...)
	return b
}

// A session holding a role whose glob_writes entry names the directory an
// over-budget glob removal starts in, or one above it, removes through the
// glob, from any directory and in the repository's niwa worktree, and the
// verdict names the role and the entry. A link in the part the gate read
// that leads nowhere protected doesn't stop it.
func TestGlobWritesLift(t *testing.T) {
	env, inst := globWritesFixture(t)
	b := holdingGlob("deps", []string{"public/*/node_modules"})
	nm := filepath.Join(inst, "public", "niwa", "node_modules")
	wt := filepath.Join(inst, ".niwa", "worktrees", "niwa-bbbb2222")
	for _, tc := range []struct{ cmd, dir string }{
		{"cd public/niwa/node_modules && rm -rf **/cache", inst},
		{"cd public/niwa/node_modules && rm -f **/*.x", inst},
		{"rm -rf public/niwa/node_modules/**", inst},
		{"cd public/niwa/node_modules && rmdir **/cache", inst},
		{"rm -rf **/cache", nm},
		{"rm -rf node_modules/**", filepath.Join(inst, "public", "niwa")},
		{"cd public/niwa && rm -rf node_modules/**", inst},
		{"cd .niwa/worktrees/niwa-bbbb2222/node_modules && rm -rf **/cache", inst},
		{"rm -rf **/cache", filepath.Join(wt, "node_modules")},
		{"cd " + nm + " && rm -rf **/cache", inst},
		{"rm -rf " + nm + "/**", inst},
	} {
		if ops := gateWrites(tc.cmd, tc.dir, env); len(ops) == 0 {
			t.Fatalf("%s: no gate-write, want the glob over its bounds", tc.cmd)
		}
		v := decideWrite(t, tc.cmd, tc.dir, env, b)
		wantVerdict(t, tc.cmd, v, VerdictNone)
		if v.Rule != "role:deps" || !strings.Contains(v.Reason, "glob_writes entry public/*/node_modules") {
			t.Errorf("%s: rule %q reason %q, want role:deps naming the entry", tc.cmd, v.Rule, v.Reason)
		}
	}
}

// Past the bounds, nothing but a removal is lifted, and a removal is lifted
// only when its directory is at or under a held entry, can mean one place,
// isn't protected or above anything protected, its pattern can't name a
// protected path, and the part the gate read holds no protected name and no
// link to a protected path. A role's writes entries never lift it, a
// glob_writes entry never lifts a protected write, and a session that
// doesn't hold the role, or whose record is unusable, isn't lifted.
func TestGlobWritesNotLifted(t *testing.T) {
	env, inst := globWritesFixture(t)
	nm := "public/niwa/node_modules"
	b := holdingGlob("deps", []string{"public/*/node_modules"})

	// Not a removal, or not one the role's entries name: nothing lifts it.
	for _, cmd := range []string{
		"touch " + nm + "/*/*.x",
		"echo x > " + nm + "/*/*.x",
		"tee " + nm + "/*/*.x",
		"sed -i s/a/b/ " + nm + "/*/*.x",
		"cp x " + nm + "/*/*.x",
		"mv " + nm + "/*/*.x /tmp/out/",
		"chmod 644 " + nm + "/*/*.x",
		// The pattern could name a protected path.
		"rm -rf " + nm + "/**/.git",
		"rm -rf " + nm + "/*/.c*/settings.json",
		"rm -rf " + nm + "/**/.niwa",
		"rm -f " + nm + "/**/.mcp.json",
		// A .. or a link on the way to the directory it starts in.
		"rm -rf public/niwa/../niwa/node_modules/**/cache",
		"rm -rf public/dot-niwa/node_modules/**/cache",
		// The directory holds a .git and a .niwa, which the read part shows.
		"rm -rf public/niwa/**/cache",
		// The instance root, above the gate's own files.
		"rm -rf **/cache",
		// A ** that isn't the pattern's first component, which bash's
		// globstar reads through a linked directory.
		"rm -rf " + nm + "/**/cache",
		"rm -f " + nm + "/**/*.x",
		"rmdir " + nm + "/**/cache",
		"cd public/niwa && rm -rf node_modules/**/cache",
		"cd public/niwa/node_modules && rm -rf ./**/cache",
	} {
		v := decideWrite(t, cmd, inst, env, b)
		wantVerdict(t, cmd, v, VerdictDeny, "no role lifts")
		if v.Rule != RuleGateWrite {
			t.Errorf("%s: rule %q, want gate-write", cmd, v.Rule)
		}
	}

	// A removal a glob_writes entry could lift, refused with the entry that
	// would, or the key that could.
	rm := "cd " + nm + " && rm -rf **/cache"
	other := authority.RoleWrite{Role: "deps", Pattern: "public/*/node_modules", Source: authority.SourceDeclared}
	writesOnly := holding("upkeep", []string{"public/niwa/.niwa/**"})
	u := unusable("bad record")
	u.RoleGlobWrites = b.RoleGlobWrites
	for _, tc := range []struct {
		label string
		b     Binding
		want  string
	}{
		{"another entry", holdingGlob("dist", []string{"public/dot-niwa/node_modules"}), "[authority.roles.<name>] glob_writes"},
		{"declared, not held", holdingGlob("other", nil, other), `role deps's glob_writes entry "public/*/node_modules" lifts it`},
		{"writes only", writesOnly, "[authority.roles.<name>] glob_writes"},
		{"not dispatched", notDispatched(false), "[authority.roles.<name>] glob_writes"},
		{"unusable", u, "glob_writes"},
	} {
		v := decideWrite(t, rm, inst, env, tc.b)
		wantVerdict(t, tc.label, v, VerdictDeny, tc.want, "removes more than the gate can check")
		if v.Rule != RuleGateWrite {
			t.Errorf("%s: rule %q, want gate-write", tc.label, v.Rule)
		}
	}

	// A glob_writes entry lifts no protected write: a literal one, one inside
	// the bounds, or one past them that starts under a .niwa.
	many := filepath.Join(inst, "public", "niwa", ".niwa", "many")
	for i := 0; i <= MaxGlobMatches; i++ {
		writeFile(t, filepath.Join(many, fmt.Sprintf("f%04d", i)), "")
	}
	writeFile(t, filepath.Join(inst, "public", "niwa", "node_modules", "d000", ".git", "config"), "")
	wide := holdingGlob("wide", []string{"public/niwa"})
	for _, cmd := range []string{
		"rm -rf public/niwa/node_modules/d000/.git",
		"rm -rf public/niwa/node_modules/d00?/.git",
		"rm public/niwa/.niwa/many/*",
	} {
		wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, wide), VerdictDeny, "no role lifts")
	}
	// A write a writes entry could lift keeps that key's reason.
	v := decideWrite(t, "echo x > public/niwa/.niwa/hooks/pre.sh", inst, env, wide)
	wantVerdict(t, "under .niwa", v, VerdictDeny, "[authority.roles.<name>] writes list")
	if strings.Contains(v.Reason, "glob_writes") {
		t.Errorf("under .niwa: reason %q names glob_writes, which doesn't lift it", v.Reason)
	}
}

// A protected name, or a link to a protected path, in the part of the tree
// the gate read stops the lift.
func TestGlobWritesReadPartStops(t *testing.T) {
	for _, tc := range []struct {
		label string
		plant func(t *testing.T, nm, inst string)
	}{
		{".git", func(t *testing.T, nm, _ string) { writeFile(t, filepath.Join(nm, "d000", ".git", "HEAD"), "") }},
		{".niwa", func(t *testing.T, nm, _ string) { writeFile(t, filepath.Join(nm, "aa", ".niwa", "x"), "") }},
		{".claude", func(t *testing.T, nm, _ string) { writeFile(t, filepath.Join(nm, ".claude", "settings.json"), "{}") }},
		{"link", func(t *testing.T, nm, inst string) {
			if err := os.Symlink(filepath.Join(inst, ".claude"), filepath.Join(nm, "d000", "cl")); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			env, inst := roleWritesFixture(t)
			nm := filepath.Join(inst, "public", "niwa", "node_modules")
			overTree(t, nm)
			tc.plant(t, nm, inst)
			b := holdingGlob("deps", []string{"public/*/node_modules"})
			cmd := "cd public/niwa/node_modules && rm -rf **/cache"
			wantVerdict(t, tc.label, decideWrite(t, cmd, inst, env, b), VerdictDeny, "no role lifts")
		})
	}
}
