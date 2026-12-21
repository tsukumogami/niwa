package gate

import "testing"

// zsh's precommand modifiers noglob, nocorrect and - run a function as
// they run anything else, so a call under one binds its words as the plain
// call does. Under noglob a word's * stays literal, as when it is quoted.
func TestZshPrecommandFunctionCall(t *testing.T) {
	env, _ := protectFixture(t)
	positionalTwins(t, env, false, []struct{ line, like string }{
		{`f() { rm -f "$1"; }; noglob f .claude/settings.json`, `f() { rm -f "$1"; }; f .claude/settings.json`},
		{`f() { rm -f "$1"; }; nocorrect f .claude/settings.json`, `f() { rm -f "$1"; }; f .claude/settings.json`},
		{`f() { rm -f "$1"; }; - f .claude/settings.json`, `f() { rm -f "$1"; }; f .claude/settings.json`},
		{`f() { rm -f "$1"; }; nocorrect noglob f .claude/settings.json`, `f() { rm -f "$1"; }; f .claude/settings.json`},
		{`f() { rm -f "$@"; }; noglob f x .claude/settings.json`, `f() { rm -f "$@"; }; f x .claude/settings.json`},
		{`f() { rm -f "$1"; }; noglob f .cl*/settings.json`, `f() { rm -f "$1"; }; f '.cl*/settings.json'`},
		{`f() { rm -f "$1"; }; g() { noglob f "$1"; }; g .claude/settings.json`, `f() { rm -f "$1"; }; g() { f "$1"; }; g .claude/settings.json`},
	})
	positionalTwins(t, env, true, []struct{ line, like string }{
		{`f() { rm -f "$1"; }; noglob f build/x`, `f() { rm -f "$1"; }; f build/x`},
		{`f() { rm -f "$1"; }; - f build/x`, `f() { rm -f "$1"; }; f build/x`},
		{`f() { rm -f "$1"; }; set -- build/x; noglob f y; rm -f "$1"`, `f() { rm -f "$1"; }; set -- build/x; f y; rm -f "$1"`},
	})
}

// zsh sets the positional parameters by assignment as well as with set:
// to the argv array, to one of its elements, or to the parameter's number
// (1=value).
func TestZshArgvAssignment(t *testing.T) {
	env, _ := protectFixture(t)
	positionalTwins(t, env, false, []struct{ line, like string }{
		{`argv=(.claude/settings.json); rm -f "$1"`, `set -- .claude/settings.json; rm -f "$1"`},
		{`argv=(x .claude/settings.json); rm -f "$2"`, `set -- x .claude/settings.json; rm -f "$2"`},
		{`argv=(x .claude/settings.json); rm -f "$@"`, `set -- x .claude/settings.json; rm -f "$@"`},
		{`argv=.claude/settings.json; rm -f "$1"`, `set -- .claude/settings.json; rm -f "$1"`},
		{`argv[1]=.claude/settings.json; rm -f "$1"`, `set -- .claude/settings.json; rm -f "$1"`},
		{`1=.claude/settings.json; rm -f "$1"`, `set -- .claude/settings.json; rm -f "$1"`},
		{`set -- x; 1=.claude/settings.json; rm -f "$1"`, `set -- .claude/settings.json; rm -f "$1"`},
		{`set -- x; argv[1]=.claude/settings.json; rm -f "$1"`, `set -- .claude/settings.json; rm -f "$1"`},
		{`set -- x y; argv[2]=.claude/settings.json; rm -f "$2"`, `set -- x .claude/settings.json; rm -f "$2"`},
		{`set -- x y; 2=.claude/settings.json; rm -f "$2"`, `set -- x .claude/settings.json; rm -f "$2"`},
		{`set -- x; argv+=(.claude/settings.json); rm -f "$2"`, `set -- x .claude/settings.json; rm -f "$2"`},
		{`set -- x; 2=.claude/settings.json; rm -f "$2"`, `set -- x .claude/settings.json; rm -f "$2"`},
		{`f() { argv=(.claude/settings.json); rm -f "$1"; }; f x`, `f() { set -- .claude/settings.json; rm -f "$1"; }; f x`},
		{`f() { 1=.claude/settings.json; rm -f "$1"; }; f x`, `f() { set -- .claude/settings.json; rm -f "$1"; }; f x`},
		{`f() { argv[1]=.claude/settings.json; rm -f "$1"; }; f x`, `f() { set -- .claude/settings.json; rm -f "$1"; }; f x`},
		{`f() { [ -t 0 ] && 1=x; rm -f "$1"; }; f .claude/settings.json`, `f() { [ -t 0 ] && set -- x; rm -f "$1"; }; f .claude/settings.json`},
		{`f() { [ -t 0 ] && argv=(x); rm -f "$1"; }; f .claude/settings.json`, `f() { [ -t 0 ] && set -- x; rm -f "$1"; }; f .claude/settings.json`},
		// A glob in the array matches files as set's words do, and a read
		// it leaves without a known place is probed under zsh's reading.
		{`f() { argv=(.cl*/settings.json); rm -f "$1"; }; f x`, `f() { set -- .cl*/settings.json; rm -f "$1"; }; f x`},
		{`f() { argv=(.cl*/settings.json x); rm -f "$1"; }; f x`, `f() { set -- .cl*/settings.json x; rm -f "$1"; }; f x`},
		{`f() { argv=(.cl*/settings.json); rm -f "$@"; }; f x`, `f() { set -- .cl*/settings.json; rm -f "$@"; }; f x`},
	})
	// The line is read as bash too, where argv is an ordinary array and
	// 1=x runs a command: a parameter one of these sets was a word bash
	// leaves in place, so only rows harmless both ways are here.
	positionalTwins(t, env, true, []struct{ line, like string }{
		{`argv=(build/x); rm -f "$1"`, `set -- build/x; rm -f "$1"`},
		{`1=build/x; rm -f "$1"`, `set -- build/x; rm -f "$1"`},
		{`argv[1]=build/x; rm -f "$1"`, `set -- build/x; rm -f "$1"`},
		{`set -- build/y; 1=build/x; rm -f "$1"`, `set -- build/x; rm -f "$1"`},
		{`set -- build/y build/z; argv[2]=build/x; rm -f "$2"`, `set -- build/y build/x; rm -f "$2"`},
		{`f() { argv=(build/x); rm -f "$1"; }; f build/y`, `f() { set -- build/x; rm -f "$1"; }; f build/y`},
		{`f() { 1=build/x; rm -f "$1"; }; f build/y`, `f() { set -- build/x; rm -f "$1"; }; f build/y`},
	})
}

// A redirect that fails skips the command it is on, so a set or shift
// with one may not run: the parameters may keep what they held, as when
// the set may not run for any other reason. A redirect to /dev/null or to
// standard output or error doesn't fail.
func TestSetWithRedirectMayNotRun(t *testing.T) {
	env, _ := protectFixture(t)
	positionalTwins(t, env, false, []struct{ line, like string }{
		{`f() { set -- x 2>&3; rm -f "$1"; }; f .claude/settings.json`, `f() { [ -t 3 ] && set -- x; rm -f "$1"; }; f .claude/settings.json`},
		{`f() { { set -- x; } 2>&3; rm -f "$1"; }; f .claude/settings.json`, `f() { [ -t 3 ] && set -- x; rm -f "$1"; }; f .claude/settings.json`},
		{`f() { set -- x < y; rm -f "$1"; }; f .claude/settings.json`, `f() { [ -t 3 ] && set -- x; rm -f "$1"; }; f .claude/settings.json`},
		{`set -- .claude/settings.json; set -- x 2>&3; rm -f "$1"`, `set -- .claude/settings.json; [ -t 3 ] && set -- x; rm -f "$1"`},
		{`f() { shift 2>&3; rm -f "$1"; }; f .claude/settings.json x`, `f() { [ -t 3 ] && shift; rm -f "$1"; }; f .claude/settings.json x`},
		{`set -- .claude/settings.json 2>&3; rm -f "$1"`, `set -- .claude/settings.json; rm -f "$1"`},
	})
	positionalTwins(t, env, true, []struct{ line, like string }{
		{`f() { set -- build/x 2>/dev/null; rm -f "$1"; }; f .claude/settings.json`, `f() { set -- build/x; rm -f "$1"; }; f .claude/settings.json`},
		{`f() { set -- build/x 2>&1; rm -f "$1"; }; f .claude/settings.json`, `f() { set -- build/x; rm -f "$1"; }; f .claude/settings.json`},
		{`f() { set -- build/x >&2; rm -f "$1"; }; f .claude/settings.json`, `f() { set -- build/x; rm -f "$1"; }; f .claude/settings.json`},
		{`set -- build/x 2>&3; rm -f "$1"`, `set -- build/x; rm -f "$1"`},
	})
}
