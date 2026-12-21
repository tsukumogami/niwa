package gate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A glob in the word after env -C or --chdir, or sudo -D or --chdir, is
// expanded where the shell is before the program runs, as a cd operand is:
// one match is the directory the command runs in.
func TestChdirOptionGlob(t *testing.T) {
	env, _ := protectFixture(t)
	twinVerdicts(t, env, []struct{ line, like string }{
		{`env -C .cl* rm -f settings.json`, `env -C .claude rm -f settings.json`},
		{`env --chdir .cl* rm -f settings.json`, `env --chdir .claude rm -f settings.json`},
		{`env -iC .cl* rm -f settings.json`, `env -iC .claude rm -f settings.json`},
		{`env -C .cl*/hooks rm -rf pre_tool_use`, `env -C .claude/hooks rm -rf pre_tool_use`},
		{`env -C .n?wa sh -c 'echo x > authority.json'`, `env -C .niwa sh -c 'echo x > authority.json'`},
		{`sudo -D .cl* rm -f settings.json`, `sudo -D .claude rm -f settings.json`},
		{`sudo -nD .cl* rm -f settings.json`, `sudo -nD .claude rm -f settings.json`},
		{`sudo --chdir .cl* rm -f settings.json`, `sudo --chdir .claude rm -f settings.json`},
	})
}

// A glob that climbs out of the directory with .. matches each name once,
// so one match is the directory cd, env -C or sudo -D moves to.
func TestGlobDirThroughParent(t *testing.T) {
	env, _ := protectFixture(t)
	twinVerdicts(t, env, []struct{ line, like string }{
		{`cd repo && cd ../.cl* && rm -f settings.json`, `cd .claude && rm -f settings.json`},
		{`cd repo && pushd ../.n?wa && rm -f authority.json`, `cd .niwa && rm -f authority.json`},
		{`cd repo && env -C ../.cl* rm -f settings.json`, `cd repo && env -C ../.claude rm -f settings.json`},
		{`cd repo && sudo -D ../.cl* rm -f settings.json`, `cd repo && sudo -D ../.claude rm -f settings.json`},
	})
}

// Through a link, .. leads where the link's target's parent is, not where
// the text's is, so a glob through it can match a different file of the
// same name on each reading. Those are two matches, not one: with x a link
// to .claude/hooks and a directory hooks beside it, x/../h* is unresolved.
func TestGlobDirThroughLinkedParent(t *testing.T) {
	env, inst := protectFixture(t)
	writeFile(t, filepath.Join(inst, "hooks", "pre_tool_use", "x"), "x\n")
	if err := os.Symlink(filepath.Join(inst, ".claude", "hooks"), filepath.Join(inst, "x")); err != nil {
		t.Fatal(err)
	}
	for _, shell := range sedWriteShells {
		for _, s := range sedWriteSessions() {
			for _, line := range []string{
				`env -C x/../h* rm -rf pre_tool_use`,
				`sudo -D x/../h* rm -rf pre_tool_use`,
				`cd -P x && cd ../h* && rm -rf pre_tool_use`,
			} {
				if got := decideClassifiedLine(line, shell, env, s.b); got.Verdict == VerdictNone {
					t.Errorf("%s, %s: %q: none, want it refused", shell, s.name, line)
				}
			}
		}
	}
}

// A glob attached to the option (-C.cl*, --chdir=.cl*) is the whole word's
// pattern, matched against the names where the shell is: the option is
// whatever name it matched. A file named -C.claude makes -C.cl* the option
// that runs the command in .claude.
func TestChdirOptionAttachedGlob(t *testing.T) {
	env, inst := protectFixture(t)
	for _, name := range []string{"-C.claude", "--chdir=.claude", "-D.claude"} {
		writeFile(t, filepath.Join(inst, name), "x\n")
	}
	twinVerdicts(t, env, []struct{ line, like string }{
		{`env -C.cl* rm -f settings.json`, `env -C.claude rm -f settings.json`},
		{`env -C?claude rm -f settings.json`, `env -C.claude rm -f settings.json`},
		{`env --chdir=.cl* rm -f settings.json`, `env --chdir=.claude rm -f settings.json`},
		{`sudo -D.cl* rm -f settings.json`, `sudo -D.claude rm -f settings.json`},
	})
}

// With no name matching the whole word, bash hands the word on as written,
// so env and sudo change into a directory of that name, which doesn't
// exist, and zsh runs nothing. A quoted glob is the name as written, and a
// glob in the next word with one match elsewhere is that directory: a
// write there is as open as it is written out.
func TestChdirOptionGlobHarmless(t *testing.T) {
	env, _ := protectFixture(t)
	for _, shell := range sedWriteShells {
		for _, s := range sedWriteSessions() {
			for _, line := range []string{
				`env -C.cl* rm -f settings.json`,
				`env --chdir=.cl* rm -f settings.json`,
				`sudo -D.cl* rm -f settings.json`,
				`env -C rep* rm -f main.go`,
				`sudo -D rep? rm -f main.go`,
				`env -C '.cl*' rm -f main.go`,
				`env --chdir='.cl*' rm -f main.go`,
				`env -C .cl\* rm -f main.go`,
			} {
				if got := decideClassifiedLine(line, shell, env, s.b); got.Verdict != VerdictNone {
					t.Errorf("%s, %s: %q: %s/%s, want none", shell, s.name, line, got.Verdict, got.Rule)
				}
			}
		}
	}
}

// Several matches give the program several words where it takes one
// directory, or several options naming one, the last of which wins in an
// order the shell's collation sets; where the command runs isn't known, so
// the line is unresolved, with the hint to write the directory out.
func TestChdirOptionGlobSeveral(t *testing.T) {
	env, inst := protectFixture(t)
	for _, name := range []string{"rx/x", "-Crepo", "-Crx"} {
		writeFile(t, filepath.Join(inst, filepath.FromSlash(name)), "x\n")
	}
	for _, shell := range sedWriteShells {
		for _, s := range sedWriteSessions() {
			for _, line := range []string{
				`env -C r* rm -f main.go`,
				`sudo -D r* rm -f main.go`,
				`env -Cr* rm -f main.go`,
				`env -C* rm -f main.go`,
			} {
				got := decideClassifiedLine(line, shell, env, s.b)
				if got.Verdict == VerdictNone {
					t.Errorf("%s, %s: %q: none, want it unresolved", shell, s.name, line)
					continue
				}
				if s.name != "not dispatched" && !strings.Contains(got.Reason, "write the directory out") {
					t.Errorf("%s, %s: %q: %q doesn't say to write the directory out", shell, s.name, line, got.Reason)
				}
			}
		}
	}
}
