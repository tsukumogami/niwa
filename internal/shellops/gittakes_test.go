package shellops

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// ClassifyTakes lists what a git clean or a git stash takes, with the path as
// written and how git reads it; Classify gives no write for it.
func TestGitTakes(t *testing.T) {
	for _, tc := range []struct {
		cmd  string
		want string
	}{
		{"git clean -fdx", ". in /w"},
		{"git clean -ffdX", ". in /w nested"},
		{"git clean -x -f a -f b", "a in /w nested, b in /w nested"},
		{"git clean -fdx -- -a", "-a in /w"},
		{"git clean -fdx -e a b", "b in /w"},
		{"git clean -fdxea b", "b in /w"},
		{"git clean --exc a -fdx b", "b in /w"},
		{"git clean -fdx 'a/*.o'", "a/*.o in /w"},
		{"git clean -fdx a/*.o", "a/* in /w"},
		{`git clean -fdx "$X" b`, "b in /w"},
		{`git clean -fdx "$X"`, ""},
		{"git -C a clean -fdx", ". in /w/a"},
		{`git -C "$X" clean -fdx`, ". in  lost"},
		{`git -C "$PWD/a" clean -fdx "$HOME/b"`, "/h/b in /w/a"},
		{"f() { git -C a -C b clean -fdx; }; f", ". in  from a/b"},
		{`f() { for d in a b; do git -C "$d" clean -fdx; done; }; f`, ". in  from a, . in  from b, . in  lost"},
		{"git clean -fd", ""},
		{"git clean -fdx --dry", ""},
		{"git clean -fdx -n --no-dry-run", ". in /w"},
		{"git clean -nxfd --no-dry", ". in /w"},
		{"git stash -a", ". in /w top"},
		{"git stash save -a a b", ". in /w top"},
		{"git stash push -a -m m a", "a in /w"},
		{"git stash push -am m", ". in /w top"},
		{"git stash push --all --pathspec-from-file=l", ""},
		{"git stash show -a", ""},
		{"git stash push -u a", ""},
		{"for d in a b; do git clean -fdx $d; done", "a in /w, b in /w"},
		{"for d in a b; do git -C $d clean -fdx; done", ". in  lost, . in /w/a, . in /w/b"},
		{"for d in a b; do rm -r $d/x; git clean -fdx $d/y; done", "a/y in /w, b/y in /w"},
		{`f() { git clean -fdx "$1"; }; f a`, "a in /w"},
	} {
		opts := Options{Cwd: "/w", Home: "/h", HomeOf: func(string) (string, bool) { return "", false }}
		takes, over := ClassifyTakes(tc.cmd, opts)
		if over {
			t.Errorf("%s: over a limit", tc.cmd)
		}
		var got []string
		for _, w := range takes {
			s := w.Path + " in " + w.Dir
			if w.Rel != "" {
				s += " from " + w.Rel
			}
			for _, k := range []struct {
				on   bool
				name string
			}{{w.Top, " top"}, {w.Nested, " nested"}, {w.Lost, " lost"}} {
				if k.on {
					s += k.name
				}
			}
			if !slices.Contains(got, s) {
				got = append(got, s)
			}
		}
		slices.Sort(got)
		if g := strings.Join(got, ", "); g != tc.want {
			t.Errorf("%s: %q, want %q", tc.cmd, g, tc.want)
		}
		for _, w := range Classify(tc.cmd, opts).Writes {
			if strings.Contains(w.Path+w.Via, takeMark) {
				t.Errorf("%s: write %+v", tc.cmd, w)
			}
		}
	}
}

// Past a loop's limit the reading says so, for such a command only.
func TestGitTakesOver(t *testing.T) {
	var dirs strings.Builder
	for i := range MaxLoopNames + 1 {
		fmt.Fprintf(&dirs, " d%d", i)
	}
	for _, tc := range []struct {
		body string
		want bool
	}{
		{"git clean -fdx $d", true},
		{"git -C $d stash -a", true},
		{"(cd $d && git clean -fdx)", true},
		{"git clean -fd $d", false},
		{"rm -r $d/x", false},
		{"rm -r $d/x; git clean -fdx", false},
	} {
		if _, over := ClassifyTakes("for d in"+dirs.String()+"; do "+tc.body+"; done", Options{Cwd: "/w"}); over != tc.want {
			t.Errorf("%s: over %v, want %v", tc.body, over, tc.want)
		}
	}
}
