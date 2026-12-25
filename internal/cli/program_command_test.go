package cli

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// besideNiwasPrompt are transcripts where a command follows a prompt niwa sent
// at sent, and when a person may last have been active in each, zero when only
// niwa was. Each starts with older, finished work.
func besideNiwasPrompt(sent time.Time) map[string]struct {
	lines string
	maybe time.Time
} {
	const form = "a user entry"
	prompt := sent.Add(3 * time.Second)
	command := prompt.Add(10 * time.Second)
	turn := transcriptTurn(prompt.UTC().Format(time.RFC3339Nano), "human", "carry on")
	return map[string]struct {
		lines string
		maybe time.Time
	}{
		"a command after the prompt":               {turn + typedCommands(command)[form], command},
		"the prompt is a command":                  {typedCommands(prompt)[form], time.Time{}},
		"the prompt is a command, and one follows": {typedCommands(prompt)[form] + typedCommands(command)[form], command},
	}
}

func TestWakeTellsNiwasCommandFromAPersons(t *testing.T) {
	sent := wakeTestNow.Add(-10 * time.Minute)
	for name, tc := range besideNiwasPrompt(sent) {
		t.Run(name, func(t *testing.T) {
			s := newStopNoteSession(t)
			hs := hiddenSession{s.root, stopNoteSID, s.transcript}
			hs.write(t, finishedWork(wakeTestNow.Add(-5*time.Hour))+tc.lines, wakeTestNow)
			hs.sent(t, sent)
			reason, until := s.wakeAt(t, wakeTestNow)
			if tc.maybe.IsZero() {
				if reason != "" {
					t.Errorf("refused %q until %v, want the wake to go on", reason, until)
				}
				return
			}
			end := tc.maybe.Add(wakeQuietPeriod)
			if reason != wakeReasonQuietPeriod || !until.Equal(end) {
				t.Errorf("reason %q until %v, want %q until %v", reason, until, wakeReasonQuietPeriod, end)
			}
			if reason, _ := s.wakeAt(t, end); reason != "" {
				t.Errorf("at the end of the period the wake is refused %q", reason)
			}
		})
	}
}

func TestRemovalTellsNiwasCommandFromAPersons(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	sent := now.Add(-time.Hour)
	for name, tc := range besideNiwasPrompt(sent) {
		t.Run(name, func(t *testing.T) {
			f := newMarkedPass(t, 0, true)
			s := hiddenSession{f.root, passSessionID, sessionattach.TranscriptPath(f.home, f.inst, passSessionID)}
			s.write(t, finishedWork(now.Add(-5*time.Hour))+tc.lines, now)
			s.sent(t, sent)
			keepsAt := func(now time.Time) []removal.Check {
				facts, read := removalpass.UnitSessionFacts(context.Background(), f.root, f.inst, f.jobsDir, now, io.Discard)
				if !read || len(facts) != 1 {
					t.Fatalf("facts = %+v, read %v", facts, read)
				}
				return removal.SessionKeeps(facts, now)
			}
			keeps := keepsAt(now)
			if tc.maybe.IsZero() {
				if len(keeps) != 0 {
					t.Errorf("keeps = %+v, want none", keeps)
				}
				return
			}
			review := tc.maybe.Add(removal.ActivityWindow)
			if len(keeps) != 1 || !keeps[0].Review.Equal(review) || keeps[0].Due {
				t.Errorf("keeps = %+v, want one until %v", keeps, review)
			}
			if keeps := keepsAt(review.Add(time.Second)); len(keeps) != 0 {
				t.Errorf("past the window keeps = %+v, want none", keeps)
			}
		})
	}
}
