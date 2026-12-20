package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/wake"
)

// The package's tests see no terminal attached unless a test asks for the
// real check (wakeAttached) or says what a terminal does: their fixtures
// write no Claude Code status record, which the real check reads as
// attached. The live tests put the real check back.
func init() {
	wakeAttachedFunc = func(workerView, workerSnapshot) (bool, string) { return false, "" }
}

// withAttached makes the attach check answer from attached, called with the
// count of checks made so far.
func withAttached(t *testing.T, attached func(n int) bool) {
	t.Helper()
	saved := wakeAttachedFunc
	t.Cleanup(func() { wakeAttachedFunc = saved })
	n := 0
	wakeAttachedFunc = func(workerView, workerSnapshot) (bool, string) {
		n++
		if attached(n) {
			return true, "a terminal is attached in this test"
		}
		return false, ""
	}
}

// The real check: the wake may stop a session only when its process's status
// record reads unwatched true and no claude attach process is found. The
// attach-signal probe saw the field true with no viewer and absent while a
// terminal was attached; every other answer, a failed check included, holds.
func TestWakeAttachedReadsTheRecordAndTheProcesses(t *testing.T) {
	const sid = "11111111-1111-4111-8111-111111111111"
	view := workerView{SessionID: sid, ShortID: "abcd1234"}
	snap := workerSnapshot{View: view, State: liveIdle}
	snap.Row.PID = 4242
	for _, tc := range []struct {
		name     string
		record   string // "" writes none
		pid      int
		found    bool
		procErr  error
		attached bool
	}{
		{name: "unwatched true and no attach process", record: `{"sessionId":"` + sid + `","status":"idle","unwatched":true}`, pid: 4242},
		{name: "unwatched absent, as while attached", record: `{"sessionId":"` + sid + `","status":"idle"}`, pid: 4242, attached: true},
		{name: "unwatched false", record: `{"sessionId":"` + sid + `","status":"idle","unwatched":false}`, pid: 4242, attached: true},
		{name: "a record that doesn't decode", record: `{"sessionId":`, pid: 4242, attached: true},
		{name: "another session's record", record: `{"sessionId":"other","unwatched":true}`, pid: 4242, attached: true},
		{name: "no record", pid: 4242, attached: true},
		{name: "no pid", record: `{"sessionId":"` + sid + `","unwatched":true}`, pid: 0, attached: true},
		{name: "an attach process with unwatched true", record: `{"sessionId":"` + sid + `","unwatched":true}`, pid: 4242, found: true, attached: true},
		{name: "a process table that can't be read", record: `{"sessionId":"` + sid + `","unwatched":true}`, pid: 4242, procErr: errors.New("pgrep isn't installed"), attached: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := t.TempDir()
			t.Setenv("CLAUDE_CONFIG_DIR", cfg)
			dir := statusRecordsDirFor(userHomeDir())
			if dir != filepath.Join(cfg, "sessions") {
				t.Fatalf("status record directory = %q, want under CLAUDE_CONFIG_DIR", dir)
			}
			if tc.record != "" {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "4242.json"), []byte(tc.record), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			saved := attachProcessFunc
			t.Cleanup(func() { attachProcessFunc = saved })
			asked := ""
			attachProcessFunc = func(short string) (bool, error) {
				asked = short
				return tc.found, tc.procErr
			}
			s := snap
			s.Row.PID = tc.pid
			attached, why := wakeAttached(view, s)
			if attached != tc.attached {
				t.Fatalf("wakeAttached = %t (%s), want %t", attached, why, tc.attached)
			}
			if attached && why == "" {
				t.Error("an attached answer says nothing about why")
			}
			if tc.name == "unwatched true and no attach process" && asked != "abcd1234" {
				t.Errorf("process check asked about %q, want the session's handle", asked)
			}
		})
	}
}

// The attach process check refuses a handle it wouldn't match safely.
func TestAttachProcessFoundRefusesAnUnsafeHandle(t *testing.T) {
	if _, err := attachProcessFound("a b|c"); err == nil {
		t.Fatal("attachProcessFound took an unsafe handle")
	}
}

// The real process check on this host, Linux or macOS: no match is "not
// found" with no error, and a process whose command line ends in
// `claude attach <handle>` is found. Without pgrep the check fails, which
// the wake counts as attached.
func TestAttachProcessFoundOnThisHost(t *testing.T) {
	if lookPathIn("pgrep", "/usr/bin:/bin") == "" {
		found, err := attachProcessFound("zz9nomatch")
		if err == nil || found {
			t.Fatalf("attachProcessFound without pgrep = %t, %v; want an error", found, err)
		}
		return
	}
	if found, err := attachProcessFound("zz9nomatch"); err != nil || found {
		t.Fatalf("attachProcessFound with nothing attached = %t, %v; want false, nil", found, err)
	}
	script := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nsleep 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", script, "attach", "zz9abc12")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	var found bool
	var err error
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if found, err = attachProcessFound("zz9abc12"); found || err != nil {
			break
		}
	}
	if err != nil || !found {
		t.Fatalf("attachProcessFound with a claude attach process = %t, %v; want true, nil", found, err)
	}
	if found, err := attachProcessFound("zz9abc1"); err != nil || found {
		t.Fatalf("attachProcessFound for a handle that only prefixes the running one = %t, %v; want false, nil", found, err)
	}
}

// The pass holds a live idle session with a terminal attached: before the
// stop, and again in the last read under the lock when the terminal attached
// between the two. The hold writes no stops block and maps to no alert.
func TestWakeStopIdleHoldsAnAttachedSession(t *testing.T) {
	ctx := context.Background()

	t.Run("attached before the stop holds attached", func(t *testing.T) {
		withAttached(t, func(int) bool { return true })
		w, home := stopIdleRun(t)
		if got := hookReason(t, w.preStop(ctx, idleSnapshot(true))); got != wakeReasonAttached {
			t.Fatalf("reason = %q, want attached", got)
		}
		if w.stopIdle {
			t.Fatal("stopIdle set for an attached session")
		}
		rec := readTestRecord(t, home)
		if rec.State != wake.StateHeld || rec.Reason != wakeReasonAttached {
			t.Fatalf("record = %+v, want held attached", rec)
		}
		if _, err := wake.ReadStopsBlock(home); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("stops block read = %v, want none written", err)
		}
		if kind, _, ok := wakeAlertFor(rec); ok {
			t.Errorf("the attached hold maps to alert %q, want none", kind)
		}
	})

	t.Run("not attached goes on to the stop", func(t *testing.T) {
		withAttached(t, func(int) bool { return false })
		w, _ := stopIdleRun(t)
		if err := w.preStop(ctx, idleSnapshot(true)); err != nil {
			t.Fatalf("preStop = %v, want nil", err)
		}
		if err := w.preStopFinal(ctx, idleSnapshot(true)); err != nil {
			t.Fatalf("preStopFinal = %v, want nil", err)
		}
	})

	t.Run("attached between the first read and the last holds attached", func(t *testing.T) {
		withAttached(t, func(n int) bool { return n > 1 })
		w, home := stopIdleRun(t)
		if err := w.preStop(ctx, idleSnapshot(true)); err != nil {
			t.Fatalf("preStop = %v, want nil", err)
		}
		if got := hookReason(t, w.preStopFinal(ctx, idleSnapshot(true))); got != wakeReasonAttached {
			t.Fatalf("reason = %q, want attached", got)
		}
		if rec := readTestRecord(t, home); rec.Reason != wakeReasonAttached {
			t.Fatalf("record = %+v, want held attached", rec)
		}
	})

	t.Run("a hold as long as a running one is marked running-overdue", func(t *testing.T) {
		withAttached(t, func(int) bool { return true })
		w, home := stopIdleRun(t)
		since := wakeTestNow.Add(-wakeRunningOverdue - time.Minute)
		writeTestRecord(t, home, wake.Record{SessionID: wakeTestSession, WaitID: w.target.WaitID, State: wake.StateHeld, Reason: wakeReasonAttached, HeldSince: &since})
		if got := hookReason(t, w.preStop(ctx, idleSnapshot(true))); got != wakeReasonRunningOverdue {
			t.Fatalf("reason = %q, want running-overdue", got)
		}
	})
}

// retaskCore's own guard refuses the wake's stop of an attached session,
// whatever the hooks said, on its first read and on the read under the lock;
// nothing is stopped.
func TestWakeCoreRefusesAnAttachedSession(t *testing.T) {
	for _, tc := range []struct {
		name     string
		attached func(n int) bool
	}{
		{"attached at the first read", func(int) bool { return true }},
		{"attached between the first read and the read under the lock", func(n int) bool { return n > 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withStopIdleAllowed(t, true, true)
			withAttached(t, tc.attached)
			rf := newRetaskFixture(t, nil)
			rf.writeTranscriptLines(t, tTurn("user", "u-1", "first task"), tTurn("assistant", "a-1", "done"))
			rf.setJobFields(t, map[string]any{"inFlight": map[string]any{"tasks": 0, "queued": 0}})
			res, err := retaskCore(context.Background(), observeView(t, rf), wakeCoreCaller())
			var hr *retaskHookRefusal
			if !errors.As(err, &hr) || hr.Reason != wakeReasonAttached || res.Stopped {
				t.Fatalf("core = %+v, %v; want refused attached with nothing stopped", res, err)
			}
			if stops, _, wakes := actionCount(rf.stubCalls(t)); stops != 0 || wakes != 0 {
				t.Errorf("stub log holds %d stops and %d wakes, want none", stops, wakes)
			}
		})
	}
}
