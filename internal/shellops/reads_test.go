package shellops

import (
	"fmt"
	"slices"
	"testing"
)

// readsOf lists what the line's readers print, as program:path, with the
// directory where it isn't /w and a * before a pattern.
func readsOf(line string) []string {
	r := Classify(line, Options{Home: "/home/u", HomeOf: func(string) (string, bool) { return "", false }, Cwd: "/w"})
	var out []string
	for _, c := range slices.Concat(r.Commands, r.Reads) {
		for _, w := range ReadWords(c) {
			s := c.Argv[0] + ":"
			if w.Glob {
				s += "*"
			}
			s += w.Path
			if c.Dir != "/w" {
				s += fmt.Sprintf(" in %q", c.Dir)
			}
			if !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
	}
	return out
}

func TestReadWords(t *testing.T) {
	for _, tc := range []struct {
		line string
		want []string
	}{
		{"cat a.json", []string{"cat:a.json"}},
		{"/bin/cat -n a.json b", []string{"/bin/cat:-n", "/bin/cat:a.json", "/bin/cat:b"}},
		{"sudo cat a.json", []string{"cat:a.json"}},
		{"bash -c 'cat a.json'", []string{"cat:a.json"}},
		{"f=a.json; cat $f", []string{"cat:a.json"}},
		{"cd sub && cat a.json", []string{`cat:a.json in "/w/sub"`}},
		{"cat a*.json", []string{"cat:*a*.json"}},
		{"cat ~/a.json", []string{"cat:/home/u/a.json"}},
		{`cat "$HOME/a.json"`, []string{"cat:/home/u/a.json"}},
		{`sudo cat "$HOME/a.json"`, []string{"cat:/home/u/a.json"}},
		{`cat "$PWD/a.json"`, []string{"cat:/w/a.json"}},
		{`jq keys "$HOME/a.json"`, []string{"jq:keys", "jq:/home/u/a.json"}},
		{`cd "$HOME/d" && cat a.json`, []string{`cat:a.json in ""`, `cat:a.json in "/home/u/d"`}},
		{`cat ~/*.json`, []string{"cat:*/home/u/*.json"}},
		// An input redirect, on a command, alone in $( ) and on a loop.
		{"cat < a.json", []string{"<:a.json"}},
		{"x=$(<a.json)", []string{"<:a.json"}},
		{"while read l; do echo x; done < a.json", []string{"<:a.json"}},
		{`cat < "$HOME/a.json"`, []string{"<:/home/u/a.json"}},
		{`cat < "$PWD/a.json"`, []string{"<:/w/a.json"}},
		{"cat < ~/a.json", []string{"<:/home/u/a.json"}},
		// A for loop's items.
		{`for f in a.json b.json; do cat "$f"; done`, []string{"cat:a.json", "cat:b.json"}},
		{`for f in a.json; do head -1 < "$f"; done`, []string{"head:-1", "<:a.json"}},
		{`for d in x y; do for f in 1 2; do cat "$d/$f"; done; done`, []string{"cat:x/1", "cat:y/1", "cat:x/2", "cat:y/2"}},
		{`for d in x; do cat "$d/a.json"; done`, []string{"cat:x/a.json"}},
		{`for d in x; do (cd "$d" && cat a.json); done`, []string{`cat:a.json in ""`, `cat:a.json in "/w/x"`}},
		{`for f in x/*.json; do cat "$f"; done`, []string{"cat:*x/*.json"}},
		{`for f in "$HOME/a.json"; do cat "$f"; done`, []string{"cat:/home/u/a.json"}},
		// A pattern or a program isn't a file.
		{"grep a.json b", []string{"grep:b"}},
		{"grep -A 3 a.json b", []string{"grep:b"}},
		{"grep -nA3 a.json b", []string{"grep:b"}},
		{"grep -e x a.json", []string{"grep:a.json"}},
		{"grep --regexp=x a.json", []string{"grep:a.json"}},
		{"grep --regexp x -- a.json", []string{"grep:a.json"}},
		{`grep "$P" a.json`, []string{"grep:a.json"}},
		{"rg -g '*.go' a.json src", []string{"rg:src"}},
		{"sed -n 1p a.json", []string{"sed:a.json"}},
		{"sed -ne 1p a.json", []string{"sed:a.json"}},
		{"sed s#a.json#b# c", []string{"sed:c"}},
		{"awk -F: '{print}' a.json", []string{"awk:a.json"}},
		{"awk -F : '{print}' a.json", []string{"awk:a.json"}},
		{"awk -f p.awk a.json", []string{"awk:a.json"}},
		{"dd if=a.json of=b", []string{"dd:a.json"}},
		// Commands that print nothing of what the file holds.
		{"ls -l a.json", nil},
		{"wc -c a.json", nil},
		{"echo a.json", nil},
		{"git add a.json", nil},
		{"cat <<< a.json", nil},
		{`cat "$X"`, nil},
		{`cat < "$X"`, nil},
	} {
		if got := readsOf(tc.line); !slices.Equal(got, tc.want) {
			t.Errorf("%s: reads %q, want %q", tc.line, got, tc.want)
		}
	}
}
