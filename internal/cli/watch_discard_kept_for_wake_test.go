package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/observe"
)

const (
	lookForRecords = "start a Claude Code session on this account and look whether the folder is there; then run discard again"
	endTheHold     = "niwa hold end"
)

// The record of a review whose instance is gone, kept for a wake, says how it can
// go, and that leads there: niwa takes no such review up again, has no hold to end
// and has no directory to move. The wake stays owed.
func TestOpenElsewhere_DiscardSaysHowARecordKeptForAWakeGoes(t *testing.T) {
	const other = "cafe1234-0000-4000-8000-000000000003"
	for name, tc := range map[string]struct {
		owe  func(t *testing.T, s *settleReview) (session string)
		word string
	}{
		"its own, pending": {func(t *testing.T, s *settleReview) string {
			oweWake(t, s.rec.InstancePath, s.rec.SessionID)
			return s.rec.SessionID
		}, "niwa stopped it and still owes it a wake"},
		"its own, given up": {func(t *testing.T, s *settleReview) string {
			dropWake(t, s.rec.InstancePath, s.rec.SessionID)
			return s.rec.SessionID
		}, "gave up on waking it"},
		// Its transcript is under a folder's name and gives no folder.
		"another session's, for work niwa can't place": {func(t *testing.T, s *settleReview) string {
			oweWake(t, filepath.Join(s.rec.InstancePath, "sub"), other)
			return other
		}, "which instance it worked in can't be told"},
		"another session's, with no transcript": {func(t *testing.T, s *settleReview) string {
			dir := filepath.Join(s.root, "ws+other")
			oweWake(t, dir, other)
			if err := os.Remove(transcriptIn(s, dir, other)); err != nil {
				t.Fatal(err)
			}
			return other
		}, "Claude Code's folder of process records isn't there"},
	} {
		t.Run(name, func(t *testing.T) {
			s := withoutProcessRecords(t)
			session := tc.owe(t, s)
			reason := s.assertRecordKept(t, clidoc.DiscardStepChecks, tc.word).Reason
			for _, want := range []string{"session " + session, "Claude Code's folder " + s.sessionsDir() + " is missing", lookForRecords} {
				if !strings.Contains(reason, want) {
					t.Errorf("the reason doesn't say %q: %s", want, reason)
				}
			}
			for _, not := range []string{endTheHold, "resume the session", "move the directory", "put it back", "--force"} {
				if strings.Contains(reason, not) {
					t.Errorf("the reason says %q: %s", not, reason)
				}
			}

			// Any session of Claude Code's makes the folder.
			if err := os.Mkdir(s.sessionsDir(), 0o700); err != nil {
				t.Fatal(err)
			}
			openedBy(t, "held", s.jobsDir, "beef1234-0000-4000-8000-000000000004")
			s.assertDiscarded(t, s.rec)
			st, err := observe.ReadUnstickState(enginebase.HomeDir(), session)
			if err != nil || st.PendingWake == nil && st.DroppedWake == nil {
				t.Errorf("the wake is no longer recorded: %+v, %v", st, err)
			}
		})
	}
}

// A job entry keeps the record of such a review too, with Claude Code's folder of
// process records there or not, and while it does the record isn't as harmless as
// without one. The wake is named first, so nobody removes the session unaware of it.
func TestOpenElsewhere_DiscardNamesTheJobEntryBesideAWake(t *testing.T) {
	s := withoutProcessRecords(t)
	oweWake(t, s.rec.InstancePath, s.rec.SessionID)
	writeJobStateFile(t, s.jobsDir, s.rec.ShortID, s.rec.SessionID, s.rec.InstancePath, map[string]any{"state": "stopped"})
	entry := filepath.Join(s.jobsDir, s.rec.ShortID)

	reason := s.assertRecordKept(t, clidoc.DiscardStepChecks, "still owes it a wake").Reason
	owed, remove := strings.Index(reason, "still owes it a wake"), strings.Index(reason, "remove session "+s.rec.SessionID+" in Claude Code's agent view only once its work is over")
	if remove < owed || !strings.Contains(reason, "it still has the job entry "+entry) {
		t.Errorf("the reason doesn't name the job entry after the wake: %s", reason)
	}
	for _, not := range []string{"each watch pass names it", "it holds up no other review", "process records", s.sessionsDir(), lookForRecords, endTheHold} {
		if strings.Contains(reason, not) {
			t.Errorf("the reason says %q: %s", not, reason)
		}
	}

	// The session removed there, the record waits for the folder alone.
	if err := os.RemoveAll(entry); err != nil {
		t.Fatal(err)
	}
	s.assertRecordKept(t, clidoc.DiscardStepChecks, lookForRecords)
	if err := os.Mkdir(s.sessionsDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	s.assertDiscarded(t, s.rec)
	if st, err := observe.ReadUnstickState(enginebase.HomeDir(), s.rec.SessionID); err != nil || st.PendingWake == nil {
		t.Errorf("the wake is no longer recorded: %+v, %v", st, err)
	}
}

// Where a program holds the review, its hold is what there is to end, whether a
// wake is owed as well or not.
func TestOpenElsewhere_DiscardSaysHowAHoldOfAGoneReviewEnds(t *testing.T) {
	for name, owed := range map[string]bool{"held": false, "held, and owed a wake": true} {
		t.Run(name, func(t *testing.T) {
			s := withoutProcessRecords(t)
			if owed {
				oweWake(t, s.rec.InstancePath, s.rec.SessionID)
			}
			holdSession(t, s.root, s.rec.InstancePath, s.rec.SessionID)
			if h, err := launchreg.ReadHolder(s.root, s.rec.SessionID); err != nil || !h.Holds() {
				t.Fatalf("no hold: %+v, %v", h, err)
			}
			res, _, code := s.discardJSON(t, s.rec.Handle)
			if code != 1 || res.Outcome != clidoc.WatchKept || !recordThere(s.root, s.rec.Handle) {
				t.Fatalf("exit %d, %+v; want its record kept", code, res)
			}
			if !strings.Contains(res.Reason, endTheHold) || strings.Contains(res.Reason, lookForRecords) {
				t.Errorf("the reason doesn't say how the hold ends, or says how a wake's record goes: %s", res.Reason)
			}
		})
	}
}

func transcriptIn(s *settleReview, dir, session string) string {
	return claudeconfig.TranscriptPath(filepath.Dir(s.jobsDir), dir, session)
}
