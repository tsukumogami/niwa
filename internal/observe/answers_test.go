package observe

import (
	"fmt"
	"testing"
	"time"
)

// TestAnswerWordsCarryTheirDecisions pins the word table: a
// command's hold is leave, and a failed, timed-out or undecided run, an answer or
// a configuration that couldn't be read is cant-tell. The guide renders the
// same rows (TestGuideTablesMatchTheCode).
func TestAnswerWordsCarryTheirDecisions(t *testing.T) {
	want := map[DecisionReason]Decision{
		WhyWorkspaceHeld:           DecisionLeave,
		WhyAnswerFailed:            DecisionCantTell,
		WhyAnswerTimeout:           DecisionCantTell,
		WhyAnswerUndecided:         DecisionCantTell,
		WhyAnswerUnreadable:        DecisionCantTell,
		WhyAnswersConfigUnreadable: DecisionCantTell,
	}
	for word, d := range want {
		if got := refusalDecision(word); got != d {
			t.Errorf("%s decides %s, want %s", word, got, d)
		}
	}
}

// TestOnDialogDropsAnswersWhenTheCallChanges: a changed call under the same
// question dialog drops the hold and the release but keeps the first-seen
// time, so niwa's own dialog wait doesn't move; leaving the dialog drops all
// three.
func TestOnDialogDropsAnswersWhenTheCallChanges(t *testing.T) {
	t0 := time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC)
	st := UnstickState{Class: ClassQuestionDialog, FirstSeen: t0, CallID: "a", RefusedAt: t0,
		AnswerHold: &AnswerHold{Reason: "r", CallID: "a"}, AnswerReleased: &AnswerRelease{CallID: "a"}}
	same := st.onDialog(ClassQuestionDialog, "a", "", t0.Add(time.Minute))
	if same.AnswerHold == nil || same.AnswerReleased == nil || same.RefusedAt.IsZero() {
		t.Fatalf("the same call lost its answers: %+v", same)
	}
	next := st.onDialog(ClassQuestionDialog, "b", "", t0.Add(time.Minute))
	if next.AnswerHold != nil || next.AnswerReleased != nil || !next.RefusedAt.IsZero() || next.CallID != "b" || !next.FirstSeen.Equal(t0) {
		t.Fatalf("a new call = %+v", next)
	}
	off, changed := st.offDialog(t0.Add(time.Minute))
	if !changed || off.CallID != "" || off.AnswerHold != nil || off.AnswerReleased != nil {
		t.Fatalf("off the dialog = %+v", off)
	}
}

// TestDecideOrderPutsSkippedSessionsFirst: the sessions the last pass
// skipped come first in skip order, then the rest in marker order; a skipped
// session with no marker any more is passed over.
func TestDecideOrderPutsSkippedSessionsFirst(t *testing.T) {
	markers := []Marker{{SessionID: "a"}, {SessionID: "b"}, {SessionID: "c"}, {SessionID: "d"}}
	for _, c := range []struct {
		first []string
		want  string
	}{
		{nil, "[0 1 2 3]"},
		{[]string{"c"}, "[2 0 1 3]"},
		{[]string{"d", "b"}, "[3 1 0 2]"},
		{[]string{"gone", "c", "c"}, "[2 0 1 3]"},
	} {
		if got := fmt.Sprint(decideOrder(markers, c.first)); got != c.want {
			t.Errorf("decideOrder(%v) = %s, want %s", c.first, got, c.want)
		}
	}
}
