package mirror

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Only a context WithDisposableGit marked makes a git process lead its own
// session with a cancel that reaches the whole group.
func TestMakeDisposable_OnlyUnderTheMark(t *testing.T) {
	plain := exec.CommandContext(context.Background(), "git", "version")
	makeDisposable(context.Background(), plain)
	if plain.SysProcAttr != nil || plain.WaitDelay != 0 {
		t.Fatalf("an unmarked context changed the command: %+v, wait delay %s", plain.SysProcAttr, plain.WaitDelay)
	}

	ctx := WithDisposableGit(context.Background())
	marked := exec.CommandContext(ctx, "git", "version")
	makeDisposable(ctx, marked)
	if marked.SysProcAttr == nil || !marked.SysProcAttr.Setsid {
		t.Fatal("a marked context left git in the caller's session")
	}
	if marked.Cancel == nil || marked.WaitDelay != gitWaitDelay {
		t.Fatalf("a marked context set no group cancel or wait delay (%s)", marked.WaitDelay)
	}
}

// sentSignals counts the signals StopProcessGroup sends a group, probes left out.
type sentSignals struct {
	mu   sync.Mutex
	sent map[syscall.Signal]int
}

func (s *sentSignals) count(sig syscall.Signal) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sent[sig]
}

// replaceKill puts fn in the place of syscall.Kill for the test and counts the
// signals sent through it.
func replaceKill(t *testing.T, fn func(pid int, sig syscall.Signal) error) *sentSignals {
	t.Helper()
	s := &sentSignals{sent: map[syscall.Signal]int{}}
	real := kill
	kill = func(pid int, sig syscall.Signal) error {
		if sig != 0 {
			s.mu.Lock()
			s.sent[sig]++
			s.mu.Unlock()
		}
		return fn(pid, sig)
	}
	t.Cleanup(func() { kill = real })
	return s
}

// startDisposable runs a shell that starts a helper, set up by the shell
// commands in helper, and waits for it, the way git does, as a disposable
// command. It returns once the helper is set up, with the function that
// cancels the command. The helper ends by itself after 20 seconds.
func startDisposable(t *testing.T, helper string) (*exec.Cmd, context.CancelFunc) {
	t.Helper()
	ready := filepath.Join(t.TempDir(), "ready")
	ctx, cancel := context.WithCancel(WithDisposableGit(context.Background()))
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, "sh", "-c", `( `+helper+`; : > "$0"; exec sleep 20 ) & wait`, ready)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	makeDisposable(ctx, cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(ready); err == nil {
			return cmd, cancel
		}
		if time.Now().After(deadline) {
			cancel()
			_ = cmd.Wait()
			t.Fatal("the helper wasn't set up within 10s")
		}
	}
}

// A cancelled command whose processes all end on SIGTERM is over well before
// the SIGKILL is due, and gets none, then or later: its group's id may be
// another process's by then.
func TestMakeDisposable_NormalStopIsQuickAndSendsNoKill(t *testing.T) {
	sent := replaceKill(t, syscall.Kill)
	cmd, cancel := startDisposable(t, ":")
	began := time.Now()
	cancel()
	_ = cmd.Wait()
	if took := time.Since(began); took >= groupKillDelay {
		t.Errorf("the stop took %s, want less than the %s before a SIGKILL", took, groupKillDelay)
	}

	time.Sleep(groupKillDelay + 300*time.Millisecond)
	if n := sent.count(syscall.SIGTERM); n != 1 {
		t.Errorf("the cancelled group got %d SIGTERMs, want 1", n)
	}
	if n := sent.count(syscall.SIGKILL); n != 0 {
		t.Errorf("the group got %d SIGKILLs, want none", n)
	}
}

// Wait on a cancelled command doesn't return while a helper that ignores
// SIGTERM runs, though the command itself has ended and the helper holds none
// of its output.
func TestMakeDisposable_WaitOutlastsAHelperThatIgnoresTerm(t *testing.T) {
	sent := replaceKill(t, syscall.Kill)
	cmd, cancel := startDisposable(t, "trap '' TERM; exec </dev/null >/dev/null 2>&1")
	began := time.Now()
	cancel()
	_ = cmd.Wait()
	took := time.Since(began)
	if err := syscall.Kill(-cmd.Process.Pid, 0); err == nil {
		t.Errorf("Wait returned after %s and the helper keeps running", took)
	}
	if took < groupKillDelay || took >= groupKillDelay+groupKilledWait {
		t.Errorf("the stop took %s, want the helper to have %s to end and to be gone within %s of the SIGKILL", took, groupKillDelay, groupKilledWait)
	}
	if n := sent.count(syscall.SIGKILL); n != 1 {
		t.Errorf("the group got %d SIGKILLs, want 1", n)
	}
}

// A group that never goes, not even on SIGKILL, holds the stop no longer than
// its two limits.
func TestStopProcessGroup_GivesUpOnAGroupThatNeverGoes(t *testing.T) {
	const pgid = 4242
	sent := replaceKill(t, func(int, syscall.Signal) error { return nil })
	began := time.Now()
	if err := StopProcessGroup(pgid); err != nil {
		t.Errorf("StopProcessGroup: %v", err)
	}
	limit := groupKillDelay + groupKilledWait
	if took := time.Since(began); took < limit || took > limit+time.Second {
		t.Errorf("the stop took %s, want about %s", took, limit)
	}
	if n := sent.count(syscall.SIGKILL); n != 1 {
		t.Errorf("the group got %d SIGKILLs, want 1", n)
	}
}

// Each answer that says git's group is gone ends the stop at once, with no
// further signal to a group that may be another process's.
func TestStopProcessGroup_SignalsNoGroupThatIsGone(t *testing.T) {
	const pgid = 4242
	for _, c := range []struct {
		name string
		// group and git answer the looks at the group and at git's own id,
		// in order, the last one for good.
		group, git []error
	}{
		{"no process is left", []error{nil, syscall.ESRCH}, []error{nil}},
		{"none is left that can be signalled", []error{nil, syscall.EPERM}, []error{nil}},
		{"git's id is another process's", []error{nil}, []error{nil, syscall.ESRCH, nil}},
		{"git's id is another user's process's", []error{nil}, []error{nil, syscall.ESRCH, syscall.EPERM}},
	} {
		t.Run(c.name, func(t *testing.T) {
			next := func(answers *[]error) error {
				a := (*answers)[0]
				if len(*answers) > 1 {
					*answers = (*answers)[1:]
				}
				return a
			}
			sent := replaceKill(t, func(pid int, sig syscall.Signal) error {
				switch {
				case sig != 0:
					return nil
				case pid == -pgid:
					return next(&c.group)
				case pid == pgid:
					return next(&c.git)
				}
				t.Errorf("a look at %d, which isn't git or its group", pid)
				return nil
			})
			began := time.Now()
			if err := StopProcessGroup(pgid); err != nil {
				t.Errorf("StopProcessGroup: %v", err)
			}
			if took := time.Since(began); took >= groupKillDelay {
				t.Errorf("the stop took %s, want it to end at once", took)
			}
			if n := sent.count(syscall.SIGKILL); n != 0 {
				t.Errorf("the group got %d SIGKILLs, want none", n)
			}
		})
	}
}

// A group that is gone before the SIGTERM is reported as such, so Wait gives
// the command's own result.
func TestStopProcessGroup_NoGroupLeft(t *testing.T) {
	replaceKill(t, func(int, syscall.Signal) error { return syscall.ESRCH })
	if err := StopProcessGroup(4242); !errors.Is(err, os.ErrProcessDone) {
		t.Errorf("StopProcessGroup = %v, want os.ErrProcessDone", err)
	}
}
