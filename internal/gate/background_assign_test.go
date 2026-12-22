package gate

import "testing"

// A command run in the background runs in a subshell, so what it assigns,
// sets or moves to never reaches the shell that started it.
func TestBackgroundCommandLeavesTheShellAsItWas(t *testing.T) {
	env, _ := protectFixture(t)
	const target, write = `P=.claude/settings.json; `, `rm -f .claude/settings.json`
	var pairs []struct{ line, like string }
	for _, cmd := range []string{
		`P=x & `,
		`P=x & ls; `,
		`export P=x & `,
		`declare P=x & ls; `,
		`unset P & ls; `,
		`read P & ls; `,
		`eval "$u" & `,
		`: "${P:=x}" & `,
		`{ P=x; } & ls; `,
		`true && P=x & ls; `,
		`if true; then P=x; fi & ls; `,
		`for P in x y; do ls; done & `,
		`for i in 1 2; do P=x & done; ls; `,
		`a() { P=x; }; a & ls; `,
		`a() { P=x & }; a; `,
		`a() { P=x & ls; }; a; `,
		`a() { eval "$1" & }; a y; `,
		`a() { b() { P=x; }; b & }; a; `,
		`P=x &! ls; `,
		`P=x &| ls; `,
		`coproc { P=x; }; ls; `,
		`a() { coproc { P=x; }; }; a; `,
		`declare -i P & ls; `,
		`readonly P=x & ls; `,
	} {
		// The command itself may be refused: the write is refused too.
		pairs = append(pairs, struct{ line, like string }{target + cmd + `rm -f "$P"`, target + cmd + write})
	}
	pairs = append(pairs, []struct{ line, like string }{
		// The background command itself sees what it assigned.
		{`P=x; { P=.claude/settings.json; rm -f "$P"; } & ls`, write},
		{`P=x; P=.claude/settings.json && rm -f "$P" & ls`, write},
		// So does a positional parameter, or a directory.
		{`set -- .claude/settings.json; set -- x & rm -f "$1"`, write},
		{`set -- .claude/settings.json; shift & rm -f "$1"`, write},
		{`cd /tmp & ` + write, write},
	}...)
	positionalTwins(t, env, false, pairs)
}

// A harmless word the shell held before the background command is what a
// later command reads, whatever the background one assigned.
func TestBackgroundAssignmentRefusesNothingAfterIt(t *testing.T) {
	env, _ := protectFixture(t)
	positionalTwins(t, env, true, []struct{ line, like string }{
		{`P=notes.txt; P=.claude/settings.json & rm -f "$P"`, `rm -f notes.txt`},
		{`P=notes.txt; { P=.claude/settings.json; ls; } & ls; rm -f "$P"`, `rm -f notes.txt`},
		{`X=echo; X=y & $X hi`, `echo hi`},
		{`X=echo; a() { X=y & }; a; $X hi`, `echo hi`},
		{`set -- notes.txt; set -- .claude/settings.json & rm -f "$1"`, `rm -f notes.txt`},
	})
}
