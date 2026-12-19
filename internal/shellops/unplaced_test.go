package shellops

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestUnplacedWritesStayBounded checks that a text writing many targets
// through parameters the walker can't place, given many words, and texts
// nested in one another, classify well inside the gate's 1.5 s watchdog: the
// targets recorded are charged to the step and expansion budgets, and a nested text
// isn't probed again inside a probe.
func TestUnplacedWritesStayBounded(t *testing.T) {
	var text, words strings.Builder
	for i := range 1500 {
		fmt.Fprintf(&text, "rm a%d$2; ", i)
		fmt.Fprintf(&words, " w%d", i)
	}
	nested := `rm "$1"`
	for range 6 {
		nested = "sh -c " + quoteSingle(nested) + ` _ $X "$1"`
	}
	for name, line := range map[string]string{
		"many": "sh -c '" + text.String() + "' _ $X" + words.String(),
		"nest": nested + " .niwa/x",
	} {
		start := time.Now()
		Classify(line, Options{Cwd: "/w"})
		d := time.Since(start)
		t.Logf("%s: %v", name, d)
		if d > time.Second {
			t.Errorf("%s: took %v, want under 1s", name, d)
		}
	}
}

func quoteSingle(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
