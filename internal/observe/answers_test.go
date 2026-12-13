package observe

import (
	"testing"
	"time"
)

// TestAnswerWordsCarryTheirDecisions pins the word table: a failed,
// timed-out or undecided run and a command's hold are leave, and an answer or
// configuration that couldn't be read is cant-tell. The guide renders the
// same rows (TestGuideTablesMatchTheCode).
func TestAnswerWordsCarryTheirDecisions(t *testing.T) {
	want := map[DecisionReason]Decision{
		WhyWorkspaceHeld:           DecisionLeave,
		WhyAnswerFailed:            DecisionLeave,
		WhyAnswerTimeout:           DecisionLeave,
		WhyAnswerUndecided:         DecisionLeave,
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
// dialog drops the hold and the release but keeps the first-seen time, so
// niwa's own dialog wait doesn't move; leaving the dialog drops all three.
func TestOnDialogDropsAnswersWhenTheCallChanges(t *testing.T) {
	t0 := time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC)
	st := UnstickState{Class: ClassPermissionPrompt, FirstSeen: t0, CallID: "a",
		AnswerHold: &AnswerHold{Reason: "r", CallID: "a"}, AnswerReleased: &AnswerRelease{CallID: "a"}}
	same := st.onDialog(ClassPermissionPrompt, "a", t0.Add(time.Minute))
	if same.AnswerHold == nil || same.AnswerReleased == nil {
		t.Fatalf("the same call lost its answers: %+v", same)
	}
	next := st.onDialog(ClassPermissionPrompt, "b", t0.Add(time.Minute))
	if next.AnswerHold != nil || next.AnswerReleased != nil || next.CallID != "b" || !next.FirstSeen.Equal(t0) {
		t.Fatalf("a new call = %+v", next)
	}
	off, changed := st.offDialog(t0.Add(time.Minute))
	if !changed || off.CallID != "" || off.AnswerHold != nil || off.AnswerReleased != nil {
		t.Fatalf("off the dialog = %+v", off)
	}
}
