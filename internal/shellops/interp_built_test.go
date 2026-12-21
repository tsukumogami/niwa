package shellops

import (
	"slices"
	"testing"
)

// builtNames reads the names code builds from literals, and stops cleanly
// on code it can't finish reading: an unterminated literal, an escape with
// nothing after it, an empty \x{} or \u{}.
func TestBuiltNames(t *testing.T) {
	for _, tc := range []struct {
		family, code string
		want         []string
	}{
		{"python", `open('.cla' + 'ude/x', 'w')`, []string{".claude/x"}},
		{"python", `open('a' 'b' 'c/d')`, []string{"abc/d"}},
		{"python", `os.path.join('.claude', 'hooks', 'h.sh')`, []string{".claude/hooks/h.sh"}},
		{"python", `'/'.join(['.git', 'config'])`, []string{".git/config"}},
		{"python", `open("\x2egit/config")`, []string{".git/config"}},
		{"python", `open(r"\x2egit/config")`, nil},
		{"python", `open(f"{d}/.git/config")`, nil},
		{"python", `open(home + '/.cla' + 'ude/x')`, nil},
		{"python", `open('.cla' + name)`, nil},
		{"js", "fs.writeFileSync(`${d}/x`)", nil},
		{"js", `['.git', 'config'].join('/')`, []string{".git/config"}},
		{"ruby", `File.write("#{d}/.git" + "/config")`, nil},
		{"ruby", `File.write('\x2egit/config')`, nil},
		{"perl", `open(F, ">", "$d/.git" . "/config")`, nil},
		{"lua", `io.open("\046git/config")`, []string{".git/config"}},
	} {
		if got := builtNames(tc.family, tc.code); !slices.Equal(got, tc.want) {
			t.Errorf("%s %s: %q, want %q", tc.family, tc.code, got, tc.want)
		}
	}
	for _, code := range []string{`"abc`, `'''abc`, `"\`, `"\x{}"`, `"\u{"`, `"\x"`, `'a' +`, `join(`, `[`, `['a',`, `'.'.join(`} {
		for _, family := range []string{"python", "js", "perl", "ruby", "php", "lua", "awk"} {
			builtNames(family, code)
		}
	}
}
