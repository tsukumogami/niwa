package gate

import "testing"

// A program can't change the shell's variables, so one run before or after
// an assignment leaves the variable holding what it was assigned: the write
// through it lands where the word names, as on a line that writes the word
// itself.
func TestVariableKeepsItsValueAcrossPrograms(t *testing.T) {
	env, _ := protectFixture(t)
	positionalTwins(t, env, false, []struct{ line, like string }{
		{`E=.claude/settings.json; ls; rm -f "$E"`, `ls; rm -f .claude/settings.json`},
		{`E=.claude/settings.json; rm -f y; rm -f "$E"`, `rm -f y; rm -f .claude/settings.json`},
		{`E=.claude/settings.json; git status; echo x > "$E"`, `git status; echo x > .claude/settings.json`},
		{`E=.claude/settings.json; ls | grep y; rm -f "$E"`, `ls | grep y; rm -f .claude/settings.json`},
		{`E=.claude/settings.json; for i in 1 2; do ls; done; rm -f "$E"`, `for i in 1 2; do ls; done; rm -f .claude/settings.json`},
	})
	positionalTwins(t, env, true, []struct{ line, like string }{
		{`E=notes.txt; ls; rm -f "$E"`, `ls; rm -f notes.txt`},
	})
}

// A variable assigned after a command that drops the variables holds what
// it was assigned: the write through it lands where the word names, as on
// a line that writes the word itself.
func TestVariableAssignedAfterCommandKeepsItsValue(t *testing.T) {
	env, _ := protectFixture(t)
	positionalTwins(t, env, false, []struct{ line, like string }{
		{`read Q; E=.claude/settings.json; rm -f "$E"`, `read Q; rm -f .claude/settings.json`},
		{`unset Q; E=.claude/settings.json; rm -f "$E"`, `unset Q; rm -f .claude/settings.json`},
		{`rm -f x; E=.claude/settings.json; rm -f "$E"`, `rm -f x; rm -f .claude/settings.json`},
		{`ls; E=.claude/settings.json; rm -f "$E"`, `ls; rm -f .claude/settings.json`},
		{`cat x; E=.claude/settings.json; echo x > "$E"`, `cat x; echo x > .claude/settings.json`},
		{`rm -f x; E=.claude; rm -f "$E/settings.json"`, `rm -f x; rm -f .claude/settings.json`},
		{`rm -f x; E=.claude/settings.json; ls; rm -f "$E"`, `rm -f x; ls; rm -f .claude/settings.json`},
		{`rm -f x; E=.claude/settings.json; git status; sed -i s/a/b/ "$E"`, `rm -f x; git status; sed -i s/a/b/ .claude/settings.json`},
		{`D=x; rm -f "$D"; D=.claude/settings.json; rm -f "$D"`, `rm -f x; rm -f .claude/settings.json`},
		{`set -euo pipefail; rm -f x; E=.claude/settings.json; rm -f "$E"`, `set -euo pipefail; rm -f x; rm -f .claude/settings.json`},
		{`for i in 1 2; do rm -f x; E=.claude/settings.json; rm -f "$E"; done`, `for i in 1 2; do rm -f x; rm -f .claude/settings.json; done`},
		{`a() { :; }; a; g=.claude/settings.json; rm -f "$g"`, `a() { :; }; a; rm -f .claude/settings.json`},
		{`f() { local D=$1; rm -f "$D"; }; f x; f .claude/settings.json`, `f() { rm -f "$1"; }; f x; f .claude/settings.json`},
		{`f() { D=$1; rm -f "$D"; }; f x; f .claude/settings.json`, `f() { rm -f "$1"; }; f x; f .claude/settings.json`},
		{`a() { local f=$1; echo "$f"; }; b() { local f=$1; rm -f "$f"; }; a x; b .claude/settings.json`, `a() { echo "$1"; }; b() { rm -f "$1"; }; a x; b .claude/settings.json`},
	})
	positionalTwins(t, env, true, []struct{ line, like string }{
		{`rm -f x; E=notes.txt; rm -f "$E"`, `rm -f x; rm -f notes.txt`},
		{`f() { local D=$1; rm -f "$D"; }; f x; f notes.txt`, `f() { rm -f "$1"; }; f x; f notes.txt`},
	})
}

// A command that may change a variable, or how a later assignment to it
// lands, still leaves it unknown: the line reads as one that never
// assigned it.
func TestVariableChangedAfterAssignmentStaysUnknown(t *testing.T) {
	env, _ := protectFixture(t)
	for _, shell := range sedWriteShells {
		for _, s := range sedWriteSessions() {
			for _, p := range []struct{ line, like string }{
				// The command after the assignment may change it.
				{`rm -f x; E=.claude/settings.json; eval "$y"; rm -f "$E"`, `rm -f x; eval "$y"; rm -f "$U"`},
				{`rm -f x; E=.claude/settings.json; source ./env.sh; rm -f "$E"`, `rm -f x; source ./env.sh; rm -f "$U"`},
				{`rm -f x; E=.claude/settings.json; read E; rm -f "$E"`, `rm -f x; read E; rm -f "$E"`},
				{`rm -f x; E=.claude/settings.json; a() { E=x; }; a; rm -f "$E"`, `rm -f x; a() { E=x; }; a; rm -f "$U"`},
				// The command before it may change how the assignment
				// lands: a trap that runs before each command, a
				// reference to another variable, or text the walk can't
				// read.
				{`rm -f x; eval "$y"; E=.claude/settings.json; rm -f "$E"`, `rm -f x; eval "$y"; rm -f "$U"`},
				{`rm -f x; source ./env.sh; E=.claude/settings.json; rm -f "$E"`, `rm -f x; source ./env.sh; rm -f "$U"`},
				{`rm -f x; trap 'E=x' DEBUG; E=.claude/settings.json; rm -f "$E"`, `rm -f x; trap 'E=x' DEBUG; rm -f "$U"`},
				{`rm -f x; declare -n E=F; E=.claude/settings.json; F=x; rm -f "$E"`, `rm -f x; declare -n E=F; F=x; rm -f "$U"`},
				{`a() { eval "$1"; }; a x; E=.claude/settings.json; rm -f "$E"`, `a() { eval "$1"; }; a x; rm -f "$U"`},
				{`builtin eval "$y"; E=.claude/settings.json; rm -f "$E"`, `builtin eval "$y"; rm -f "$U"`},
				{`$c x; E=.claude/settings.json; rm -f "$E"`, `$c x; rm -f "$U"`},
				{`rm -f x; . ./env.sh; E=.claude/settings.json; ls; rm -f "$E"`, `rm -f x; . ./env.sh; ls; rm -f "$U"`},
				// A program of a name the line defines as a function or
				// alias is that function or alias.
				{`ls() { E=x; }; E=.claude/settings.json; ls; rm -f "$E"`, `ls() { E=x; }; ls; rm -f "$U"`},
			} {
				got := decideHookLine(p.line, shell, env.Instance, env, s.b)
				want := decideHookLine(p.like, shell, env.Instance, env, s.b)
				if got.Verdict != want.Verdict || got.Rule != want.Rule {
					t.Errorf("%s, %s: %q: %s/%s, want %s/%s as %s", shell, s.name, p.line, got.Verdict, got.Rule, want.Verdict, want.Rule, p.like)
				}
			}
		}
	}
}
