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
		{`for d in */; do cat "$d/a.json"; done`, []string{"cat:**//a.json"}},
		{`for d in */; do (cd "$d" && cat -n a.json); done`, []string{`cat:-n in ""`, `cat:a.json in ""`, "cat:-n", "cat:*/w/*//a.json"}},
		{`for d in */; do cat "$d"/*.json; done`, []string{"cat:**//*.json"}},
		{`for d in x; do for f in "$d"/*.json; do cat "$f"; done; done`, []string{"cat:*x/*.json"}},
		{`for f in *.json; do dd if="$f"; done`, []string{"dd:**.json"}},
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
		{"awk -f p.awk a.json", []string{"awk:p.awk", "awk:a.json"}},
		// An option that takes the next word in some versions only: every
		// word after it is judged.
		{"grep --context x a.json", []string{"grep:a.json"}},
		{"grep --context=2 x a.json", []string{"grep:a.json"}},
		{"grep --max-count 1 x a.json", []string{"grep:a.json"}},
		{"grep --include-dir d x a.json", []string{"grep:a.json"}},
		{"sed -l p a.json", []string{"sed:a.json"}},
		{"sed -nl p a.json", []string{"sed:a.json"}},
		{"sed -l 80 p a.json", []string{"sed:p", "sed:a.json"}},
		{"sed -i '' p a.json", []string{"sed:a.json"}},
		{"sed -i '' 's/mcp.json/.mcp.json/' README.md", []string{"sed:README.md"}},
		{"sed '' a.json", []string{"sed:a.json"}},
		{"diff -r -x a.json b c", []string{"diff:-r", "diff:-x", "diff:b", "diff:c"}},
		{"diff -rx a.json b c", []string{"diff:-rx", "diff:x", "diff:b", "diff:c"}},
		{"diff --exclude a.json b c", []string{"diff:--exclude", "diff:b", "diff:c"}},
		{"diff -Dx a.json b", []string{"diff:-Dx", "diff:x", "diff:a.json", "diff:b"}},
		{"diff -- -x a.json", []string{"diff:--", "diff:-x", "diff:a.json"}},
		{"jq --arg n a.json .x b.json", []string{"jq:--arg", "jq:.x", "jq:b.json"}},
		{"od -x a.json", []string{"od:-x", "od:a.json"}},
		{"ag -r x a.json", []string{"ag:a.json"}},
		{"ag -t x a.json", []string{"ag:a.json"}},
		{"ag -f x a.json", []string{"ag:a.json"}},
		{"ag -A 3 a.json docs", []string{"ag:docs"}},
		{"ag -A x a.json", []string{"ag:a.json"}},
		{"ag -iB x a.json", []string{"ag:a.json"}},
		{"ag -C x -B 2 a.json", []string{"ag:a.json"}},
		{"ag --width 80 x a.json", []string{"ag:a.json"}},
		{"ack --not y x a.json", []string{"ack:a.json"}},
		{"ack --files-from a.json x", []string{"ack:a.json"}},
		{"dd if=a.json of=b", []string{"dd:a.json"}},
		{"ack -r x a.json", []string{"ack:a.json"}},
		{"ack --match=x a.json", []string{"ack:a.json"}},
		{"ack --match x a.json", []string{"ack:a.json"}},
		{"ack --type go a.json docs", []string{"ack:docs"}},
		{"gawk --assign v=1 '{print}' a.json", []string{"gawk:{print}", "gawk:a.json"}},
		// A long name cut short.
		{"grep --regex=x a.json", []string{"grep:a.json"}},
		{"grep --reg x a.json", []string{"grep:a.json"}},
		{"sed --expr=p a.json", []string{"sed:a.json"}},
		// A file attached to an option, or given as the patterns or program.
		{"diff --from-file=a.json b", []string{"diff:--from-file=a.json", "diff:a.json", "diff:b"}},
		{"base64 --input=a.json", []string{"base64:--input=a.json", "base64:a.json"}},
		{"base64 -ia.json", []string{"base64:-ia.json", "base64:a.json"}},
		{"diff --exclude=a.json b c", []string{"diff:--exclude=a.json", "diff:b", "diff:c"}},
		{"diff -xa.json b c", []string{"diff:-xa.json", "diff:b", "diff:c"}},
		{"grep -f a.json b", []string{"grep:a.json", "grep:b"}},
		{"grep -vfa.json b", []string{"grep:a.json", "grep:b"}},
		{"grep --file=a.json b", []string{"grep:a.json", "grep:b"}},
		{"grep --file a.json b", []string{"grep:a.json", "grep:b"}},
		{"rg -f a*.json b", []string{"rg:*a*.json", "rg:b"}},
		{"sed -nf a.json b", []string{"sed:a.json", "sed:b"}},
		{"sed --file=a.json b", []string{"sed:a.json", "sed:b"}},
		{"awk -fa.json b", []string{"awk:a.json", "awk:b"}},
		{"gawk -i a.json '{print}' b", []string{"gawk:a.json", "gawk:{print}", "gawk:b"}},
		{"grep -r x --exclude=a.json .", []string{"grep:."}},
		// An option's value, then the pattern.
		{"rg --color never a.json docs", []string{"rg:docs"}},
		{"rg --engine auto a.json docs", []string{"rg:docs"}},
		{"rg --colors match:none --sort path a.json docs", []string{"rg:docs"}},
		{"grep --devices skip a.json docs", []string{"grep:docs"}},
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
