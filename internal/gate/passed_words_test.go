package gate

import "testing"

// A function that passes its words on to another gives that one the same
// words however it spells its name, and whatever it held them in first.
func TestPassedWordsReachTheFunctionCalled(t *testing.T) {
	env, _ := protectFixture(t)
	const g, call, write = `g() { rm -f "$1"; }; `, `; f .claude/settings.json`, `rm -f .claude/settings.json`
	var pairs []struct{ line, like string }
	for _, body := range []string{
		// The name quoted or escaped.
		`"g" "$1"`,
		`'g' "$1"`,
		`\g "$1"`,
		`g"" "$1"`,
		`$'g' "$1"`,
		`noglob "g" "$1"`,
		`local c=g; $c "$1"`,
		`eval 'g "$1"'`,
		// A variable that holds the word.
		`local p=$1; g "$p"`,
		`local p="$1"; g "$p"`,
		`local p; p=$1; g "$p"`,
		`p=$1; g "$p"`,
		`declare p=$1; g "$p"`,
		`local p=$1; local q=$p; g "$q"`,
		`local p=$1; ls; g "$p"`,
		`local p=$1; "g" "$p"`,
		`local p=$1; h() { g "$1"; }; h "$p"`,
		`for p in "$@"; do g "$p"; done`,
		`for p; do g "$p"; done`,
		`for p; do "g" "$p"; done`,
		`for p; do local q=$p; g "$q"; done`,
		// Where the call stands.
		`local p=$1; (g "$p")`,
		`local p=$1; x=$(g "$p")`,
		`local p=$1; true && g "$p" | cat`,
		`local p; if [ -n "$1" ]; then p=$1; fi; g "$p"`,
	} {
		pairs = append(pairs, struct{ line, like string }{g + `f() { ` + body + `; }` + call, write})
	}
	pairs = append(pairs, []struct{ line, like string }{
		// Part of the word, and another of them.
		{g + `f() { local d=$1; g "$d/settings.json"; }; f .claude`, write},
		{g + `f() { local a=$1 b=$2; g "$b"; }; f x .claude/settings.json`, write},
		// Through two functions, defined in either order.
		{g + `h() { local p=$1; g "$p"; }; f() { local p=$1; h "$p"; }` + call, write},
		{`f() { local p=$1; g "$p"; }; ` + g + `f .claude/settings.json`, write},
		{`f() { "g" "$1"; }; ` + g + `f .claude/settings.json`, write},
		// Each item of a loop, in a function or not.
		{g + `f() { for p; do g "$p"; done; }; f x .claude/settings.json`, write},
		{g + `for p in x .claude/settings.json; do g "$p"; done`, write},
		{g + `for p in .claude/*.json; do "g" "$p"; done`, `for p in .claude/*.json; do rm -f "$p"; done`},
		{g + `h() { for q; do g "$q"; done; }; f() { for p; do h "$p"; done; }; f .claude/settings.json`, write},
		// A function that calls itself with each of its words.
		{`f() { for p; do rm -f "$p"; f "$p"; done; }; f .claude/settings.json`, write},
		{`f() { local p=$1; rm -f "$p"; f "$p"; }; f .claude/settings.json`, write},
		{`g() { rm -f "$1/settings.json"; }; for p in .claude; do g "$p"; done`, write},
		// A word without a known place: any of the call's may be it.
		{g + `f() { while [ $# -gt 0 ]; do g "$1"; shift; done; }; f x .claude/settings.json`, write},
		{g + `f() { while [ $# -gt 0 ]; do local p=$1; "g" "$p"; shift; done; }; f x .claude/settings.json`, write},
		{g + `f() { local p=$2; g "$p"; }; f $X y .claude/settings.json`, write},
		// A call after another, which a quoted name leaves no variable known
		// after, into a function that holds the word in a variable.
		{`g() { q=$1; rm -f "$q"; }; f() { "g" "$1"; }; f x; f .claude/settings.json`, write},
		{`g() { local q=$1; rm -f "$q"; }; f() { \g "$1"; }; f x; f .claude/settings.json`, write},
		{g + `f() { local p=$1; "g" "$p"; }; f x; f .claude/settings.json`, write},
	}...)
	positionalTwins(t, env, false, pairs)
	if t.Failed() {
		t.Log("a function called by a quoted or escaped name, or with a word held in a variable, lost the words passed on to it")
	}
}

// A loop that shifts hands on each word of the call, whatever the body does
// with the word before it calls the function that writes it.
func TestPassedWordsFromALoopThatShifts(t *testing.T) {
	env, _ := protectFixture(t)
	const g, write = `g() { rm -f "$1"; }; `, `rm -f .claude/settings.json`
	const h, held = `h() { g "$1"; }; `, `h() { local q=$1; g "$q"; }; `
	loop := func(body string) string {
		return `f() { while [ $# -gt 0 ]; do ` + body + `; shift; done; }; `
	}
	const call = `f x .claude/settings.json`
	positionalTwins(t, env, false, []struct{ line, like string }{
		{g + loop(`p=$1; g "$p"`) + call, write},
		{g + loop(`local p="$1"; "g" "$p"`) + `f .claude/settings.json`, write},
		{g + loop(`local p=$1; local d=$p; g "$d"`) + call, write},
		{g + loop(`local p=$1; (g "$p")`) + call, write},
		{g + loop(`local p=$1; x=$(g "$p")`) + call, write},
		{g + loop(`local p=$1; for i in "$p"; do g "$i"; done`) + call, write},
		{g + loop(`local p=$1; case $p in *) g "$p";; esac`) + call, write},
		{g + loop(`case $1 in -v) ;; *) local p=$1; g "$p";; esac`) + `f -v .claude/settings.json`, write},
		{g + `f() { while (($#)); do local p="$1"; g "$p"; shift; done; }; ` + call, write},
		{g + `f() { while [ $# -gt 0 ]; do p=$1; shift; g "$p"; done; }; ` + call, write},
		{g + `f() { shift; local p=$1; g "$p"; }; ` + call, write},
		{g + loop(`local p=$1; g "$p/settings.json"`) + `f x .claude`, write},
		// The functions defined in either order, one or two of them on the way.
		{loop(`local p=$1; g "$p"`) + g + call, write},
		{g + h + loop(`local p=$1; h "$p"`) + call, write},
		{g + held + loop(`local p=$1; h "$p"`) + call, write},
		{held + loop(`local p=$1; h "$p"`) + g + call, write},
		// Words a set binds, in a function or not.
		{g + `set -- x .claude/settings.json; while [ $# -gt 0 ]; do g "$1"; shift; done`, write},
		{g + `set -- x .claude/settings.json; while [ $# -gt 0 ]; do p=$1; g "$p"; shift; done`, write},
		{g + `true && set -- .claude/settings.json; p=$1; g "$p"`, write},
		{g + `f() { true && set -- .claude/settings.json; local p=$1; g "$p"; }; f`, write},
		// A shell's -c text may call a function the line defines, which may
		// be exported, with a word that has no known place.
		{g + `bash -c 'g "$2"' x $X y .claude/settings.json`, write},
		{g + `sh -c 'p=$2; g "$p"' x $X y .claude/settings.json`, write},
	})
	positionalTwins(t, env, true, []struct{ line, like string }{
		{g + `f() { local p=$2; g "$p"; }; f $X y notes.txt`, `rm -f notes.txt`},
		{g + loop(`local p=$1; g notes.txt; echo "$p"`) + call, `rm -f notes.txt`},
		// command runs a program, never a function.
		{g + `f() { local p=$2; command g "$p"; }; f $X y .claude/settings.json`, `g .claude/settings.json`},
	})
}

// A harmless word passed on the same way is refused nowhere.
func TestPassedWordsRefuseNothingHarmless(t *testing.T) {
	env, _ := protectFixture(t)
	const g, write = `g() { rm -f "$1"; }; `, `rm -f notes.txt`
	positionalTwins(t, env, true, []struct{ line, like string }{
		{g + `f() { "g" "$1"; }; f notes.txt`, write},
		{g + `f() { local p=$1; g "$p"; }; f notes.txt`, write},
		{g + `f() { local p=$1; g "$p"; }; f notes.txt; f other.txt`, write},
		{`g() { echo "$1"; }; f() { local p=$1; g "$p"; }; f .claude/settings.json`, `echo hi`},
		{`g() { cp "$1" out; }; f() { local p=$1; "g" "$p"; }; f .claude/settings.json`, `cp .claude/settings.json out`},
		{`g() { cp "$1" out; }; for p in .claude/*.json; do g "$p"; done`, `cp .claude/settings.json out`},
		{g + `for p in a.txt b.txt; do g "$p"; done`, write},
		{g + `f() { local p=$1; g notes.txt; }; f .claude/settings.json`, write},
		{g + `f() { while [ $# -gt 0 ]; do local p=$1; g "$p"; shift; done; }; f x y.txt`, write},
		{g + `f() { while [ $# -gt 0 ]; do local p=$1; echo "$p"; g x; shift; done; }; f x .claude/settings.json`, write},
		// A word the call didn't pass is empty.
		{`g() { rm -f "$2"; }; for p in .claude/settings.json; do g "$p"; done`, `rm -f ""`},
		{`g() { rm -f "$2"; }; f() { for p; do "g" "$p"; done; }; f .claude/settings.json`, `rm -f ""`},
	})
}

// What a quoted name leaves unknown stays unknown to everything but the
// words passed on: a line refused for it is refused still.
func TestQuotedNameKeepsWhatItLeavesUnresolved(t *testing.T) {
	env, _ := protectFixture(t)
	const g = `g() { :; }; f() { "g" x; }; f; `
	for _, line := range []string{g + `S=ls; bash -c "$S"`, g + `S=ls; $S`, g + `M=GET; gh api -X "$M" /repos/a/b`} {
		for _, shell := range sedWriteShells {
			for _, s := range sedWriteSessions() {
				if d := decideHookLine(line, shell, env.Instance, env, s.b); d.Verdict == VerdictNone {
					t.Errorf("%s, %s: %q gets none, want it unresolved", shell, s.name, line)
				}
			}
		}
	}
}

// A word a loop or function is handed counts as written where the gate can't
// tell which path is, and the refusal says what to write instead. The line it
// asks for is decided on the path it names.
func TestHandedWordSaysWhatToWrite(t *testing.T) {
	env, _ := protectFixture(t)
	for _, sh := range sedWriteShells {
		for _, s := range sedWriteSessions() {
			for _, line := range []string{
				`g() { rm -f "$1/settings.json"; }; for p in .claude/settings.json; do g "$p"; done`,
				`g() { rm -f "$1"; }; f() { g "$1"; }; f $X .claude/settings.json`,
			} {
				d := decideHookLine(line, sh, env.Instance, env, s.b)
				if d.Verdict != VerdictDeny || d.Reason != reasonGateWriteHanded {
					t.Errorf("%s, %s: %s: got %s: %s", sh, s.name, line, d.Verdict, d.Reason)
				}
			}
			if d := decideHookLine("rm -f .claude/settings.json/settings.json.bak out.txt", sh, env.Instance, env, s.b); d.Reason == reasonGateWriteHanded {
				t.Errorf("a command naming its own path got the handed-word reason")
			}
		}
	}
	if len(reasonGateWriteHanded) > MaxReason {
		t.Errorf("the reason is %d bytes, want at most %d", len(reasonGateWriteHanded), MaxReason)
	}
}

// A role's glob_writes entry lifts a removal only on a line with no function,
// so a glob passed on through two is refused as one handed to a single
// function is, and the removal alone is lifted.
func TestPassedWordsAndRoleGlobWrites(t *testing.T) {
	env, inst := globWritesFixture(t)
	b := holdingGlob("deps", []string{"public/*/node_modules"})
	const glob = `public/niwa/node_modules/**`
	for _, sh := range sedWriteShells {
		for _, tc := range []struct{ line, want string }{
			{`rm -rf ` + glob, VerdictNone},
			{`f() { rm -rf "$1"; }; f ` + glob, VerdictDeny},
			{`g() { rm -rf "$1"; }; f() { local p=$1; g "$p"; }; f ` + glob, VerdictDeny},
			{`g() { rm -rf "$1"; }; f() { "g" "$1"; }; f ` + glob, VerdictDeny},
		} {
			if d := decideHookLine(tc.line, sh, inst, env, b); d.Verdict != tc.want {
				t.Errorf("%s: %s: got %s: %s, want %s", sh, tc.line, d.Verdict, d.Reason, tc.want)
			}
		}
	}
}

// A role's writes entry lifts a write only as a call of its own, so a write
// through a passed word is refused as the same write in one function is, and
// the call the refusal asks for is lifted.
func TestPassedWordsAndRoleWrites(t *testing.T) {
	env, inst := roleWritesFixture(t)
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/**"})
	const file = "public/dot-niwa/.niwa/hooks/pre.sh"
	for _, sh := range sedWriteShells {
		for _, tc := range []struct{ line, want string }{
			{`rm -f ` + file, VerdictNone},
			{`f() { rm -f "$1"; }; f ` + file, VerdictDeny},
			{`g() { rm -f "$1"; }; f() { local p=$1; g "$p"; }; f ` + file, VerdictDeny},
			{`g() { rm -f "$1"; }; f() { local p=$1; "g" "$p"; }; f ` + file, VerdictDeny},
		} {
			if d := decideHookLine(tc.line, sh, inst, env, b); d.Verdict != tc.want {
				t.Errorf("%s: %s: got %s: %s, want %s", sh, tc.line, d.Verdict, d.Reason, tc.want)
			}
		}
	}
}
