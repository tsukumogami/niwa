package gate

import (
	"fmt"
	"strings"
	"testing"
)

// A call after another binds its words as the first did: the walker
// leaving the directory unfollowed after a call, or after a cd to a place
// it can't read, doesn't stop a later call's words reaching the body.
func TestFunctionPositionalLaterCall(t *testing.T) {
	env, _ := protectFixture(t)
	var many strings.Builder
	many.WriteString(`f() { rm -f "$1"; }; `)
	for k := 0; k < 300; k++ {
		fmt.Fprintf(&many, "f n%d; ", k)
	}
	var logs strings.Builder
	logs.WriteString(`log() { echo "$1" >&2; }; f() { rm -f "$1"; }; `)
	for k := 0; k < 300; k++ {
		fmt.Fprintf(&logs, "log n%d; ", k)
	}
	positionalTwins(t, env, false, []struct{ line, like string }{
		{`g() { :; }; f() { rm -f "$1"; }; g; f ~/.config/niwa/config.toml`, `g() { :; }; f() { rm -f "$1"; }; g; rm -f ~/.config/niwa/config.toml`},
		{`f() { rm -f "$1"; }; f x; f ~/.config/niwa/config.toml`, `f() { rm -f "$1"; }; f x; rm -f ~/.config/niwa/config.toml`},
		{`f() { rm -f "$1"; }; f x; f .claude/settings.json`, `f() { rm -f "$1"; }; f x; rm -f .claude/settings.json`},
		{`cd "$X"; f() { rm -f "$1"; }; f ~/.config/niwa/config.toml`, `cd "$X"; f() { rm -f "$1"; }; rm -f ~/.config/niwa/config.toml`},
		{`f() { echo x > "$1"; }; f a; f b; f .niwa/authority.json`, `f() { echo x > "$1"; }; f a; f b; echo x > .niwa/authority.json`},
		{many.String() + `f ~/.config/niwa/config.toml`, many.String() + `rm -f ~/.config/niwa/config.toml`},
		{logs.String() + `f ~/.config/niwa/config.toml`, logs.String() + `rm -f ~/.config/niwa/config.toml`},
		// Two words alike in everything but which characters are quoted:
		// the first is no glob of a name there, the second matches .claude.
		{`f() { rm -f $1; }; f '.c*'*/settings.json; f .c**/settings.json`, `f() { rm -f $1; }; f '.c*'*/settings.json; rm -f .c**/settings.json`},
		// The same, with a quoted tilde, which names no home directory.
		{`f() { rm -f $1; }; f '~'/.config/niwa/config.toml; f ~/.config/niwa/config.toml`, `f() { rm -f $1; }; f '~'/.config/niwa/config.toml; rm -f ~/.config/niwa/config.toml`},
		{`f() { rm -f "$1"; }; f '~'/.config/niwa/config.toml; f ~/.config/niwa/config.toml`, `f() { rm -f "$1"; }; f '~'/.config/niwa/config.toml; rm -f ~/.config/niwa/config.toml`},
		// The same words under other values of a variable the body reads.
		{`f() { rm -f "$D/$1"; }; D=a; (f settings.json); D=.claude; f settings.json`, `f() { rm -f "$D/$1"; }; D=a; (f settings.json); D=.claude; rm -f "$D/settings.json"`},
		{`f() { $D "$1"; }; D=echo; (f x); D=rm; f ~/.config/niwa/config.toml`, `f() { $D "$1"; }; D=echo; (f x); D=rm; $D ~/.config/niwa/config.toml`},
		{`f() { $D "$1"; }; D=echo; (f x); D=rm; f .claude/settings.json`, `f() { $D "$1"; }; D=echo; (f x); D=rm; $D .claude/settings.json`},
	})
}

// A program, or a function of the line's, can't change the caller's
// positional parameters, so a call's words keep their places after one the
// walker doesn't follow: copying from a protected file is no write to it.
func TestFunctionPositionalProgramKeepsWords(t *testing.T) {
	env, _ := protectFixture(t)
	positionalTwins(t, env, true, []struct{ line, like string }{
		{`f() { mkdir -p d; cp "$2" "$1"; }; f out .claude/settings.json`, `mkdir -p d; cp .claude/settings.json out`},
		{`f() { date; cat x | grep y; cp "$2" "$1"; }; f out .claude/settings.json`, `date; cat x | grep y; cp .claude/settings.json out`},
		{`g() { set -- a b; }; f() { g; cp "$2" "$1"; }; f out .claude/settings.json`, `g() { set -- a b; }; g; cp .claude/settings.json out`},
		{`f() { for i in 1 2; do date; done; cp "$2" "$1"; }; f out .claude/settings.json`, `for i in 1 2; do date; done; cp .claude/settings.json out`},
		{`f() { false && date; cp "$2" "$1"; }; f out .claude/settings.json`, `false && date; cp .claude/settings.json out`},
	})
}

// A set that may not run, or may run a function of the line's named set,
// leaves the call's words where they were, or not: either way a later read
// of a positional parameter may be the call's word.
func TestFunctionPositionalSetMayNotRun(t *testing.T) {
	env, _ := protectFixture(t)
	for _, shell := range sedWriteShells {
		for _, s := range sedWriteSessions() {
			for _, line := range []string{
				`f() { false && set -- x; rm -f "$1"; }; f .claude/settings.json`,
				`f() { set -- x | cat; rm -f "$1"; }; f .claude/settings.json`,
				`f() { if false; then set -- x; fi; rm -f "$1"; }; f .claude/settings.json`,
				`f() { while false; do set -- x; done; rm -f "$1"; }; f .claude/settings.json`,
				`f() { for i in; do set -- x; done; rm -f "$1"; }; f .claude/settings.json`,
				`f() { until true; do set -- x; done; rm -f "$1"; }; f .claude/settings.json`,
				`f() { case $X in a) set -- x;; esac; rm -f "$1"; }; f .claude/settings.json`,
				`set() { :; }; f() { set -- x; rm -f "$1"; }; f .claude/settings.json`,
				`f() { set -- x; rm -f "$1"; }; set() { :; }; f .claude/settings.json`,
				`f() { false && set -- x; rm -f "$1"; }; f ~/.config/niwa/config.toml`,
				`sh -c 'false && set -- x; rm -f "$1"' sh .claude/settings.json`,
				`sh -c 'set -- x | cat; rm -f "$1"' sh .claude/settings.json`,
				`sh -c 'if false; then set -- x; fi; rm -f "$1"' sh .claude/settings.json`,
				// A shift in a loop or a pipeline may move them, or not.
				`sh -c 'for x in a b; do shift; done; rm -f "$1"' sh a .claude/settings.json`,
				`sh -c 'while read l; do shift; done; rm -f "$1"' sh a .claude/settings.json`,
				`sh -c 'shift | cat; rm -f "$1"' sh a .claude/settings.json`,
				`f() { for x in a b; do shift; done; rm -f "$1"; }; f a .claude/settings.json`,
			} {
				if got := decideHookLine(line, shell, env.Instance, env, s.b); got.Verdict != VerdictDeny {
					t.Errorf("%s, %s: %q: %s/%s, want deny", shell, s.name, line, got.Verdict, got.Rule)
				}
			}
		}
	}
}

// A set that may not run may bind its own words: a later read of a
// positional parameter may be any of them, as well as any the shell or the
// call was given, at the top of the line, in a function's body and in a
// shell's -c text alike.
func TestPositionalSetMayBindItsWords(t *testing.T) {
	env, _ := protectFixture(t)
	for _, shell := range sedWriteShells {
		for _, s := range sedWriteSessions() {
			for _, line := range []string{
				`true && set -- .claude/settings.json; rm -f "$1"`,
				`if true; then set -- .claude/settings.json; fi; rm -f "$1"`,
				`for i in 1; do set -- .claude/settings.json; done; rm -f "$1"`,
				`for i in 1; do set -- "$i" .claude/settings.json; done; rm -f "$2"`,
				`true && set -- ~/.config/niwa/config.toml; rm -f "$1"`,
				`true && set -- .c*/settings.json; rm -f $1`,
				`true && set -- a .niwa/authority.json; echo x > "$2"`,
				`f() { set -- x; }; true && set -- .claude/settings.json; rm -f "$1"`,
				`true && set -- .claude/settings.json; f() { rm -f "$1"; }; f "$1"`,
				`true && set -- .claude/settings.json; sh -c 'rm -f "$1"' sh "$1"`,
				`f() { true && set -- .claude/settings.json; rm -f "$1"; }; f x`,
				`f() { if true; then set -- .claude/settings.json; fi; rm -f "$1"; }; f x`,
				`f() { for i in 1; do set -- .claude/settings.json; done; rm -f "$1"; }; f x`,
				`g() { true && set -- .claude/settings.json; f() { rm -f "$1"; }; f "$1"; }; g x`,
				`sh -c 'true && set -- .claude/settings.json; rm -f "$1"' sh x`,
				// The words the parameters held before a set that may not
				// run, or a shift the walker doesn't follow, may still be
				// there.
				`set -- .claude/settings.json; true && set -- x; rm -f "$1"`,
				`sh -c 'set -- .claude/settings.json; shift $N; rm -f "$1"' sh a`,
				`set -- $X .claude/settings.json; rm -f "$2"`,
				// set -- "$@" x keeps the parameters it starts with.
				`set -- a; true && set -- "$@" .claude/settings.json; rm -f "$2"`,
				`set -- a "$W"; true && set -- "$@" .claude/settings.json; rm -f "$3"`,
				`f() { true && set -- "$@" .claude/settings.json; rm -f "$2"; }; f a`,
			} {
				if got := decideHookLine(line, shell, env.Instance, env, s.b); got.Verdict != VerdictDeny {
					t.Errorf("%s, %s: %q: %s/%s, want deny", shell, s.name, line, got.Verdict, got.Rule)
				}
			}
		}
	}
	// The words are only candidates for a read that writes: reading one,
	// or a set the walker follows after it, or a call or shell with words
	// of its own, writes nothing protected.
	positionalTwins(t, env, true, []struct{ line, like string }{
		{`true && set -- notes.txt; rm -f "$1"`, `rm -f notes.txt`},
		{`true && set -- .claude/settings.json; wc -l "$1"`, `wc -l .claude/settings.json`},
		{`for i in 1; do set -- .claude/settings.json; done; cp "$1" out`, `cp .claude/settings.json out`},
		{`true && set -- .claude/settings.json; set -- notes.txt; rm -f "$1"`, `rm -f notes.txt`},
		{`true && set -- .claude/settings.json; sh -c 'rm -f "$1"' sh notes.txt`, `rm -f notes.txt`},
		{`true && set -- .claude/settings.json; f() { rm -f "$1"; }; f notes.txt`, `rm -f notes.txt`},
		{`f() { rm -f "$1"; }; true && set -- .claude/settings.json; f notes.txt`, `rm -f notes.txt`},
		{`set -- notes.txt; true && set -- x; rm -f "$1"`, `rm -f notes.txt`},
		// command skips a function of the name.
		{`true && set -- .claude/settings.json; f() { rm -f "$1"; }; command f "$1"`, `command f .claude/settings.json`},
		// A set that adds to the parameters, as scripts build a command's
		// words, keeps every one of them in its place.
		{`set -- a "$W"; true && set -- "$@" --worker "$O"; bash m.sh "$@" > out.json`, `bash m.sh a "$W" --worker "$O" > out.json`},
		{`set -- check "$W"; [ "$O" = none ] || set -- "$@" --worker "$O"; cat "$5" > out.json`, `cat --worker > out.json`},
	})
}
