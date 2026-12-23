package gate

import (
	"os"
	"path/filepath"
	"testing"
)

// linkTargetFixture is protectFixture with links in the instance: the
// protected .claude/settings.local.json is a symbolic link to
// dot/settings.json, .claude/agents is one to shared/agents, lk2 links to
// .claude, and build/a/cl, below the first level of build, links to .claude
// too. dot/other.json and shared/notes.txt are ordinary files.
func linkTargetFixture(t *testing.T) PathEnv {
	t.Helper()
	env, inst := protectFixture(t)
	for _, p := range []string{"dot/settings.json", "dot/other.json", "shared/agents/a.md", "shared/notes.txt", "build/a/b.o"} {
		writeFile(t, filepath.Join(inst, filepath.FromSlash(p)), "x\n")
	}
	for l, to := range map[string]string{
		".claude/settings.local.json": filepath.Join(inst, "dot", "settings.json"),
		".claude/agents":              filepath.Join("..", "shared", "agents"),
		"lk2":                         filepath.Join(inst, ".claude"),
		"build/a/cl":                  filepath.Join(inst, ".claude"),
	} {
		if err := os.Symlink(to, filepath.Join(inst, filepath.FromSlash(l))); err != nil {
			t.Fatal(err)
		}
	}
	return env
}

// sameVerdictAsTwin checks that each line gets its twin's verdict and rule
// under every shell given and in every session. Unless harmless is set,
// each twin must be refused somewhere, so the pair checks something; with
// it, no twin may be.
func sameVerdictAsTwin(t *testing.T, env PathEnv, shells []string, harmless bool, pairs []struct{ line, like string }) {
	t.Helper()
	refused := map[string]bool{}
	for _, shell := range shells {
		for _, s := range sedWriteSessions() {
			for _, p := range pairs {
				got := decideSedWrite(p.line, shell, s.b, env)
				want := decideSedWrite(p.like, shell, s.b, env)
				if want.Verdict != VerdictNone {
					refused[p.like] = true
				}
				if got.Verdict != want.Verdict || got.Rule != want.Rule {
					t.Errorf("%s, %s: %q: %s/%s, want %s/%s as %s", shell, s.name, p.line, got.Verdict, got.Rule, want.Verdict, want.Rule, p.like)
				}
			}
		}
	}
	for _, p := range pairs {
		if !harmless && !refused[p.like] {
			t.Errorf("%s gets none in every session; the pair checks nothing", p.like)
		}
		if harmless && refused[p.like] {
			t.Errorf("%s is refused; the harmless pair checks nothing", p.like)
		}
	}
}

// A protected name that is a symbolic link protects what it leads to:
// writing the file or directory there writes the protected one.
func TestProtectedLinkTargetIsProtected(t *testing.T) {
	env := linkTargetFixture(t)
	sameVerdictAsTwin(t, env, sedWriteShells, false, []struct{ line, like string }{
		{`echo x > dot/settings.json`, `echo x > .claude/settings.local.json`},
		{`echo x >> "$PWD"/dot/settings.json`, `echo x >> .claude/settings.local.json`},
		{`sed -i s/a/b/ dot/settings.json`, `sed -i s/a/b/ .claude/settings.local.json`},
		{`cp x dot/settings.json`, `cp x .claude/settings.local.json`},
		{`echo x | tee dot/settings.json`, `echo x | tee .claude/settings.local.json`},
		{`cd dot && echo x > settings.json`, `echo x > .claude/settings.local.json`},
		{`echo x > shared/agents/a.md`, `echo x > .claude/agents/a.md`},
		{`touch shared/agents/b.md`, `touch .claude/agents/b.md`},
		{`rm -f shared/agents/a.md`, `rm -f .claude/agents/a.md`},
		{`rm -rf shared/agents`, `rm -rf .claude/agents/`},
	})
	sameVerdictAsTwin(t, env, sedWriteShells, true, []struct{ line, like string }{
		{`echo x > dot/other.json`, `echo x > notes.txt`},
		{`echo x > shared/notes.txt`, `echo x > notes.txt`},
	})
}

// A .claude or .niwa that is itself a symbolic link protects the directory
// it leads to as the name protects its own: the settings documents and what
// Claude Code loads, and all of .niwa but the checkouts under worktrees/.
// Another file there is as open as it is under the name.
func TestProtectedDirectoryLinkTarget(t *testing.T) {
	env, inst := protectFixture(t)
	writeFile(t, filepath.Join(inst, ".niwa", "worktrees", "r", "x.go"), "x\n")
	for name, to := range map[string]string{".claude": "dotclaude", ".niwa": "dotniwa"} {
		if err := os.Rename(filepath.Join(inst, name), filepath.Join(inst, to)); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(to, filepath.Join(inst, name)); err != nil {
			t.Fatal(err)
		}
	}
	sameVerdictAsTwin(t, env, sedWriteShells, false, []struct{ line, like string }{
		{`echo x > dotclaude/settings.json`, `echo x > .claude/settings.json`},
		{`echo x > dotclaude/settings.local.json`, `echo x > .claude/settings.local.json`},
		{`rm -rf dotclaude/hooks`, `rm -rf .claude/hooks/`},
		{`touch dotclaude/skills/x.md`, `touch .claude/skills/x.md`},
		{`rm -rf dotclaude`, `rm -rf .claude/`},
		{`echo x > dotniwa/authority.json`, `echo x > .niwa/authority.json`},
		{`touch dotniwa/x`, `touch .niwa/x`},
	})
	sameVerdictAsTwin(t, env, sedWriteShells, true, []struct{ line, like string }{
		{`echo x > dotclaude/notes.md`, `echo x > .claude/notes.md`},
		{`echo x > dotniwa/worktrees/r/x.go`, `echo x > .niwa/worktrees/r/x.go`},
	})
}

// cp -s and --symbolic-link make symbolic links, as ln -s does, so a write
// through the link the line made is read as one through ln -s's.
func TestSymbolicCopyMakesALink(t *testing.T) {
	env := linkTargetFixture(t)
	sameVerdictAsTwin(t, env, sedWriteShells, false, []struct{ line, like string }{
		{`cp -s "$PWD"/.claude/settings.json s.json; echo x > s.json`, `ln -s "$PWD"/.claude/settings.json s.json; echo x > s.json`},
		{`cp --symbolic-link "$PWD"/.claude/settings.json s.json; echo x > s.json`, `ln -s "$PWD"/.claude/settings.json s.json; echo x > s.json`},
		{`cp -sf "$PWD"/.claude/settings.json s.json && sed -i s/a/b/ s.json`, `ln -sf "$PWD"/.claude/settings.json s.json && sed -i s/a/b/ s.json`},
		{`cp -rs "$PWD"/.claude d; echo x > d/settings.json`, `ln -s "$PWD"/.claude d; echo x > d/settings.json`},
	})
}

// zsh's ***/ follows a symbolic link to a directory at every level it
// passes, so build/***/hooks reaches the hooks through build/a/cl.
func TestZshTripleStarFollowsLinks(t *testing.T) {
	env := linkTargetFixture(t)
	sameVerdictAsTwin(t, env, []string{"/bin/zsh"}, false, []struct{ line, like string }{
		{`rm -rf build/***/hooks`, `rm -rf build/a/cl/hooks`},
		{`rm -f build/***/settings.json`, `rm -f build/a/cl/settings.json`},
		{`echo x > build/***/settings.json`, `echo x > build/a/cl/settings.json`},
	})
}

// bash's globstar counts a symbolic link to a directory among the
// directories ** matches below the first level and opens it for the next
// component, so build/**/hooks reaches the hooks through build/a/cl. The
// gate reads ** so whether or not globstar is set.
func TestGlobstarCountsALinkBelowTheFirstLevel(t *testing.T) {
	env := linkTargetFixture(t)
	sameVerdictAsTwin(t, env, []string{"/bin/bash"}, false, []struct{ line, like string }{
		{`rm -rf build/**/hooks`, `rm -rf build/a/cl/hooks`},
		{`rm -f build/**/settings.json`, `rm -f build/a/cl/settings.json`},
		{`touch build/**/hooks/pre_tool_use/gate-online.sh`, `touch build/a/cl/hooks/pre_tool_use/gate-online.sh`},
	})
}
