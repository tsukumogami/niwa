package gate

import "testing"

// bash gives the variable of a coprocess's name the coprocess's descriptors,
// but leaves a read-only one as it was: a write through it is checked against
// the value it held.
func TestNamedCoprocessKeepsAReadOnlyValue(t *testing.T) {
	env, _ := protectFixture(t)
	const start = `coproc P { ls; }; `
	var pairs []struct{ line, like string }
	add := func(before, after string) {
		for _, use := range []struct{ line, like string }{
			{`rm -f "$P"`, `rm -f .claude/settings.json`},
			{`echo x > "$P"`, `echo x > .claude/settings.json`},
		} {
			pairs = append(pairs, struct{ line, like string }{
				before + start + use.line + after, before + start + use.like + after,
			})
		}
	}
	const value = `P=.claude/settings.json`
	for _, before := range []string{
		// Read-only from an earlier command.
		value + `; readonly P; `,
		value + `; declare -r P; `,
		value + `; typeset -r P; `,
		value + `; export P; readonly P; `,
		// From the declaration that sets it.
		`readonly ` + value + `; `,
		`declare -r ` + value + `; `,
		`typeset -r ` + value + `; `,
		`declare -rx ` + value + `; `,
		`declare -xr ` + value + `; `,
		`typeset -gr ` + value + `; `,
		`declare -x -r ` + value + `; `,
		// Whether or not the line says so.
		value + `; `,
		value + `; ls; `,
		`o=-r; ` + value + `; declare $o P; `,
	} {
		add(before, "")
		add(`a() { `+before, `; }; a`)
	}
	add(`a() { local -r `+value+`; `, `; }; a`)
	add(`a() { local -xr `+value+`; `, `; }; a`)
	add(`a() { local `+value+`; readonly P; `, `; }; a`)
	pairs = append(pairs, []struct{ line, like string }{
		{`eval 'readonly P=.claude/settings.json; coproc P { ls; }; rm -f "$P"'`, `eval 'coproc P { ls; }; rm -f .claude/settings.json'`},
		{`readonly P=.claude/settings.json; eval 'coproc P { ls; }; rm -f "$P"'`, `eval 'coproc P { ls; }; rm -f .claude/settings.json'`},
		{`bash -c 'readonly P=.claude/settings.json; coproc P { ls; }; rm -f "$P"'`, `bash -c 'rm -f .claude/settings.json'`},
		{`readonly P=.claude/settings.json; { coproc P { ls; }; rm -f "$P"; } & ls`, `{ coproc P { ls; }; rm -f .claude/settings.json; } & ls`},
		{`readonly P=.claude/settings.json; coproc P { ls; }; Q=x & rm -f "$P"`, `coproc P { ls; }; Q=x & rm -f .claude/settings.json`},
		{`readonly D=.claude; coproc D { ls; }; rm -f "$D/settings.json"`, `coproc D { ls; }; rm -f .claude/settings.json`},
	}...)
	positionalTwins(t, env, false, pairs)
}

// The variable may hold the descriptors too, so a command it names is
// unresolved, as one named by an unknown variable is.
func TestCommandNamedByACoprocessVariableIsUnresolved(t *testing.T) {
	env, _ := protectFixture(t)
	positionalTwins(t, env, false, []struct{ line, like string }{
		{`X=echo; coproc X { ls; }; $X hi`, `coproc X { ls; }; $U hi`},
		{`readonly X=echo; coproc X { ls; }; $X hi`, `coproc X { ls; }; $U hi`},
		{`a() { local -r X=echo; coproc X { ls; }; $X hi; }; a`, `a() { coproc X { ls; }; $U hi; }; a`},
		{`X=echo; a() { coproc X { ls; }; }; a; $X hi`, `a() { coproc X { ls; }; }; a; $U hi`},
	})
}

// A named coprocess refuses nothing of its own in bash. zsh has none, so
// there the line is unresolved whatever it holds.
func TestNamedCoprocessRefusesNoHarmlessLine(t *testing.T) {
	env, _ := protectFixture(t)
	for _, line := range []string{
		`coproc LOG { ls; }; echo hi`,
		`LOG=notes.txt; coproc LOG { ls; }; echo x > "$LOG"`,
		`readonly LOG=notes.txt; coproc LOG { ls; }; rm -f "$LOG"`,
		`coproc CAT { cat; }; echo hi >&"${CAT[1]}"; read -r line <&"${CAT[0]}"`,
	} {
		for _, s := range sedWriteSessions() {
			if d := decideHookLine(line, "/bin/bash", env.Instance, env, s.b); d.Verdict != VerdictNone {
				t.Errorf("%s: %q: %s/%s, want none", s.name, line, d.Verdict, d.Rule)
			}
		}
	}
}
