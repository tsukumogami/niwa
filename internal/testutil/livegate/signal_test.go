package livegate

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/testutil/ownargs"
)

// reexecVar, set in a re-executed test binary, names the directory the
// child of TestSignalTeardownReexec works in. reexecHangVar makes its
// teardown hang.
const (
	reexecVar     = "NIWA_LIVEGATE_REEXEC_DIR"
	reexecHangVar = "NIWA_LIVEGATE_REEXEC_HANG"
)

type reexecReady struct {
	Root    string `json:"root"`
	Sleeper int    `json:"sleeper"`
}

// TestReexecChild is the child TestSignalTeardownReexec starts; it skips
// everywhere else. It creates a temp root, registers that root's teardown
// with the signal hook, starts a sleeping process under the root, says it's
// ready, and waits for a signal.
func TestReexecChild(t *testing.T) {
	dir := os.Getenv(reexecVar)
	if dir == "" {
		t.Skip("only runs as the re-executed child of TestSignalTeardownReexec")
	}
	root, err := NewRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	td := &Teardown{}
	addRootSteps(td, root)
	if os.Getenv(reexecHangVar) != "" {
		td.Add("hang", func() error {
			_ = os.WriteFile(filepath.Join(dir, "tearing-down"), nil, 0o600)
			select {}
		})
	}
	register(td)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	sleeper := exec.Command(exe, root.Path)
	sleeper.Env = append(os.Environ(), sleepVar+"=1")
	if err := sleeper.Start(); err != nil {
		t.Fatal(err)
	}
	ownargs.Wait(t, sleeper)
	go func() { _ = sleeper.Wait() }()
	b, _ := json.Marshal(reexecReady{Root: root.Path, Sleeper: sleeper.Process.Pid})
	tmp := filepath.Join(dir, "ready.tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, "ready.json")); err != nil {
		t.Fatal(err)
	}
	select {}
}

// TestSignalTeardownReexec re-executes the test binary as a child that owns
// a temp root with a sleeping process under it, then signals it. On SIGINT
// and on SIGTERM the child exits non-zero with its root gone and the sleeper
// stopped. A second signal while teardown hangs makes it exit at once.
func TestSignalTeardownReexec(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			dir := shortDir(t)
			child, out, ready, exitc := startReexecChild(t, dir, false)
			sleeperStart := processStart(ready.Sleeper)
			if sleeperStart == "" {
				t.Fatal("the child's sleeping process isn't running")
			}
			_ = child.Process.Signal(sig)
			var err error
			select {
			case err = <-exitc:
			case <-time.After(60 * time.Second):
				_ = child.Process.Kill()
				t.Fatalf("the child didn't exit after %v:\n%s", sig, out)
			}
			var ee *exec.ExitError
			if !errors.As(err, &ee) || ee.ExitCode() == 0 {
				t.Fatalf("the child exited with %v after %v, want a non-zero exit:\n%s", err, sig, out)
			}
			t.Logf("the child exited with code %d after %v", ee.ExitCode(), sig)
			if _, err := os.Stat(ready.Root); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the child's temp root %s is still there (%v)", ready.Root, err)
			} else {
				t.Logf("the child's temp root %s is absent", ready.Root)
			}
			if !gone(Proc{PID: ready.Sleeper, Start: sleeperStart}, 5*time.Second) {
				t.Errorf("the child's sleeping process %d is still running", ready.Sleeper)
			} else {
				t.Logf("the child's sleeping process %d is no longer running", ready.Sleeper)
			}
		})
	}

	t.Run("second signal", func(t *testing.T) {
		dir := shortDir(t)
		child, out, ready, exitc := startReexecChild(t, dir, true)
		// The hung teardown leaves its root and sleeper behind: once the
		// child is gone, a sweep clears both, as the next run's would.
		t.Cleanup(func() {
			_ = child.Process.Kill()
			gone(Proc{PID: child.Process.Pid, Start: processStart(child.Process.Pid)}, 5*time.Second)
			if _, problems := Sweep(dir); len(problems) > 0 {
				t.Errorf("sweeping the hung child's root: %v", problems)
			}
			if procs, _ := Under(ready.Root); len(procs) > 0 {
				t.Errorf("the sweep left processes under %s: %v", ready.Root, procs)
			}
		})
		_ = child.Process.Signal(syscall.SIGINT)
		waitForFile(t, filepath.Join(dir, "tearing-down"), 30*time.Second)
		sent := time.Now()
		_ = child.Process.Signal(syscall.SIGINT)
		select {
		case err := <-exitc:
			var ee *exec.ExitError
			if !errors.As(err, &ee) || ee.ExitCode() == 0 {
				t.Fatalf("the child exited with %v after a second signal, want non-zero:\n%s", err, out)
			}
			t.Logf("the child exited with code %d %s after the second signal", ee.ExitCode(), time.Since(sent).Round(time.Millisecond))
		case <-time.After(10 * time.Second):
			_ = child.Process.Kill()
			t.Fatalf("the child kept tearing down after a second signal:\n%s", out)
		}
		if _, err := os.Stat(ready.Root); err != nil {
			t.Errorf("the root is gone, so teardown wasn't cut short: %v", err)
		}
	})
}

// startReexecChild starts TestReexecChild in dir and waits until it is
// ready.
func startReexecChild(t *testing.T, dir string, hang bool) (*exec.Cmd, *bytes.Buffer, reexecReady, <-chan error) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestReexecChild$", "-test.timeout=5m", "-test.v")
	cmd.Env = append(os.Environ(), reexecVar+"="+dir)
	if hang {
		cmd.Env = append(cmd.Env, reexecHangVar+"=1")
	}
	out := &bytes.Buffer{}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exitc := make(chan error, 1)
	go func() { exitc <- cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	readyPath := filepath.Join(dir, "ready.json")
	waitForFile(t, readyPath, 60*time.Second)
	var ready reexecReady
	b, _ := os.ReadFile(readyPath)
	if err := json.Unmarshal(b, &ready); err != nil {
		t.Fatalf("reading the child's ready file: %v", err)
	}
	return cmd, out, ready, exitc
}

func waitForFile(t *testing.T, path string, d time.Duration) {
	t.Helper()
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s never appeared", path)
}

// gone reports whether p stops running within d.
func gone(p Proc, d time.Duration) bool {
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if !running(p) {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return !running(p)
}

// TestSignalHookIdleWithoutARun shows the installed hook leaves a signal to
// the package's own handlers while no live run is registered: the test
// binary signals itself, as internal/cli's interrupt tests do, and its own
// channel gets the signal while the binary keeps running.
// TestSignalTeardownReexec covers the hook while a run is registered.
func TestSignalHookIdleWithoutARun(t *testing.T) {
	InstallSignalHook() // Main installed it already; this is a no-op.
	registryMu.Lock()
	n := len(registry)
	registryMu.Unlock()
	if n != 0 {
		t.Fatalf("%d runs registered at the start", n)
	}
	mine := make(chan os.Signal, 1)
	signal.Notify(mine, syscall.SIGINT)
	defer signal.Stop(mine)
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	select {
	case <-mine:
	case <-time.After(5 * time.Second):
		t.Fatal("the test's own handler never got the signal")
	}
	// Had the hook been listening it would have exited the binary by now.
	time.Sleep(200 * time.Millisecond)
}
