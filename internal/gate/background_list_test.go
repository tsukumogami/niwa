package gate

import "testing"

// zsh runs only the last pipeline of a list ended by &, &! or &| in the
// background, and the rest of it in the shell itself, where bash runs the
// whole list in a subshell.
func TestZshBackgroundsOnlyTheLastPipeline(t *testing.T) {
	env, _ := protectFixture(t)
	const protected = `P=x; P=.claude/settings.json`
	for _, line := range []string{
		protected + ` && ls & rm -f "$P"`,
		protected + ` && ls &! rm -f "$P"`,
		protected + ` && ls &| rm -f "$P"`,
		protected + ` && ls && ls & rm -f "$P"`,
		protected + ` || ls & rm -f "$P"`,
		protected + ` && ls | cat & rm -f "$P"`,
		`P=x; { P=.claude/settings.json; } && ls & rm -f "$P"`,
		`set -- x; set -- .claude/settings.json && ls & rm -f "$1"`,
		`cd .claude && ls & rm -f settings.json`,
		`f() { P=x; P=.claude/settings.json && ls & rm -f "$P"; }; f`,
		`eval 'P=x; P=.claude/settings.json && ls & rm -f "$P"'`,
	} {
		for _, s := range sedWriteSessions() {
			got := decideHookLine(line, "/bin/zsh", env.Instance, env, s.b)
			want := decideHookLine(`rm -f .claude/settings.json`, "/bin/zsh", env.Instance, env, s.b)
			if want.Verdict == VerdictNone || got.Verdict != want.Verdict || got.Rule != want.Rule {
				t.Errorf("%s: %q: %s/%s, want %s/%s", s.name, line, got.Verdict, got.Rule, want.Verdict, want.Rule)
			}
		}
	}
	// The last pipeline itself changes nothing in the shell.
	positionalTwins(t, env, false, []struct{ line, like string }{
		{`P=.claude/settings.json; ls && P=x & rm -f "$P"`, `rm -f .claude/settings.json`},
		{`P=.claude/settings.json; ls || P=x & rm -f "$P"`, `rm -f .claude/settings.json`},
		{`P=.claude/settings.json; ls | P=x & rm -f "$P"`, `rm -f .claude/settings.json`},
	})
}

// The shell that started a background command still holds the protected
// value, whatever follows the command.
func TestBackgroundCommandHidesNoWriteAfterIt(t *testing.T) {
	env, _ := protectFixture(t)
	const protected, write = `P=.claude/settings.json; `, `rm -f .claude/settings.json`
	var pairs []struct{ line, like string }
	for _, line := range []string{
		protected + `P=x & wait; rm -f "$P"`,
		protected + `P=x & wait %1; rm -f "$P"`,
		protected + `P=x & builtin wait; rm -f "$P"`,
		protected + `P=x & Q=$!; rm -f "$P"`,
		protected + `P=x & kill $!; rm -f .claude/settings.json`,
		protected + `P=x & b() { wait; }; b; rm -f "$P"`,
		protected + `{ P=x; ls; } & wait; rm -f "$P"`,
		protected + `a() { P=x; }; a & wait; rm -f "$P"`,
		protected + `a() { P=x & }; a; wait; rm -f "$P"`,
		protected + `P=x &! wait; rm -f "$P"`,
		protected + `P=x &| wait; rm -f "$P"`,
		`P=x & P=.claude/settings.json; rm -f "$P"`,
		`P=.claude/settings.json & P=.claude/settings.json; rm -f "$P"`,
	} {
		pairs = append(pairs, struct{ line, like string }{line, write})
	}
	// zsh's reading of a coproc is unresolved whatever follows it.
	pairs = append(pairs, struct{ line, like string }{
		protected + `coproc { P=x; }; wait; rm -f "$P"`,
		protected + `coproc { P=x; }; wait; ` + write,
	})
	positionalTwins(t, env, false, pairs)
	// bash's wait -p writes a variable, and so may a word known only at run
	// time or a function of the name: what $X holds is unknown after one.
	positionalTwins(t, env, false, []struct{ line, like string }{
		{`X=echo; wait -p X; $X hi`, `$U hi`},
		{`X=echo; wait -npX; $X hi`, `$U hi`},
		{`X=echo; wait "$u"; $X hi`, `$U hi`},
		{`wait() { X=y; }; X=echo; wait; $X hi`, `$U hi`},
	})
}

// What a refusal that goes away rests on: the shell that runs the write
// holds a harmless word, whatever the background command assigned.
func TestBackgroundAssignmentAloneRefusesNothing(t *testing.T) {
	env, _ := protectFixture(t)
	const harmless, write = `P=notes.txt; `, `rm -f notes.txt`
	var pairs []struct{ line, like string }
	for _, cmd := range []string{
		`P=.claude/settings.json & `,
		`P=.claude/settings.json & wait; `,
		`P=.claude/settings.json & Q=$!; `,
		`{ P=.claude/settings.json; ls; } & `,
		`a() { P=.claude/settings.json; }; a & `,
		`a() { P=.claude/settings.json & }; a; `,
		`P=.claude/settings.json &! `,
		`ls && P=.claude/settings.json & `,
		`X=.claude/settings.json & P=notes.txt; `,
		`P=.claude/settings.json & P=notes.txt; `,
	} {
		pairs = append(pairs, struct{ line, like string }{harmless + cmd + `rm -f "$P"`, write})
	}
	positionalTwins(t, env, true, pairs)
}
