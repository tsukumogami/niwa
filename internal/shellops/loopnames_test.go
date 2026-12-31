package shellops

import (
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func loopItems(prefix string, n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, " %s%d", prefix, i)
	}
	return b.String()
}

// loopTargets counts the files below out/ line names in full, and reports
// whether the line is one that writes more than MaxLoopNames.
func loopTargets(t *testing.T, line string) (n int, over bool) {
	t.Helper()
	r := Classify(line, Options{Cwd: "/w"})
	for _, o := range r.Operations {
		if o.Kind == Unresolved {
			t.Errorf("%.60q is unresolved (%s)", line, o.Reason)
		}
		over = over || o.Kind == GateWrite && o.Reason == ReasonLoopNames
	}
	for _, w := range r.Writes {
		if strings.HasPrefix(w.Path, "out/") && !strings.Contains(w.Path, NonLiteral) {
			n++
		}
	}
	return n, over
}

// A line's loops are filled in for up to MaxLoopNames targets, loops inside
// loops multiplied and loops after each other added, the same loop again
// counting once; past that the loop's variable stays unknown, and the line
// is one with too many names.
func TestLoopNamesLimit(t *testing.T) {
	for _, c := range []struct {
		name, line string
		want       int
		over       bool
	}{
		{"one loop at the limit", "for f in" + loopItems("f", MaxLoopNames) + "; do cp a out/$f; done", MaxLoopNames, false},
		{"one loop past it", "for f in" + loopItems("f", MaxLoopNames+1) + "; do cp a out/$f; done", 0, true},
		{"two writes at the limit", "for f in" + loopItems("f", MaxLoopNames/2) + "; do cp a out/$f; cp a out/$f.b; done", MaxLoopNames, false},
		{"two writes past it", "for f in" + loopItems("f", MaxLoopNames/2+1) + "; do cp a out/$f; cp a out/$f.b; done", 0, true},
		{"nested past it", "for d in" + loopItems("d", 17) + "; do for f in" + loopItems("f", 16) + "; do cp a out/$d/$f; done; done", 0, true},
		// The inner loop's names count too: a few beside the 15 times 16.
		{"nested under it", "for d in" + loopItems("d", 15) + "; do for f in" + loopItems("f", 16) + "; do cp a out/$d/$f; done; done", 15 * 16, false},
		{"in a folder of the body, unknown where", "f() { for f in" + loopItems("f", 150) + "; do cd a; cp b out/$f; cd ..; done; }", 150, false},
		{"after each other", "for f in" + loopItems("f", 250) + "; do cp a out/$f; done; for g in" + loopItems("g", 7) + "; do cp a out/$g; done", 250, true},
		{"the same loop twice", strings.Repeat("for f in"+loopItems("f", 150)+"; do cp a out/$f; done; ", 2), 150, false},
	} {
		if got, over := loopTargets(t, c.line); got != c.want || over != c.over {
			t.Errorf("%s: %d targets named, over %t, want %d, %t", c.name, got, over, c.want, c.over)
		}
	}
}

// Very large lists and deep loops end soon: what filling them in costs is
// bounded apart from the line's own work. The time is only a backstop, far
// above what a slow machine needs.
func TestLoopNamesLarge(t *testing.T) {
	deep := "cp a out/$a0/$a6"
	for i := 6; i >= 0; i-- {
		deep = fmt.Sprintf("for a%d in x y; do %s; done", i, deep)
	}
	for name, line := range map[string]string{
		"one long list":  "for f in" + loopItems("f", 6000) + "; do cp a out/$f; done",
		"two long lists": "for d in" + loopItems("d", 300) + "; do for f in" + loopItems("f", 300) + "; do cp a out/$d/$f; done; done",
		"many writes":    "for f in" + loopItems("f", 250) + "; do " + strings.Repeat("cp a out/$f; ", 200) + "done",
		"deep":           deep,
		"one loop often": strings.Repeat("for f in"+loopItems("f", 250)+"; do cp a out/$f; done; ", 10),
	} {
		opts := Options{Cwd: "/w"}
		opts.emptyCall = new(bool)
		at := time.Now()
		c := run(opts, nil, func(c *classifier) {
			sc := newScope(opts.Cwd)
			sc.facts = &lineFacts{}
			c.classifyExact(line, dialectHost, sc, 0, "")
		})
		if c.tripped {
			t.Errorf("%s: the line reaches its own limit", name)
		}
		if w := c.loopWork; w.names > MaxLoopNames || w.steps > MaxSteps+MaxLoopNames {
			t.Errorf("%s: %d names and %d steps for the loops", name, w.names, w.steps)
		}
		if took := time.Since(at); took > 30*time.Second {
			t.Errorf("%s took %s", name, took)
		}
	}
}

// A path shown to a person has no mark of the classifier's in it.
func TestWithoutStandInsShowsNoMark(t *testing.T) {
	for _, mark := range []string{findMatch, findMatch + "-item1-", rangeMark + "12-", bareMatch, dirMatch, nameMatch} {
		if got, want := WithoutStandIns("out/"+mark+".b"), "out/"+UnknownPart+".b"; got != want {
			t.Errorf("%s: shown as %s, want %s", mark, got, want)
		}
	}
}

// What a loop writes in a folder the walker doesn't know is named from there,
// and nothing Classify returns holds the folder's stand-in.
func TestLoopInUnknownFolderNames(t *testing.T) {
	for _, c := range []struct{ body, want string }{
		{`(cd "$d" && cp y out)`, "a/out|b/out"},
		{`(cd s/"$d"/u && cp y out)`, "s/a/u/out|s/b/u/out"},
		{`(cd ../../"$d" && cp y out)`, "../../a/out|../../b/out"},
		{`(cd ../../../../../../"$d" && cp y out)`, "../../../../../../a/out|../../../../../../b/out"},
		{`for e in s; do (cd "$e" && cp y "$d"/out); done`, "a/out|b/out|s/a/out|s/b/out"},
		{`for e in s; do (cd "$e" && rm -f "$d"/*.out); done`, "a/*.out|b/*.out|s/a/*.out|s/b/*.out"},
		{`(cd "$d" && cp y "$PWD"/out)`, "./out|a/out|b/out"},
		{`(cd s && cp y "$d"/out)`, "a/out|b/out"},
		{`(cd "$d" && cp y "/bak$PWD"/out)`, "/bak/w/a/out|/bak/w/b/out"},
		{`(cd "$d" && rm -f "/bak$PWD"/*.out)`, "/bak/w/a/*.out|/bak/w/b/*.out"},
		{`for e in "$PWD"/s; do cp y "$d/$e"/out; done`, "a/./s/out|b/./s/out"},
		{`for e in "$PWD"/s; do rm -f "$d/$e"/*.out; done`, "a/./s/*.out|b/./s/*.out"},
		{`(cd /z/"$d" && cp y out)`, ""},
		{`(cd /z/"$d" && rm -f *.out)`, ""},
		{`(cd "$d" && cp y /z/out)`, "/z/out"},
		{`(cd "$d" && env -C s rm -f *.out)`, "a/s/*.out|a/*.out|b/s/*.out|b/*.out"},
		{`(cd "$d" && rm -f /z/*.out)`, "/z/*.out"},
		{`(cd "$d" && rm -rf /)`, ""},
		{`(cd "$d" && parallel cp {} s/{/} ::: ../q/*)`, ""},
	} {
		for _, line := range []string{
			"f() { for d in a b; do " + c.body + "; done; }; f",
			`cd "$X"; for d in a b; do ` + c.body + "; done",
		} {
			r := Classify(line, Options{Cwd: "/w"})
			if all := fmt.Sprintf("%v", r); strings.Contains(all, "\x05") {
				t.Errorf("%s: the stand-in is in %q", line, all)
			}
			var got []string
			add := func(p, dir string) {
				if dir == "" && strings.Contains(p, "out") && strings.Contains(p, "/") && !slices.Contains(got, p) {
					got = append(got, p)
				}
			}
			for _, w := range r.Writes {
				if w.Path == "" {
					t.Errorf("%s: a target has no path", line)
				}
				add(w.Path, w.Dir)
			}
			for _, x := range r.Commands {
				for _, p := range x.Patterns {
					add(p, x.Dir)
				}
			}
			slices.Sort(got)
			want := strings.Split(c.want, "|")
			slices.Sort(want)
			if strings.Join(got, "|") != strings.Join(want, "|") {
				t.Errorf("%s: names %q, want %q", line, got, want)
			}
		}
	}
}

// limitsNoted are the limits on names line is refused for.
func limitsNoted(line string) (out []string) {
	for _, o := range Classify(line, Options{Cwd: "/w"}).Operations {
		if o.Kind == GateWrite && slices.Contains([]string{ReasonLoopNames, ReasonLoopWork, ReasonBraceWords}, o.Reason) {
			out = append(out, o.Reason)
		}
	}
	return out
}

// A line is refused only for the limit it is past: a short list after loops
// that take too much work isn't one with too many words.
func TestLimitNotedIsTheOnePassed(t *testing.T) {
	work := "for a in" + loopItems("a", 200) + "; do cp x out/$a/" + strings.Repeat("a", 22000) + "; done"
	many := "rm -f {b" + strings.ReplaceAll(loopItems("a", MaxBraceWords), " ", ",") + "}"
	for _, c := range []struct {
		name, line string
		want       []string
	}{
		{"too much work", work, []string{ReasonLoopWork}},
		{"a short list after it", work + "; rm -f {b,c}", []string{ReasonLoopWork}},
		{"a short list in a loop after it", work + "; for a in a; do echo x > out/$a/" + strings.Repeat("a", 60000) + " > out/{b,c}; done", []string{ReasonLoopWork}},
		{"a long list after it", work + "; " + many, []string{ReasonLoopWork, ReasonBraceWords}},
		{"a long list", many, []string{ReasonBraceWords}},
	} {
		if got := limitsNoted(c.line); !slices.Equal(got, c.want) {
			t.Errorf("%s: noted %v, want %v", c.name, got, c.want)
		}
	}
}

// A $HOME or $PWD in a loop's list is read as the directory it holds, until
// the line may have changed it; then the item is a word known only at run
// time.
func TestLoopItemHomeAndPWD(t *testing.T) {
	for _, c := range []struct {
		line, want string
	}{
		{`for d in "$HOME"/x; do rm -f "$d"/a; done`, "/home/u/x/a"},
		{`HOME=/z; for d in "$HOME"/x; do rm -f "$d"/a; done`, "/z/x/a"},
		{`read HOME; for d in "$HOME"/x; do rm -f "$d"/a; done`, ""},
		{`. ./env; for d in "$HOME"/x; do rm -f "$d"/a; done`, ""},
		{`HOME=$X; for d in "$HOME"/x; do rm -f "$d"/a; done`, ""},
		{`for d in "$PWD"/x; do rm -f "$d"/a; done`, "/w/x/a"},
		{`cd sub; for d in "$PWD"/x; do rm -f "$d"/a; done`, "/w/sub/x/a"},
		{`PWD=/z; for d in "$PWD"/x; do rm -f "$d"/a; done`, "/z/x/a"},
		{`read PWD; for d in "$PWD"/x; do rm -f "$d"/a; done`, ""},
		{`cd "$X"; for d in "$PWD"/x; do rm -f "$d"/a; done`, "./x/a"},
		{`. ./env; for d in "$PWD"/x; do rm -f "$d"/a; done`, ""},
		{`PWD=$X; for d in "$PWD"/x; do rm -f "$d"/a; done`, ""},
	} {
		got := ""
		r := Classify(c.line, Options{Cwd: "/w", Home: "/home/u", HomeOf: func(string) (string, bool) { return "", false }})
		for _, w := range r.Writes {
			if strings.HasSuffix(w.Path, "/x/a") && !strings.Contains(w.Path, NonLiteral) {
				got += w.Path
			}
		}
		if got != c.want {
			t.Errorf("%s: names %q, want %q", c.line, got, c.want)
		}
	}
}

// A reading told to stop ends at its next step, as one past a limit does.
func TestStopEndsReading(t *testing.T) {
	var stop atomic.Bool
	limited := func() bool {
		res := ClassifyUnknown(`for n in a b; do cp x out/$n; done`, Options{Stop: &stop})
		return slices.ContainsFunc(res.Operations, func(o Operation) bool { return o.Reason == ReasonLimit })
	}
	if limited() {
		t.Error("stopped before it was told to")
	}
	if stop.Store(true); !limited() {
		t.Error("went on after it was told to stop")
	}
}

// ToItem marks the cd to an item in a loop whose items and moves are all known.
func TestLoopItemMoves(t *testing.T) {
	for line, want := range map[string]string{
		`for d in a b; do cd "$d"; echo "$X"; cd ..; done`:                   "cd",
		`for d in a b; do chdir "$d"; chdir ..; done`:                        "chdir",
		`for d in a "$X"; do cd "$d"; cd ..; done`:                           "",
		`for d in a b; do cd "$d"; cd "$X"; done`:                            "",
		`for d in a; do (cd "$d"); done; for e; do pushd "$e"; done`:         "cd",
		`for d in a; do (cd "$d"); done; pushd "$X"`:                         "cd",
		`for d in a; do for e in b; do (cd "$d"/"$e" && cp x y); done; done`: "cd",
	} {
		var got []string
		for _, x := range Classify(line, Options{Cwd: "/w"}).Commands {
			if x.ToItem {
				got = append(got, x.Argv[0])
			}
		}
		if g := strings.Join(slices.Compact(got), " "); g != want {
			t.Errorf("%s: items %q, want %q", line, g, want)
		}
	}
}

// A command the line runs itself isn't taken for one of a loop's items.
func TestLoopItemCommand(t *testing.T) {
	item := Command{Argv: []string{"rm", NonLiteral}, Patterns: []string{"", "*.o"}, Dir: "/w/a", LoopItem: true}
	own := item
	own.LoopItem = false
	for _, xs := range [][]Command{{item, own}, {own, item}} {
		if out := dedupeCommands(xs); len(out) != 1 || out[0].LoopItem {
			t.Errorf("dedupeCommands(%v) = %v", xs, out)
		}
	}
	if out := dedupeCommands([]Command{item, item}); len(out) != 1 || !out[0].LoopItem {
		t.Errorf("two items = %v", out)
	}
	read := Command{Argv: []string{"cd", NonLiteral}, ToItem: true}
	unread := Command{Argv: read.Argv}
	for _, xs := range [][]Command{{read, unread}, {unread, read}} {
		if out := dedupeCommands(xs); len(out) != 1 || !MovesUnread(out[0]) {
			t.Errorf("dedupeCommands(%v) = %v", xs, out)
		}
	}
}
