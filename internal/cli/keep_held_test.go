package cli

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// writeHoldingKeep writes a keep record that holds the instance at inst,
// written at at.
func writeHoldingKeep(t *testing.T, inst string, at time.Time, review string) {
	t.Helper()
	r := map[string]any{
		"schema":     removal.KeepSchema,
		"instance":   filepath.Base(inst),
		"owner":      "dana",
		"reason":     "benchmark results",
		"written":    at.UTC().Format(time.DateOnly),
		"written_at": at.UTC().Format(time.RFC3339),
		"protects":   []string{removal.ProtectsInstance},
	}
	if review != "" {
		r["review"] = review
	}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(inst, removal.KeepRecordPath), string(b))
}

// A stopped, unmarked unit its keep record holds is never asked the over
// question, carries no mark after the pass, and is listed as held with its
// owner, reason and review day, in text and JSON.
func TestPassUnit_HeldByKeepRecordIsNotAskedAndListed(t *testing.T) {
	f := newOverPass(t, "done", "idle")
	writeHoldingKeep(t, f.inst, time.Now().Add(-time.Hour), "2026-01-02")
	f.run(t)
	if n := f.asked(); n != 0 {
		t.Fatalf("the over command was asked %d times about a held unit", n)
	}
	if _, err := os.Lstat(filepath.Join(f.inst, removal.MarkPath)); !os.IsNotExist(err) {
		t.Fatalf("a held unit carries a mark after the pass: %v", err)
	}
	u := f.unitAt(t)
	if u.State != removal.UnitNotAsked || u.Held == nil || u.Held.Owner != "dana" || u.Held.Reason != "benchmark results" ||
		u.Held.Review == nil || u.Held.Review.Format(time.DateOnly) != "2026-01-02" {
		t.Fatalf("record = %+v, held %+v", u, u.Held)
	}
	text := f.listOutput(t, false)
	if !strings.Contains(text, "  held by keep record (owner dana): benchmark results; review due 2026-01-02\n") {
		t.Errorf("list =\n%s", text)
	}
	doc, ok := f.listedUnit(t)
	if !ok {
		t.Fatal("no unit object")
	}
	held, ok := doc["held"].(map[string]any)
	if !ok || held["owner"] != "dana" || held["reason"] != "benchmark results" ||
		held["review_due"] != "2026-01-02" || held["due"] != true {
		t.Fatalf("held = %#v", doc["held"])
	}
}

// A hold a session's later work ended doesn't keep the unit from the
// question, and the unit isn't listed as held.
func TestPassUnit_EndedHoldIsAskedAndNotListed(t *testing.T) {
	f := newOverPass(t, "done", "idle")
	writeHoldingKeep(t, f.inst, time.Now().Add(-time.Hour), "")
	prev := removalpass.UnitSessionFactsFunc
	removalpass.UnitSessionFactsFunc = func(ctx context.Context, root, inst, jobsDir string, now time.Time, warn io.Writer) ([]removal.SessionFacts, bool) {
		facts, ok := prev(ctx, root, inst, jobsDir, now, warn)
		return append(facts, removal.SessionFacts{ID: "later", Activity: time.Now()}), ok
	}
	t.Cleanup(func() { removalpass.UnitSessionFactsFunc = prev })
	f.run(t)
	if f.asked() != 1 {
		t.Fatalf("asked %d, want the unit asked once its hold ended", f.asked())
	}
	if u := f.unitAt(t); u.Held != nil {
		t.Fatalf("an ended hold is recorded: %+v", u.Held)
	}
	if text := f.listOutput(t, false); strings.Contains(text, "held by keep record") {
		t.Errorf("list =\n%s", text)
	}
}

func TestHeldLine(t *testing.T) {
	review := time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		held removal.UnitHeld
		want string
	}{
		{removal.UnitHeld{Owner: "dana", Reason: "benchmark results", Review: &review},
			"held by keep record (owner dana): benchmark results; review due 2026-11-21"},
		{removal.UnitHeld{Reason: "benchmark results"}, "held by keep record: benchmark results"},
		{removal.UnitHeld{}, "held by keep record"},
	} {
		if got := heldLine(tc.held); got != tc.want {
			t.Errorf("heldLine(%+v) = %q, want %q", tc.held, got, tc.want)
		}
	}
	// A record edited after the pass wrote it is scrubbed again on read.
	got := heldLine(removal.UnitHeld{Owner: "\x1b[31mdana", Reason: "token ghp_abcdefghijklmnopqrstuvwxyz0123456789"})
	if strings.Contains(got, "\x1b") || strings.Contains(got, "ghp_") {
		t.Errorf("unscrubbed line %q", got)
	}
}

// Whether a hold's review is due is worked out when the listing is read.
func TestUnitDocHeldDueIsComputedOnRead(t *testing.T) {
	review := time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)
	rec := removal.UnitRecord{State: removal.UnitKept, Held: &removal.UnitHeld{Owner: "dana", Reason: "r", Review: &review}}
	read := removal.UnitRead{Kind: removal.UnitValid, Record: &rec}
	d, _ := unitDoc(read, review.Add(-time.Hour))
	if d.Held == nil || d.Held.Due || d.Held.ReviewDue != "2026-11-21" {
		t.Fatalf("held before its review = %+v", d.Held)
	}
	d, _ = unitDoc(read, review.Add(time.Hour))
	if !d.Held.Due {
		t.Fatal("a hold past its review is not due")
	}
	rec.Held.Review = nil
	if d, _ = unitDoc(read, review.Add(time.Hour)); d.Held.Due || d.Held.ReviewDue != "" {
		t.Fatalf("undated hold = %+v", d.Held)
	}
}

// The pass records the hold the over step skipped on, or the one the rule's
// hold check kept with, and nothing when neither found one.
func TestBuildUnitRecordHeld(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	review := time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)
	h := &removal.KeepHold{Owner: "dana", Reason: "benchmark results", Review: review}
	over := removalpass.UnitOver{Skipped: "its keep record holds it", Held: h, Reach: removalpass.ReachDone}
	r := removalpass.BuildUnitRecord(removalpass.UnitOutcome{Kind: removalpass.OutcomeKept, Over: &over, Reach: removalpass.ReachDone}, nil, time.Time{}, nil, now)
	if r.Held == nil || r.Held.Owner != "dana" || r.Held.Review == nil || !r.Held.Review.Equal(review) {
		t.Fatalf("held from the over step = %+v", r.Held)
	}
	checks := []removal.Check{
		{Name: removal.CheckLiveness, Evidence: "stopped"},
		{Name: removal.CheckHold, Evidence: "held by keep record (owner dana)", Hold: h},
	}
	r = removalpass.BuildUnitRecord(removalpass.UnitOutcome{Kind: removalpass.OutcomeKept, Checks: checks, Judged: true, Reach: removalpass.ReachDone}, nil, time.Time{}, nil, now)
	if r.Held == nil || r.Held.Reason != "benchmark results" {
		t.Fatalf("held from the rule = %+v", r.Held)
	}
	prev := removal.UnitRecord{State: removal.UnitKept, Held: removal.UnitHeldOf(*h)}
	r = removalpass.BuildUnitRecord(removalpass.UnitOutcome{Kind: removalpass.OutcomeKept, Checks: checks[:1], Judged: true, Reach: removalpass.ReachDone}, &prev, time.Time{}, nil, now)
	if r.Held != nil {
		t.Fatalf("a hold the pass didn't find again is carried: %+v", r.Held)
	}
}
