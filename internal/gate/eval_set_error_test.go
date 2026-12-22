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
