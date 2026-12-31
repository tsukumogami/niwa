// Package ownargs waits until a process a test has started shows its own
// command line.
//
// os/exec's Start can return before that on Linux: for a moment
// /proc/<pid>/cmdline still holds the command line of the program that started
// the process, or nothing. The first happens when several processes are started
// at once. A test that reads the command line, the program or the environment
// right after Start then reads the wrong ones.
package ownargs

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// limit is how long Wait waits. A process shows its command line within
// milliseconds, so reaching it means that something else is wrong.
const limit = 30 * time.Second

// Wait returns once the process cmd started shows cmd's own command line, and
// fails the test when it doesn't within 30 seconds. Elsewhere than on Linux it
// returns at once: only Linux has been seen to need the wait.
//
// cmd has to run a program itself. A script shows its interpreter's command
// line, which is never cmd's, so the wait for one runs into the limit.
func Wait(t testing.TB, cmd *exec.Cmd) {
	t.Helper()
	if runtime.GOOS != "linux" {
		return
	}
	if err := wait(cmd.Process.Pid, cmd.Args, limit); err != nil {
		t.Fatal(err)
	}
}

func wait(pid int, args []string, limit time.Duration) error {
	dir := filepath.Join("/proc", strconv.Itoa(pid))
	want := strings.Join(args, "\x00") + "\x00"
	for end := time.Now().Add(limit); ; time.Sleep(time.Millisecond) {
		got, err := os.ReadFile(filepath.Join(dir, "cmdline"))
		if err == nil && string(got) == want {
			return nil
		}
		if time.Now().After(end) {
			exe, _ := os.Readlink(filepath.Join(dir, "exe"))
			stat, _ := os.ReadFile(filepath.Join(dir, "stat"))
			return fmt.Errorf("the test's own process %d didn't show its command line %q within %s, so nothing was checked: it shows %q (%v), runs %q, and its stat is %q",
				pid, want, limit, got, err, exe, stat)
		}
	}
}
