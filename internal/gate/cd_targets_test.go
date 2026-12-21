package gate

import (
	"path/filepath"
	"testing"
)

// twinVerdicts checks that each line, read as the hook reads it from the
// instance (decideHookLine), gets its twin's verdict and rule in bash and
// zsh and in every session, and that each twin is refused somewhere, so the
// pair checks something.
func twinVerdicts(t *testing.T, env PathEnv, pairs []struct{ line, like string }) {
	t.Helper()
	refused := map[string]bool{}
	for _, shell := range sedWriteShells {
		for _, s := range sedWriteSessions() {
			for _, p := range pairs {
				got := decideHookLine(p.line, shell, env.Instance, env, s.b)
				want := decideHookLine(p.like, shell, env.Instance, env, s.b)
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
		if !refused[p.like] {
			t.Errorf("%s gets none in every session; the pair checks nothing", p.like)
		}
	}
}

// A wrapper runs its command in the shell's directory, so a "$PWD" path
// under env, sudo, nohup or nice is read as it is without the wrapper.
func TestWrapperKeepsThePWDReading(t *testing.T) {
	env, _ := protectFixture(t)
	twinVerdicts(t, env, []struct{ line, like string }{
		{`env rm -f "$PWD/.claude/settings.json"`, `rm -f "$PWD/.claude/settings.json"`},
		{`sudo rm -f "$PWD/.claude/settings.json"`, `rm -f "$PWD/.claude/settings.json"`},
		{`nohup rm -f "$PWD/.claude/settings.json"`, `rm -f "$PWD/.claude/settings.json"`},
		{`nice rm -f "$PWD/.claude/settings.json"`, `rm -f "$PWD/.claude/settings.json"`},
		{`env -i rm -f "$PWD"/.niwa/authority.json`, `rm -f "$PWD"/.niwa/authority.json`},
		{`env sed -i s/a/b/ "$PWD"/.claude/settings.json`, `sed -i s/a/b/ "$PWD"/.claude/settings.json`},
		{`env rm -rf "$PWD"`, `rm -rf "$PWD"`},
		{`cd repo && env rm -f "$PWD"/../.claude/settings.json`, `cd repo && rm -f "$PWD"/../.claude/settings.json`},
	})
}

// A glob as cd's operand is expanded where the shell is: one match is that
// directory, and more than one leaves the directory unknown, as a cd to a
// value known only at run time does.
func TestCdGlobOperand(t *testing.T) {
	env, inst := protectFixture(t)
	writeFile(t, filepath.Join(inst, "rx", "x"), "x\n")
	twinVerdicts(t, env, []struct{ line, like string }{
		{`cd .cl* && rm -f settings.json`, `cd .claude && rm -f settings.json`},
		{`cd .cl*/hooks && rm -rf pre_tool_use`, `cd .claude/hooks && rm -rf pre_tool_use`},
		{`cd .n?wa && echo x > authority.json`, `cd .niwa && echo x > authority.json`},
		{`pushd .cl* && rm -f settings.json`, `pushd .claude && rm -f settings.json`},
		{`cd r* && rm -f ../.claude/settings.json`, `cd "$D" && rm -f ../.claude/settings.json`},
	})
}

// cd to a path through ~, ~+ or "$PWD" moves to that path, as the same
// path written out does.
func TestCdThroughHomeAndPWD(t *testing.T) {
	env, _ := protectFixture(t)
	twinVerdicts(t, env, []struct{ line, like string }{
		{`cd ~/.claude && rm -f settings.json`, `rm -f ~/.claude/settings.json`},
		{`cd "$HOME"/.claude && rm -f settings.json`, `rm -f ~/.claude/settings.json`},
		{`cd "$PWD/.claude" && rm -f settings.json`, `cd .claude && rm -f settings.json`},
		{`cd "$PWD"/.claude && echo x > settings.json`, `cd .claude && echo x > settings.json`},
		{`cd ~+/.claude && rm -f settings.json`, `cd .claude && rm -f settings.json`},
		{`cd "$(pwd)/.claude" && rm -f settings.json`, `cd .claude && rm -f settings.json`},
		{`cd repo && cd "$PWD"/../.niwa && rm -f authority.json`, `cd .niwa && rm -f authority.json`},
	})
}
