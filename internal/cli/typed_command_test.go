package cli

import (
	"context"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// A slash command a person types may be their only recent action in a session.
// The wake holds for the quiet period after it and removal keeps the session
// for its window, in each form Claude Code writes a command in. Every
// transcript here is made up, in a temporary home.

// typedCommands are the forms with no label that says who sent the command,
// each written at at.
func typedCommands(at time.Time) map[string]string {
	ts := at.UTC().Format(time.RFC3339Nano)
	return map[string]string{
		"a user entry":          fmt.Sprintf(`{"type":"user","isSidechain":false,"timestamp":%q,"message":{"role":"user","content":"<command-name>/model</command-name>\n<command-message>model</command-message>\n<command-args></command-args>"}}`+"\n", ts),
		"a local command entry": fmt.Sprintf(`{"type":"system","subtype":"local_command","isSidechain":false,"isMeta":false,"timestamp":%q,"content":"<command-name>/model</command-name>\n<command-message>model</command-message>\n<command-args></command-args>"}`+"\n", ts),
		"a compaction by hand":  fmt.Sprintf(`{"type":"system","subtype":"compact_boundary","isSidechain":false,"timestamp":%q,"content":"Conversation compacted","compactMetadata":{"trigger":"manual"}}`+"\n", ts),
	}
}

// finishedWork is a session's opening turn and the reply to it, at at.
func finishedWork(at time.Time) string {
	return transcriptTurn(at.UTC().Format(time.RFC3339Nano), "human", "go") + transcriptReply(at.Add(time.Minute))
}

func TestWakeHeldForATypedCommand(t *testing.T) {
	at := wakeTestNow.Add(-10 * time.Minute)
	end := at.Add(wakeQuietPeriod)
	for form, command := range typedCommands(at) {
		t.Run(form, func(t *testing.T) {
			s := newStopNoteSession(t)
			s.writeRaw(t, finishedWork(wakeTestNow.Add(-5*time.Hour))+command)
			if reason, until := s.wakeAt(t, wakeTestNow); reason != wakeReasonQuietPeriod || !until.Equal(end) {
				t.Errorf("reason %q until %v, want %q until %v: the wake pass doesn't hold for the quiet period after a typed command",
					reason, until, wakeReasonQuietPeriod, end)
			}
			// The hold ends with the period, by the wake's own clock.
			if reason, _ := s.wakeAt(t, end); reason != "" {
				t.Errorf("at the end of the period the wake is refused %q", reason)
			}
		})
	}
}

func TestRemovalKeepsForATypedCommand(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	at := now.Add(-time.Hour)
	for form, command := range typedCommands(at) {
		t.Run(form, func(t *testing.T) {
			f := newMarkedPass(t, 0, true)
			s := hiddenSession{f.root, passSessionID, sessionattach.TranscriptPath(f.home, f.inst, passSessionID)}
			s.write(t, finishedWork(now.Add(-5*time.Hour))+command, now)
			keepsAt := func(now time.Time) []removal.Check {
				facts, read := removalpass.UnitSessionFacts(context.Background(), f.root, f.inst, f.jobsDir, now, io.Discard)
				if !read || len(facts) != 1 {
					t.Fatalf("facts = %+v, read %v", facts, read)
				}
				return removal.SessionKeeps(facts, now)
			}
			review := at.Add(removal.ActivityWindow)
			if keeps := keepsAt(now); len(keeps) != 1 || !keeps[0].Review.Equal(review) || keeps[0].Due {
				t.Errorf("keeps = %+v, want one until %v: no activity reason to keep the session for 72 hours after a typed command", keeps, review)
			}
			if keeps := keepsAt(review.Add(time.Second)); len(keeps) != 0 {
				t.Errorf("past the window keeps = %+v, want none", keeps)
			}
		})
	}
}
