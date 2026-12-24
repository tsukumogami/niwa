package cli

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// hiddenEdges are the two transcripts hidden_newer_turn_test.go leaves out,
// each with an entry niwa can't count written no later than at: one read whole
// that holds no turn of a person's niwa can count, and one that ends with the
// entry, so only the file's last write bounds it.
func hiddenEdges(at, now time.Time) map[string]func(t *testing.T, s hiddenSession, known time.Time) {
	edges := map[string]func(t *testing.T, s hiddenSession, known time.Time){}
	for kind, h := range hiddenTurns(at, now) {
		edges[kind+" with nothing known"] = func(t *testing.T, s hiddenSession, known time.Time) {
			opening := transcriptTurn(known.UTC().Format(time.RFC3339Nano), "human", "go")
			s.write(t, opening+h.lines, now)
			s.sent(t, h.sent)
		}
		last, found := strings.CutSuffix(h.lines, transcriptReply(at))
		if !found {
			continue // the claimed turn carries its own time
		}
		for settled, write := range settledBy {
			edges[kind+" last, after "+settled] = func(t *testing.T, s hiddenSession, known time.Time) {
				write(t, s, known, last, at)
			}
		}
	}
	return edges
}

func TestWakeHeldForAHiddenTurnAtTheEdges(t *testing.T) {
	at := wakeTestNow.Add(-10 * time.Minute)
	end := at.Add(wakeQuietPeriod)
	for name, write := range hiddenEdges(at, wakeTestNow) {
		t.Run(name, func(t *testing.T) {
			s := newStopNoteSession(t)
			write(t, hiddenSession{s.root, stopNoteSID, s.transcript}, wakeTestNow.Add(-5*time.Hour))
			if reason, until := s.wakeAt(t, wakeTestNow); reason != wakeReasonQuietPeriod || !until.Equal(end) {
				t.Errorf("reason %q until %v, want %q until %v", reason, until, wakeReasonQuietPeriod, end)
			}
			if reason, _ := s.wakeAt(t, end); reason != "" {
				t.Errorf("at the end of the period the wake is refused %q", reason)
			}
		})
	}
}

func TestRemovalKeepsForAHiddenTurnAtTheEdges(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	at := now.Add(-time.Hour)
	for name, write := range hiddenEdges(at, now) {
		t.Run(name, func(t *testing.T) {
			f := newMarkedPass(t, 0, true)
			write(t, hiddenSession{f.root, passSessionID, sessionattach.TranscriptPath(f.home, f.inst, passSessionID)}, now.Add(-removal.ActivityWindow-time.Hour))
			keepsAt := func(now time.Time) []removal.Check {
				facts, read := removalpass.UnitSessionFacts(context.Background(), f.root, f.inst, f.jobsDir, now, io.Discard)
				if !read || len(facts) != 1 {
					t.Fatalf("facts = %+v, read %v", facts, read)
				}
				return removal.SessionKeeps(facts, now)
			}
			if keeps := keepsAt(now); len(keeps) != 1 || !keeps[0].Review.Equal(at.Add(removal.ActivityWindow)) {
				t.Errorf("keeps = %+v, want one until %v", keeps, at.Add(removal.ActivityWindow))
			}
			if keeps := keepsAt(at.Add(removal.ActivityWindow + time.Second)); len(keeps) != 0 {
				t.Errorf("past the window keeps = %+v, want none", keeps)
			}
		})
	}
}
