package livegate

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// seedRoot makes dir/name holding an owner marker for pid and start (none
// when pid is 0).
func seedRoot(t *testing.T, dir, name string, pid int, start string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.Mkdir(p, 0o700); err != nil {
		t.Fatal(err)
	}
	if pid != 0 {
		b, _ := json.Marshal(Owner{PID: pid, Start: start})
		if err := os.WriteFile(filepath.Join(p, ownerFile), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

// deadPID returns the pid of a process that has exited.
func deadPID(t *testing.T) int {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

// TestSweep seeds a private stand-in for os.TempDir() with six entries and
// shows the sweep removes only the stale roots, stopping the processes under
// them (one of which ignores SIGTERM), while a process under the live root
// keeps running.
func TestSweep(t *testing.T) {
	old := StopGrace
	StopGrace = 500 * time.Millisecond
	defer func() { StopGrace = old }()
	dir := shortDir(t)
	self := os.Getpid()
	deadOwner := seedRoot(t, dir, RootPrefix+"deadbeef", deadPID(t), "Thu Jan  1 00:00:00 2001")
	reusedOwner := seedRoot(t, dir, RootPrefix+"0reused0", self, "Mon Jan  1 00:00:00 2001")
	live := seedRoot(t, dir, RootPrefix+"0live000", self, processStart(self))
	noMarker := seedRoot(t, dir, RootPrefix+"nomarker", 0, "")
	other := seedRoot(t, dir, "other-dir", deadPID(t), "Thu Jan  1 00:00:00 2001")
	target := seedRoot(t, shortDir(t), RootPrefix+"target00", deadPID(t), "Thu Jan  1 00:00:00 2001")
	if err := os.WriteFile(filepath.Join(target, "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, RootPrefix+"symlink0")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	staleSleeper := startSleeper(t, deadOwner, "1")
	stubborn := startSleeper(t, deadOwner, "ignore-term")
	liveSleeper := startSleeper(t, live, "1")
	waitUnder(t, deadOwner, 2)
	waitUnder(t, live, 1)

	removed, problems := Sweep(dir)
	sort.Strings(removed)
	want := []string{reusedOwner, deadOwner}
	sort.Strings(want)
	if strings.Join(removed, ",") != strings.Join(want, ",") || len(problems) != 0 {
		t.Fatalf("Sweep removed %v (problems %v), want %v", removed, problems, want)
	}
	for _, p := range []string{deadOwner, reusedOwner} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("stale root %s is still there", p)
		}
	}
	for _, p := range []string{live, noMarker, other, link, target, filepath.Join(target, "keep")} {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s was removed: %v", p, err)
		}
	}
	if !exited(staleSleeper, 5*time.Second) || !exited(stubborn, 5*time.Second) {
		t.Error("a process under the stale root is still running")
	}
	if exited(liveSleeper, 300*time.Millisecond) {
		t.Error("the process under the live root was stopped")
	}
}

// waitUnder waits until Under(root) finds n processes.
func waitUnder(t *testing.T, root string, n int) []Proc {
	t.Helper()
	for i := 0; i < 200; i++ {
		procs, err := Under(root)
		if err != nil {
			t.Fatal(err)
		}
		if len(procs) == n {
			return procs
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("Under(%s) never found %d processes", root, n)
	return nil
}

// TestUnderStopRechecksStart shows Stop never signals a pid whose start time
// no longer matches the one recorded at scan time.
func TestUnderStopRechecksStart(t *testing.T) {
	root := filepath.Join(shortDir(t), RootPrefix+"recheck0")
	sleeper := startSleeper(t, root, "1")
	procs := waitUnder(t, root, 1)
	if procs[0].PID != sleeper.Process.Pid || procs[0].Start == "" {
		t.Fatalf("Under found %+v, want pid %d with a start time", procs, sleeper.Process.Pid)
	}
	Stop([]Proc{{PID: procs[0].PID, Start: "Mon Jan  1 00:00:00 2001"}})
	if exited(sleeper, 300*time.Millisecond) {
		t.Fatal("Stop signalled a pid whose start time didn't match")
	}
	Stop(procs)
	if !exited(sleeper, 5*time.Second) {
		t.Fatal("Stop didn't stop the matching process")
	}
}

// TestUnderPostTeardownCheck shows the post-teardown check fails naming a
// process under the root, by command line and, on Linux, by HOME or
// CLAUDE_CONFIG_DIR, and passes when none is left.
func TestUnderPostTeardownCheck(t *testing.T) {
	root, err := NewRoot(shortDir(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckNoneUnder(root.Path); err != nil {
		t.Fatalf("CheckNoneUnder with nothing under the root = %v", err)
	}
	byArg := startSleeper(t, root.Path, "1")
	waitUnder(t, root.Path, 1)
	err = CheckNoneUnder(root.Path)
	if err == nil || !strings.Contains(err.Error(), strconv.Itoa(byArg.Process.Pid)) {
		t.Fatalf("CheckNoneUnder = %v, want it to name pid %d", err, byArg.Process.Pid)
	}
	_ = byArg.Process.Kill()
	exited(byArg, 5*time.Second)
	if runtime.GOOS == "linux" {
		for _, kv := range []string{"HOME=" + root.Home(), "CLAUDE_CONFIG_DIR=" + root.Config()} {
			byEnv := startSleeper(t, "no-root-here", "1", kv)
			waitUnder(t, root.Path, 1)
			if err := CheckNoneUnder(root.Path); err == nil || !strings.Contains(err.Error(), strconv.Itoa(byEnv.Process.Pid)) {
				t.Errorf("with %s: CheckNoneUnder = %v, want it to name pid %d", strings.SplitN(kv, "=", 2)[0], err, byEnv.Process.Pid)
			}
			_ = byEnv.Process.Kill()
			exited(byEnv, 5*time.Second)
		}
	}
	waitUnder(t, root.Path, 0)
	if err := CheckNoneUnder(root.Path); err != nil {
		t.Fatalf("CheckNoneUnder after the processes ended = %v", err)
	}
}
