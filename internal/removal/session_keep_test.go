package removal

import (
	"context"
	"strings"
	"testing"
	"time"
)

// A session made interactive at dispatch keeps an otherwise empty unit with a
// hold naming the session, dated 14 days after the mode was set and not due
// before then. The same unit with no session facts is let go.
func TestSessionModeKeepsAnIdleUnitWithALookAgainDate(t *testing.T) {
	set := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	now := set.Add(24 * time.Hour)
	p := Policy{Processes: &Listing{}, Now: now}
	bare := Unit{InstancePath: t.TempDir(), Liveness: LivenessGone}
	if v := Evaluate(context.Background(), bare, p); v.Kind != Reap {
		t.Fatalf("a unit with no session facts: verdict %s %+v; want reap", v.Kind, v.Checks)
	}

	held := Unit{InstancePath: t.TempDir(), Liveness: LivenessGone, Sessions: []SessionFacts{{
		ID:   "01a40000-0000-7000-8000-00000000dead",
		Mode: SessionMode{Value: "interactive", SetBy: "dispatch", SetAt: set},
	}}}
	v := Evaluate(context.Background(), held, p)
	first, _ := v.First()
	if v.Kind != Keep || len(v.Checks) != 1 || first.Name != CheckHold {
		t.Fatalf("verdict %s %+v; want one hold check", v.Kind, v.Checks)
	}
	if !strings.Contains(first.Evidence, "01a40000-0000-7000-8000-00000000dead") ||
		!strings.Contains(first.Evidence, "mode interactive, set by dispatch") {
		t.Errorf("evidence %q; want the session id and the mode", first.Evidence)
	}
	if want := set.Add(14 * 24 * time.Hour); !first.Review.Equal(want) || first.Due {
		t.Errorf("review %v, due %v; want %v, not due", first.Review, first.Due, want)
	}
	if strings.Contains(first.Evidence, "due") {
		t.Errorf("evidence %q says due before the review date", first.Evidence)
	}
}

// Only an interactive mode someone recorded keeps: auto, an unrecorded
// mode and an unreadable one (no value) don't.
func TestSessionModeThatDoesNotKeep(t *testing.T) {
	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	for _, m := range []SessionMode{
		{Value: "auto", SetBy: "dispatch", SetAt: now.Add(-time.Hour)},
		{Value: "interactive", SetBy: "not-recorded"},
		{},
	} {
		u := Unit{Sessions: []SessionFacts{{ID: "s", Mode: m}}}
		if keeps := sessionKeeps(u, Policy{Now: now}); len(keeps) != 0 {
			t.Errorf("mode %+v keeps: %+v", m, keeps)
		}
	}
}

// Keeps come in session id order, each with its own date, and a date past
// Now is shown due in the field and in words.
func TestSessionKeepsOrderAndDue(t *testing.T) {
	now := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	u := Unit{Sessions: []SessionFacts{
		{ID: "b", Mode: SessionMode{Value: "interactive", SetBy: "person", SetAt: now.Add(-time.Hour)}},
		{ID: "a", Mode: SessionMode{Value: "interactive", SetBy: "dispatch", SetAt: now.Add(-15 * 24 * time.Hour)}},
	}}
	keeps := sessionKeeps(u, Policy{Now: now})
	if len(keeps) != 2 || !strings.Contains(keeps[0].Evidence, "session a") || !strings.Contains(keeps[1].Evidence, "session b") {
		t.Fatalf("keeps %+v; want a then b", keeps)
	}
	if !keeps[0].Due || !strings.HasSuffix(keeps[0].Evidence, ", due") {
		t.Errorf("past its date: %+v; want due", keeps[0])
	}
	if keeps[1].Due {
		t.Errorf("inside its date: %+v; want not due", keeps[1])
	}
}
