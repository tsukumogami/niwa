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
		takes, over, unread := ClassifyTakes(tc.cmd, opts)
		if over || unread {
			t.Errorf("%s: over a limit %v, unread %v", tc.cmd, over, unread)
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
		if _, over, _ := ClassifyTakes("for d in"+dirs.String()+"; do "+tc.body+"; done", Options{Cwd: "/w"}); over != tc.want {
			t.Errorf("%s: over %v, want %v", tc.body, over, tc.want)
		}
	}
}

// A reading that panics says so, before or after the command, and whether it
// came to one. So does one of a text that doesn't parse, which comes to none.
// One with such a text inside doesn't.
func TestClassifyTakesUnread(t *testing.T) {
	for _, tc := range []struct {
		cmd        string
		want, over bool
	}{
		{"git clean -fdx; ls ~a", true, true},
		{"GIT clean -fdx; ls ~a", true, true},
		{"other clean -fdx; ls ~a", true, true},
		{"git clean -fd; ls ~a", true, false},
		{"tool clean -fdx; ls ~a", true, true},
		{"make clean -x; ls ~a", true, false},
		{"ls ~a; git clean -fdx", true, false},
		{"git clean -fdx; ((", true, false},
		{"git clean -fdx; eval 'x (('", false, true},
		{"bash -c 'x (('", false, false},
		{"git clean -fdx", false, false},
	} {
		opts := Options{Cwd: "/w", Home: "/h", HomeOf: func(string) (string, bool) { panic("planted") }, Identify: otherGit}
		takes, over, unread := ClassifyTakes(tc.cmd, opts)
		if unread != tc.want || over != tc.over || unread && len(takes) != 0 {
			t.Errorf("%s: takes %v, over %v, unread %v, want over %v, unread %v", tc.cmd, takes, over, unread, tc.over, tc.want)
		}
	}
}

// otherGit is an Options.Identify for which other is git, and tool and make
// share its file.
func otherGit(word string) (string, bool) {
	if word == "other" || word == "tool" || word == "make" {
		return "git", word != "other"
	}
	return "", false
}

// A command's words are enough to tell one that may take ignored files along,
// whatever name git has in them.
func TestMayTakeIgnored(t *testing.T) {
	for cmd, want := range map[string]bool{
		"git clean -fdx":            true,
		"/usr/bin/GIT clean -X -f":  true,
		"git -C d stash push --all": true,
		"env -i other clean -xdf":   true,
		"other stash -a":            true,
		"GIT clean -fd":             false,
		"git stash -u":              false,
		"other status -x":           false,
		"tool clean -x":             true,
		"tool clean -f":             false,
		"make clean -x":             false,
		"clean -x":                  false,
	} {
		if got := MayTakeIgnored(strings.Fields(cmd), Options{Identify: otherGit}); got != want {
			t.Errorf("%s: %v, want %v", cmd, got, want)
		}
	}
	for _, opts := range []Options{{}, {Identify: otherGit, ReadOnly: []string{"Other"}}, {Identify: otherGit, Scripts: []string{"other"}}} {
		if MayTakeIgnored([]string{"other", "clean", "-x"}, opts) {
			t.Errorf("other is git with ReadOnly %v and Scripts %v", opts.ReadOnly, opts.Scripts)
		}
	}
}
