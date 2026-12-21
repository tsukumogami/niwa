package gate

import "testing"

// positionalTwins checks that each line gets its twin's verdict and rule in
// bash and zsh and in every session, read from the instance as the hook
// reads it, and that each twin is refused somewhere unless harmless, in
// which case neither may be refused anywhere.
func positionalTwins(t *testing.T, env PathEnv, harmless bool, pairs []struct{ line, like string }) {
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
		if harmless && refused[p.like] {
			t.Errorf("%s is refused somewhere; a harmless pair must not be", p.like)
		}
		if !harmless && !refused[p.like] {
			t.Errorf("%s gets none in every session; the pair checks nothing", p.like)
		}
	}
}

// A positional parameter a function call binds to a literal word reads as
// a variable holding the same word: the write lands where the word names.
func TestFunctionPositionalIsItsArgument(t *testing.T) {
	env, _ := protectFixture(t)
	positionalTwins(t, env, false, []struct{ line, like string }{
		{`f() { echo x > "$1"; }; f .niwa/authority.json`, `echo x > .niwa/authority.json`},
		{`f() { rm -f "$1"; }; f .claude/settings.json`, `rm -f .claude/settings.json`},
		{`f() { rm -f "$2"; }; f x .claude/settings.json`, `rm -f .claude/settings.json`},
		{`f() { rm -f "$@"; }; f x .claude/settings.json`, `rm -f x .claude/settings.json`},
		{`f() { echo x > "$1"/settings.json; }; f .claude`, `echo x > .claude/settings.json`},
		{`f() { shift; rm -f "$1"; }; f x .claude/settings.json`, `rm -f .claude/settings.json`},
		{`f() { for p; do rm -f "$p"; done; }; f x .claude/settings.json`, `rm -f x .claude/settings.json`},
		{`g() { rm -f "$1"; }; f() { g "$1"; }; f .claude/settings.json`, `rm -f .claude/settings.json`},
		{`f() { set -- .claude/settings.json; rm -f "$1"; }; f x`, `rm -f .claude/settings.json`},
		{`function f { sed -i s/a/b/ "$1"; }; f .claude/settings.json`, `sed -i s/a/b/ .claude/settings.json`},
	})
	positionalTwins(t, env, true, []struct{ line, like string }{
		{`f() { echo x > "$1"; }; f notes.txt`, `echo x > notes.txt`},
		{`f() { rm -f "$1"; }; f repo/main.go`, `rm -f repo/main.go`},
	})
}

// A positional bound to a word known only at run time is unknown, as "$X"
// is: neither is refused.
func TestFunctionPositionalUnknown(t *testing.T) {
	env, _ := protectFixture(t)
	positionalTwins(t, env, true, []struct{ line, like string }{
		{`f() { echo x > "$1"/settings.json; }; f "$X"`, `echo x > "$X"/settings.json`},
		{`f() { echo x > .claude/"$1"; }; f "$X"`, `echo x > .claude/"$X"`},
	})
}
