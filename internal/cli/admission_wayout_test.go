package cli

import (
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

func wayOutUnits() []removalpass.UnitVerdict {
	return []removalpass.UnitVerdict{
		{Name: "ws-1", Reached: true, Verdict: removal.Verdict{Kind: removal.Reap}},
		{Name: "ws-2", Reached: true, Verdict: removal.Verdict{
			Kind:   removal.Keep,
			Checks: []removal.Check{{Name: removal.CheckLiveness, Evidence: "session is live"}},
		}},
		// Every unreached unit a pass returns carries its reason: here, the
		// pass's deadline ended before its turn.
		{Name: "ws-3", OutOfTime: removalpass.OutOfTimePass},
	}
}

func TestFormatWayOutListsVerdicts(t *testing.T) {
	got := formatWayOut(wayOutUnits(), true, "")
	for _, want := range []string{
		wayOutHeading,
		"  reap would remove:\n    ws-1\n",
		"  reap keeps 2 instances:\n",
		"    ws-2: liveness check: session is live\n",
		"    ws-3: not reached: the pass's time ran out before its turn\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("block missing %q:\n%s", want, got)
		}
	}
	if !strings.HasSuffix(got, "  "+wayOutClosing) {
		t.Errorf("without a hint the block ends at the fixed line:\n%s", got)
	}
}

func TestFormatWayOutHintStrippedAndCut(t *testing.T) {
	hint := "For caches and session transcripts, see docs/cleanup.md\x1b[31m\x07" + strings.Repeat("x", 300)
	got := formatWayOut(wayOutUnits(), true, hint)
	lines := strings.Split(got, "\n")
	last := strings.TrimPrefix(lines[len(lines)-1], "  ")
	if lines[len(lines)-2] != "  "+wayOutClosing {
		t.Errorf("hint must follow the fixed line:\n%s", got)
	}
	if strings.ContainsAny(last, "\x1b\x07") {
		t.Errorf("hint kept a control character: %q", last)
	}
	if n := len([]rune(last)); n > wayOutHintMax {
		t.Errorf("hint is %d characters, want at most %d", n, wayOutHintMax)
	}
	if !strings.HasPrefix(last, "For caches and session transcripts, see docs/cleanup.md") {
		t.Errorf("hint lost its start: %q", last)
	}
}

func TestFormatWayOutCannotJudge(t *testing.T) {
	got := formatWayOut(nil, false, "a hint")
	if strings.Contains(got, "reap would remove") || strings.Contains(got, "reap keeps") {
		t.Errorf("an unjudged block lists verdicts:\n%s", got)
	}
	if !strings.Contains(got, "could not judge") || !strings.Contains(got, "niwa reap --verdict-only") {
		t.Errorf("an unjudged block must say so and point at the command:\n%s", got)
	}
}

func TestFormatWayOutNoVerdicts(t *testing.T) {
	got := formatWayOut(nil, true, "")
	if !strings.Contains(got, "\n  reap would remove: none\n") || !strings.Contains(got, "reap keeps 0 instances:") {
		t.Errorf("empty pass block wrong:\n%s", got)
	}
	if strings.Contains(got, "(none)") || strings.Contains(got, "reap would remove:\n") {
		t.Errorf("an empty remove list is one line with no separate (none):\n%s", got)
	}
}
