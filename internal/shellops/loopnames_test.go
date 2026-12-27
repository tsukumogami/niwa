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

// loopTargets counts the files below out/ line names in full.
func loopTargets(t *testing.T, line string) int {
	t.Helper()
	r := Classify(line, Options{Cwd: "/w"})
	for _, o := range r.Operations {
		if o.Kind == Unresolved {
			t.Errorf("%.60q is unresolved (%s)", line, o.Reason)
		}
	}
	n := 0
	for _, w := range r.Writes {
		if strings.HasPrefix(w.Path, "out/") && !strings.Contains(w.Path, NonLiteral) {
			n++
		}
	}
	return n
}

// A line's loops are filled in for up to MaxLoopNames targets, loops inside
// loops multiplied and loops after each other added, the same loop again
// counting once; past that the loop's variable stays unknown, and the line
// itself is judged as ever.
func TestLoopNamesLimit(t *testing.T) {
	for _, c := range []struct {
		name, line string
		want       int
	}{
		{"one loop at the limit", "for f in" + loopItems("f", MaxLoopNames) + "; do cp a out/$f; done", MaxLoopNames},
		{"one loop past it", "for f in" + loopItems("f", MaxLoopNames+1) + "; do cp a out/$f; done", 0},
		{"two writes at the limit", "for f in" + loopItems("f", MaxLoopNames/2) + "; do cp a out/$f; cp a out/$f.b; done", MaxLoopNames},
		{"two writes past it", "for f in" + loopItems("f", MaxLoopNames/2+1) + "; do cp a out/$f; cp a out/$f.b; done", 0},
		{"nested past it", "for d in" + loopItems("d", 17) + "; do for f in" + loopItems("f", 16) + "; do cp a out/$d/$f; done; done", 0},
		{"after each other", "for f in" + loopItems("f", 250) + "; do cp a out/$f; done; for g in" + loopItems("g", 7) + "; do cp a out/$g; done", 250},
		{"the same loop twice", strings.Repeat("for f in"+loopItems("f", 150)+"; do cp a out/$f; done; ", 2), 150},
	} {
		if got := loopTargets(t, c.line); got != c.want {
			t.Errorf("%s: %d targets named, want %d", c.name, got, c.want)
		}
	}
	// The inner loop's names count too: a few beside the 15 times 16.
	if got := loopTargets(t, "for d in"+loopItems("d", 15)+"; do for f in"+loopItems("f", 16)+"; do cp a out/$d/$f; done; done"); got != 15*16 {
		t.Errorf("nested under the limit: %d targets named, want %d", got, 15*16)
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
		{`cd "$X"; for d in "$PWD"/x; do rm -f "$d"/a; done`, ""},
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
}
