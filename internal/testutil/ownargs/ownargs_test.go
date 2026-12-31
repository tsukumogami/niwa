package ownargs

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func start(t *testing.T) *exec.Cmd {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd
}

// Several processes are started at once, which is when one can still show the
// test program's command line after Start.
func TestWaitReturnsOnceTheCommandLineIsTheProcesssOwn(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	var cmds [16]*exec.Cmd
	var wg sync.WaitGroup
	for i := range cmds {
		wg.Go(func() {
			cmds[i] = exec.Command("sleep", "60")
			if err := cmds[i].Start(); err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = cmds[i].Process.Kill(); _ = cmds[i].Wait() }()
			if err := wait(cmds[i].Process.Pid, cmds[i].Args, limit); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}

// A process that never shows the command line gets a message of its own, with
// what it shows instead, and the wait ends.
func TestWaitEndsWithItsOwnMessage(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	cmd := start(t)
	Wait(t, cmd)
	err := wait(cmd.Process.Pid, []string{"sleep", "61"}, 20*time.Millisecond)
	if err == nil {
		t.Fatal("waiting for another command line succeeded")
	}
	exe, _ := os.Readlink("/proc/self/exe")
	for _, want := range []string{"the test's own process", `"sleep\x0061\x00" within 20ms`, `it shows "sleep\x0060\x00"`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q doesn't say %q", err, want)
		}
	}
	if strings.Contains(err.Error(), exe) {
		t.Errorf("%q names the test program", err)
	}
}
