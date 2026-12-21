package gate

import "testing"

// A set the shell runs through eval, or through a word that only chooses
// what runs (builtin, command, zsh's noglob), replaces the positional
// parameters as a plain set does, on the line and in a function body.
func TestSetThroughAnotherCommand(t *testing.T) {
	env, _ := protectFixture(t)
	positionalTwins(t, env, false, []struct{ line, like string }{
		{`builtin set -- .claude/settings.json; rm -f "$1"`, `set -- .claude/settings.json; rm -f "$1"`},
		{`command set -- .claude/settings.json; rm -f "$1"`, `set -- .claude/settings.json; rm -f "$1"`},
		{`command -p set -- .claude/settings.json; rm -f "$1"`, `set -- .claude/settings.json; rm -f "$1"`},
		{`noglob set -- .claude/settings.json; rm -f "$1"`, `set -- .claude/settings.json; rm -f "$1"`},
		{`builtin set x .claude/settings.json; rm -f "$2"`, `set -- x .claude/settings.json; rm -f "$2"`},
		{`f() { builtin set -- .claude/settings.json; rm -f "$1"; }; f x`, `f() { set -- .claude/settings.json; rm -f "$1"; }; f x`},
		{`f() { command set -- .claude/settings.json; rm -f "$1"; }; f x`, `f() { set -- .claude/settings.json; rm -f "$1"; }; f x`},
		{`f() { noglob set -- .claude/settings.json; rm -f "$1"; }; f x`, `f() { set -- .claude/settings.json; rm -f "$1"; }; f x`},
		{`eval 'set -- .claude/settings.json'; rm -f "$1"`, `set -- .claude/settings.json; rm -f "$1"`},
		{`eval set -- .claude/settings.json; rm -f "$1"`, `set -- .claude/settings.json; rm -f "$1"`},
		{`eval 'set -- x .claude/settings.json'; rm -f "$2"`, `set -- x .claude/settings.json; rm -f "$2"`},
		{`eval "set -- .claude/settings.json"; rm -f "$@"`, `set -- .claude/settings.json; rm -f "$@"`},
		{`builtin eval 'set -- .claude/settings.json'; rm -f "$1"`, `set -- .claude/settings.json; rm -f "$1"`},
		{`eval 'eval "set -- .claude/settings.json"'; rm -f "$1"`, `set -- .claude/settings.json; rm -f "$1"`},
		{`eval '[ -t 0 ] && set -- .claude/settings.json'; rm -f "$1"`, `set -- .claude/settings.json; rm -f "$1"`},
		{`f() { eval 'set -- .claude/settings.json'; rm -f "$1"; }; f x`, `f() { set -- .claude/settings.json; rm -f "$1"; }; f x`},
		// The set may not run, so the words before it still count.
		{`set -- .claude/settings.json; [ -t 0 ] && eval 'set -- x'; rm -f "$1"`, `set -- .claude/settings.json; rm -f "$1"`},
		{`set x .claude/settings.json; rm -f "$2"`, `set -- x .claude/settings.json; rm -f "$2"`},
		{`set -e x .claude/settings.json; rm -f "$2"`, `set -- x .claude/settings.json; rm -f "$2"`},
		// zsh's command runs only a program and bash has no noglob, so
		// either may leave the words the parameters held.
		{`set -- .claude/settings.json; command set -- build/x; rm -f "$1"`, `set -- .claude/settings.json; rm -f "$1"`},
		{`set -- .claude/settings.json; noglob set -- build/x; rm -f "$1"`, `set -- .claude/settings.json; rm -f "$1"`},
		{`set -- .claude/settings.json; command eval 'set -- build/x'; rm -f "$1"`, `set -- .claude/settings.json; rm -f "$1"`},
		{`f() { command shift; rm -f "$1"; }; f .claude/settings.json build/x`, `f() { rm -f "$1"; }; f .claude/settings.json`},
		// A command the walk can't follow may leave them too.
		{`set -- .claude/settings.json; . ./env.sh; rm -f "$1"`, `set -- .claude/settings.json; rm -f "$1"`},
		{`alias s='set -- .claude/settings.json'; s; rm -f "$1"`, `set -- .claude/settings.json; rm -f "$1"`},
		{`eval() { :; }; set -- .claude/settings.json; eval 'set -- build/x'; rm -f "$1"`, `set -- .claude/settings.json; rm -f "$1"`},
	})
	positionalTwins(t, env, true, []struct{ line, like string }{
		{`builtin set -- build/x; rm -f "$1"`, `set -- build/x; rm -f "$1"`},
		{`command set -- build/x; rm -f "$1"`, `set -- build/x; rm -f "$1"`},
		{`noglob set -- build/x; rm -f "$1"`, `set -- build/x; rm -f "$1"`},
		{`eval 'set -- build/x'; rm -f "$1"`, `set -- build/x; rm -f "$1"`},
		{`set -- .claude/settings.json; eval 'set -- build/x'; rm -f "$1"`, `set -- build/x; rm -f "$1"`},
		{`set -- .claude/settings.json; builtin set -- build/x; rm -f "$1"`, `set -- build/x; rm -f "$1"`},
		{`set -- build/x; . ./env.sh; rm -f "$1"`, `set -- build/x; rm -f "$1"`},
		{`set -- build/x; (eval 'set -- .claude/settings.json'); rm -f "$1"`, `set -- build/x; rm -f "$1"`},
	})
}
