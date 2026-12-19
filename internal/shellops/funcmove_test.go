package shellops

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestDenseFunctionLineIsFast pins that a line defining many functions that
// call one another is walked in well under the gate's bound: reading which
// callee moves the directory mustn't cost a walk of every function at every
// call.
func TestDenseFunctionLineIsFast(t *testing.T) {
	const n = 80
	// The last function moves or doesn't; a move must still reach f1's
	// caller. A function no one calls that moves, defined first, must
	// neither slow the walk nor reach f1.
	for _, first := range []string{"", "g() { cd /tmp; }\n"} {
		for _, last := range []string{"", "cd /tmp; "} {
			var b strings.Builder
			b.WriteString(first)
			for i := 1; i <= n; i++ {
				fmt.Fprintf(&b, "f%d() { ", i)
				if i == n {
					b.WriteString(last)
				}
				for j := 1; j <= n; j++ {
					if j != i {
						fmt.Fprintf(&b, "f%d; ", j)
					}
				}
				b.WriteString("}\n")
			}
			b.WriteString("f1\necho x > notes.txt\n")
			line := b.String()
			best := time.Hour
			var r Result
			for k := 0; k < 3; k++ {
				start := time.Now()
				r = Classify(line, testOpts())
				if d := time.Since(start); d < best {
					best = d
				}
			}
			// A third of the gate's 1.5 s watchdog, so a slow CI host (about
			// 200 ms here) passes and a walk that grows with every call
			// still fails well before the watchdog would.
			if best > 500*time.Millisecond {
				t.Errorf("%d functions calling one another (last moves: %v) took %v, want under 500ms", n, last != "", best)
			}
			moved := false
			for _, op := range r.Operations {
				if op.Reason == ReasonMovedDir {
					moved = true
				}
			}
			if moved != (last != "") {
				t.Errorf("last moves: %v: a moved-dir operation is %v, want %v", last != "", moved, last != "")
			}
		}
	}
}
