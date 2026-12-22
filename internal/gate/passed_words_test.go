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
		`noglob "g" "$1"`,
		// A variable that holds the word.
		`local p=$1; g "$p"`,
		`local p="$1"; g "$p"`,
		`local p; p=$1; g "$p"`,
		`p=$1; g "$p"`,
		`declare p=$1; g "$p"`,
		`local p=$1; local q=$p; g "$q"`,
		`local p=${1:-x}; g "$p"`,
		`local p=$1; ls; g "$p"`,
		`local p=$1; "g" "$p"`,
		`local p=$1; h() { g "$1"; }; h "$p"`,
		`for p in "$@"; do g "$p"; done`,
		`for p; do g "$p"; done`,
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
	}...)
	positionalTwins(t, env, false, pairs)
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
	})
}
