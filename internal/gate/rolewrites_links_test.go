package gate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

const (
	wantFullPath = "write the file's full path, with no .. and no link on the way"
	wantLink     = "a symbolic link"
)

// linkedHooks is roleWritesFixture with links in both hooks directories, the
// checkout's and its recorded worktree's:
//
//	own     to the instance's .niwa/sub-<n>, which holds t, a link back to
//	        pre.sh, and d, a directory
//	down    to that d
//	out     to the other repository's hooks, which hold t too
//	same    to pre.sh
//	near    to n, a directory beside it
//	gone    to a name that doesn't exist
//	n/li    to pre.sh, in a directory of its own
func linkedHooks(t *testing.T) (PathEnv, string) {
	t.Helper()
	env, inst := roleWritesFixture(t)
	others := map[string]string{
		hooksRel:   "public/niwa/.niwa/hooks",
		wtHooksRel: ".niwa/worktrees/niwa-bbbb2222/.niwa/hooks",
	}
	for h, other := range others {
		hooks := filepath.Join(inst, filepath.FromSlash(h))
		sub := filepath.Join(inst, ".niwa", "sub-"+strings.ReplaceAll(filepath.Dir(filepath.Dir(h)), "/", "-"))
		for _, d := range []string{filepath.Join(sub, "d"), filepath.Join(hooks, "n"), filepath.Join(hooks, "held")} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		pre := filepath.Join(hooks, "pre.sh")
		out := filepath.Join(inst, filepath.FromSlash(other))
		linkTo(t, sub, filepath.Join(hooks, "own"))
		linkTo(t, filepath.Join(sub, "d"), filepath.Join(hooks, "down"))
		linkTo(t, out, filepath.Join(hooks, "out"))
		linkTo(t, pre, filepath.Join(sub, "t"))
		linkTo(t, pre, filepath.Join(out, "t"))
		linkTo(t, "pre.sh", filepath.Join(hooks, "same"))
		linkTo(t, "n", filepath.Join(hooks, "near"))
		linkTo(t, "nothing-here", filepath.Join(hooks, "gone"))
		linkTo(t, "../pre.sh", filepath.Join(hooks, "held", "li"))
	}
	return env, inst
}

// A command that changes a link itself changes the directory the link is in,
// not the file it leads to, so a role lifts none whose path goes through a
// link: the link may lead out of the entries and hold one that leads back.
func TestRoleWritesLinkItself(t *testing.T) {
	env, inst := linkedHooks(t)
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/**"})
	inHooks([]string{
		"rm H/out/t",
		"rm -f H/own/t",
		"rm -rf H/own/t",
		"ln -sf a H/out/t",
		"ln -s -f a H/own/t",
		"mv H/pre.sh H/own/t",
		"mv H/own/t H/a.sh",
		"install a.sh H/own/t",
		"cp -a a.sh H/own/t",
		"cd H/own && rm t",
		"cd H/out && ln -sf a t",
		"cd H/own && mv t u",
		// The last name is the link.
		"rm H/same",
		"rm H/gone",
		"rm -rf H/near",
		"rm -rf H/near/",
		"mv H/same H/a.sh",
		"ln -sf a H/same",
		"install a.sh H/same",
	}, func(cmd string) {
		v := decideWrite(t, cmd, inst, env, b)
		wantVerdict(t, cmd, v, VerdictDeny)
		if strings.Contains(v.Reason, "full path") && !strings.Contains(cmd, "cp ") {
			t.Errorf("%s: reason %q, want none that says to write a path naming another file", cmd, v.Reason)
		}
	})
	// From a directory reached through a link, the name above it.
	for _, h := range []string{hooksRel, wtHooksRel} {
		dir := filepath.Join(inst, filepath.FromSlash(h), "down")
		for _, cmd := range []string{"rm ../t", "ln -sf a ../t", "cd .. && rm t", "mv ../t " + filepath.Join(inst, filepath.FromSlash(h), "a.sh")} {
			wantVerdict(t, cmd+" in "+dir, decideWrite(t, cmd, dir, env, b), VerdictDeny)
		}
	}
	// An edit tool's path has no line to read.
	for _, h := range []string{hooksRel, wtHooksRel} {
		for _, p := range []string{"own/t", "out/t", "same", "gone", "near", "near/a.sh"} {
			if got := LiftPath(filepath.Join(inst, filepath.FromSlash(h), filepath.FromSlash(p)), env); got != "" {
				t.Errorf("LiftPath(%s/%s) = %q, want none", h, p, got)
			}
		}
	}
}

// A path with a .. in it or through a link is refused even where the file is
// one the role writes, and the reason says to write its full path.
func TestRoleWritesFullPathReason(t *testing.T) {
	env, inst := linkedHooks(t)
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/hooks/**"})
	elsewhere := holding("other", nil, b.DeclaredWrites...)
	abs := filepath.Join(inst, filepath.FromSlash(hooksRel), "a.sh")
	lines := []string{
		"echo x > H/n/../a.sh",
		"tee H/n/../a.sh < a",
		"rm H/n/../pre.sh",
		"cp a.sh H/n/../a.sh",
		"cp a.sh H/n/../n/",
		"mv H/pre.sh H/n/../a.sh",
		"cd H/n && echo x > ../a.sh",
		"cd H/n && cd .. && echo x > a.sh",
		"cd H/n/.. && rm pre.sh",
		// Through a link, or to one.
		"echo x > H/near/a.sh",
		"echo x > H/same",
		"chmod +x H/same",
		"cp a.sh H/near/",
		"cd H/near && echo x > a.sh",
		"cd H/near && rm a.sh",
		// The path is in full, after a cd that goes up.
		"cd H/.. && echo x > " + abs,
		"cd H/n/.. && cd '" + inst + "' && echo x > H/a.sh",
	}
	inHooks(lines, func(cmd string) {
		wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny, wantFullPath, "no role lifts")
		wantVerdict(t, cmd+" with no role", decideWrite(t, cmd, inst, env, elsewhere), VerdictDeny, wantFullPath, "drop any cd with a .. in it")
	})
}

// Where the program, its form or the entries would refuse the full path too,
// the reason names that instead.
func TestRoleWritesOtherReasonsFirst(t *testing.T) {
	env, inst := linkedHooks(t)
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/hooks/**"}, authority.RoleWrite{Role: "other", Pattern: "public/niwa/.niwa/hooks/one.sh", Source: "declared"})
	for cmd, want := range map[string]string{
		"sed -i '' s/a/b/ H/n/../pre.sh":               "the program sed",
		"python3 gen.py > H/n/../a.sh":                 "the program python3",
		"python3 gen.py > H/near/a.sh":                 "the program python3",
		"cp -P a.sh H/n/../a.sh":                       "the option -P",
		"echo x > H/n/../a.sh && echo y > H/n/../b.sh": "more than one command",
		"rm H/n/../*.sh":                               "a glob (name the files)",
		"tee H/n/../a.sh notes.txt < a":                "a path outside the role's entries",
		"rm H/n/../same":                               wantLink,
		"rm H/same":                                    wantLink,
		// A copy into a directory that holds a link.
		"cp a.sh H/held/":        "write the destination file in full",
		"cp a.sh H/held":         "write the destination file in full",
		"cp a.sh H/n/../held/":   "write the destination file in full",
		"cd H/n && cp a ../held": "write the destination file in full",
		// A file no entry names, and one no role writes.
		"echo x > H/../workspace.toml":  "[authority.roles.<name>] writes",
		"echo x > H/out/pre.sh":         "[authority.roles.<name>] writes",
		"echo x > H/own/a.sh":           "no role lifts",
		"echo x > H/n/../.mcp.json":     "no role lifts",
		"rm -rf H/n/../held":            "no role lifts",
		"echo x > H/../wake/../a/wake/": "gate-write",
	} {
		inHooks([]string{cmd}, func(cmd string) {
			v := decideWrite(t, cmd, inst, env, b)
			wantVerdict(t, cmd, v, VerdictDeny, want)
			if strings.Contains(v.Reason, "full path") {
				t.Errorf("%s: reason %q, want none naming the full path", cmd, v.Reason)
			}
		})
	}
}

// The hook finds the instance root with its links followed, so under a linked
// parent directory a path is lifted written that way, and one through the
// link, or relative to a directory reached through it, is refused. The reason
// says to write it with no link on the way. TestGateHookRoleWritesUnderALinkedParent
// runs the hook.
func TestRoleWritesUnderALinkedParent(t *testing.T) {
	env, real := roleWritesFixture(t)
	real, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(t.TempDir(), "link")
	linkTo(t, filepath.Dir(filepath.Dir(real)), parent)
	linked := filepath.Join(parent, "ws", "inst")
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/hooks/**"})
	lines := func(dir string) []string {
		return []string{
			"echo x > H/pre.sh",
			"echo x > H/a.sh",
			"echo x > H/new/sub/a.sh",
			"echo x > " + dir + "/H/a.sh",
			"cd H && echo x > a.sh",
			"cd '" + dir + "' && cd H && rm pre.sh",
			"cp a.sh H/",
			"cp a.sh H/new/a.sh",
			"cp -R tmpl H/new",
			"rm H/pre.sh",
			"mv H/pre.sh H/b.sh",
			"ln -s a.sh H/b.sh",
		}
	}
	e := env
	e.Instance, e.WorkspaceRoot = real, filepath.Dir(real)
	inHooks(lines(real), func(cmd string) {
		v := decideWrite(t, cmd, real, e, b)
		wantVerdict(t, cmd, v, VerdictNone)
		if v.Rule != "role:upkeep" {
			t.Errorf("%s: rule %q, want role:upkeep", cmd, v.Rule)
		}
	})
	inHooks([]string{"echo x > " + real + "/H/a.sh", "cd '" + real + "' && cd H && rm pre.sh"}, func(cmd string) {
		wantVerdict(t, cmd+" from the linked root", decideWrite(t, cmd, linked, e, b), VerdictNone)
	})
	inHooks(lines(linked), func(cmd string) {
		wantVerdict(t, cmd+" from the linked root", decideWrite(t, cmd, linked, e, b), VerdictDeny, wantFullPath)
	})
	inHooks([]string{"echo x > " + linked + "/H/a.sh", "cd '" + linked + "' && cd H && rm pre.sh"}, func(cmd string) {
		wantVerdict(t, cmd, decideWrite(t, cmd, real, e, b), VerdictDeny, wantFullPath)
	})
}

// A component niwa can't look at means no lift, whatever is below it.
func TestRoleWritesUnreadableComponent(t *testing.T) {
	env, inst := roleWritesFixture(t)
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/**"})
	// pre.sh is a file, so a name below it is an error other than one that
	// doesn't exist.
	inHooks([]string{"echo x > H/pre.sh/a.sh", "rm -rf H/pre.sh/a/b"}, func(cmd string) {
		wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny, "no role lifts")
	})
}
