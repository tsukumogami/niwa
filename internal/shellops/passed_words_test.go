package shellops

import (
	"fmt"
	"strings"
	"testing"
)

// TestPassedWordsStayBounded checks that following words from function to
// function costs a few walks of each body, not a walk per path: each line
// has far more paths through its functions than the budget has steps.
//
//   - chain: 30 functions, each handing its word to the next four times by a
//     quoted name, through a variable, so each call after the first is read
//     both with and without what the one before it leaves unknown.
//   - loops: 30 functions, each looping over its words three times to hand
//     them to the next.
//   - shifts: 12 functions, each handing its word to the next from a loop
//     that shifts, which leaves the word without a known place.
//   - items: 60 loops at the top of the line, each handing its items to a
//     function that hands them on.
func TestPassedWordsStayBoundedAtEachDepth(t *testing.T) {
	twice := func(i int) string {
		return fmt.Sprintf(`local p=$1; "f%d" "$p"; "f%d" "$p"; `, i-1, i-1)
	}
	shift := func(i int) string {
		return fmt.Sprintf(`while [ $# -gt 0 ]; do local p=$1; "f%d" "$p"; f%d "$p"; shift; done; `, i-1, i-1)
	}
	for _, n := range []int{8, 12, 16, 20, 30} {
		build := func(f0 string, body func(int) string) string {
			var b strings.Builder
			b.WriteString(f0)
			for i := 1; i <= n; i++ {
				fmt.Fprintf(&b, `f%d() { %s}; `, i, body(i))
			}
			return b.String()
		}
		for _, tc := range []struct {
			name, line string
			writes     bool
		}{
			{"quoted, reads", build(`f0() { local q=$1; echo "$q"; }; `, twice) + fmt.Sprintf("f%d a; f%d b", n, n), false},
			{"quoted, reads an unset word", build(`f0() { local q=$1; echo "$q"; }; `, twice) + fmt.Sprintf("f%d $X; f%d $X", n, n), false},
			{"quoted, writes", build(`f0() { rm "$1"; }; `, twice) + fmt.Sprintf("f%d $X; f%d .niwa/x", n, n), true},
			{"shift, reads", build(`f0() { echo "$1"; }; `, shift) + fmt.Sprintf("f%d x .niwa/x", n), false},
			{"shift, writes", build(`f0() { rm "$1"; }; `, shift) + fmt.Sprintf("f%d x .niwa/x", n), true},
		} {
			r, cpu, _ := classifyCost(t, tc.line, Options{Cwd: "/w"})
			t.Logf("%d functions, %s: %v CPU, unresolved %v", n, tc.name, cpu, r.Unresolved())
			if cpu > classifyCPUBound {
				t.Errorf("%d functions, %s: took %v of CPU, want at most %v", n, tc.name, cpu, classifyCPUBound)
			}
			found := false
			for _, w := range r.Writes {
				found = found || w.Path == ".niwa/x"
			}
			if found && !tc.writes {
				t.Errorf("%d functions, %s: .niwa/x is among the writes", n, tc.name)
			}
			// Past the budget the line is unresolved, which refuses it.
			if tc.writes && !found && !r.Unresolved() {
				t.Errorf("%d functions, %s: .niwa/x isn't among the writes", n, tc.name)
			}
		}
	}
}

func TestPassedWordsStayBounded(t *testing.T) {
	var chain, loops, shifts, items strings.Builder
	chain.WriteString(`f0() { local q=$1; rm "$q"; }; `)
	loops.WriteString(`f0() { rm "$1"; }; `)
	shifts.WriteString(`f0() { rm "$1"; }; `)
	for i := 1; i <= 30; i++ {
		call := fmt.Sprintf(`"f%d" "$p"; `, i-1)
		fmt.Fprintf(&chain, `f%d() { local p=$1; %s}; `, i, strings.Repeat(call, 4))
		loop := fmt.Sprintf(`for p; do f%d "$p"; done; `, i-1)
		fmt.Fprintf(&loops, `f%d() { %s}; `, i, strings.Repeat(loop, 3))
		if i > 12 {
			continue
		}
		fmt.Fprintf(&shifts, `f%d() { while [ $# -gt 0 ]; do local p=$1; f%d "$p"; f%d "$p"; shift; done; }; `, i, i-1, i-1)
	}
	items.WriteString(`g() { rm "$1"; }; f() { local p=$1; g "$p"; }; `)
	for i := range 60 {
		fmt.Fprintf(&items, `for p in a%d b%d .niwa/x; do f "$p"; done; `, i, i)
	}
	for _, tc := range []struct{ name, line string }{
		{"chain", chain.String() + "f30 a; f30 .niwa/x"},
		{"loops", loops.String() + "f30 .niwa/x"},
		{"shifts", shifts.String() + "f12 x .niwa/x"},
		{"items", items.String()},
	} {
		r, cpu, alloc := classifyCost(t, tc.line, Options{Cwd: "/w"})
		t.Logf("%s: %v CPU, %d KB allocated, %d writes", tc.name, cpu, alloc>>10, len(r.Writes))
		if cpu > classifyCPUBound {
			t.Errorf("%s: took %v of CPU, want at most %v", tc.name, cpu, classifyCPUBound)
		}
		if r.Unresolved() {
			t.Errorf("%s: unresolved, want it read inside the budget: %q", tc.name, summary(r))
		}
		found := false
		for _, w := range r.Writes {
			found = found || w.Path == ".niwa/x"
		}
		if !found {
			t.Errorf("%s: .niwa/x isn't among the writes", tc.name)
		}
	}
}
