package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Claude Code can briefly list a waking session under another session id, as
// seen on 2.1.358 (niwa#1929). These tests cover a wake listed that way.

// callsAfterWake returns the stub's calls after its one wake.
func (rf *retaskFixture) callsAfterWake(t *testing.T) [][]string {
	t.Helper()
	calls := rf.stubCalls(t)
	if _, _, wakes := actionCount(calls); wakes != 1 {
		t.Fatalf("stub log holds %d wakes, want 1:\n%s", wakes, claudestub.Quote(calls))
	}
	at := slices.IndexFunc(calls, func(c []string) bool { return claudestub.HasPrefix(c, "--bg") })
	return calls[at+1:]
}

// addCopyAtListing adds a running session under another short id to the
// instance just before the nth listing after the wake.
func addCopyAtListing(t *testing.T, rf *retaskFixture, n int) {
	t.Helper()
	list := removalpass.ListClaudeSessionsFunc
	seen := 0
	removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		if claudestub.Count(rf.stubCalls(t), "--bg") > 0 {
			if seen++; seen == n {
				addStray(t, rf, rf.instancePath())
			}
		}
		return list(ctx)
	}
	t.Cleanup(func() { removalpass.ListClaudeSessionsFunc = list })
}

func TestRetaskWakeListedUnderAnotherID(t *testing.T) {
	for _, w := range []struct {
		name string
		mod  func(*retaskFixture, *retaskSetup)
	}{
		{"stopped", stoppedInPlace},
		{"live idle", nil},
		{"failed job", failedWorker},
	} {
		for _, listings := range []string{"1", "4"} {
			t.Run(w.name+", "+listings+" listings", func(t *testing.T) {
				rf := newRetaskFixture(t, w.mod)
				claudeSessionsDir(t)
				rf.writeStopNote(t, workspace.StopNote{SessionID: resumeTestSessionID, PendingCallIDs: []string{}, PriorClass: stopPriorBusy})
				setKnob(t, rf, "WAKE_OTHER_ID", listings)
				if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
					t.Fatalf("retask: %v\nstderr:\n%s", err, stderr)
				}
				after := rf.callsAfterWake(t)
				if stops, rms, _ := actionCount(after); stops != 0 || rms != 0 {
					t.Errorf("%d stops and %d removals after the wake, want none:\n%s", stops, rms, claudestub.Quote(after))
				}
				if listed, running := rf.rowRunning(t, resumeTestSessionID); !listed || !running {
					t.Errorf("the worker is listed=%v running=%v, want running", listed, running)
				}
				if _, err := os.Stat(rf.stopNoteFile(resumeTestSessionID)); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("the stop note is still there after a delivered wake (%v)", err)
				}
				rf.assertStoresUnchanged(t)
			})
		}

		t.Run(w.name+", saved options drift", func(t *testing.T) {
			rf := newRetaskFixture(t, w.mod)
			claudeSessionsDir(t)
			drifted := recordRespawn(rf.rec)
			drifted[slices.Index(drifted, "--permission-mode")+1] = "plan"
			data, err := json.Marshal(drifted)
			if err != nil {
				t.Fatal(err)
			}
			setKnob(t, rf, "WAKE_RESPAWN", string(data))
			setKnob(t, rf, "WAKE_OTHER_ID", "2")
			_, _, err = rf.run(t, resumeTestInstance, retaskTestPrompt)
			assertRefusal(t, err, resumeTestInstance, retaskWokeWithDrift)
			after := rf.callsAfterWake(t)
			if stops, rms, _ := actionCount(after); stops != 1 || rms != 0 {
				t.Errorf("%d stops and %d removals after the wake, want the drift's one stop:\n%s", stops, rms, claudestub.Quote(after))
			}
		})
	}
}

// TestRetaskWakeKeepsAnotherID: the other id still stands when the bound
// passes, so it is a copy retask leaves alone.
func TestRetaskWakeKeepsAnotherID(t *testing.T) {
	rf := newRetaskFixture(t, stoppedInPlace)
	shortenRetaskBounds(t, 5*time.Second, 300*time.Millisecond)
	setKnob(t, rf, "WAKE_OTHER_ID", "100000")
	_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
	msg := assertRefusal(t, err, resumeTestInstance, retaskCopyLeft)
	for _, w := range []string{claudestub.TemporaryID(retaskTestShort), "the worker's own short id " + retaskTestShort} {
		if !strings.Contains(msg, w) {
			t.Errorf("refusal lacks %q: %s", w, msg)
		}
	}
	after := rf.callsAfterWake(t)
	if stops, rms, _ := actionCount(after); stops != 0 || rms != 0 {
		t.Errorf("%d stops and %d removals after the wake, want none:\n%s", stops, rms, claudestub.Quote(after))
	}
	if n := claudestub.Count(after, "agents"); n < 2 {
		t.Errorf("retask listed %d times after the wake, want it to look again before calling it a copy", n)
	}
}

// TestRetaskWakeUnderAnotherIDBesideACopy: a copy under another short id is
// found and removed, whether it shows beside the temporary id or once the
// worker's own id is back, and nothing acts on the worker's short id.
func TestRetaskWakeUnderAnotherIDBesideACopy(t *testing.T) {
	for _, c := range []struct {
		name      string
		listings  string
		copyAt    int
		wantState string
	}{
		{"beside the temporary id", "3", 2, retaskCopyLeft},
		{"beside the worker's own id again", "1", 2, retaskCopyStarted},
	} {
		t.Run(c.name, func(t *testing.T) {
			rf := newRetaskFixture(t, stoppedInPlace)
			setKnob(t, rf, "WAKE_OTHER_ID", c.listings)
			addCopyAtListing(t, rf, c.copyAt)
			_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
			assertRefusal(t, err, resumeTestInstance, c.wantState)
			after := rf.callsAfterWake(t)
			if stops, rms, _ := actionCount(after); stops != 1 || rms != 1 ||
				claudestub.Count(after, "stop", "22222222") != 1 || claudestub.Count(after, "rm", "22222222") != 1 {
				t.Errorf("after the wake, want one stop and one removal, both of the copy:\n%s", claudestub.Quote(after))
			}
			if got, _ := rf.stub.JobEntries(); !slices.Equal(got, []string{retaskTestShort}) {
				t.Errorf("job entries %q, want the worker's alone", got)
			}
		})
	}
}

// TestRetaskVerifyAnotherIDUnderOwnShort covers verify's own answers.
func TestRetaskVerifyAnotherIDUnderOwnShort(t *testing.T) {
	inst := canonicalTempDir(t)
	v := workerView{SessionID: resumeTestSessionID, ShortID: retaskTestShort, InstancePath: inst}
	own := removalpass.ClaudeSessionRow{ID: retaskTestShort, SessionID: resumeTestSessionID, Cwd: inst, PID: 4242, Status: "idle"}
	other := own
	other.SessionID = claudestub.TemporaryID(retaskTestShort)
	cp := removalpass.ClaudeSessionRow{ID: "22222222", SessionID: retaskTestOtherSID, Cwd: inst, PID: 1, Status: "idle"}
	type answer struct {
		rows   []removalpass.ClaudeSessionRow
		err    error
		cancel bool
	}
	shows := func(rows ...removalpass.ClaudeSessionRow) answer { return answer{rows: rows} }
	failed := answer{err: errors.New("no listing")}

	for _, c := range []struct {
		name    string
		bound   time.Duration
		answers []answer // the last one repeats
		state   string
		copies  []removalpass.ClaudeSessionRow
		calls   int // 0 is any number
	}{
		{"own id back", 10 * time.Second, []answer{shows(other), shows(other), shows(own)}, "", nil, 3},
		{"both ids listed, then the own one alone", 10 * time.Second, []answer{shows(own, other), shows(own)}, "", nil, 2},
		{"other id gone and no row left", 10 * time.Second, []answer{shows(other), shows()}, retaskWakeUnconfirmed, nil, 2},
		{"other id stands past the bound", 50 * time.Millisecond, []answer{shows(other)}, retaskCopyStarted, []removalpass.ClaudeSessionRow{other}, 0},
		{"a copy beside it, at once", 10 * time.Second, []answer{shows(other, cp)}, retaskCopyStarted, []removalpass.ClaudeSessionRow{other, cp}, 1},
		{"a copy beside the own id again", 10 * time.Second, []answer{shows(other), shows(own, cp)}, retaskCopyStarted, []removalpass.ClaudeSessionRow{cp}, 2},
		{"a failed read between", 10 * time.Second, []answer{shows(other), failed, shows(own)}, "", nil, 3},
		{"reads fail up to the bound", 50 * time.Millisecond, []answer{shows(other), failed}, retaskCopyStarted, []removalpass.ClaudeSessionRow{other}, 0},
		{"no read succeeds", 50 * time.Millisecond, []answer{failed}, retaskWakeUnconfirmed, nil, 0},
		{"cancelled while it stands", 10 * time.Second, []answer{{rows: shows(other).rows, cancel: true}}, retaskWakeUnconfirmed, nil, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			shortenRetaskBounds(t, time.Second, c.bound)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls := 0
			prev := removalpass.ListClaudeSessionsFunc
			t.Cleanup(func() { removalpass.ListClaudeSessionsFunc = prev })
			removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) {
				a := c.answers[min(calls, len(c.answers)-1)]
				calls++
				if a.cancel {
					cancel()
				}
				return a.rows, a.err
			}
			r := &retaskRun{ctx: ctx, v: v}
			state, copies := r.verify(map[string]bool{resumeTestSessionID: true})
			if state != c.state || !slices.Equal(copies, c.copies) {
				t.Errorf("verify = %q %+v, want %q %+v", state, copies, c.state, c.copies)
			}
			if c.calls != 0 && calls != c.calls {
				t.Errorf("verify listed %d times, want %d", calls, c.calls)
			}
		})
	}
}

// TestTwoRetasksAtOnce: two retasks of different workers in one workspace
// check their wakes at the same time, each while Claude Code lists its worker
// under another session id, and both deliver their own prompt.
func TestTwoRetasksAtOnce(t *testing.T) {
	const (
		secondSID        = "33333333-2222-4333-8444-555555555555"
		secondShort      = "33333333"
		secondInstance   = "rs+work-89abcdef"
		secondDispatchID = "1b1c2d3e-4f50-4a6b-8c7d-8e9fa0b1c2d3"
	)
	rf := newRetaskFixture(t, stoppedInPlace)

	// The second worker, stopped in its own instance.
	rec, m := rf.rec, rf.mapping
	inst := filepath.Join(rf.root, secondInstance)
	rec.DispatchID, rec.SessionID, rec.InstanceName, rec.SessionName = secondDispatchID, secondSID, secondInstance, "work-89abcdef"
	rec.Settings = strings.ReplaceAll(rec.Settings, resumeTestDispatchID, secondDispatchID)
	rec.Env = map[string]string{config.ReapKeyEnv: secondDispatchID, resumeTestPassName: "anchor-recorded"}
	m.DispatchID, m.SessionID, m.InstanceName, m.SessionName = secondDispatchID, secondSID, secondInstance, rec.SessionName
	m.InstancePath, m.Handle = inst, secondShort
	rf.writeRecord(t, rec)
	if err := workspace.WriteSessionMapping(rf.root, m); err != nil {
		t.Fatal(err)
	}
	if err := writeMinimalInstanceState(inst); err != nil {
		t.Fatal(err)
	}
	transcript := sessionattach.TranscriptPath(rf.home, inst, secondSID)
	if err := os.MkdirAll(filepath.Dir(transcript), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transcript, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := rf.stub.AddSession(claudestub.Session{Short: secondShort, SessionID: secondSID, Cwd: inst, State: "stopped", Respawn: recordRespawn(rec)}); err != nil {
		t.Fatal(err)
	}
	setKnob(t, rf, "WAKE_OTHER_ID", "6")

	workers := []struct{ short, sid, instance, prompt, transcript string }{
		{retaskTestShort, resumeTestSessionID, resumeTestInstance, "FIRST", sessionattach.TranscriptPath(rf.home, rf.instancePath(), resumeTestSessionID)},
		{secondShort, secondSID, secondInstance, "SECOND", transcript},
	}

	// Each run stops at its first sight of its own worker's other id until
	// the other run has had the same sight, so the two checks overlap.
	type runKey struct{}
	met := map[string]chan struct{}{retaskTestShort: make(chan struct{}), secondShort: make(chan struct{})}
	once := map[string]*sync.Once{retaskTestShort: {}, secondShort: {}}
	list := removalpass.ListClaudeSessionsFunc
	removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		rows, err := list(ctx)
		short, _ := ctx.Value(runKey{}).(string)
		if _, ok := findSessionRow(rows, claudestub.TemporaryID(short)); ok {
			once[short].Do(func() {
				close(met[short])
				for s, ch := range met {
					select {
					case <-ch:
					case <-time.After(30 * time.Second):
						t.Errorf("the run of %s never checked its wake beside the run of %s", s, short)
					}
				}
			})
		}
		return rows, err
	}
	t.Cleanup(func() { removalpass.ListClaudeSessionsFunc = list })

	errs := make([]error, len(workers))
	var wg sync.WaitGroup
	for i, w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cmd := &cobra.Command{}
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetErr(&bytes.Buffer{})
			cmd.SetContext(context.WithValue(context.Background(), runKey{}, w.short))
			errs[i] = runRetask(cmd, []string{w.instance, w.prompt})
		}()
	}
	wg.Wait()

	for i, w := range workers {
		if errs[i] != nil {
			t.Errorf("retask of %s: %v", w.instance, errs[i])
		}
		if listed, running := rf.rowRunning(t, w.sid); !listed || !running {
			t.Errorf("%s is listed=%v running=%v, want running", w.instance, listed, running)
		}
		prompts, err := claudestub.TranscriptPrompts(w.transcript)
		if err != nil {
			t.Fatal(err)
		}
		if len(prompts) != 1 || wakeTaskOf(prompts[0]) != w.prompt {
			t.Errorf("%s was sent %q, want its own prompt once", w.instance, prompts)
		}
	}
	if got, _ := rf.stub.JobEntries(); !slices.Equal(got, []string{retaskTestShort, secondShort}) {
		t.Errorf("job entries %q, want the two workers'", got)
	}
}
