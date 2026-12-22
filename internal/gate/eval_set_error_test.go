package gate

import (
	"strings"
	"testing"
)

// In zsh an error in eval's text ends the text and not the line, so a set
// after the error, or with the error in its own words, doesn't run and the
// parameters keep the words they held.
func TestSetInEvalTextAfterAnErrorMayNotRun(t *testing.T) {
	env, _ := protectFixture(t)
	type pair = struct{ line, like string }
	var pairs []pair
	for _, text := range []string{
		// A glob with no match.
		`ls *.nomatch; set -- build/x`,
		`set -- *.nomatch build/x`,
		`set -- build/[x`,
		// A command or a user the shell can't find.
		`ls =nosuch; set -- build/x`,
		`set -- =nosuch build/x`,
		`ls ~nosuch; set -- build/x`,
		`set -- ~nosuch build/x`,
		// Arithmetic that fails.
		`: $((1/0)); set -- build/x`,
		`set -- $((1/0)) build/x`,
		// An assignment to a readonly variable.
		`readonly R=1; R=2; set -- build/x`,
		`set -- ${R:=2} build/x`,
		`R=2 set -- build/x`,
		// A value an integer variable can't take.
		`typeset -i i; i=1+; set -- build/x`,
		`set -- ${i:=1+} build/x`,
		// A redirect that may fail to open.
		`set -- build/x < nosuch`,
	} {
		inner := strings.ReplaceAll(text, `$`, `\$`)
		pairs = append(pairs,
			pair{`f() { eval '` + text + `'; rm -f "$1"; }; f .claude/settings.json`, `rm -f .claude/settings.json`},
			pair{`zsh -c 'eval "` + inner + `"; rm -f "$1"' zsh .claude/settings.json`, `rm -f .claude/settings.json`},
			pair{`bash -c 'eval "` + inner + `"; rm -f "$1"' bash .claude/settings.json`, `rm -f .claude/settings.json`},
			pair{`set -- .claude/settings.json; eval '` + text + `'; rm -f "$1"`, `rm -f .claude/settings.json`},
		)
	}
	positionalTwins(t, env, false, pairs)
	// One plain set of literal words can't fail, so what it replaces is gone.
	var plain []pair
	for _, text := range []string{
		`set -- build/x`, `set build/x`, `set -e build/x`, `set -- "build/x"`, `set -- build/x --k=v "a b";`,
	} {
		plain = append(plain,
			pair{`f() { eval '` + text + `'; rm -f "$1"; }; f .claude/settings.json`, `rm -f build/x`},
			pair{`set -- .claude/settings.json; eval '` + text + `'; rm -f "$1"`, `rm -f build/x`},
		)
	}
	positionalTwins(t, env, true, plain)
}

// With zsh's magicequalsubst on, =name is expanded after an = inside a word
// too, and a name it can't find is an error that skips the set.
func TestSetWithAnInnerEqualsNameMayNotRun(t *testing.T) {
	env, _ := protectFixture(t)
	type pair = struct{ line, like string }
	var pairs, plain []pair
	for _, opt := range []string{`-o magicequalsubst`, `--magicequalsubst`, `-o magic_equal_subst`} {
		for _, word := range []string{`a==nosuch`, `a=x:=nosuch`, `\"\"=nosuch`} {
			pairs = append(pairs,
				pair{`zsh ` + opt + ` -c 'eval "set -- build/x ` + word + `"; rm -f "$1"' zsh .claude/settings.json`, `rm -f .claude/settings.json`},
				pair{`zsh ` + opt + ` -c 'f() { eval "set -- build/x ` + word + `"; rm -f "$1"; }; f .claude/settings.json'`, `rm -f .claude/settings.json`},
			)
		}
		plain = append(plain,
			pair{`zsh ` + opt + ` -c 'eval "set -- build/x --k=v"; rm -f "$1"' zsh .claude/settings.json`, `rm -f build/x`},
			pair{`zsh ` + opt + ` -c 'f() { eval "set -- build/x --k=v"; rm -f "$1"; }; f .claude/settings.json'`, `rm -f build/x`},
		)
	}
	positionalTwins(t, env, false, pairs)
	positionalTwins(t, env, true, plain)
}

// With zsh's cshjunkiequotes on, a quoted part can't hold a bare newline,
// and a backslash in double quotes escapes nothing, so a quoted word may be
// an error that skips the set.
func TestSetWithAQuotedPartCshRefusesMayNotRun(t *testing.T) {
	env, _ := protectFixture(t)
	type pair = struct{ line, like string }
	// lines runs eval with its word written as given, in -c text and in a
	// function inside it.
	lines := func(opt, word, like string) []pair {
		run := strings.ReplaceAll(`eval `+word+`; rm -f "$1"`, `'`, `'\''`)
		return []pair{
			{`zsh ` + opt + ` -c '` + run + `' zsh .claude/settings.json`, like},
			{`zsh ` + opt + ` -c 'f() { ` + run + `; }; f .claude/settings.json'`, like},
		}
	}
	var pairs, plain []pair
	for _, opt := range []string{`-o cshjunkiequotes`, `--cshjunkiequotes`, `-o csh_junkie_quotes`} {
		for _, word := range []string{
			`$'set -- build/x \'a\nb\''`,
			`$'set -- build/x "a\nb"'`,
			`'set -- build/x "a\$b"'`,
			`'set -- build/x "a\"b"'`,
			`'set -- build/x "a\\b"'`,
		} {
			pairs = append(pairs, lines(opt, word, `rm -f .claude/settings.json`)...)
		}
		for _, word := range []string{
			`'set -- build/x "a b"'`,
			`$'set -- build/x \'x.y\''`,
			`'set -- build/x "*.txt"'`,
			`'set -- build/x "--k=v"'`,
		} {
			plain = append(plain, lines(opt, word, `rm -f build/x`)...)
		}
	}
	positionalTwins(t, env, false, pairs)
	positionalTwins(t, env, true, plain)
}

// A global alias may be named --, or any other word that starts with a dash,
// and then the set that follows holds what the alias stands for.
func TestSetAfterADashNamedGlobalAliasMayNotRun(t *testing.T) {
	refusedOrNone(t, true, []string{
		`zsh -c 'alias -g -- --="*.nomatch"; eval "set -- build/x"; rm -f "$1"' zsh .claude/settings.json`,
		`zsh -c 'alias -g -- -x="*.nomatch"; eval "set -- build/x -x"; rm -f "$1"' zsh .claude/settings.json`,
	})
	refusedOrNone(t, false, []string{
		`zsh -c 'alias -- ll=ls; eval "set -- build/x"; rm -f "$1"' zsh .claude/settings.json`,
	})
}

// With bash's keyword option on, a word that reads as an assignment is one
// and not a parameter, so a set with no other word replaces nothing.
func TestSetUnderBashKeywordMayNotRun(t *testing.T) {
	var lines []string
	for _, sh := range []string{
		`bash -k -c`, `bash -kc`, `bash -ek -c`, `bash -o keyword -c`, `bash -eo keyword -c`, `sh -k -c`, `sh -o keyword -c`,
	} {
		for _, run := range []string{`set build=x`, `eval "set build=x"`} {
			lines = append(lines,
				sh+` '`+run+`; rm -f "$1"' bash .claude/settings.json`,
				sh+` 'f() { `+run+`; rm -f "$1"; }; f .claude/settings.json'`,
			)
		}
	}
	refusedOrNone(t, true, lines)
	refusedOrNone(t, false, []string{
		`bash -c 'set -- build/x; rm -f "$1"' bash .claude/settings.json`,
		`bash -c 'eval "set -- build/x"; rm -f "$1"' bash .claude/settings.json`,
		`bash -ec 'ls'`,
		`bash -euo pipefail -c 'eval "set -- build/x"; rm -f "$1"' bash y`,
		`bash +k -c 'ls'`,
		`sh -c 'rm -f "$1"' sh build/x`,
		`bash build.sh -k`,
	})
}

// The third character of zsh's histchars starts a comment, so a value the
// line gives it may make a comment of the set.
func TestSetUnderHistcharsMayNotRun(t *testing.T) {
	const run = `eval "set -- build/x"; rm -f "$1"`
	const inner = `zsh -c '` + run + `' zsh .claude/settings.json`
	refusedOrNone(t, true, []string{
		`zsh -c 'histchars="!^s"; ` + run + `' zsh .claude/settings.json`,
		`zsh -c 'histchars=$V; ` + run + `' zsh .claude/settings.json`,
		`zsh -c 'f() { histchars="!^s"; ` + run + `; }; f .claude/settings.json'`,
		`zsh -c 'typeset histchars="!^s"; ` + run + `' zsh .claude/settings.json`,
		`zsh -c 'read histchars; ` + run + `' zsh .claude/settings.json`,
		`histchars='!^s' ` + inner,
		`histchars="$V" ` + inner,
		`export histchars='!^s'; ` + inner,
		`histchars='!^s'; export histchars; ` + inner,
		`env histchars='!^s' ` + inner,
		`env histchars="$V" ` + inner,
		`HISTCHARS='!^s' ` + inner,
		`env HISTCHARS='!^s' ` + inner,
	})
	refusedOrNone(t, false, []string{
		inner,
		`X='!^s' ` + inner,
		`env X='!^s' ` + inner,
		`zsh -c 'echo "$histchars"; ` + run + `' zsh .claude/settings.json`,
	})
}

// refusedOrNone checks that every line is refused in every session, or in
// none.
func refusedOrNone(t *testing.T, refused bool, lines []string) {
	t.Helper()
	env, _ := protectFixture(t)
	for _, line := range lines {
		for _, shell := range sedWriteShells {
			for _, s := range sedWriteSessions() {
				if got := decideHookLine(line, shell, env.Instance, env, s.b); (got.Verdict != VerdictNone) != refused {
					t.Errorf("%s, %s: %q: %s, want refused %t", shell, s.name, line, got.Verdict, refused)
				}
			}
		}
	}
}

// An assignment before the command fails when the variable is readonly, and
// bash then skips the command and goes on with the line.
func TestSetBehindAnAssignmentMayNotRun(t *testing.T) {
	env, _ := protectFixture(t)
	type pair = struct{ line, like string }
	var pairs []pair
	for _, run := range []string{`eval 'set -- build/x'`, `builtin set -- build/x`, `set build/x`, `set -- build/x`} {
		pairs = append(pairs,
			pair{`f() { R=2 ` + run + `; rm -f "$1"; }; f .claude/settings.json`, `rm -f .claude/settings.json`},
			pair{`set -- .claude/settings.json; R=2 ` + run + `; rm -f "$1"`, `rm -f .claude/settings.json`},
		)
	}
	positionalTwins(t, env, false, pairs)
}

// A function of the line's named as a word before the set runs in its
// place, so the parameters may keep the words they held.
func TestSetBehindARedefinedWordMayNotRun(t *testing.T) {
	env, _ := protectFixture(t)
	type pair = struct{ line, like string }
	var pairs []pair
	for _, word := range []string{"builtin", "command", "noglob", "nocorrect", "-"} {
		for _, run := range []string{`eval 'set -- build/x'`, `set -- build/x`} {
			body := word + ` ` + run + `; rm -f "$1"`
			pairs = append(pairs,
				pair{word + `() { :; }; f() { ` + body + `; }; f .claude/settings.json`, `rm -f .claude/settings.json`},
				pair{word + `() { :; }; set -- .claude/settings.json; ` + body, `rm -f .claude/settings.json`},
				pair{`function ` + word + ` { :; }; set -- .claude/settings.json; ` + body, `rm -f .claude/settings.json`},
			)
		}
	}
	// The words before the inner one count too.
	pairs = append(pairs,
		pair{`builtin() { :; }; set -- .claude/settings.json; command builtin set -- build/x; rm -f "$1"`, `rm -f .claude/settings.json`},
		pair{`eval 'builtin() { :; }'; set -- .claude/settings.json; builtin set -- build/x; rm -f "$1"`, `rm -f .claude/settings.json`},
	)
	positionalTwins(t, env, false, pairs)
}
