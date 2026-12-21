package gate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// globLinkFixture is roleWritesFixture with an over-budget node_modules tree
// in public/niwa, the tree glob_writes entry public/*/node_modules names.
func globLinkFixture(t *testing.T) (PathEnv, string, string) {
	t.Helper()
	env, inst := roleWritesFixture(t)
	nm := filepath.Join(inst, "public", "niwa", "node_modules")
	overTree(t, nm)
	return env, inst, nm
}

func wantNoGlobLift(t *testing.T, label string, v Verdict) {
	t.Helper()
	if v.Verdict != VerdictDeny || v.Rule == "role:deps" {
		t.Errorf("%s: %s/%s (%s), want a deny no role lifts", label, v.Verdict, v.Rule, v.Reason)
	}
}

func wantGlobLift(t *testing.T, label string, v Verdict) {
	t.Helper()
	if v.Verdict != VerdictNone || v.Rule != "role:deps" {
		t.Errorf("%s: %s/%s (%s), want none, lifted by role:deps", label, v.Verdict, v.Rule, v.Reason)
	}
}

// A glob_writes entry vouches only for the real directories below its root:
// a pattern is lifted only as the root, then whole ** components, then one
// last name, so nothing before the last name can follow a link the gate
// didn't read. A link in the part the expansion never read, to the gate's
// own files, is reached by every other form.
func TestGlobWritesFollowNoLink(t *testing.T) {
	env, inst, nm := globLinkFixture(t)
	if err := os.Symlink(filepath.Join(inst, ".claude"), filepath.Join(nm, "d109", "sub")); err != nil {
		t.Fatal(err)
	}
	b := holdingGlob("deps", []string{"public/*/node_modules"})
	n := "public/niwa/node_modules"
	for _, shell := range sedWriteShells {
		for _, cmd := range []string{
			"rm -rf " + n + "/*/*/hooks",
			"rm -rf " + n + "/**/sub/hooks",
			"rm -rf " + n + "/*/*/",
			"rm -f " + n + "/*/*/settings.json",
			"rm -f " + n + "/*/*.x",
			"rm -rf " + n + "/d0*/**",
			"rmdir " + n + "/*/*",
			// A trailing slash makes rm follow a link at the last name.
			"rm -rf " + n + "/**/",
			"rm -rf " + n + "/**/sub/",
			"rm -rf " + n + "/**/cache/",
			"rm -rf " + n + "/**/cache/.",
			// Only an exact ** component counts: zsh's ***/ follows links,
			// and ** inside a word is *.
			"rm -rf " + n + "/***/*.x",
			"rm -rf " + n + "/d**/*.x",
			"rm -rf " + n + "/**0/*.x",
			// Without globstar a ** is a *, so a second one may stand for a
			// link the expansion never read.
			"rm -rf " + n + "/**/**/hooks",
		} {
			wantNoGlobLift(t, shell+" "+cmd, decideSedWrite(cmd, shell, b, env))
		}
	}
	// A glob qualifier or an extended glob is never a lift: zsh's (@) and
	// (-/) and bash's @(...) choose by what a link leads to.
	for _, cmd := range []string{
		"rm -rf " + n + "/**/cache(N)",
		"rm -rf " + n + "/**/*(@)",
		"rm -rf " + n + "/**/*(-/)",
	} {
		wantNoGlobLift(t, "zsh "+cmd, decideSedWrite(cmd, "/bin/zsh", b, env))
	}
	cmd := "shopt -s extglob; rm -rf " + n + "/**/@(cache)"
	wantNoGlobLift(t, "bash "+cmd, decideSedWrite(cmd, "/bin/bash", b, env))
}

// The forms the entry still lifts with that link in place, run by the
// system's rm: a ** that is the pattern's first component, from the
// directory the entry names, then one last name; and a ** that is the last
// name. bash skips a linked directory only where every directory component
// is ** (its glob.c all-** case), and rm takes a link a trailing ** matches
// off by its name (POSIX rm: the links themselves are removed, not
// followed).
func TestGlobWritesLiftWithUnreadLink(t *testing.T) {
	env, inst, nm := globLinkFixture(t)
	if err := os.Symlink(filepath.Join(inst, ".claude"), filepath.Join(nm, "d109", "sub")); err != nil {
		t.Fatal(err)
	}
	b := holdingGlob("deps", []string{"public/*/node_modules"})
	n := "public/niwa/node_modules"
	for _, shell := range sedWriteShells {
		for _, cmd := range []string{
			"cd " + n + " && rm -rf **/cache",
			"cd " + n + " && rm -f **/*.x",
			"cd " + n + " && rmdir **/cache",
			"cd " + n + " && command rm -rf **/cache",
			"cd " + n + " && env rm -rf **/cache",
			"cd " + n + " && sudo rm -rf **/cache",
			"cd " + n + " && /bin/rm -rf **/cache",
			"cd " + n + " && echo start && rm -rf **/cache",
			"rm -rf " + n + "/**",
			"cd public/niwa && rm -rf node_modules/**",
		} {
			wantGlobLift(t, shell+" "+cmd, decideSedWrite(cmd, shell, b, env))
		}
	}
}

// bash's globstar adds a linked directory to what a ** before the last name
// matches, without going into it, and then opens every match to find the
// last name, which follows the link. Only a ** that is the pattern's first
// component, which bash expands without linked directories, is lifted: the
// line itself is read as either shell may run it, and text a shell -c runs
// is never lifted, zsh's included.
func TestGlobWritesStarStarFollowsLinkInBash(t *testing.T) {
	n := "public/niwa/node_modules"
	b := holdingGlob("deps", []string{"public/*/node_modules"})
	for _, tc := range []struct {
		label string
		plant func(t *testing.T, nm, inst string)
		rms   []string
	}{
		// A directory below the root that is a link to the gate's files.
		{"va", func(t *testing.T, nm, inst string) {
			if err := os.Symlink(filepath.Join(inst, ".claude"), filepath.Join(nm, "d109", "sub")); err != nil {
				t.Fatal(err)
			}
		}, []string{n + "/**/hooks", n + "/**/cache", n + "/**/sub"}},
		// A root entry linked to a directory below the root, which holds
		// the link.
		{"vc", func(t *testing.T, nm, inst string) {
			if err := os.Symlink(filepath.Join(nm, "d109"), filepath.Join(nm, "lodash")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(inst, ".claude"), filepath.Join(nm, "d109", "sub")); err != nil {
				t.Fatal(err)
			}
		}, []string{n + "/**/hooks"}},
		// The last name's directory is itself the link.
		{"vg", func(t *testing.T, nm, inst string) {
			if err := os.Symlink(filepath.Join(inst, ".claude"), filepath.Join(nm, "d109", "hooks")); err != nil {
				t.Fatal(err)
			}
		}, []string{n + "/**/hooks"}},
	} {
		env, inst, nm := globLinkFixture(t)
		tc.plant(t, nm, inst)
		for _, rm := range tc.rms {
			for _, shell := range sedWriteShells {
				for _, cmd := range []string{
					"rm -rf " + rm,
					"cd public/niwa && rm -rf " + strings.TrimPrefix(rm, "public/niwa/"),
					"rm -rf " + filepath.Join(inst, rm),
					"bash -c 'rm -rf " + rm + "'",
					"sh -c 'rm -rf " + rm + "'",
				} {
					wantNoGlobLift(t, tc.label+" "+shell+" "+cmd, decideSedWrite(cmd, shell, b, env))
				}
				// From the root, with ** first, bash leaves linked
				// directories out of what ** matches.
				cmd := "cd " + n + " && rm -rf " + strings.TrimPrefix(rm, n+"/")
				wantGlobLift(t, tc.label+" "+shell+" "+cmd, decideSedWrite(cmd, shell, b, env))
			}
		}
		// Text only zsh runs, whose **/ follows no link, isn't lifted
		// either: no shell's -c text is.
		if tc.label == "va" {
			for _, shell := range sedWriteShells {
				for _, cmd := range []string{
					"zsh -c 'rm -rf " + n + "/**/cache'",
					"zsh -c 'cd " + n + " && rm -rf **/cache'",
				} {
					wantNoGlobLift(t, shell+" "+cmd, decideSedWrite(cmd, shell, b, env))
				}
			}
		}
	}
	// No link at all: the shape alone stops it where bash may run the line.
	env, _, _ := globLinkFixture(t)
	for _, shell := range sedWriteShells {
		cmd := "rm -rf " + n + "/**/cache"
		wantNoGlobLift(t, shell+" "+cmd, decideSedWrite(cmd, shell, b, env))
	}
}

// A ** before the last name is a * where globstar is off, and the gate can't
// tell whether it is, so a link among the root's own entries stops the lift
// even when it leads nowhere protected.
func TestGlobWritesRootLinkStops(t *testing.T) {
	env, _, nm := globLinkFixture(t)
	if err := os.Symlink(t.TempDir(), filepath.Join(nm, "lk")); err != nil {
		t.Fatal(err)
	}
	b := holdingGlob("deps", []string{"public/*/node_modules"})
	for _, shell := range sedWriteShells {
		cmd := "cd public/niwa/node_modules && rm -rf **/cache"
		wantNoGlobLift(t, shell+" "+cmd, decideSedWrite(cmd, shell, b, env))
		// One last name follows no link: the removal takes the name, and
		// inside the bounds needs no lift.
		cmd = "rm -rf public/niwa/node_modules/*"
		wantVerdict(t, shell+" "+cmd, decideSedWrite(cmd, shell, b, env), VerdictNone)
	}
}

// A link among the root's entries that leads to a directory below the root,
// as pnpm lays out node_modules, keeps the lift: the entry vouches for that
// directory.
func TestGlobWritesRootLinkBelowLifts(t *testing.T) {
	env, _, nm := globLinkFixture(t)
	if err := os.Symlink(filepath.Join(nm, "d000"), filepath.Join(nm, "lodash")); err != nil {
		t.Fatal(err)
	}
	b := holdingGlob("deps", []string{"public/*/node_modules"})
	for _, shell := range sedWriteShells {
		cmd := "cd public/niwa/node_modules && rm -rf **/cache"
		wantGlobLift(t, shell+" "+cmd, decideSedWrite(cmd, shell, b, env))
	}
}

// A set that only turns on errexit, xtrace or nounset leaves the lift.
func TestGlobWritesPlainSetLifts(t *testing.T) {
	env, _, _ := globLinkFixture(t)
	b := holdingGlob("deps", []string{"public/*/node_modules"})
	for _, shell := range sedWriteShells {
		for _, pre := range []string{"set -e; ", "set -eux && ", "set +x; ", "set -- a b; ", "set -eo pipefail; "} {
			cmd := pre + "cd public/niwa/node_modules && rm -rf **/cache"
			wantGlobLift(t, shell+" "+cmd, decideSedWrite(cmd, shell, b, env))
		}
	}
}

// A line that may make a link, or run something the gate can't read, is
// never lifted: the link needn't exist before the line runs.
func TestGlobWritesLinkMakingLine(t *testing.T) {
	env, _, _ := globLinkFixture(t)
	b := holdingGlob("deps", []string{"public/*/node_modules"})
	n := "public/niwa/node_modules"
	for _, shell := range sedWriteShells {
		for _, pre := range []string{
			`ln -s "$PWD/.claude" ` + n + `/d109/zz; `,
			`ln -s "$PWD/.claude" ` + n + `/d109/zz && `,
			"link a " + n + "/d000/b; ",
			"cp -s a " + n + "/d000/b; ",
			"cp -l a " + n + "/d000/b; ",
			"cp -R a " + n + "/d000/; ",
			"mv a " + n + "/d000/; ",
			"rsync -a a/ " + n + "/d000/; ",
			"tar xf a.tar; ",
			"unzip a.zip; ",
			"git checkout x; ",
			"git worktree add ../w; ",
			"git clone u d; ",
			"./build.sh; ",
			"f() { ln -s a b; }; ",
			`eval "$x"; `,
			"x=$(ln -s a b); ",
			// set writes zsh's path array, or an option that changes
			// what a name or a glob means, as PATH= does.
			"set -A path /tmp/x; ",
			"set -A path /tmp/x && ",
			"set +A path /tmp/x; ",
			"set -eA path /tmp/x; ",
			"set -o globstarshort; ",
			"set +o nullglob; ",
			`set "$x"; `,
			"command set -A path /tmp/x; ",
			"builtin set -A path /tmp/x; ",
			`\set -A path /tmp/x; `,
			"'set' -A path /tmp/x; ",
			"command set -o globstarshort; ",
			"builtin set -o chaselinks; ",
			"x=1 set -A path /tmp/x; ",
			"{ set -A path /tmp/x; }; ",
			"(set -A path /tmp/x); ",
			"set -A path /tmp/x | cat; ",
			"command -p set -A path /tmp/x; ",
			"setopt globstarshort; ",
			"unsetopt bareglobqual; ",
			"builtin setopt chaselinks; ",
		} {
			for _, rm := range []string{"cd " + n + " && rm -rf **/cache", "rm -rf " + n + "/*/*/hooks"} {
				cmd := pre + rm
				wantNoGlobLift(t, shell+" "+cmd, decideSedWrite(cmd, shell, b, env))
			}
		}
	}
}
