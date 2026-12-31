package gate

import (
	"fmt"
	"strings"
	"testing"
)

var sprintf = fmt.Sprintf

// samePWDVerdict checks that each line gets the verdict and rule of its
// like, in every session and under either host shell.
func samePWDVerdict(t *testing.T, pairs []struct{ line, like string }) {
	t.Helper()
	env, inst := protectFixture(t)
	for _, shell := range sedWriteShells {
		for _, p := range pairs {
			like, line := readHookLine(p.like, shell, inst, env), readHookLine(p.line, shell, inst, env)
			for _, s := range inPlaceSessions() {
				want, got := decideFor(like, s.b), decideFor(line, s.b)
				if got.Verdict != want.Verdict || got.Rule != want.Rule {
					t.Errorf("%s, %s: %s: %s/%s %q, want %s/%s as %s", shell, s.name, p.line, got.Verdict, got.Rule, got.Reason, want.Verdict, want.Rule, p.like)
				}
			}
		}
	}
}

// pwdWrites are writes through $PWD, with %s where the $PWD word goes and
// the path after it, so the relative twin is the line with "%s/" removed.
var pwdWrites = []string{
	`rm -f %s/.claude/settings.json`,
	`echo x > %s/.claude/settings.json`,
	`echo x >> %s/.niwa/authority.json`,
	`sed -i s/a/b/ %s/.claude/settings.json`,
	`sed -i s/a/b/ %s/.claude/*.json`,
	`echo x > %s/.claude/*.json`,
	`cp x %s/.claude/settings.json`,
	`echo x | tee %s/.claude/settings.json`,
	`rm -f %s/../.claude/settings.json`,
	`rm -f %s/repo/main.go`,
	`echo x > %s/notes.txt`,
	`rm -rf %s/build/x`,
}

// A PWD= prefix takes effect after the shell has expanded the command's own
// words and redirects, so $PWD there is still the directory the line is in:
// the write is checked as the path written out.
func TestPWDPrefixReadsTheLinesDirectory(t *testing.T) {
	samePWDVerdict(t, []struct{ line, like string }{
		{`PWD=/tmp rm -f "$PWD"/.claude/settings.json`, `rm -f .claude/settings.json`},
		{`PWD=/tmp echo x > "$PWD"/.claude/settings.json`, `echo x > .claude/settings.json`},
		{`PWD=/tmp sed -i s/a/b/ "$PWD"/.claude/settings.json`, `sed -i s/a/b/ .claude/settings.json`},
		{`PWD=/tmp cp x "${PWD}/.niwa/authority.json"`, `cp x .niwa/authority.json`},
		{`echo x | PWD=/tmp tee "$PWD"/.claude/settings.json`, `echo x | tee .claude/settings.json`},
		{`PWD=/tmp X=1 rm -f $PWD/.claude/settings.json`, `rm -f .claude/settings.json`},
		{`PWD="$Y" rm -f "$PWD"/.claude/settings.json`, `rm -f .claude/settings.json`},
		{`PWD=/tmp rm -f "$PWD"/.claude/*.json`, `rm -f .claude/*.json`},
		{`cd repo && PWD=/tmp rm -f "$PWD"/../.claude/settings.json`, `rm -f .claude/settings.json`},
		{`PWD=/tmp rm -f "$PWD"/repo/main.go`, `rm -f repo/main.go`},
		{`PWD=/tmp echo x > "$PWD"/notes.txt`, `echo x > notes.txt`},
		{`PWD=/tmp rm -rf "$PWD"/build/x`, `rm -rf build/x`},
	})
}

// Where the gate doesn't follow the directory to a path, $PWD is read as
// the relative path at the same point: in a function body, after a cd, a
// sourced file or a function call it can't follow, after a cd - with no
// move to undo, in a trap handler, and in text eval or a shell runs. The
// verdict is the relative twin's.
func TestPWDUnreadLikeRelative(t *testing.T) {
	var pairs []struct{ line, like string }
	for _, ctx := range []string{
		`f() { %s; }; f`,
		`cd "$D" && %s`,
		`source x.sh; %s`,
		`. "$HOME/.cargo/env"; %s`,
		`g() { cd "$D"; }; g; %s`,
		`cd - && %s`,
		`trap '%s' EXIT`,
		`eval '%s'`,
		`bash -c '%s'`,
		`sh -c '%s'`,
	} {
		for _, w := range pwdWrites {
			rel := strings.Replace(w, "%s/", "", 1)
			for _, pwd := range []string{`"$PWD"`, `${PWD}`, `"${PWD}"`} {
				pairs = append(pairs, struct{ line, like string }{sprintf(ctx, sprintf(w, pwd)), sprintf(ctx, rel)})
			}
		}
		pairs = append(pairs,
			struct{ line, like string }{sprintf(ctx, `echo x > "$PWD/.claude/settings.json"`), sprintf(ctx, `echo x > .claude/settings.json`)},
			struct{ line, like string }{sprintf(ctx, `rm -rf "$PWD"`), sprintf(ctx, `rm -rf .`)},
		)
	}
	samePWDVerdict(t, pairs)
}

// After PWD is given a value, $PWD is that value: one the gate can't know
// is read as any other variable it can't know is. That includes a PWD=
// prefix on a function call, which may outlast the call, and a function
// body that assigns PWD.
func TestPWDAssignedLikeItsValue(t *testing.T) {
	var pairs []struct{ line, like string }
	for _, ctx := range []string{
		`PWD=$Y; %s`,
		`g() { :; }; PWD=/tmp g; %s`,
		`g() { PWD=$Y; }; g; %s`,
		`g() { PWD=$Y; }; h() { g; }; h; %s`,
		`read -r PWD; %s`,
	} {
		for _, w := range pwdWrites {
			pairs = append(pairs, struct{ line, like string }{sprintf(ctx, sprintf(w, `"$PWD"`)), sprintf(ctx, sprintf(w, `"$Y"`))})
		}
	}
	pairs = append(pairs,
		struct{ line, like string }{`PWD=/tmp; rm -f "$PWD"/.claude/settings.json`, `rm -f /tmp/.claude/settings.json`},
		struct{ line, like string }{`PWD=repo; rm -f "$PWD"/main.go`, `rm -f repo/main.go`},
	)
	samePWDVerdict(t, pairs)
}

// A command of assignments and redirects with no command name: bash makes
// the assignments before it opens the redirects, so a redirect target is
// read with the value the line gives. zsh's manual doesn't give the order,
// so the value before the assignment is read too.
func TestBareAssignmentBeforeItsRedirects(t *testing.T) {
	samePWDVerdict(t, []struct{ line, like string }{
		{`PWD=.claude > "$PWD"/settings.json`, `> .claude/settings.json`},
		{`PWD=.claude >> "$PWD"/settings.json`, `>> .claude/settings.json`},
		{`PWD=.niwa X=1 > ${PWD}/authority.json`, `> .niwa/authority.json`},
		{`F=.claude/settings.json > "$F"`, `> .claude/settings.json`},
		{`F=.claude/settings.json 2> "$F"`, `2> .claude/settings.json`},
		{`cd repo && PWD=../.claude > "$PWD"/settings.json`, `> .claude/settings.json`},
		{`PWD=/tmp > "$PWD"/.claude/settings.json`, `> .claude/settings.json`},
		{`PWD=repo > "$PWD"/notes.txt`, `> repo/notes.txt`},
	})
}

// A line that leaves PWD holding the shell's directory reads $PWD as that
// directory: export and readonly with no value don't change it, and a cd or
// pushd the rest of an && list runs only after sets it to the directory it
// moves to. A cd that may have failed leaves PWD as it was, and after
// readonly PWD a cd can't set it. declare, typeset, export and readonly with
// a literal value give PWD that value, as a plain assignment does.
func TestPWDKeptOrResetByBuiltins(t *testing.T) {
	samePWDVerdict(t, []struct{ line, like string }{
		{`export PWD; rm -f "$PWD"/.claude/settings.json`, `rm -f .claude/settings.json`},
		{`readonly PWD; echo x > "$PWD"/.claude/settings.json`, `echo x > .claude/settings.json`},
		{`export PWD X; rm -f "$PWD"/.niwa/authority.json`, `rm -f .niwa/authority.json`},
		{`export -n PWD; rm -f "$PWD"/.claude/settings.json`, `rm -f .claude/settings.json`},
		{`readonly PWD; cd .claude && rm -f "$PWD"/settings.json`, `rm -f settings.json`},
		{`readonly PWD; cd repo; rm -f "$PWD"/.claude/settings.json`, `rm -f "$Y"/.claude/settings.json`},
		{`PWD=/tmp; cd . && rm -f "$PWD"/.claude/settings.json`, `rm -f .claude/settings.json`},
		{`PWD=$Y; cd repo && rm -f "$PWD"/../.claude/settings.json`, `rm -f .claude/settings.json`},
		{`PWD=$Y; pushd repo && rm -f "$PWD"/../.claude/settings.json`, `rm -f .claude/settings.json`},
		{`PWD=$Y; cd "$D" && rm -f "$PWD"/.claude/settings.json`, `cd "$D" && rm -f .claude/settings.json`},
		{`PWD=$Y; cd repo && rm -f "$PWD"/main.go`, `cd repo && rm -f main.go`},
		{`PWD=$Y; cd repo; rm -f "$PWD"/../.claude/settings.json`, `rm -f "$Y"/../.claude/settings.json`},
		{`PWD=/tmp; cd . && rm -f "$PWD"/.claude/**/settings.json`, `PWD=/tmp; cd . && rm -f .claude/**/settings.json`},
		{`PWD=/tmp; cd . && echo x > "$PWD"/.claude/*.json`, `echo x > .claude/*.json`},
		{`PWD=.claude; cd repo && PWD=$Z && rm -f "$PWD"/settings.json`, `rm -f "$Z"/settings.json`},
		{`PWD=.claude; cd repo && cd .. && PWD=.niwa && rm -f "$PWD"/authority.json`, `rm -f .niwa/authority.json`},
		{`PWD=.claude; cd repo || rm -f "$PWD"/settings.json`, `rm -f .claude/settings.json`},
		{`PWD=.claude; true && cd repo; rm -f "$PWD"/settings.json`, `rm -f .claude/settings.json`},
		{`PWD=.claude; pushd -n repo && rm -f "$PWD"/settings.json`, `rm -f "$Y"/settings.json`},
		{`declare -r PWD; cd .claude && rm -f "$PWD"/settings.json`, `rm -f settings.json`},
		{`typeset -r PWD; cd .claude && rm -f "$PWD"/settings.json`, `rm -f settings.json`},
		{`readonly PWD; pushd .claude && rm -f "$PWD"/settings.json`, `rm -f settings.json`},
		{`declare $O PWD; cd .claude && rm -f "$PWD"/settings.json`, `rm -f settings.json`},
		{`PWD=$Y; cd .claude && rm -f "$PWD"/settings.json`, `cd .claude && rm -f settings.json`},
		{`PWD=.claude; cd repo && cd .. ; rm -f "$PWD"/settings.json`, `rm -f .claude/settings.json`},
		{`PWD=.claude; rm -f "$PWD"/settings.json`, `rm -f .claude/settings.json`},
		{`declare PWD=.claude; rm -f "$PWD"/settings.json`, `rm -f .claude/settings.json`},
		{`typeset PWD=.claude; rm -f "$PWD"/settings.json`, `rm -f .claude/settings.json`},
		{`export PWD=.claude; rm -f "$PWD"/settings.json`, `rm -f .claude/settings.json`},
		{`readonly PWD=.niwa; echo x > "$PWD"/authority.json`, `echo x > .niwa/authority.json`},
		{`export PWD=repo; rm -f "$PWD"/main.go`, `rm -f repo/main.go`},
		{`declare PWD=$Y; rm -f "$PWD"/.claude/settings.json`, `rm -f "$Y"/.claude/settings.json`},
		// A function of a mover's name runs in its place and may not move,
		// wherever the line defines it.
		{`cd() { :; }; PWD=.claude; cd repo && rm -f "$PWD"/settings.json`, `rm -f .claude/settings.json`},
		{`cd() { return 0; }; PWD=.claude; cd repo && echo x > "$PWD"/settings.json`, `echo x > .claude/settings.json`},
		{`function cd { :; }; PWD=.claude; cd repo && cp x "$PWD"/settings.json`, `cp x .claude/settings.json`},
		{`PWD=.claude; cd() { :; }; cd .. && sed -i s/a/b/ "$PWD"/settings.json`, `sed -i s/a/b/ .claude/settings.json`},
		{`PWD=.claude; cd repo && rm -f "$PWD"/settings.json; cd() { :; }`, `rm -f .claude/settings.json`},
		{`cd() { :; }; PWD=.claude; cd repo && cd sub && rm -f "$PWD"/settings.json`, `rm -f .claude/settings.json`},
		{`PWD=.claude; cd "" && rm -f "$PWD"/settings.json`, `rm -f .claude/settings.json`},
		{`PWD=.claude; cd "" && echo x > "$PWD"/settings.json`, `echo x > .claude/settings.json`},
		// builtin runs the builtin, which sets PWD.
		{`cd() { :; }; PWD=$Y; builtin cd .claude && rm -f "$PWD"/settings.json`, `cd .claude && rm -f settings.json`},
	})
	// enable -n and zsh's disable turn the builtin off, so a program of
	// the name runs: the line is refused in every session.
	env, _ := protectFixture(t)
	for _, line := range []string{
		`enable -n cd; PWD=.claude; cd repo && rm -f "$PWD"/settings.json`,
		`disable cd; PWD=.claude; cd repo && rm -f "$PWD"/settings.json`,
	} {
		for _, shell := range sedWriteShells {
			for _, s := range sedWriteSessions() {
				if v := decideSedWrite(line, shell, s.b, env); v.Verdict == VerdictNone {
					t.Errorf("%s, %s: %q: none, want refused", shell, s.name, line)
				}
			}
		}
	}
}

// In zsh a keyed write to the functions hash defines a function, so one
// named cd runs in its place as cd() { :; } does, and the line gets the
// verdict of the write to the assigned PWD in every session. The write to
// the hash also makes command names unknown, so a bound session may report
// that rule instead; the verdict is what's checked. A line is read in both
// grammars whatever the shell, so bash's verdict is the same.
func TestPWDZshFunctionsHashDefinesAMover(t *testing.T) {
	env, inst := protectFixture(t)
	for _, c := range []struct{ line, like string }{
		{`functions[cd]=:; PWD=.claude; cd repo && rm -f "$PWD"/settings.json`, `rm -f .claude/settings.json`},
		{`functions+=(cd :); PWD=.claude; cd repo && rm -f "$PWD"/settings.json`, `rm -f .claude/settings.json`},
		{`typeset -A functions; functions[cd]=:; PWD=.claude; cd repo && rm -f "$PWD"/settings.json`, `rm -f .claude/settings.json`},
		{`functions=(cd :); PWD=.claude; cd repo && echo x > "$PWD"/settings.json`, `echo x > .claude/settings.json`},
		{`PWD=.claude; cd repo && rm -f "$PWD"/settings.json; functions[cd]=:`, `rm -f .claude/settings.json`},
	} {
		for _, shell := range sedWriteShells {
			for _, s := range inPlaceSessions() {
				want := decideHookLine(c.like, shell, inst, env, s.b)
				got := decideHookLine(c.line, shell, inst, env, s.b)
				if got.Verdict != want.Verdict {
					t.Errorf("%s, %s: %s: %s/%s %q, want %s as %s", shell, s.name, c.line, got.Verdict, got.Rule, got.Reason, want.Verdict, c.like)
				}
			}
		}
	}
}

// A glob through $PWD the gate reads is expanded as the written-out glob
// is, in every session.
func TestPWDGlobWritesPinned(t *testing.T) {
	samePWDVerdict(t, []struct{ line, like string }{
		{`echo x > "$PWD"/.claude/*.json`, `echo x > .claude/*.json`},
		{`sed -i s/a/b/ "$PWD"/.claude/*.json`, `sed -i s/a/b/ .claude/*.json`},
		{`sed -i s/a/b/ ${PWD}/.claude/settings.js*`, `sed -i s/a/b/ .claude/settings.js*`},
		{`echo x > "$PWD"/repo/*.go`, `echo x > repo/*.go`},
	})
}

// $PWD in a word that isn't written reads as before.
func TestPWDUnreadNotWritten(t *testing.T) {
	samePWDVerdict(t, []struct{ line, like string }{
		{`f() { ls "$PWD"/.claude; }; f`, `f() { ls .claude; }; f`},
		{`f() { cat "$PWD"/.claude/settings.json; }; f`, `f() { cat .claude/settings.json; }; f`},
		{`f() { cp "$PWD"/notes.txt /tmp/y; }; f`, `f() { cp notes.txt /tmp/y; }; f`},
		{`cd "$D" && echo "$PWD"`, `cd "$D" && echo x`},
		{`cd "$D" && grep x "$PWD"/notes.txt > /tmp/out.txt`, `cd "$D" && grep x notes.txt > /tmp/out.txt`},
		{`bash -c 'ls "$PWD"/.claude'`, `bash -c 'ls .claude'`},
		{`rm -f "$PWD"/repo/main.go`, `rm -f repo/main.go`},
		{`echo x > "$PWD"/notes.txt`, `echo x > notes.txt`},
	})
}
