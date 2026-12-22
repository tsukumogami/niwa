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
		// A set with an option the shell doesn't have fails and leaves them;
		// one the walk can't read may bind any word after it.
		{`set -- .claude/settings.json; set -Q build/x; rm -f "$1"`, `set -Q build/x; rm -f .claude/settings.json`},
		{`set -- .claude/settings.json; set -o nosuch build/x; rm -f "$1"`, `set -o nosuch build/x; rm -f .claude/settings.json`},
		// An older zsh has no pipefail.
		{`set -- .claude/settings.json; set -euo pipefail build/x; rm -f "$1"`, `set -- .claude/settings.json; rm -f "$1"`},
		{`set $opts .claude/settings.json; rm -f "$1"`, `set $opts x; rm -f .claude/settings.json`},
		{`set -s .claude/settings.json; rm -f "$1"`, `set -s x; rm -f .claude/settings.json`},
		// $10 is known only at run time; the words after it move all the same.
		{`f() { shift $n; rm -f "${11}"; }; f 1 2 3 4 5 6 7 8 9 "$X" build/x .claude/settings.json`, `f() { rm -f "$1"; }; f .claude/settings.json`},
		// zsh sets the parameters through argv.
		{`eval 'argv=(.claude/settings.json)'; rm -f "$1"`, `set -- .claude/settings.json; rm -f "$1"`},
		// A command the walk can't follow may leave them too.
		{`set -- .claude/settings.json; . ./env.sh; rm -f "$1"`, `. ./env.sh; rm -f .claude/settings.json`},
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
		{`set -- .claude/settings.json; set -euo noglob build/x; rm -f "$1"`, `set -- build/x; rm -f "$1"`},
		{`set -- build/x; set -euo pipefail; rm -f "$1"`, `set -- build/x; rm -f "$1"`},
		{`set -- /tmp/x; . ./env.sh; rm -f "$1"`, `. ./env.sh; rm -f /tmp/x`},
		{`set -- build/x; (eval 'set -- .claude/settings.json'); rm -f "$1"`, `set -- build/x; rm -f "$1"`},
	})
}
