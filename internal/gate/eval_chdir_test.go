package gate

import (
	"os"
	"path/filepath"
	"testing"
)

// dirLinkFixture is protectFixture with lk2 and -, at the top, and
// build/a/cl, below the first level of build, all symbolic links to .claude.
// src holds names .claude has no file of: settings.local.json and
// hooks/x.sh.
func dirLinkFixture(t *testing.T) PathEnv {
	t.Helper()
	env, inst := protectFixture(t)
	for _, p := range []string{"build/a/b.o", ".claude/settings.json", "src/settings.local.json", "src/hooks/x.sh", "src/main.go"} {
		writeFile(t, filepath.Join(inst, filepath.FromSlash(p)), "x\n")
	}
	for _, l := range []string{"lk2", "-", "build/a/cl"} {
		if err := os.Symlink(filepath.Join(inst, ".claude"), filepath.Join(inst, filepath.FromSlash(l))); err != nil {
			t.Fatal(err)
		}
	}
	return env
}

type linePair = struct{ line, like string }

// sameVerdictUnder checks that each line gets its twin's verdict under
// every shell given and in every session. Unless harmless is set, each twin
// must be refused somewhere, so the pair checks something; with harmless
// set, no twin may be.
func sameVerdictUnder(t *testing.T, env PathEnv, shells []string, harmless bool, pairs []linePair) {
	t.Helper()
	checks := map[string]bool{}
	for _, shell := range shells {
		for _, s := range sedWriteSessions() {
			for _, p := range pairs {
				got := decideSedWrite(p.line, shell, s.b, env)
				want := decideSedWrite(p.like, shell, s.b, env)
				if want.Verdict != VerdictNone {
					checks[p.like] = true
				}
				if got.Verdict != want.Verdict || got.Rule != want.Rule {
					t.Errorf("%s, %s: %q: %s/%s, want %s/%s as %s", shell, s.name, p.line, got.Verdict, got.Rule, want.Verdict, want.Rule, p.like)
				}
			}
		}
	}
	for _, p := range pairs {
		if !harmless && !checks[p.like] {
			t.Errorf("%s gets none in every session; the pair checks nothing", p.like)
		}
		if harmless && checks[p.like] {
			t.Errorf("%s is refused; the harmless pair checks nothing", p.like)
		}
	}
}

// eval text that neither changes directory, sources a file nor calls a
// function leaves the directory as it was, so a write after it through a
// link or a glob is read as the same write without the eval.
func TestEvalKeepsTheDirectory(t *testing.T) {
	env := dirLinkFixture(t)
	sameVerdictUnder(t, env, sedWriteShells, false, []linePair{
		{`eval x; rm -rf lk2/`, `rm -rf lk2/`},
		{`eval ls; echo x > lk2/settings.json`, `echo x > lk2/settings.json`},
		{`eval x; rm -f .claude/*.json`, `rm -f .claude/*.json`},
		{`eval 'x y'; rm -rf lk2/*`, `rm -rf lk2/*`},
		{`eval true && rm -rf build/*/cl/`, `rm -rf build/*/cl/`},
		{`eval x; rm -rf lk2/hooks`, `rm -rf lk2/hooks`},
		{`eval x; rm -rf lk2`, `x; rm -rf lk2`},
		{`eval 'source x.sh'; rm -f .claude/settings.json`, `source x.sh; rm -f .claude/settings.json`},
		{`f() { cd "$D"; }; eval f; rm -rf lk2/`, `f() { cd "$D"; }; f; rm -rf lk2/`},
	})
	sameVerdictUnder(t, env, sedWriteShells, true, []linePair{
		{`eval x; rm -f notes.txt`, `rm -f notes.txt`},
	})
}

// env -C and --chdir, and sudo -D and --chdir, run the command in the
// directory named, so its relative paths are read as the same command's
// after a cd there. A redirect on the line is the shell's, in the
// directory the shell is in, and so is the next command.
func TestCommandDirectoryOptions(t *testing.T) {
	env := dirLinkFixture(t)
	sameVerdictUnder(t, env, sedWriteShells, false, []linePair{
		{`env -C .claude rm -f settings.json`, `(cd .claude && rm -f settings.json)`},
		{`env -C.claude rm -f settings.json`, `(cd .claude && rm -f settings.json)`},
		{`env --chdir=.claude rm -f settings.json`, `(cd .claude && rm -f settings.json)`},
		{`env --chdir .claude rm -f settings.json`, `(cd .claude && rm -f settings.json)`},
		{`env -i -C .claude rm -f settings.json`, `(cd .claude && env -i rm -f settings.json)`},
		{`env -C .claude sh -c 'echo x > settings.json'`, `(cd .claude && sh -c 'echo x > settings.json')`},
		{`env -C repo sed -i s/a/b/ ../.claude/settings.json`, `(cd repo && sed -i s/a/b/ ../.claude/settings.json)`},
		{`env -C lk2 rm -f settings.json`, `(cd lk2 && rm -f settings.json)`},
		// env and sudo chdir to the name as given: - is a directory, not
		// OLDPWD.
		{`env -C - rm -f settings.json`, `(cd ./- && rm -f settings.json)`},
		{`env --chdir=- rm -f settings.json`, `(cd ./- && rm -f settings.json)`},
		{`cd repo && cd .. && env -C - rm -f settings.json`, `(cd ./- && rm -f settings.json)`},
		{`sudo -D - rm -f settings.json`, `(cd ./- && sudo rm -f settings.json)`},
		// A value known only at run time, in the option's own word, is
		// the directory as it is in a word of its own.
		{`env --chdir="$D" touch .claude/settings.json`, `(cd "$D" && touch .claude/settings.json)`},
		{`env -C"$D" rm -f .claude/settings.json`, `(cd "$D" && rm -f .claude/settings.json)`},
		{`env -iC"$D" rm -f .claude/settings.json`, `(cd "$D" && env -i rm -f .claude/settings.json)`},
		{`env --ch="$D" sed -i s/a/b/ ../.claude/settings.json`, `(cd "$D" && sed -i s/a/b/ ../.claude/settings.json)`},
		{`sudo --chdir="$D" rm -f .claude/settings.json`, `(cd "$D" && sudo rm -f .claude/settings.json)`},
		{`sudo -D"$D" tee .claude/settings.json`, `(cd "$D" && sudo tee .claude/settings.json)`},
		{`sudo -D .claude rm -f settings.json`, `(cd .claude && sudo rm -f settings.json)`},
		{`sudo --chdir=.claude rm -f settings.json`, `(cd .claude && sudo rm -f settings.json)`},
		{`sudo --chdir .claude rm -f settings.json`, `(cd .claude && sudo rm -f settings.json)`},
		{`sudo -u x -D .claude rm -f settings.json`, `(cd .claude && sudo -u x rm -f settings.json)`},
		{`env -iC .claude rm -f settings.json`, `(cd .claude && env -i rm -f settings.json)`},
		{`env -iC.claude rm -f settings.json`, `(cd .claude && env -i rm -f settings.json)`},
		{`env --ch=.claude rm -f settings.json`, `(cd .claude && rm -f settings.json)`},
		{`env -C repo -C ../.claude rm -f settings.json`, `(cd .claude && rm -f settings.json)`},
		{`env -C .claude X=1 rm -f settings.json`, `(cd .claude && X=1 rm -f settings.json)`},
		{`env -C .claude -S 'rm -f settings.json'`, `(cd .claude && rm -f settings.json)`},
		{`env -C .claude -- rm -f settings.json`, `(cd .claude && rm -f settings.json)`},
		{`sudo -nD .claude rm -f settings.json`, `(cd .claude && sudo -n rm -f settings.json)`},
		{`sudo -D.claude rm -f settings.json`, `(cd .claude && sudo rm -f settings.json)`},
		{`sudo --chd=.claude rm -f settings.json`, `(cd .claude && sudo rm -f settings.json)`},
		{`sudo -D .claude -s rm -f settings.json`, `(cd .claude && sudo -s rm -f settings.json)`},
		// The shell expands a glob where it is; the command takes the
		// names it gives in the directory named.
		{`cd src && env -C ../.claude touch *.local.json`, `cd src && (cd ../.claude && touch settings.local.json)`},
		{`cd src && env -C ../.claude cp x *.local.json`, `cd src && (cd ../.claude && cp x settings.local.json)`},
		{`cd src && env -C ../.claude touch */x.sh`, `cd src && (cd ../.claude && touch hooks/x.sh)`},
		{`cd src && sudo -D ../.claude tee *.local.json`, `cd src && (cd ../.claude && sudo tee settings.local.json)`},
		{`cd src && env -C ../lk2 touch *.local.json`, `cd src && (cd ../lk2 && touch settings.local.json)`},
		{`cd src && env -C ../.claude rm -f *.local.json`, `cd src && (cd ../.claude && rm -f settings.local.json)`},
		// A glob in shell text the command runs is the inner shell's,
		// expanded in the directory named.
		{`env -C .claude sh -c 'rm -f *.json'`, `(cd .claude && sh -c 'rm -f *.json')`},
		{`env -C .claude bash -c 'echo x | tee *.json'`, `(cd .claude && bash -c 'echo x | tee *.json')`},
		{`sudo -D .claude sh -c 'rm -f *.json'`, `(cd .claude && sudo sh -c 'rm -f *.json')`},
		{`env -C repo true > .claude/settings.json`, `true > .claude/settings.json`},
		{`env -C repo true; rm -f .claude/settings.json`, `rm -f .claude/settings.json`},
	})
	sameVerdictUnder(t, env, sedWriteShells, true, []linePair{
		{`env -C repo rm -f main.go`, `(cd repo && rm -f main.go)`},
		{`env -C .claude true > notes.txt`, `true > notes.txt`},
		{`sudo -D repo rm -f main.go`, `(cd repo && sudo rm -f main.go)`},
		{`env -C "$D" rm -f settings.json`, `(cd "$D" && rm -f settings.json)`},
		{`env -C .claude -u X ls`, `(cd .claude && env -u X ls)`},
		{`env -i ls .claude`, `ls .claude`},
		{`cd src && env -C ../repo touch *.local.json`, `cd src && (cd ../repo && touch settings.local.json)`},
		{`cd src && env -C ../repo sh -c 'rm -f *'`, `cd src && (cd ../repo && sh -c 'rm -f *')`},
	})
}
