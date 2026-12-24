package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// compactSummary is a compaction summary written at at, during a turn
// labelled as a person's.
func compactSummary(at time.Time) string {
	return strings.Replace(transcriptTurn(at.Format(time.RFC3339Nano), "human", "a summary"),
		`"isSidechain":false`, `"isSidechain":false,"isCompactSummary":true`, 1)
}

// fillerAt is transcriptFiller with its lines dated at.
func fillerAt(n int, at time.Time) string {
	return strings.ReplaceAll(transcriptFiller(n), "2026-12-07T10:00:01Z", at.UTC().Format(time.RFC3339))
}

// A finished worker that compacted in its opening turn isn't kept for a
// person's activity; one a person typed in beside a compaction is.
func TestRemovalIgnoresCompactSummary(t *testing.T) {
	start := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	opening := transcriptTurn(start.Format(time.RFC3339Nano), "human", "go")
	typed := transcriptTurn(start.Add(30*time.Minute).Format(time.RFC3339Nano), "human", "hi")
	for name, tc := range map[string]struct {
		transcript string
		keeps      int
	}{
		"a summary alone":          {opening + compactSummary(start.Add(time.Hour)), 0},
		"after a person's turn":    {opening + typed + compactSummary(start.Add(time.Hour)), 1},
		"before a person's turn":   {opening + compactSummary(start.Add(time.Minute)) + typed, 1},
		"no summary and no person": {opening, 0},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMarkedPass(t, 0, true)
			writePassTranscript(t, f, tc.transcript, start)
			facts, read := unitSessionFacts(context.Background(), f.root, f.inst, f.jobsDir, time.Now())
			if !read || len(facts) != 1 {
				t.Fatalf("facts = %+v, read %v", facts, read)
			}
			if keeps := removal.SessionKeeps(facts, time.Now()); len(keeps) != tc.keeps {
				t.Errorf("keeps = %+v, want %d", keeps, tc.keeps)
			}
		})
	}
}

// writeRaw writes the session's transcript as given.
func (s stopNoteSession) writeRaw(t *testing.T, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(s.transcript), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.transcript, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A compaction in the opening turn starts no quiet period and doesn't start
// the wake count again.
func TestWakeIgnoresCompactSummary(t *testing.T) {
	s := newStopNoteSession(t)
	since := wakeTestNow.Add(-2 * time.Hour)
	s.writeRaw(t, transcriptTurn(wakeTestNow.Add(-3*time.Hour).Format(time.RFC3339Nano), "human", "go")+
		compactSummary(wakeTestNow.Add(-10*time.Minute)))
	w, home := wakeTestRun(t)
	w.person = wakePersonTurnOf
	writeTestRecord(t, home, wake.Record{WaitID: "w-000000000000", State: wake.StateDelivered, Wakes: 3, WakesSince: &since})
	if err := w.preStop(t.Context(), s.snapshot()); err != nil {
		t.Fatalf("preStop = %v, want it to pass", err)
	}
	if w.count.wakes != 3 || !w.count.since.Equal(since) {
		t.Fatalf("count = %+v, want 3 since %v", w.count, since)
	}
}

// A long-running worker whose read tail holds no person's turn but a
// compaction summary can still be woken, with and without a checkpoint that
// covers what the read didn't reach.
func TestWakeLongTranscriptWithCompactSummary(t *testing.T) {
	typed := wakeTestNow.Add(-5 * time.Hour)
	head := transcriptTurn(wakeTestNow.Add(-6*time.Hour).Format(time.RFC3339Nano), "human", "go") +
		transcriptTurn(typed.Format(time.RFC3339Nano), "human", "hi")
	size := int(activity.MaxRead)
	for name, checkpoint := range map[string]bool{"with a checkpoint": true, "without one": false} {
		t.Run(name, func(t *testing.T) {
			s := newStopNoteSession(t)
			body := head + fillerAt(size/2, wakeTestNow.Add(-4*time.Hour))
			if checkpoint {
				err := workspace.RefreshCheckpoint(t.Context(), s.root, stopNoteSID, "test", func(workspace.SessionState) (workspace.Checkpoint, bool) {
					return workspace.Checkpoint{LastPersonAt: &typed, ScannedSize: int64(len(body)), At: wakeTestNow}, true
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			s.writeRaw(t, body+fillerAt(size*3/4, wakeTestNow.Add(-3*time.Hour))+compactSummary(wakeTestNow.Add(-time.Hour)))
			w, _ := wakeTestRun(t)
			w.person = wakePersonTurnOf
			if err := w.preStop(t.Context(), s.snapshot()); err != nil {
				t.Fatalf("preStop = %v, want it to pass", err)
			}
		})
	}
}

// With no person's turn in reach, the first dated line the read reached
// decides the quiet period: whatever the read missed is no newer than it.
func TestWakeQuietPeriodBeyondRead(t *testing.T) {
	since := wakeTestNow.Add(-20 * time.Hour)
	// The same length as "timestamp", so the file stays longer than the read.
	undated := strings.ReplaceAll(transcriptFiller(int(activity.MaxRead)+1000), `"timestamp"`, `"writtenAt"`)
	for name, tc := range map[string]struct {
		transcript string
		wakes      int
		want       string // "" when the wake passes
	}{
		"exactly 15 minutes": {fillerAt(int(activity.MaxRead)+1000, wakeTestNow.Add(-wakeQuietPeriod)), 3, ""},
		"under 15 minutes":   {fillerAt(int(activity.MaxRead)+1000, wakeTestNow.Add(-wakeQuietPeriod+time.Second)), 3, wakeReasonCantTell},
		"in the future":      {fillerAt(int(activity.MaxRead)+1000, wakeTestNow.Add(time.Hour)), 3, wakeReasonCantTell},
		"nothing dated":      {undated, 3, wakeReasonCantTell},
		"at the wake limit":  {fillerAt(int(activity.MaxRead)+1000, wakeTestNow.Add(-5*time.Hour)), wakeLimit, wakeReasonWakeLimit},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStopNoteSession(t)
			s.writeRaw(t, tc.transcript)
			w, home := wakeTestRun(t)
			w.person = wakePersonTurnOf
			writeTestRecord(t, home, wake.Record{WaitID: "w-000000000000", State: wake.StateDelivered, Wakes: tc.wakes, WakesSince: &since})
			err := w.preStop(t.Context(), s.snapshot())
			if tc.want == "" {
				if err != nil {
					t.Fatalf("preStop = %v, want it to pass", err)
				}
			} else if got := hookReason(t, err); got != tc.want {
				t.Fatalf("reason = %q, want %q", got, tc.want)
			}
			if w.count.wakes != tc.wakes || !w.count.since.Equal(since) {
				t.Errorf("count = %+v, want %d since %v", w.count, tc.wakes, since)
			}
		})
	}
}
