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

// A function the line defines whose body can't assign a variable keeps
// them as a program does.
func TestVariableKeepsItsValueAcrossFunctionsThatDontAssign(t *testing.T) {
	env, _ := protectFixture(t)
	positionalTwins(t, env, false, []struct{ line, like string }{
		{`say() { echo "$*" >&2; }; E=.claude/settings.json; say hi; rm -f "$E"`, `say() { echo "$*" >&2; }; say hi; rm -f .claude/settings.json`},
		{`lower() { printf '%s\n' "$1" | LC_ALL=C tr A-Z a-z; }; E=.claude/settings.json; lower X; rm -f "$E"`, `lower() { printf '%s\n' "$1" | LC_ALL=C tr A-Z a-z; }; lower X; rm -f .claude/settings.json`},
		{`b() { ls; }; c() { b; git status; }; E=.claude/settings.json; c; rm -f "$E"`, `b() { ls; }; c() { b; git status; }; c; rm -f .claude/settings.json`},
		{`die() { echo "$*" >&2; exit 1; }; E=.claude/settings.json; [ -f x ] || die no; rm -f "$E"`, `die() { echo "$*" >&2; exit 1; }; [ -f x ] || die no; rm -f .claude/settings.json`},
		{`f() { local E=$1; echo "$E"; }; E=.claude/settings.json; f x; rm -f "$E"`, `f() { local E=$1; echo "$E"; }; f x; rm -f .claude/settings.json`},
		{`f() ( E=x; cd /; eval "$1" ); E=.claude/settings.json; f y; rm -f "$E"`, `f() ( E=x; cd /; eval "$1" ); f y; rm -f .claude/settings.json`},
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

// What a call does follows the functions it reaches as they stand then,
// whatever an earlier call found.
func TestCallFollowsAFunctionDefinedAgain(t *testing.T) {
	env, _ := protectFixture(t)
	positionalTwins(t, env, false, []struct{ line, like string }{
		{`X=echo; f() { :; }; g() { f; }; g; f() { X=rm; }; g; $X -f .claude/settings.json`,
			`f() { :; }; g() { f; }; g; f() { X=rm; }; g; $U -f .claude/settings.json`},
		{`g() { echo "$1"; }; f() { g "$1"; }; f x; g() { rm -f "$1"; }; f .claude/settings.json`,
			`g() { echo "$1"; }; f() { g "$1"; }; g() { rm -f "$1"; }; f .claude/settings.json`},
		{`g() { echo "$1"; }; f() { g "$1"; }; f x; h() { g() { rm -f "$1"; }; }; h; f .claude/settings.json`,
			`g() { echo "$1"; }; f() { g "$1"; }; g() { rm -f "$1"; }; f .claude/settings.json`},
		{`E=notes.txt; g() { ls; }; f() { g; }; f <x; g() { rm -f "$E"; }; E=.claude/settings.json; f <x`,
			`rm -f .claude/settings.json`},
	})
	positionalTwins(t, env, true, []struct{ line, like string }{
		{`g() { ls; }; f() { g; }; f; g() { git status; }; E=notes.txt; f; rm -f "$E"`,
			`g() { ls; }; f() { g; }; f; g() { git status; }; f; rm -f notes.txt`},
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
				// A function whose body may assign, in any form, or calls
				// one that may.
				{`a() { (( E++ )); }; E=.claude/settings.json; a; rm -f "$E"`, `a() { (( E++ )); }; a; rm -f "$U"`},
				{`a() { for E in x; do :; done; }; E=.claude/settings.json; a; rm -f "$E"`, `a() { for E in x; do :; done; }; a; rm -f "$U"`},
				{`a() { printf -v E x; }; E=.claude/settings.json; a; rm -f "$E"`, `a() { printf -v E x; }; a; rm -f "$U"`},
				{`a() { export E=x; }; E=.claude/settings.json; a; rm -f "$E"`, `a() { export E=x; }; a; rm -f "$U"`},
				{`a() { : "${E:=x}"; }; E=.claude/settings.json; unset E; a; rm -f "$E"`, `a() { : "${E:=x}"; }; unset E; a; rm -f "$U"`},
				{`a() { E=x; }; b() { a; }; E=.claude/settings.json; b; rm -f "$E"`, `a() { E=x; }; b() { a; }; b; rm -f "$U"`},
				{`a() { [[ $1 -eq 1 ]]; }; E=.claude/settings.json; a "$v"; rm -f "$E"`, `a() { [[ $1 -eq 1 ]]; }; a "$v"; rm -f "$U"`},
				{`a() { E=x; local E; }; E=.claude/settings.json; a; rm -f "$E"`, `a() { E=x; local E; }; a; rm -f "$U"`},
				{`a() { local -g E=x; }; E=.claude/settings.json; a; rm -f "$E"`, `a() { local -g E=x; }; a; rm -f "$U"`},
				{`a() { [ -n "$1" ] && local E; E=x; }; E=.claude/settings.json; a; rm -f "$E"`, `a() { [ -n "$1" ] && local E; E=x; }; a; rm -f "$U"`},
				{`a() { local E & E=x; }; E=.claude/settings.json; a; rm -f "$E"`, `a() { local E & E=x; }; a; rm -f "$U"`},
				{`a() { return $((E=1)); }; E=.claude/settings.json; a; rm -f "$E"`, `a() { return $((E=1)); }; a; rm -f "$U"`},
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
