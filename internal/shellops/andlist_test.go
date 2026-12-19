package shellops

import (
	"strings"
	"testing"
	"time"
)

// TestLongAndListIsFast pins that a long list of commands joined by && is
// walked in time that grows with its length, not its square: the walker
// decides once per list which moves cd - and popd may follow back through.
func TestLongAndListIsFast(t *testing.T) {
	const n = 8000
	for _, tail := range []string{
		"cd /tmp && cd - && echo x > notes.txt",
		"cd /tmp && popd && echo x > notes.txt",
		"true || cd /tmp && cd - && echo x > notes.txt",
	} {
		line := strings.Repeat(":&&", n) + tail
		best := time.Hour
		var r Result
		for k := 0; k < 3; k++ {
			start := time.Now()
			r = Classify(line, testOpts())
			if d := time.Since(start); d < best {
				best = d
			}
		}
		// A tenth of the gate's 1.5 s watchdog: a list this long takes a few
		// milliseconds when each && costs the same.
		if best > 150*time.Millisecond {
			t.Errorf("%d && joins then %q took %v, want under 150ms", n, tail, best)
		}
		// The write is recorded, or the walk stops at a limit and the line
		// is unresolved; either is an answer the gate can act on.
		if len(r.Writes) == 0 && !r.Unresolved() {
			t.Errorf("%q: no write target and nothing unresolved (%+v)", tail, r.Operations)
		}
	}
}
