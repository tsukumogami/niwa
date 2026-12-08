package observe

import (
	"testing"
	"time"
)

// readFacts are the facts of an auto session with no hold and no person
// activity.
func readFacts() SessionFacts {
	return SessionFacts{
		Mode:               Fact[string]{Value: ModeAuto, OK: true},
		Wait:               Fact[bool]{OK: true},
		LastPersonActivity: Fact[time.Time]{OK: true},
	}
}

func TestDecideTakesTheFirstRowThatApplies(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	old := now.Add(-DialogWait)
	base := DecideInput{Class: ClassPermissionPrompt, Facts: readFacts(), StateOK: true, FirstSeen: old, Now: now}
	cases := []struct {
		name     string
		edit     func(in *DecideInput)
		decision Decision
		reason   DecisionReason
	}{
		{"mode unreadable before every other fact", func(in *DecideInput) {
			in.Facts = SessionFacts{}
			in.StateOK = false
		}, DecisionCantTell, WhyModeUnreadable},
		{"hold unreadable", func(in *DecideInput) { in.Facts.Wait.OK = false; in.StateOK = false }, DecisionCantTell, WhyHoldUnreadable},
		{"state unreadable", func(in *DecideInput) {
			in.StateOK = false
			in.Facts.LastPersonActivity.OK = false
		}, DecisionCantTell, WhyAttemptsUnreadable},
		{"activity unreadable", func(in *DecideInput) { in.Facts.LastPersonActivity.OK = false }, DecisionCantTell, WhyActivityUnreadable},
		{"no first-seen time", func(in *DecideInput) { in.FirstSeen = time.Time{} }, DecisionCantTell, WhyAgeUnknown},
		{"interactive", func(in *DecideInput) { in.Facts.Mode.Value = ModeInteractive }, DecisionLeave, WhyInteractive},
		{"held question dialog", func(in *DecideInput) {
			in.Class = ClassQuestionDialog
			in.Facts.Wait.Value = true
		}, DecisionLeave, WhyHeld},
		{"held prompt with a question pending", func(in *DecideInput) {
			in.Facts.Wait.Value = true
			in.QuestionPending = true
		}, DecisionLeave, WhyHeld},
		{"held prompt with no question goes on", func(in *DecideInput) { in.Facts.Wait.Value = true }, DecisionWouldAct, WhyNobodyThere},
		{"person active 29 minutes ago", func(in *DecideInput) {
			in.Facts.LastPersonActivity.Value = now.Add(-29 * time.Minute)
		}, DecisionLeave, WhyPersonActive},
		{"person active 30 minutes ago", func(in *DecideInput) {
			in.Facts.LastPersonActivity.Value = now.Add(-PersonWindow)
		}, DecisionWouldAct, WhyNobodyThere},
		{"person active and too soon gives person-active", func(in *DecideInput) {
			in.Facts.LastPersonActivity.Value = now.Add(-time.Minute)
			in.FirstSeen = now
		}, DecisionLeave, WhyPersonActive},
		{"first pass on the dialog", func(in *DecideInput) { in.FirstSeen = now }, DecisionLeave, WhyTooSoon},
		{"nine minutes", func(in *DecideInput) { in.FirstSeen = now.Add(-9 * time.Minute) }, DecisionLeave, WhyTooSoon},
		{"ten minutes", func(*DecideInput) {}, DecisionWouldAct, WhyNobodyThere},
		{"a host that can act", func(in *DecideInput) { in.CanAct = true }, DecisionAct, WhyNobodyThere},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := base
			c.edit(&in)
			d, r := Decide(in)
			if d != c.decision || r != c.reason {
				t.Fatalf("Decide = %s, %s; want %s, %s", d, r, c.decision, c.reason)
			}
		})
	}
}
