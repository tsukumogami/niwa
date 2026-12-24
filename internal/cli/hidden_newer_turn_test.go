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
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A person's turn niwa can't count, newer than the last one it can, isn't
// passed over: the wake holds for the quiet period and removal keeps for its
// window, both from the latest time the entry may have been written. Every
// transcript here is made up, in a temporary home.

// hiddenTurn is one kind of entry niwa can't count, as the transcript lines
// that hold it: the entry, written no later than at, and a dated line at at
// that says so. sent is when the ledger says niwa sent a prompt, zero for a
// kind that needs none.
type hiddenTurn struct {
	lines string
	sent  time.Time
}

// hiddenTurns are the kinds, each written no later than at, read at now.
func hiddenTurns(at, now time.Time) map[string]hiddenTurn {
	stamp := func(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
	reply := transcriptReply(at)
	person := transcriptTurn(stamp(at.Add(-time.Second)), "human", "hi")
	answer := `{"type":"user","timestamp":"` + stamp(now.AddDate(1, 0, 0)) + `","permissionDecision":{"source":"user_temporary"}}` + "\n"
	return map[string]hiddenTurn{
		"over 1 MiB":         {lines: strings.Replace(person, `"hi"`, `"`+strings.Repeat("m", activity.MaxLine)+`"`, 1) + reply},
		"undecodable":        {lines: person[:len(person)/2] + "\n" + reply},
		"undated turn":       {lines: transcriptTurn("", "human", "hi") + reply},
		"undated answer":     {lines: `{"type":"user","permissionDecision":{"source":"user_temporary"}}` + "\n" + reply},
		"turn dated ahead":   {lines: transcriptTurn(stamp(now.AddDate(1, 0, 0)), "human", "hi") + reply},
		"answer dated ahead": {lines: answer + reply},
		"claimed for a prompt that never arrived": {
			lines: transcriptTurn(stamp(at), "human", "hi"),
			sent:  at.Add(-time.Minute),
		},
	}
}

// transcriptReply is a dated line that is nobody's prompt.
func transcriptReply(at time.Time) string {
	return `{"type":"assistant","timestamp":"` + at.UTC().Format(time.RFC3339Nano) + `"}` + "\n"
}

// hiddenSession is where a test session's transcript and state live.
type hiddenSession struct{ root, id, transcript string }

// settledBy are the two ways an activity is settled before the hidden entry:
// a known turn in the read, at known, or a checkpoint that says known for a
// turn the read doesn't reach. Each writes before, the older part of the
// transcript, then lines, with the file last written at written.
var settledBy = map[string]func(t *testing.T, s hiddenSession, known time.Time, lines string, written time.Time){
	"a known turn": func(t *testing.T, s hiddenSession, known time.Time, lines string, written time.Time) {
		s.write(t, openingAndTurn(known)+lines, written)
	},
	"a checkpoint": func(t *testing.T, s hiddenSession, known time.Time, lines string, written time.Time) {
		head := openingAndTurn(known) + fillerAt(100<<10, known.Add(time.Minute))
		err := workspace.RefreshCheckpoint(t.Context(), s.root, s.id, "test", func(workspace.SessionState) (workspace.Checkpoint, bool) {
			return workspace.Checkpoint{LastPersonAt: &known, ScannedSize: int64(len(head)), At: known.Add(time.Minute)}, true
		})
		if err != nil {
			t.Fatal(err)
		}
		// The read starts in the filler, after the turn and before the
		// checkpoint's size.
		fill := fillerAt(int(activity.MaxRead)-len(lines)-50<<10, known.Add(2*time.Minute))
		body := head + fill + lines
		if start := len(body) - int(activity.MaxRead); start <= len(openingAndTurn(known)) || start >= len(head) {
			t.Fatalf("the read starts at %d, outside the filler", start)
		}
		s.write(t, body, written)
	},
}

func openingAndTurn(known time.Time) string {
	return transcriptTurn(known.Add(-time.Hour).UTC().Format(time.RFC3339Nano), "human", "go") +
		transcriptTurn(known.UTC().Format(time.RFC3339Nano), "human", "hello")
}

func (s hiddenSession) write(t *testing.T, body string, written time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(s.transcript), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.transcript, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(s.transcript, written, written); err != nil {
		t.Fatal(err)
	}
}

// sent records niwa's own prompt in the session's ledger at at.
func (s hiddenSession) sent(t *testing.T, at time.Time) {
	t.Helper()
	if at.IsZero() {
		return
	}
	if err := workspace.AppendSessionLedger(t.Context(), s.root, s.id, "test", workspace.LedgerKindRetask, at); err != nil {
		t.Fatal(err)
	}
}

// wakeAt is what the wake's first check says of the session at now: "" when
// the wake may go on, else the reason it doesn't, with the time a quiet
// period ends.
func (s stopNoteSession) wakeAt(t *testing.T, now time.Time) (string, time.Time) {
	t.Helper()
	w, home := wakeTestRun(t)
	w.now = func() time.Time { return now }
	w.person = wakePersonTurnOf
	err := w.preStop(t.Context(), s.snapshot())
	if err == nil {
		return "", time.Time{}
	}
	reason := hookReason(t, err)
	if reason != wakeReasonQuietPeriod {
		return reason, time.Time{}
	}
	rec := readTestRecord(t, home)
	if rec.QuietUntil == nil {
		t.Fatalf("record = %+v, want the time the hold ends", rec)
	}
	return reason, *rec.QuietUntil
}

func TestWakeHeldForAHiddenNewerTurn(t *testing.T) {
	at := wakeTestNow.Add(-10 * time.Minute)
	end := at.Add(wakeQuietPeriod)
	for settled, write := range settledBy {
		for kind, h := range hiddenTurns(at, wakeTestNow) {
			t.Run(kind+" after "+settled, func(t *testing.T) {
				s := newStopNoteSession(t)
				hs := hiddenSession{s.root, stopNoteSID, s.transcript}
				write(t, hs, wakeTestNow.Add(-5*time.Hour), h.lines, wakeTestNow)
				hs.sent(t, h.sent)
				reason, until := s.wakeAt(t, wakeTestNow)
				if reason != wakeReasonQuietPeriod || !until.Equal(end) {
					t.Errorf("reason %q until %v, want %q until %v: The wake pass can then wake a session within the quiet period of a person's message",
						reason, until, wakeReasonQuietPeriod, end)
				}
				// The doubt ends with the period, by the wake's own clock.
				if reason, _ := s.wakeAt(t, end); reason != "" {
					t.Errorf("at the end of the period the wake is refused %q", reason)
				}
			})
		}
	}
}

// The same entries, known to be older than the latest turn, change nothing.
func TestWakeNotHeldForAnOlderHiddenTurn(t *testing.T) {
	known := wakeTestNow.Add(-20 * time.Minute)
	for kind, h := range hiddenTurns(known.Add(-5*time.Minute), wakeTestNow) {
		t.Run(kind, func(t *testing.T) {
			s := newStopNoteSession(t)
			hs := hiddenSession{s.root, stopNoteSID, s.transcript}
			hs.write(t, openingAndTurn(known.Add(-time.Hour))+h.lines+
				transcriptTurn(known.Format(time.RFC3339Nano), "human", "later"), wakeTestNow)
			hs.sent(t, h.sent)
			if got := wakePersonTurnOf(s.snapshot(), wakeTestNow); got.State != activity.StateAt || !got.At.Equal(known) {
				t.Fatalf("activity = %+v, want the turn at %v", got, known)
			}
			if reason, _ := s.wakeAt(t, wakeTestNow); reason != "" {
				t.Errorf("refused %q, want the wake to go on", reason)
			}
			if reason, until := s.wakeAt(t, known.Add(time.Minute)); reason != wakeReasonQuietPeriod || !until.Equal(known.Add(wakeQuietPeriod)) {
				t.Errorf("reason %q until %v, want the known turn's period", reason, until)
			}
		})
	}
}

func TestRemovalKeepsForAHiddenNewerTurn(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	at := now.Add(-time.Hour)
	for settled, write := range settledBy {
		for kind, h := range hiddenTurns(at, now) {
			t.Run(kind+" after "+settled, func(t *testing.T) {
				f := newMarkedPass(t, 0, true)
				s := hiddenSession{f.root, passSessionID, sessionattach.TranscriptPath(f.home, f.inst, passSessionID)}
				write(t, s, now.Add(-removal.ActivityWindow-time.Hour), h.lines, now)
				s.sent(t, h.sent)
				read := func(now time.Time) removal.SessionFacts {
					facts, read := removalpass.UnitSessionFacts(context.Background(), f.root, f.inst, f.jobsDir, now, io.Discard)
					if !read || len(facts) != 1 {
						t.Fatalf("facts = %+v, read %v", facts, read)
					}
					return facts[0]
				}
				facts := read(now)
				keeps := removal.SessionKeeps([]removal.SessionFacts{facts}, now)
				if len(keeps) != 1 || !keeps[0].Review.Equal(at.Add(removal.ActivityWindow)) || keeps[0].Due {
					t.Errorf("keeps = %+v, want one until %v", keeps, at.Add(removal.ActivityWindow))
				}
				if got := facts.LatestActivity(); !got.Equal(at) {
					t.Errorf("a mark is checked against %v, want %v", got, at)
				}
				after := at.Add(removal.ActivityWindow + time.Second)
				if keeps := removal.SessionKeeps([]removal.SessionFacts{read(after)}, after); len(keeps) != 0 {
					t.Errorf("past the window keeps = %+v, want none", keeps)
				}
			})
		}
	}
}
