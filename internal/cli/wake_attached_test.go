package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/wake"
)

// The package's tests see no terminal attached unless a test asks for the
// real check (wakeAttached) or says what a terminal does: their fixtures
// write no Claude Code status record, which the real check reads as
// attach-unknown. The live tests put the real check back.
func init() {
	wakeAttachedFunc = func(workerView, workerSnapshot) attachRead { return attachRead{} }
}

// testAttached and testAttachUnknown are what withAttached's check answers.
var (
	testAttached      = attachRead{reason: wakeReasonAttached, read: "a claude attach process for the session is running"}
	testAttachUnknown = attachRead{reason: wakeReasonAttachUnknown, read: "Claude Code's status record has no unwatched field"}
)

// withAttached makes the attach check answer from answer, called with the
// count of checks made so far.
func withAttached(t *testing.T, answer func(n int) attachRead) {
	t.Helper()
	saved := wakeAttachedFunc
	t.Cleanup(func() { wakeAttachedFunc = saved })
	n := 0
	wakeAttachedFunc = func(workerView, workerSnapshot) attachRead {
		n++
		return answer(n)
	}
}

// The real check: an attach process found is attached; with none, the wake
// may stop a session only when its process's status record reads unwatched
// true, and every other answer, a failed search included, is attach-unknown
// naming what was read. The attach-signal probe saw the field true with no
// viewer and absent while a terminal was attached.
func TestWakeAttachedReadsTheRecordAndTheProcesses(t *testing.T) {
	const sid = "11111111-1111-4111-8111-111111111111"
	view := workerView{SessionID: sid, ShortID: "abcd1234"}
	snap := workerSnapshot{View: view, State: liveIdle}
	for _, tc := range []struct {
		name    string
		record  string // "" writes none
		pid     int
		found   bool
		procErr error
		reason  string
		read    string
	}{
		{name: "unwatched true and no attach process", record: `{"sessionId":"` + sid + `","status":"idle","unwatched":true}`, pid: 4242},
		{name: "an attach process with unwatched true", record: `{"sessionId":"` + sid + `","unwatched":true}`, pid: 4242, found: true, reason: wakeReasonAttached, read: "a claude attach process for the session is running"},
		{name: "an attach process with no record", pid: 4242, found: true, reason: wakeReasonAttached, read: "a claude attach process for the session is running"},
		{name: "unwatched absent, as while attached", record: `{"sessionId":"` + sid + `","status":"idle"}`, pid: 4242, reason: wakeReasonAttachUnknown, read: "Claude Code's status record has no unwatched field"},
		{name: "unwatched false", record: `{"sessionId":"` + sid + `","status":"idle","unwatched":false}`, pid: 4242, reason: wakeReasonAttachUnknown, read: "Claude Code's status record reads unwatched false"},
		{name: "a record that doesn't decode", record: `{"sessionId":`, pid: 4242, reason: wakeReasonAttachUnknown, read: "Claude Code's status record isn't valid JSON"},
		{name: "another session's record", record: `{"sessionId":"other","unwatched":true}`, pid: 4242, reason: wakeReasonAttachUnknown, read: "Claude Code's status record names another session"},
		{name: "no record", pid: 4242, reason: wakeReasonAttachUnknown, read: "Claude Code has no status record for the session's process"},
		{name: "no pid", record: `{"sessionId":"` + sid + `","unwatched":true}`, pid: 0, reason: wakeReasonAttachUnknown, read: "the session is listed with no process id"},
		{name: "a process table that can't be searched", record: `{"sessionId":"` + sid + `","unwatched":true}`, pid: 4242, procErr: errors.New("pgrep isn't installed"), reason: wakeReasonAttachUnknown, read: "the process table can't be searched for a claude attach process"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := t.TempDir()
			t.Setenv("CLAUDE_CONFIG_DIR", cfg)
			dir := statusRecordsDirFor(enginebase.HomeDir())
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
			got := wakeAttached(view, s)
			if got.reason != tc.reason || got.read != tc.read {
				t.Fatalf("wakeAttached = %+v, want reason %q read %q", got, tc.reason, tc.read)
			}
			if asked != "abcd1234" {
				t.Errorf("process check asked about %q, want the session's handle", asked)
			}
			if strings.Contains(got.read, cfg) {
				t.Errorf("read %q names a path", got.read)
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
// the wake holds attach-unknown.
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

// The pass holds a live idle session the attach check holds, with the check's
// reason: before the stop, and again in the last read under the lock when the
// answer changed between the two. A hold writes no stops block and maps to no
// alert; an attach-unknown hold records what was read.
func TestWakeStopIdleHoldsAnAttachedSession(t *testing.T) {
	ctx := context.Background()
	for _, a := range []attachRead{testAttached, testAttachUnknown} {
		t.Run(a.reason+" before the stop", func(t *testing.T) {
			withAttached(t, func(int) attachRead { return a })
			w, home := stopIdleRun(t)
			if got := hookReason(t, w.preStop(ctx, idleSnapshot(true))); got != a.reason {
				t.Fatalf("reason = %q, want %s", got, a.reason)
			}
			if w.stopIdle {
				t.Fatal("stopIdle set for a held session")
			}
			rec := readTestRecord(t, home)
			if rec.State != wake.StateHeld || rec.Reason != a.reason {
				t.Fatalf("record = %+v, want held %s", rec, a.reason)
			}
			wantRead := ""
			if a.reason == wakeReasonAttachUnknown {
				wantRead = a.read
			}
			if rec.AttachRead != wantRead {
				t.Errorf("attach_read = %q, want %q", rec.AttachRead, wantRead)
			}
			if _, err := wake.ReadStopsBlock(home); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("stops block read = %v, want none written", err)
			}
			if kind, _, ok := wakeAlertFor(rec); ok {
				t.Errorf("the hold maps to alert %q, want none", kind)
			}
		})

		t.Run(a.reason+" between the first read and the last", func(t *testing.T) {
			withAttached(t, func(n int) attachRead {
				if n > 1 {
					return a
				}
				return attachRead{}
			})
			w, home := stopIdleRun(t)
			if err := w.preStop(ctx, idleSnapshot(true)); err != nil {
				t.Fatalf("preStop = %v, want nil", err)
			}
			if got := hookReason(t, w.preStopFinal(ctx, idleSnapshot(true))); got != a.reason {
				t.Fatalf("reason = %q, want %s", got, a.reason)
			}
			if rec := readTestRecord(t, home); rec.Reason != a.reason {
				t.Fatalf("record = %+v, want held %s", rec, a.reason)
			}
		})
	}

	t.Run("nothing attached goes on to the stop", func(t *testing.T) {
		withAttached(t, func(int) attachRead { return attachRead{} })
		w, _ := stopIdleRun(t)
		if err := w.preStop(ctx, idleSnapshot(true)); err != nil {
			t.Fatalf("preStop = %v, want nil", err)
		}
		if err := w.preStopFinal(ctx, idleSnapshot(true)); err != nil {
			t.Fatalf("preStopFinal = %v, want nil", err)
		}
	})
}

// Each attach hold that stands for the same wait for wakeRunningOverdue is
// marked its overdue form, keeping held_since, and stays marked on later
// passes; a hold of the other kind, a newer wait or a running hold starts
// again with a fresh held_since, and none of them reads running-overdue.
func TestWakeAttachHoldMarksItsOverdueForm(t *testing.T) {
	ctx := context.Background()
	overdueOf := map[string]string{wakeReasonAttached: wakeReasonAttachedOverdue, wakeReasonAttachUnknown: wakeReasonAttachUnknownOverdue}
	for _, a := range []attachRead{testAttached, testAttachUnknown} {
		over := overdueOf[a.reason]
		t.Run(a.reason+" under the mark stays "+a.reason, func(t *testing.T) {
			withAttached(t, func(int) attachRead { return a })
			w, home := stopIdleRun(t)
			since := wakeTestNow.Add(-wakeRunningOverdue + time.Minute)
			writeTestRecord(t, home, wake.Record{SessionID: wakeTestSession, WaitID: w.target.WaitID, State: wake.StateHeld, Reason: a.reason, HeldSince: &since})
			if got := hookReason(t, w.preStop(ctx, idleSnapshot(true))); got != a.reason {
				t.Fatalf("reason = %q, want %s", got, a.reason)
			}
			if rec := readTestRecord(t, home); !rec.HeldSince.Equal(since) {
				t.Fatalf("held_since = %v, want kept at %v", rec.HeldSince, since)
			}
		})

		t.Run(a.reason+" past the mark is "+over+" keeping held_since", func(t *testing.T) {
			withAttached(t, func(int) attachRead { return a })
			w, home := stopIdleRun(t)
			since := wakeTestNow.Add(-wakeRunningOverdue - time.Minute)
			writeTestRecord(t, home, wake.Record{SessionID: wakeTestSession, WaitID: w.target.WaitID, State: wake.StateHeld, Reason: a.reason, HeldSince: &since})
			if got := hookReason(t, w.preStop(ctx, idleSnapshot(true))); got != over {
				t.Fatalf("reason = %q, want %s", got, over)
			}
			rec := readTestRecord(t, home)
			if rec.Reason != over || rec.HeldSince == nil || !rec.HeldSince.Equal(since) {
				t.Fatalf("record = %+v, want %s since %v", rec, over, since)
			}
			if kind, key, ok := wakeAlertFor(rec); !ok || kind != over || key != since.UTC().Format(time.RFC3339) {
				t.Fatalf("alert = %q %q %t, want %s keyed by held_since", kind, key, ok, over)
			}
			// A later pass keeps the overdue mark and its held_since.
			if got := hookReason(t, w.preStop(ctx, idleSnapshot(true))); got != over {
				t.Fatalf("reason on the next pass = %q, want %s", got, over)
			}
			if rec := readTestRecord(t, home); !rec.HeldSince.Equal(since) {
				t.Fatalf("held_since on the next pass = %v, want %v", rec.HeldSince, since)
			}
		})

		t.Run(a.reason+" after another hold starts again", func(t *testing.T) {
			withAttached(t, func(int) attachRead { return a })
			for _, prior := range []string{wakeReasonRunning, wakeReasonAttachedOverdue, wakeReasonAttachUnknownOverdue, wakeReasonAttached, wakeReasonAttachUnknown} {
				if prior == a.reason || prior == over {
					continue
				}
				w, home := stopIdleRun(t)
				since := wakeTestNow.Add(-wakeRunningOverdue - time.Minute)
				writeTestRecord(t, home, wake.Record{SessionID: wakeTestSession, WaitID: w.target.WaitID, State: wake.StateHeld, Reason: prior, HeldSince: &since})
				if got := hookReason(t, w.preStop(ctx, idleSnapshot(true))); got != a.reason {
					t.Fatalf("after %s: reason = %q, want %s", prior, got, a.reason)
				}
				if rec := readTestRecord(t, home); rec.HeldSince == nil || rec.HeldSince.Equal(since) {
					t.Fatalf("after %s: held_since = %v, want a fresh one", prior, rec.HeldSince)
				}
			}
		})

		t.Run(a.reason+" for a newer wait starts again", func(t *testing.T) {
			withAttached(t, func(int) attachRead { return a })
			w, home := stopIdleRun(t)
			since := wakeTestNow.Add(-wakeRunningOverdue - time.Minute)
			writeTestRecord(t, home, wake.Record{SessionID: wakeTestSession, WaitID: "w-older", State: wake.StateHeld, Reason: over, HeldSince: &since})
			if got := hookReason(t, w.preStop(ctx, idleSnapshot(true))); got != a.reason {
				t.Fatalf("reason = %q, want %s", got, a.reason)
			}
		})
	}
}

// retaskCore's own guard refuses the wake's stop of a held session, whatever
// the hooks said, on its first read and on the read under the lock, with the
// check's reason; nothing is stopped.
func TestWakeCoreRefusesAnAttachedSession(t *testing.T) {
	for _, a := range []attachRead{testAttached, testAttachUnknown} {
		for _, tc := range []struct {
			name   string
			answer func(n int) attachRead
		}{
			{"at the first read", func(int) attachRead { return a }},
			{"between the first read and the read under the lock", func(n int) attachRead {
				if n > 1 {
					return a
				}
				return attachRead{}
			}},
		} {
			t.Run(a.reason+" "+tc.name, func(t *testing.T) {
				withStopIdleAllowed(t, true, true)
				withAttached(t, tc.answer)
				rf := newRetaskFixture(t, nil)
				rf.writeTranscriptLines(t, tTurn("user", "u-1", "first task"), tTurn("assistant", "a-1", "done"))
				rf.setJobFields(t, map[string]any{"inFlight": map[string]any{"tasks": 0, "queued": 0}})
				res, err := retaskCore(context.Background(), observeView(t, rf), wakeCoreCaller())
				var hr *retaskHookRefusal
				if !errors.As(err, &hr) || hr.Reason != a.reason || res.Stopped {
					t.Fatalf("core = %+v, %v; want refused %s with nothing stopped", res, err, a.reason)
				}
				if stops, _, wakes := actionCount(rf.stubCalls(t)); stops != 0 || wakes != 0 {
					t.Errorf("stub log holds %d stops and %d wakes, want none", stops, wakes)
				}
			})
		}
	}
}

// The overdue alerts and status lines say how the turn is sent and that
// ending or retasking the session would lose typed text, and suggest
// neither niwa retask nor niwa stop.
func TestWakeAttachOverdueTextsSuggestNoStop(t *testing.T) {
	home := t.TempDir()
	since := wakeTestNow
	writeTestRecord(t, home, wake.Record{WaitID: "w-1", State: wake.StateHeld, Reason: wakeReasonAttachUnknownOverdue, HeldSince: &since, AttachRead: testAttachUnknown.read})
	for _, kind := range []string{observe.WakeAlertAttachedOverdue, observe.WakeAlertAttachUnknownOverdue} {
		a, ok := observe.WakeAlert(kind, wakeTestSession, "w-1", "build-1")
		if !ok {
			t.Fatalf("no alert for %s", kind)
		}
		status := wakeReleaseText(home, wakeTestSession, kind)
		for name, text := range map[string]string{"alert": a.Title + " " + a.Body, "status": status} {
			if strings.Contains(text, "niwa retask") || strings.Contains(text, "niwa stop") {
				t.Errorf("%s %s suggests a stop: %q", kind, name, text)
			}
			if !strings.Contains(text, "would lose anything typed into") {
				t.Errorf("%s %s doesn't say typed text would be lost: %q", kind, name, text)
			}
		}
		if kind == observe.WakeAlertAttachUnknownOverdue {
			if !strings.Contains(a.Body, "couldn't tell whether a terminal is attached") {
				t.Errorf("alert body = %q, want it to say niwa can't tell", a.Body)
			}
			if !strings.Contains(status, "can't tell whether a terminal is attached") || !strings.Contains(status, testAttachUnknown.read) {
				t.Errorf("status = %q, want what was read", status)
			}
		}
	}
}
