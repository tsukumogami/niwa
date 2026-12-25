package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The tests in this file cover niwa stop on a session Claude Code continued
// under a new id: Claude Code lists it and writes its transcript under
// stopRunningSID, while its job state keeps tgtAlpha's id, the one niwa's
// launch record and session mapping name, and names the new id as its resume
// id.

const stopRunningSID = "99999999-8888-4777-8666-555555555555"

// continuedStopFixture is a stop fixture whose tgtAlpha runs under
// stopRunningSID, live and idle until a stop.
func continuedStopFixture(t *testing.T) *stopFixture {
	t.Helper()
	f := newStopFixture(t)
	home := enginebase.HomeDir()
	prev := removalpass.CallerRecordsHome
	removalpass.CallerRecordsHome = func() string { return home }
	t.Cleanup(func() { removalpass.CallerRecordsHome = prev })

	tgtSeed(t, f.root, tgtAlpha)
	m, err := workspace.ReadSessionMapping(f.root, tgtAlpha.sessionID)
	if err != nil {
		t.Fatal(err)
	}
	m.Origin = workspace.MappingOriginDispatch
	if err := workspace.WriteSessionMapping(f.root, m); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(m.InstancePath, 0o755); err != nil {
		t.Fatal(err)
	}
	f.job(t, tgtAlpha.sessionID, f.continuedJob(stopRunningSID, stopJobIdle))
	f.before = []removalpass.ClaudeSessionRow{continuedRow(42)}
	f.after = []removalpass.ClaudeSessionRow{continuedRow(0)}
	return f
}

// continuedJob is tgtAlpha's job state naming running as its resume id.
func (f *stopFixture) continuedJob(running, fields string) string {
	return stopJob(tgtAlpha.sessionID, `,"resumeSessionId":"`+running+`","cwd":"`+filepath.Join(f.root, tgtAlpha.instanceName)+`"`+fields)
}

// continuedRow is the listing row of the continued session: tgtAlpha's short
// id, the running id, and pid.
func continuedRow(pid int) removalpass.ClaudeSessionRow {
	return removalpass.ClaudeSessionRow{ID: tgtAlpha.handle, SessionID: stopRunningSID, PID: pid}
}

// transcript writes the transcript of the session sessionID in tgtAlpha's
// instance.
func (f *stopFixture) transcript(t *testing.T, sessionID, lines string) {
	t.Helper()
	p := sessionattach.TranscriptPath(enginebase.HomeDir(), filepath.Join(f.root, tgtAlpha.instanceName), sessionID)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
}

// openCall is a transcript whose last turn leaves the call id unanswered.
func openCall(id string) string {
	return tLine(map[string]any{
		"type": "assistant", "timestamp": time.Now().UTC().Format(time.RFC3339Nano),
		"message": map[string]any{"role": "assistant", "content": []any{
			map[string]any{"type": "tool_use", "id": id, "name": "Bash", "input": map[string]any{"command": "make"}},
		}},
	}) + "\n"
}

// assertNoStopNote checks the session has no note under either id.
func (f *stopFixture) assertNoStopNote(t *testing.T) {
	t.Helper()
	for _, id := range []string{tgtAlpha.sessionID, stopRunningSID} {
		if n, err := workspace.ReadStopNote(f.root, id); err == nil {
			t.Errorf("a stop note is there under %s: %+v", id, n)
		}
	}
}

// A continued session is stopped by any identifier niwa records for it. Its
// note is under the recorded id, and names the call the running id's
// transcript leaves open.
func TestStopContinuedSession(t *testing.T) {
	for _, target := range []string{tgtAlpha.handle, tgtAlpha.sessionID, tgtAlpha.instanceName} {
		t.Run(target, func(t *testing.T) {
			f := continuedStopFixture(t)
			f.transcript(t, tgtAlpha.sessionID, openCall("toolu_recorded"))
			f.transcript(t, stopRunningSID, openCall("toolu_running"))

			out, err := f.run(t, "--json", target)
			if err != nil {
				t.Fatalf("stop: %v", err)
			}
			doc := decodeStopDoc(t, out)
			if doc.PriorState != stopPriorIdle || !doc.StopIssued {
				t.Errorf("prior_state %q stop_issued %v, want idle true", doc.PriorState, doc.StopIssued)
			}
			if got := doc.Session["session_id"]; got != tgtAlpha.sessionID {
				t.Errorf("the document names session %v, want the recorded id %s", got, tgtAlpha.sessionID)
			}
			if !slices.Equal(f.stops, []string{tgtAlpha.handle}) {
				t.Errorf("claude stop ran for %v, want %s once", f.stops, tgtAlpha.handle)
			}
			note, err := workspace.ReadStopNote(f.root, tgtAlpha.sessionID)
			if err != nil {
				t.Fatalf("no stop note under the recorded id: %v", err)
			}
			if data, _ := json.Marshal(note); !strings.Contains(string(data), "toolu_running") || strings.Contains(string(data), "toolu_recorded") {
				t.Errorf("the note is %s, want it to name the running id's open call alone", data)
			}
			if _, err := workspace.ReadStopNote(f.root, stopRunningSID); err == nil {
				t.Error("a stop note is there under the running id")
			}
		})
	}
}

// A continued session that is already down gets its note, and no stop.
func TestStopContinuedSessionAlreadyDown(t *testing.T) {
	f := continuedStopFixture(t)
	f.before = f.after

	out, err := f.run(t, "--json", tgtAlpha.handle)
	if err != nil {
		t.Fatalf("stop: %v", err)
	}
	if doc := decodeStopDoc(t, out); doc.PriorState != stopPriorStopped || doc.StopIssued {
		t.Errorf("prior_state %q stop_issued %v, want stopped false", doc.PriorState, doc.StopIssued)
	}
	if len(f.stops) != 0 {
		t.Errorf("claude stop ran for %v", f.stops)
	}
	if _, err := workspace.ReadStopNote(f.root, tgtAlpha.sessionID); err != nil {
		t.Errorf("no stop note under the recorded id: %v", err)
	}
}

// The stop counts once the row under the running id has settled.
func TestStopContinuedSessionWaitsForTheRunningRow(t *testing.T) {
	t.Run("settles later", func(t *testing.T) {
		f := continuedStopFixture(t)
		polls := 0
		removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) {
			if !f.stopped {
				return f.before, nil
			}
			if polls++; polls < 3 {
				return f.before, nil
			}
			return f.after, nil
		}
		if _, err := f.run(t, tgtAlpha.handle); err != nil {
			t.Fatalf("stop: %v", err)
		}
		if polls < 3 {
			t.Errorf("stop returned after %d listings, before the running row settled", polls)
		}
	})
	t.Run("never settles", func(t *testing.T) {
		f := continuedStopFixture(t)
		f.after = f.before
		retaskSettleBound = 20 * time.Millisecond
		_, err := f.run(t, tgtAlpha.handle)
		if wr := tgtRefusal(t, err); wr.State != retaskSettleTimeout {
			t.Errorf("refused %q, want %s", wr.State, retaskSettleTimeout)
		}
		if _, err := workspace.ReadStopNote(f.root, tgtAlpha.sessionID); err != nil {
			t.Errorf("a stop that ran out of time left no note: %v", err)
		}
	})
	t.Run("comes back under another short id", func(t *testing.T) {
		f := continuedStopFixture(t)
		moved := continuedRow(42)
		moved.ID = "12121212"
		f.after = []removalpass.ClaudeSessionRow{moved}
		_, err := f.run(t, tgtAlpha.handle)
		if wr := tgtRefusal(t, err); wr.State != retaskStateUnknown {
			t.Errorf("refused %q, want %s", wr.State, retaskStateUnknown)
		}
	})
}

// A row niwa can't tie to the recorded session with certainty is another
// session's: stop refuses as it always did, and leaves no trace.
func TestStopContinuedSessionNotTied(t *testing.T) {
	const want = "Claude Code lists short id aaaaaaaa for another session, so a stop by that short id could stop that one"
	const other = "77777777-0000-4000-8000-000000000007"
	jobPath := func(f *stopFixture) string {
		return filepath.Join(f.jobs, tgtAlpha.sessionID[:8], "state.json")
	}
	cases := []struct {
		name  string
		setup func(t *testing.T, f *stopFixture)
	}{
		{"the record names no other id", func(t *testing.T, f *stopFixture) {
			f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobIdle))
		}},
		{"the record names an id that isn't the listed one", func(t *testing.T, f *stopFixture) {
			f.job(t, tgtAlpha.sessionID, f.continuedJob(other, stopJobIdle))
		}},
		{"two records name the running id", func(t *testing.T, f *stopFixture) {
			f.job(t, other, `{"sessionId":"`+other+`","resumeSessionId":"`+stopRunningSID+`","cwd":"`+filepath.Join(f.root, tgtAlpha.instanceName)+`"}`)
		}},
		{"the record ran outside the instance", func(t *testing.T, f *stopFixture) {
			f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, `,"resumeSessionId":"`+stopRunningSID+`","cwd":"/elsewhere"`+stopJobIdle))
		}},
		{"the mapping isn't one dispatch wrote", func(t *testing.T, f *stopFixture) {
			tgtSeed(t, f.root, tgtAlpha)
		}},
		{"the record can't be read", func(t *testing.T, f *stopFixture) {
			if err := os.WriteFile(jobPath(f), []byte("{not json"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"another session shares the short id", func(t *testing.T, f *stopFixture) {
			f.before = append(f.before, removalpass.ClaudeSessionRow{ID: tgtAlpha.handle, SessionID: other, PID: 43})
		}},
		{"the recorded id is listed beside the running one", func(t *testing.T, f *stopFixture) {
			f.before = append(f.before, stopLiveRow(tgtAlpha))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := continuedStopFixture(t)
			tc.setup(t, f)
			_, err := f.run(t, tgtAlpha.handle)
			wr := tgtRefusal(t, err)
			if wr.State != stopShortIDShared || !strings.Contains(err.Error(), want) {
				t.Errorf("refused %q with %q, want %s with %q", wr.State, err, stopShortIDShared, want)
			}
			if len(f.stops) != 0 {
				t.Errorf("claude stop ran for %v", f.stops)
			}
			f.assertNoStopNote(t)
		})
	}
}

// A record left over from an earlier resume names another id while Claude
// Code lists the session under the recorded one. Stop acts on what is listed.
func TestStopFollowsTheListingOverALeftoverRecord(t *testing.T) {
	f := continuedStopFixture(t)
	f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
	f.after = []removalpass.ClaudeSessionRow{stopDoneRow(tgtAlpha)}
	if _, err := f.run(t, tgtAlpha.handle); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if !slices.Equal(f.stops, []string{tgtAlpha.handle}) {
		t.Errorf("claude stop ran for %v, want %s once", f.stops, tgtAlpha.handle)
	}
}

// A hold is kept under the id the session ran under when it was set, so a
// continued session's may be under either. Stop reports it, and the id its
// text names lifts it.
func TestStopContinuedSessionReportsItsHold(t *testing.T) {
	cases := []struct {
		name string
		ids  []string
	}{
		{"set before the id changed", []string{tgtAlpha.sessionID}},
		{"kept under the running id", []string{stopRunningSID}},
		{"one under each", []string{tgtAlpha.sessionID, stopRunningSID}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := continuedStopFixture(t)
			for _, id := range tc.ids {
				if _, err := workspace.WriteHold(f.root, id, "waiting on a person"); err != nil {
					t.Fatal(err)
				}
			}
			doc, err := f.run(t, "--json", tgtAlpha.handle)
			if err != nil {
				t.Fatalf("stop: %v", err)
			}
			var held struct {
				Session clidoc.Session `json:"session"`
			}
			if err := json.Unmarshal([]byte(doc), &held); err != nil {
				t.Fatal(err)
			}
			if h := held.Session.HeldForPerson; h == nil || h.Reason != "waiting on a person" {
				t.Errorf("the document's hold is %+v, want the hold's reason", h)
			}

			out, err := f.run(t, tgtAlpha.handle)
			if err != nil {
				t.Fatalf("stop: %v", err)
			}
			lift := regexp.MustCompile(`niwa wait clear --session ([0-9a-f-]+)`).FindAllStringSubmatch(out, -1)
			if len(lift) != len(tc.ids) {
				t.Fatalf("stop names %d commands that lift a hold, want %d:\n%s", len(lift), len(tc.ids), out)
			}
			for _, m := range lift {
				if _, err := runWait(t, "clear", "--session", m[1], "--workspace", f.root); err != nil {
					t.Fatalf("niwa wait clear --session %s: %v", m[1], err)
				}
			}
			for _, id := range tc.ids {
				if _, err := workspace.ReadHold(f.root, id); err == nil {
					t.Errorf("the hold under %s is still there after the command stop named", id)
				}
			}
		})
	}
}

// The activity checkpoint is saved beside the running id's ledger entries,
// from its transcript, as retask saves it.
func TestStopContinuedSessionSavesTheCheckpointUnderTheRunningID(t *testing.T) {
	f := continuedStopFixture(t)
	typed := time.Now().UTC().Add(-time.Hour).Truncate(time.Millisecond)
	f.transcript(t, stopRunningSID, labelledTurn(typed.Add(-time.Hour), "human")+labelledTurn(typed, "human"))
	if _, err := f.run(t, tgtAlpha.handle); err != nil {
		t.Fatalf("stop: %v", err)
	}
	st, err := workspace.ReadSessionState(f.root, stopRunningSID)
	if err != nil {
		t.Fatalf("no session state under the running id: %v", err)
	}
	if st.Checkpoint == nil || st.Checkpoint.LastPersonAt == nil || !st.Checkpoint.LastPersonAt.Equal(typed) {
		t.Errorf("the checkpoint is %+v, want the person's turn", st.Checkpoint)
	}
	if _, err := workspace.ReadSessionState(f.root, tgtAlpha.sessionID); err == nil {
		t.Error("a session state was written under the recorded id")
	}
}
