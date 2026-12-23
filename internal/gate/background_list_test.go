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
	// A move in eval text leaves a later relative write unresolved.
	for _, line := range []string{
		`eval 'cd .claude && ls &'; rm -f settings.json`,
		`eval 'cd .claude &'; rm -f settings.json`,
	} {
		for _, s := range sedWriteSessions() {
			if got := decideHookLine(line, "/bin/zsh", env.Instance, env, s.b); got.Verdict == VerdictNone {
				t.Errorf("%s: %q: no verdict, want a refusal", s.name, line)
			}
		}
	}
	// The value the shell held before the last pipeline counts too.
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
}

// bash's wait -p writes a variable, and so may a word known only at run time,
// a function or alias named wait, or a trap a wait lets run: what $X holds is
// unknown after one.
func TestWaitThatMayAssignLeavesVariablesUnknown(t *testing.T) {
	env, _ := protectFixture(t)
	var pairs []struct{ line, like string }
	for _, line := range []string{
		`X=echo; wait -p X; $X hi`,
		`X=echo; wait -n -p X; $X hi`,
		`X=echo; wait -npX; $X hi`,
		`X=echo; wait -p X 1; $X hi`,
		`X=echo; wait "$u"; $X hi`,
		`X=echo; wait $u; $X hi`,
		`X=echo; wait $(ls); $X hi`,
		`X=echo; wait %*; $X hi`,
		`X=echo; wait 1 "$u"; $X hi`,
		`wait() { X=y; }; X=echo; wait; $X hi`,
		`function wait { X=y; }; X=echo; wait; $X hi`,
		`X=echo; b() { wait; }; wait() { X=y; }; b; $X hi`,
		"alias wait='read X'\nX=echo; wait; $X hi",
		`trap 'X=y' CHLD; X=echo; wait; $X hi`,
		`trap 'X=y' USR1; X=echo; ls & wait; $X hi`,
		`TRAPCHLD() { X=y; }; X=echo; wait; $X hi`,
		`TRAPUSR1() { X=y; }; X=echo; ls & wait; $X hi`,
	} {
		pairs = append(pairs, struct{ line, like string }{line, `$U hi`})
	}
	positionalTwins(t, env, false, pairs)
	// One that writes nothing keeps them, a protected path among them.
	positionalTwins(t, env, false, []struct{ line, like string }{
		{`P=.claude/settings.json; wait; rm -f "$P"`, `rm -f .claude/settings.json`},
		{`P=.claude/settings.json; wait 1 %2; rm -f "$P"`, `rm -f .claude/settings.json`},
	})
	positionalTwins(t, env, true, []struct{ line, like string }{
		{`X=echo; wait; $X hi`, `echo hi`},
		{`X=echo; ls & wait %1; $X hi`, `echo hi`},
	})
}

// zsh's manual doesn't say whether what a background command assigns stays
// in it, so the line is refused if either value would be.
func TestBackgroundAssignmentIsRefusedForEitherValue(t *testing.T) {
	env, _ := protectFixture(t)
	const harmless, write = `P=notes.txt; `, `rm -f .claude/settings.json`
	var pairs []struct{ line, like string }
	for _, cmd := range []string{
		`P=.claude/settings.json & `,
		`P=.claude/settings.json & wait; `,
		`P=.claude/settings.json & Q=$!; `,
		`P=.claude/settings.json &! `,
		`{ P=.claude/settings.json; ls; } & `,
		`{ P=.claude/settings.json; } & ls; `,
	} {
		pairs = append(pairs, struct{ line, like string }{harmless + cmd + `rm -f "$P"`, write})
	}
	pairs = append(pairs, []struct{ line, like string }{
		{`P=.claude/settings.json & rm -f "$P"`, write},
		{`set -- notes.txt; set -- .claude/settings.json & rm -f "$1"`, write},
		{`cd .claude & rm -f settings.json`, write},
		// The local may be the function's own, and then E=x is too.
		{`a() { local E & E=x; }; E=.claude/settings.json; a; rm -f "$E"`, write},
		{`X=echo; a() { X=y & }; a; $X hi`, `$U hi`},
		// In text bash itself runs, only the shell's own value counts.
		{`bash -c 'P=.claude/settings.json; P=x & rm -f "$P"'`, write},
	}...)
	positionalTwins(t, env, false, pairs)
}

// What a refusal that goes away rests on: neither the word the shell held
// nor the one the background command assigned is refused.
func TestBackgroundAssignmentAloneRefusesNothing(t *testing.T) {
	env, _ := protectFixture(t)
	positionalTwins(t, env, true, []struct{ line, like string }{
		{`X=echo; X=ls & ls; $X hi`, `echo hi`},
		{`X=echo; X=ls & wait; $X hi`, `echo hi`},
		{`X=echo; { X=ls; ls; } & wait; $X hi`, `echo hi`},
		{`X=echo; X=ls &! ls; $X hi`, `echo hi`},
		{`X=echo; X=ls & Q=$!; $X hi`, `echo hi`},
		{`bash -c 'P=notes.txt; P=.claude/settings.json & rm -f "$P"'`, `rm -f notes.txt`},
		{`bash -c 'X=echo; a() { X=y & }; a; $X hi'`, `echo hi`},
	})
	const harmless, write = `P=notes.txt; `, `rm -f notes.txt`
	var pairs []struct{ line, like string }
	for _, cmd := range []string{
		`P=other.txt & `,
		`P=other.txt & wait; `,
		`P=other.txt & Q=$!; `,
		`{ P=other.txt; ls; } & `,
		`a() { P=other.txt; }; a & `,
		`a() { P=other.txt & }; a; `,
		`P=other.txt &! `,
		`ls && P=other.txt & `,
		`X=.claude/settings.json & P=notes.txt; `,
		`P=.claude/settings.json & P=notes.txt; `,
	} {
		pairs = append(pairs, struct{ line, like string }{harmless + cmd + `rm -f "$P"`, write})
	}
	positionalTwins(t, env, true, pairs)
}
