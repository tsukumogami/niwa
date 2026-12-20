package shellops

import (
	"fmt"
	"strings"
	"testing"
)

// TestUnplacedWritesStayBounded checks that a text writing many targets
// through parameters the walker can't place, given many words, and texts
// nested in one another, classify well inside the gate's 1.5 s watchdog: the
// targets recorded are charged to the step and expansion budgets, and a nested text
// isn't probed again inside a probe.
//
// Each line is held to a CPU bound, and to a measure of the same work that
// doesn't depend on the host's speed or on the race detector:
//
//   - many: 1500 targets for each of 1500 words, when nothing charges them,
//     allocate over 2 GB, against 43 MB when the budgets stop the walk. The
//     CPU bound alone would miss that without the race detector, where it
//     costs about 2 s, as much as classifyCPUBound.
//   - nested: a probe inside a probe doubles the walks at every level, 16
//     in place of 5 at MaxDepth. The step budget stops them, so they never
//     cost much time; instead the line is answered unresolved for the limit.
//     The text is sized to take a little over half of MaxSteps when it is
//     probed once and nearly twice MaxSteps when it isn't.
//   - too deep: past MaxDepth the walk stops at the depth limit.
func TestUnplacedWritesStayBounded(t *testing.T) {
	var text, words strings.Builder
	for i := range 1500 {
		fmt.Fprintf(&text, "rm a%d$2; ", i)
		fmt.Fprintf(&words, " w%d", i)
	}
	nest := func(text string, levels int) string {
		for range levels {
			text = "sh -c " + quoteSingle(text) + ` _ $X "$1"`
		}
		return text + " .niwa/x"
	}
	for _, tc := range []struct {
		name, line string
		unresolved bool
	}{
		{"many", "sh -c '" + text.String() + "' _ $X" + words.String(), true},
		{"nested", nest(strings.Repeat(`rm "$1"; `, 500), MaxDepth), false},
		{"too deep", nest(`rm "$1"`, MaxDepth+2), true},
	} {
		r, cpu, alloc := classifyCost(t, tc.line, Options{Cwd: "/w"})
		t.Logf("%s: %v CPU, %d KB allocated, %q", tc.name, cpu, alloc>>10, summary(r))
		if cpu > classifyCPUBound {
			t.Errorf("%s: took %v of CPU, want at most %v", tc.name, cpu, classifyCPUBound)
		}
		if alloc > 256<<20 {
			t.Errorf("%s: allocated %d MB, want at most 256 MB", tc.name, alloc>>20)
		}
		if r.Unresolved() != tc.unresolved {
			t.Errorf("%s: unresolved is %v, want %v: %q", tc.name, r.Unresolved(), tc.unresolved, summary(r))
		}
	}
}

func quoteSingle(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
