package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A session whose state file is damaged, or a newer niwa's, isn't woken: the
// wake would write to that file. It is refused before anything is stopped or
// sent, and the file stays as it was. Every file here is made up.

func damagedState(string) string { return `{"schema":"niwa.session-state/v1","mode":` }

func newerState(id string) string {
	return `{"schema":"niwa.session-state/v3","session_id":"` + id + `","mode":{"value":"interactive"}}`
}

// writeStateFile writes data as id's state file and returns its path.
func writeStateFile(t *testing.T, root, id, data string) string {
	t.Helper()
	path, err := workspace.SessionStatePath(root, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// assertStateFile checks that the file at path is data byte for byte, with no
// copy of it set aside.
func assertStateFile(t *testing.T, path, data string) {
	t.Helper()
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, []byte(data)) {
		t.Errorf("the state file reads %q (%v), want it unchanged: %q", after, err, data)
	}
	if _, err := os.Lstat(path + ".unreadable"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the state file was set aside: %v", err)
	}
}

// The wake runs through retask's own core with its real hooks, for a stopped
// session and for a live idle one it would stop. With no file the same session
// is woken, so each state-unknown refusal is the file's doing.
func TestWakeLeavesAnUnusableStateFileAlone(t *testing.T) {
	turnAt := wakeTestNow.Add(-5 * time.Minute)
	opening := transcriptTurn(turnAt.Add(-time.Hour).Format(time.RFC3339Nano), "human", "first task")
	doubtful := opening + transcriptTurn(turnAt.Format(time.RFC3339Nano), "human", "more")
	const done = `{"type":"assistant","uuid":"a-1","message":{"role":"assistant","content":"done"}}`
	afterQuiet := turnAt.Add(wakeQuietPeriod)
	for name, tc := range map[string]struct {
		state      func(id string) string // nil for no file
		transcript string
		now        time.Time
		reason     string // "" when the session is woken
		detail     string
	}{
		"damaged with a doubtful turn, in the quiet period": {damagedState, doubtful, afterQuiet.Add(-time.Second), wakeReasonQuietPeriod, "15 minutes"},
		"damaged with a doubtful turn, after it":            {damagedState, doubtful, afterQuiet, retaskStateUnknown, "is damaged"},
		"damaged with no typed turn":                        {damagedState, opening, wakeTestNow, retaskStateUnknown, "is damaged"},
		"newer with a doubtful turn, in the quiet period":   {newerState, doubtful, afterQuiet.Add(-time.Second), wakeReasonQuietPeriod, "15 minutes"},
		"newer with a doubtful turn, after it":              {newerState, doubtful, afterQuiet, retaskStateUnknown, "is from a newer niwa"},
		"newer with no typed turn":                          {newerState, opening, wakeTestNow, retaskStateUnknown, "is from a newer niwa"},
		"no file":                                           {nil, opening, wakeTestNow, "", ""},
	} {
		for _, live := range []bool{false, true} {
			t.Run(map[bool]string{false: "stopped/", true: "live idle/"}[live]+name, func(t *testing.T) {
				withStopIdleAllowed(t, true, true)
				rf := newRetaskFixture(t, func(_ *retaskFixture, s *retaskSetup) {
					if !live {
						s.Session = &claudestub.Session{Short: s.Session.Short, SessionID: s.Session.SessionID, Cwd: s.Session.Cwd}
					}
				})
				rf.setJobFields(t, map[string]any{"inFlight": map[string]any{"tasks": 0, "queued": 0}})
				rf.writeTranscriptLines(t, tc.transcript+done)
				var path, data string
				if tc.state != nil {
					data = tc.state(resumeTestSessionID)
					path = writeStateFile(t, rf.root, resumeTestSessionID, data)
				}
				w := newWakeRun(rf.home, wakeTarget{Root: rf.root, SessionID: resumeTestSessionID, DispatchID: "d-1", WaitID: wakeTestWait}, nil)
				w.now = func() time.Time { return tc.now }
				w.readSw = func(string) (wake.Switch, error) {
					return wake.Switch{OnAt: stopIdleOnAt, Terms: wake.CurrentTerms, OnBy: wake.OnBy{User: "u", Attribution: attribution.Attribution{Kind: attribution.Person}}}, nil
				}
				w.asks = func(observe.Marker) wake.Answer { return metTimeAnswer(wakeTestWait) }
				res, err := retaskCore(t.Context(), observeView(t, rf), w.caller(metTimeAnswer(wakeTestWait)))
				if tc.reason == "" {
					if err != nil || res.Outcome != retaskDelivered || res.Stopped != live {
						t.Fatalf("core = %+v, %v; want the session woken", res, err)
					}
					return
				}
				var hr *retaskHookRefusal
				if !errors.As(err, &hr) || hr.Reason != tc.reason || res.Outcome != retaskRefused || res.Stopped {
					t.Fatalf("core = %+v, %v; want refused %s with nothing stopped", res, err, tc.reason)
				}
				if !strings.Contains(hr.Detail, tc.detail) || tc.reason == retaskStateUnknown && !strings.Contains(hr.Detail, path) {
					t.Errorf("detail = %q, want it to hold %q and name %s", hr.Detail, tc.detail, path)
				}
				rf.assertNoAction(t)
				assertStateFile(t, path, data)
			})
		}
	}
}

// The pass's line names the file and says what is wrong with it, on every
// pass; the log has the word once.
func TestWakePassNamesTheUnusableStateFile(t *testing.T) {
	for want, state := range map[string]func(string) string{"is damaged": damagedState, "is from a newer niwa": newerState} {
		t.Run(want, func(t *testing.T) {
			f := newWakePassFixture(t)
			f.turnOn(t)
			data := state(answerTestSession)
			path := writeStateFile(t, f.root, answerTestSession, data)
			for range 2 {
				out := f.run(t)
				if !strings.Contains(out, retaskStateUnknown+": the session's state file "+path+" "+want) {
					t.Errorf("the pass printed %q, want it to name %s and say it %s", out, path, want)
				}
			}
			if got := logEvents(t, f.home); len(got) != 1 || got[0] != wake.EventRefused+":"+retaskStateUnknown {
				t.Errorf("log = %v, want one refused line", got)
			}
			assertStateFile(t, path, data)
		})
	}
}

// A file damaged after the first check, or replaced by a newer niwa's, is
// caught by the read right before a live session's stop.
func TestWakeFinalReadChecksTheStateFile(t *testing.T) {
	for name, state := range map[string]func(string) string{"damaged": damagedState, "newer": newerState} {
		t.Run(name, func(t *testing.T) {
			s := newStopNoteSession(t)
			snap := idleSnapshot(true)
			snap.View = s.snapshot().View
			w, home := stopIdleRun(t)
			if err := w.preStop(t.Context(), snap); err != nil {
				t.Fatalf("preStop = %v, want nil", err)
			}
			data := state(stopNoteSID)
			path := writeStateFile(t, s.root, stopNoteSID, data)
			if got := hookReason(t, w.preStopFinal(t.Context(), snap)); got != retaskStateUnknown {
				t.Errorf("reason = %q, want %q", got, retaskStateUnknown)
			}
			assertStateFile(t, path, data)
			assertNoRecord(t, home)
		})
	}
}

// With an id no state file can be named for, the wake is refused here, not at
// the ledger write after the stop.
func TestStateFileThatCannotBeNamedIsRefused(t *testing.T) {
	s := workerSnapshot{View: workerView{Root: t.TempDir(), SessionID: "../not-an-id"}}
	if got := hookReason(t, stateFileUsable(s)); got != retaskStateUnknown {
		t.Errorf("reason = %q, want %q", got, retaskStateUnknown)
	}
}

// The refusal isn't read as a busy session's: nothing records it kept up.
func TestStateFileRefusalIsNotHeldKeptUp(t *testing.T) {
	s := newStopNoteSession(t)
	writeStateFile(t, s.root, stopNoteSID, damagedState(stopNoteSID))
	w, home := wakeTestRun(t)
	if got := hookReason(t, w.preStop(t.Context(), s.snapshot())); got != retaskStateUnknown {
		t.Fatalf("reason = %q, want %q", got, retaskStateUnknown)
	}
	stubKeptUp(t, true)
	stubFreeLock(t)
	if got := w.settleKeptUp(t.Context(), s.snapshot().View, retaskStateUnknown); got != "" {
		t.Errorf("held %q, want the refusal to stand", got)
	}
	assertNoRecord(t, home)
}

// The switch comes first: with it off the wake is held switch-off, whatever
// the file.
func TestSwitchOffComesBeforeTheStateFile(t *testing.T) {
	s := newStopNoteSession(t)
	writeStateFile(t, s.root, stopNoteSID, damagedState(stopNoteSID))
	w, _ := wakeTestRun(t)
	w.readSw = func(string) (wake.Switch, error) { return wake.Switch{}, os.ErrNotExist }
	if got := hookReason(t, w.preStop(t.Context(), s.snapshot())); got != wakeReasonSwitchOff {
		t.Errorf("reason = %q, want %q", got, wakeReasonSwitchOff)
	}
}
