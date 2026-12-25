package cli

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/wake"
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

// unlabelledOpenings are the entries with no label that can open a transcript,
// written at at. None is a person's activity itself.
func unlabelledOpenings(at time.Time) map[string]string {
	commands := typedCommands(at)
	return map[string]string{
		"a user entry":           commands["a user entry"],
		"a local command entry":  commands["a local command entry"],
		"a prompt with no label": fmt.Sprintf(`{"type":"user","isSidechain":false,"timestamp":%q,"message":{"role":"user","content":"hello"}}`+"\n", at.UTC().Format(time.RFC3339Nano)),
	}
}

// caveatAt is an entry Claude Code marks as its own, written at at.
func caveatAt(at time.Time) string {
	return fmt.Sprintf(`{"type":"user","isSidechain":false,"isMeta":true,"timestamp":%q,"message":{"role":"user","content":"<local-command-caveat>x</local-command-caveat>"}}`+"\n",
		at.UTC().Format(time.RFC3339Nano))
}

func humanTurnAt(at time.Time) string {
	return transcriptTurn(at.UTC().Format(time.RFC3339Nano), "human", "hi")
}

// A person's first message holds the wake for the quiet period, and starts the
// wake count again, when an entry with no label opened the transcript.
func TestWakeHeldForTheFirstMessageAfterAnUnlabelledOpening(t *testing.T) {
	opened := wakeTestNow.Add(-5 * time.Hour)
	at := wakeTestNow.Add(-10 * time.Minute)
	end := at.Add(wakeQuietPeriod)
	for form, opening := range unlabelledOpenings(opened) {
		t.Run(form, func(t *testing.T) {
			s := newStopNoteSession(t)
			s.writeRaw(t, opening+transcriptReply(opened.Add(time.Minute))+humanTurnAt(at))
			if reason, until := s.wakeAt(t, wakeTestNow); reason != wakeReasonQuietPeriod || !until.Equal(end) {
				t.Errorf("reason %q until %v, want %q until %v: there's no 15-minute quiet period after a person's first message",
					reason, until, wakeReasonQuietPeriod, end)
			}
			if reason, _ := s.wakeAt(t, end); reason != "" {
				t.Errorf("at the end of the period the wake is refused %q", reason)
			}

			w, home := wakeTestRun(t)
			w.now = func() time.Time { return end }
			w.person = wakePersonTurnOf
			since := wakeTestNow.Add(-2 * time.Hour)
			writeTestRecord(t, home, wake.Record{WaitID: "w-000000000000", State: wake.StateDelivered, Wakes: 3, WakesSince: &since})
			if err := w.preStop(t.Context(), s.snapshot()); err != nil {
				t.Fatalf("preStop = %v, want it to pass", err)
			}
			if w.count.wakes != 0 || w.count.since == nil || !w.count.since.Equal(at) {
				t.Errorf("count = %+v, want 0 since the message at %v", w.count, at)
			}
		})
	}
	t.Run("a dispatch prompt after a caveat", func(t *testing.T) {
		s := newStopNoteSession(t)
		s.writeRaw(t, caveatAt(at.Add(-time.Second))+humanTurnAt(at))
		if reason, _ := s.wakeAt(t, wakeTestNow); reason != "" {
			t.Errorf("the wake is refused %q after a dispatch prompt alone", reason)
		}
	})
}

// It keeps the session from removal for its window too.
func TestRemovalKeepsForTheFirstMessageAfterAnUnlabelledOpening(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	opened, at := now.Add(-5*time.Hour), now.Add(-time.Hour)
	keepsAt := func(t *testing.T, transcript string, times ...time.Time) (keeps [][]removal.Check) {
		t.Helper()
		f := newMarkedPass(t, 0, true)
		s := hiddenSession{f.root, passSessionID, sessionattach.TranscriptPath(f.home, f.inst, passSessionID)}
		s.write(t, transcript, now)
		for _, when := range times {
			facts, read := removalpass.UnitSessionFacts(context.Background(), f.root, f.inst, f.jobsDir, when, io.Discard)
			if !read || len(facts) != 1 {
				t.Fatalf("facts = %+v, read %v", facts, read)
			}
			keeps = append(keeps, removal.SessionKeeps(facts, when))
		}
		return keeps
	}
	review := at.Add(removal.ActivityWindow)
	for form, opening := range unlabelledOpenings(opened) {
		t.Run(form, func(t *testing.T) {
			keeps := keepsAt(t, opening+transcriptReply(opened.Add(time.Minute))+humanTurnAt(at), now, review.Add(time.Second))
			if len(keeps[0]) != 1 || !keeps[0][0].Review.Equal(review) || keeps[0][0].Due {
				t.Errorf("keeps = %+v, want one until %v: the message gives no reason to keep the session for 72 hours", keeps[0], review)
			}
			if len(keeps[1]) != 0 {
				t.Errorf("past the window keeps = %+v, want none", keeps[1])
			}
		})
	}
	t.Run("a dispatch prompt after a caveat", func(t *testing.T) {
		if keeps := keepsAt(t, caveatAt(at.Add(-time.Second))+humanTurnAt(at), now); len(keeps[0]) != 0 {
			t.Errorf("keeps = %+v after a dispatch prompt alone, want none", keeps[0])
		}
	})
}

// And the session watcher reads it as a person's activity, for a dialog and
// for a stopped session.
func TestWatcherReadsTheFirstMessageAfterAnUnlabelledOpening(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	opened, at := now.Add(-5*time.Hour), now.Add(-10*time.Minute)
	transcripts := map[string]struct {
		body string
		want time.Time
	}{"a dispatch prompt after a caveat": {caveatAt(at.Add(-time.Second)) + humanTurnAt(at), time.Time{}}}
	for form, opening := range unlabelledOpenings(opened) {
		transcripts[form] = struct {
			body string
			want time.Time
		}{opening + transcriptReply(opened.Add(time.Minute)) + humanTurnAt(at), at}
	}
	for form, tc := range transcripts {
		t.Run(form, func(t *testing.T) {
			f := newModeFixture(t, "auto")
			setConfigDir(t, false)
			f.writeTranscript(t, tc.body)
			m := observe.Marker{SessionID: modeTestSession, WorkspaceRoot: f.root, Instance: filepath.Join(f.root, "inst-mode")}
			for which, facts := range map[string]func(observe.Marker, time.Time) observe.SessionFacts{
				"a dialog": observerFacts, "a stop": observerBringBackFacts(nil),
			} {
				if got := facts(m, now).LastPersonActivity; !got.OK || !got.Value.Equal(tc.want) {
					t.Errorf("%s: last person activity = %+v, want %v: the message isn't seen as a person's activity", which, got, tc.want)
				}
			}
		})
	}
}
