package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// reapGateCount runs one reap pass with the before_remove settings given and
// returns its kept lines and its count line.
func reapGateCount(t *testing.T, settings string) ([]string, string) {
	t.Helper()
	root := setupHookWorkspace(t, true)
	reapableInstance(t, root, "test-ws-kept", reapDeadSessionID)
	stubDestroyAll(t)
	out := captureReapStderr(t)
	appendBeforeRemoveConfig(t, root, settings)
	res, err := runPass(context.Background(), root, removalpass.PassActAll, removalpass.PassScope{JobsDir: emptyJobsRoot(t), Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	return keptLines(out.String()), countPass(root, res).reapLine()
}

// A before_remove command that refuses with a reason keeps the unit as held,
// and the count line counts it: kept 1, one held.
func TestReapAnswer_GateRefusalIsHeldAndCounted(t *testing.T) {
	kept, line := reapGateCount(t, "command = \"echo 'kept by test'; exit 1\"")
	if len(kept) != 1 || !strings.HasPrefix(kept[0], "niwa: kept test-ws-kept: held: reason from before_remove:") {
		t.Fatalf("kept lines %q; want one starting held", kept)
	}
	if !strings.Contains(line, "kept 1 (1 held, 0 could not check);") {
		t.Errorf("count line %q; want kept 1 (1 held, 0 could not check)", line)
	}
}

// A before_remove command that never answers keeps the unit as could not
// check, and the count line splits it that way.
func TestReapAnswer_GateTimeoutIsCouldNotCheckAndCounted(t *testing.T) {
	kept, line := reapGateCount(t, "command = \"sleep 5\"\ntimeout = \"1s\"")
	if len(kept) != 1 || !strings.HasPrefix(kept[0], "niwa: kept test-ws-kept: could not check: before_remove timed out after 1s") {
		t.Fatalf("kept lines %q; want one starting could not check", kept)
	}
	if !strings.Contains(line, "kept 1 (0 held, 1 could not check);") {
		t.Errorf("count line %q; want kept 1 (0 held, 1 could not check)", line)
	}
}

// The count line counts each unit once and lets held win over could not
// check.
func TestReapAnswer_CountSplitsByUnitAnswer(t *testing.T) {
	res := removalpass.PassResult{Kept: []removalpass.KeptUnit{
		{Name: "a", Reason: "x", Class: clidoc.AnswerCouldNotCheck},
		{Name: "a", Reason: "y", Class: clidoc.AnswerHeld},
		{Name: "b", Reason: "z", Class: clidoc.AnswerCouldNotCheck},
		{Name: "c", Check: removal.Check{Name: removal.CheckHold, Evidence: "held"}},
	}}
	c := countPass(t.TempDir(), res)
	if c.Kept != 3 || c.Held != 2 || c.CouldNotCheck != 1 {
		t.Errorf("counts kept %d held %d could-not-check %d; want 3, 2, 1", c.Kept, c.Held, c.CouldNotCheck)
	}
}

// A unit record's stored reason class is read back, and a record with none
// reads as held.
func TestRecordAnswer_KeptReasonClass(t *testing.T) {
	for _, tc := range []struct {
		class, want string
	}{
		{"", clidoc.AnswerHeld},
		{removal.UnitClassCouldNotCheck, clidoc.AnswerCouldNotCheck},
	} {
		u := &removal.UnitRecord{Verdict: removal.Reap.String(), KeptReason: "before_remove timed out", KeptReasonClass: tc.class}
		if got := recordAnswer(u); got != tc.want {
			t.Errorf("class %q: answer %q, want %q", tc.class, got, tc.want)
		}
	}
}
