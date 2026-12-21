package gate

import "testing"

// The shell fills in $PWD and $HOME before a function the line defines, a
// shell's -c text or set gets its words, so a word holding either binds the
// positional parameter it lands on as the path written out does.
func TestCallBindsPWDAndHomeWords(t *testing.T) {
	env, _ := protectFixture(t)
	twinVerdicts(t, env, []struct{ line, like string }{
		{`f() { rm -f "$1"; }; f "$PWD"/.claude/settings.json`, `f() { rm -f "$1"; }; f .claude/settings.json`},
		{`f() { rm -f "$1"; }; f "$PWD/.claude/settings.json"`, `f() { rm -f "$1"; }; f .claude/settings.json`},
		{`f() { rm -f "$1"; }; f "${PWD}"/.niwa/authority.json`, `f() { rm -f "$1"; }; f .niwa/authority.json`},
		{`f() { cp x "$2"; }; f a "$PWD"/.claude/settings.json`, `f() { cp x "$2"; }; f a .claude/settings.json`},
		{`f() { for p; do rm -f "$p"; done; }; f a "$PWD"/.claude/settings.json`, `f() { for p; do rm -f "$p"; done; }; f a .claude/settings.json`},
		{`f() { local D=$1; rm -f "$D"; }; f "$PWD"/.claude/settings.json`, `f() { local D=$1; rm -f "$D"; }; f .claude/settings.json`},
		{`cd repo && f() { rm -f "$1"; }; f "$PWD"/../.claude/settings.json`, `cd repo && f() { rm -f "$1"; }; f ../.claude/settings.json`},
		{`f() { rm -f "$1"; }; f "$HOME"/.claude/settings.json`, `f() { rm -f "$1"; }; f ~/.claude/settings.json`},
		{`f() { rm -f "$1"; }; f "${HOME}/.claude/settings.json"`, `f() { rm -f "$1"; }; f ~/.claude/settings.json`},
		{`sh -c 'rm -f "$1"' sh "$PWD"/.claude/settings.json`, `sh -c 'rm -f "$1"' sh .claude/settings.json`},
		{`sh -c 'rm -f "$1"' sh "$HOME"/.claude/settings.json`, `sh -c 'rm -f "$1"' sh ~/.claude/settings.json`},
		{`set -- "$PWD"/.claude/settings.json; rm -f "$1"`, `set -- .claude/settings.json; rm -f "$1"`},
		{`set -- "$HOME"/.claude/settings.json; rm -f "$1"`, `set -- ~/.claude/settings.json; rm -f "$1"`},
	})
}

// A call whose filled-in words keep away from the gate's files, or a body
// that only reads them, gets no verdict.
func TestCallPWDAndHomeWordsHarmless(t *testing.T) {
	env, _ := protectFixture(t)
	for _, shell := range sedWriteShells {
		for _, s := range sedWriteSessions() {
			for _, line := range []string{
				`f() { rm -f "$1"; }; f "$PWD"/build/out.txt`,
				`f() { rm -f "$1"; }; f "$HOME"/build/out.txt`,
				`f() { cat "$1"; }; f "$PWD"/.claude/settings.json`,
				`f() { cat "$1"; }; f "$HOME"/.claude/settings.json`,
				`sh -c 'rm -f "$1"' sh "$PWD"/build/out.txt`,
				`set -- "$PWD"/build/out.txt; rm -f "$1"`,
			} {
				if got := decideClassifiedLine(line, shell, env, s.b); got.Verdict != VerdictNone {
					t.Errorf("%s, %s: %q: %s/%s, want none", shell, s.name, line, got.Verdict, got.Rule)
				}
			}
		}
	}
}
