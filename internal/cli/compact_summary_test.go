package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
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
		"first in the transcript":  {compactSummary(start) + typed, 1},
		"no summary and no person": {opening, 0},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMarkedPass(t, 0, true)
			writePassTranscript(t, f, tc.transcript, start)
			facts, read := removalpass.UnitSessionFacts(context.Background(), f.root, f.inst, f.jobsDir, time.Now(), io.Discard)
			if !read || len(facts) != 1 {
				t.Fatalf("facts = %+v, read %v", facts, read)
			}
			if keeps := removal.SessionKeeps(facts, time.Now()); len(keeps) != tc.keeps {
				t.Errorf("keeps = %+v, want %d", keeps, tc.keeps)
			}
		})
	}
}

// With no ledger to read, a person's first turn after a leading summary is a
// turn niwa can't place, not the opening turn.
func TestUnreadableStateKeepsTurnAfterLeadingSummary(t *testing.T) {
	start := wakeTestNow.Add(-time.Hour)
	path := filepath.Join(t.TempDir(), "t.jsonl")
	body := compactSummary(start) + transcriptTurn(start.Add(time.Minute).Format(time.RFC3339Nano), "human", "hi")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := activity.Scan(path, activity.MaxRead)
	if err != nil {
		t.Fatal(err)
	}
	person, _ := sessionlist.ResolveActivity(res, wakeTestNow, workspace.SessionState{}, false)
	if person.State != activity.StateUnknown || person.Reason != activity.ReasonAmbiguousClaim {
		t.Errorf("activity = %+v, want an ambiguous claim", person)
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
// covers what the read didn't reach. The summary is newer than the quiet
// period, so counting it would hold the wake.
func TestWakeLongTranscriptWithCompactSummary(t *testing.T) {
	typed := wakeTestNow.Add(-5 * time.Hour)
	head := transcriptTurn(wakeTestNow.Add(-6*time.Hour).Format(time.RFC3339Nano), "human", "go") +
		transcriptTurn(typed.Format(time.RFC3339Nano), "human", "hi")
	size := int(activity.MaxRead)
	for name, want := range map[string]activity.Activity{
		"with a checkpoint": {State: activity.StateAt, At: typed},
		"without one":       {State: activity.StateNone},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStopNoteSession(t)
			body := head + fillerAt(size/2, wakeTestNow.Add(-4*time.Hour))
			if want.State == activity.StateAt {
				err := workspace.RefreshCheckpoint(t.Context(), s.root, stopNoteSID, "test", func(workspace.SessionState) (workspace.Checkpoint, bool) {
					return workspace.Checkpoint{LastPersonAt: &typed, ScannedSize: int64(len(body)), At: wakeTestNow}, true
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			s.writeRaw(t, body+fillerAt(size*3/4, wakeTestNow.Add(-3*time.Hour))+compactSummary(wakeTestNow.Add(-10*time.Minute)))
			if got := wakePersonTurnOf(s.snapshot(), wakeTestNow); got.State != want.State || !got.At.Equal(want.At) {
				t.Errorf("activity = %+v, want %+v", got, want)
			}
			w, _ := wakeTestRun(t)
			w.person = wakePersonTurnOf
			if err := w.preStop(t.Context(), s.snapshot()); err != nil {
				t.Fatalf("preStop = %v, want it to pass", err)
			}
		})
	}
}

// A read that starts between niwa's own prompt and a person's gives the
// prompt's ledger entry the person's turn to claim, so the wake is refused.
// When the whole transcript is read, the entry could be either turn's, and the
// later one holds the wake for the quiet period.
func TestWakeLongTranscriptHidesProgramTurn(t *testing.T) {
	ago := func(d time.Duration) time.Time { return wakeTestNow.Add(-d) }
	turn := func(d time.Duration) string { return transcriptTurn(ago(d).Format(time.RFC3339Nano), "human", "x") }
	const (
		sent  = wakeQuietPeriod + 20*time.Second
		typed = wakeQuietPeriod - 90*time.Second
	)
	for name, tc := range map[string]struct {
		size int
		want string
	}{
		"long":  {int(activity.MaxRead) - 13000, wakeReasonCantTell},
		"short": {1000, wakeReasonQuietPeriod},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStopNoteSession(t)
			if err := workspace.AppendSessionLedger(t.Context(), s.root, stopNoteSID, "test", workspace.LedgerKindRetask, ago(sent+3*time.Second)); err != nil {
				t.Fatal(err)
			}
			// The long transcript's read starts in the filler between the two.
			head := turn(3*time.Hour) + turn(sent)
			between := fillerAt(40000, ago(wakeQuietPeriod+5*time.Second))
			after := turn(typed) + fillerAt(tc.size, ago(typed-time.Second))
			s.writeRaw(t, head+between+after)
			if cut := len(head+between+after) - int(activity.MaxRead); name == "long" && (cut <= len(head) || cut >= len(head+between)) {
				t.Fatalf("the read starts at %d, outside the filler", cut)
			}
			w, _ := wakeTestRun(t)
			w.person = wakePersonTurnOf
			if got := hookReason(t, w.preStop(t.Context(), s.snapshot())); got != tc.want {
				t.Fatalf("reason = %q, want %q", got, tc.want)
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
		// The read starts in the old lines, a few before the newer ones.
		"an old first line, newer ones after": {fillerAt(20000, wakeTestNow.Add(-5*time.Hour)) +
			fillerAt(int(activity.MaxRead)-12000, wakeTestNow.Add(-wakeQuietPeriod+time.Second)), 3, wakeReasonCantTell},
		"in the future":     {fillerAt(int(activity.MaxRead)+1000, wakeTestNow.Add(time.Hour)), 3, wakeReasonCantTell},
		"nothing dated":     {undated, 3, wakeReasonCantTell},
		"at the wake limit": {fillerAt(int(activity.MaxRead)+1000, wakeTestNow.Add(-5*time.Hour)), wakeLimit, wakeReasonWakeLimit},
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
