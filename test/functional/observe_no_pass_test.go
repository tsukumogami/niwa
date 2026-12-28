package functional

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
)

// noPassTextMax bounds each text a failed restart prints: the watcher's log and
// what the restarting command wrote.
const noPassTextMax = 4 << 10

// watcherRestart is what a restart step knows about the restart it made.
type watcherRestart struct {
	passesBefore int
	at           time.Time
	stderr       string
}

// noPassError is the error of a restart that no pass followed. What became of
// the scenario's watcher, its lock and its files goes to out, with the
// restarting command's output and the watcher's log. The error only points
// there: the test run repeats a step's error a hundred times and more. All of it
// is read from the scenario's own home and processes.
func noPassError(s *testState, r watcherRestart, waited time.Duration, out io.Writer) error {
	now := time.Now()
	facts := strings.Join([]string{
		describeWatchers(s),
		describeLock(s.homeDir),
		describeSpawned(s.homeDir, r.at, now),
		describeExiting(s.homeDir),
		describePasses(s, r.passesBefore),
	}, "\n")
	log, err := os.ReadFile(filepath.Join(hostdir.ObserverDir(s.homeDir), "watcher.log"))
	logText := lastPart(string(log))
	if err != nil {
		logText = fmt.Sprintf("(can't be read: %v)\n", err)
	}
	fmt.Fprintf(out, "\n=== no pass after the restart at %s\n%s\n--- standard error of the command that restarts the watcher\n%s--- the watcher's log\n%s=== end\n",
		stamp(r.at), facts, lastPart(r.stderr), logText)
	return fmt.Errorf("no pass within %s of the restart (why is printed once, under \"=== no pass after the restart\")", waited)
}

func stamp(t time.Time) string { return t.UTC().Format("15:04:05.000Z") }

// describeWatchers says which of the scenario's own watchers run, and for how
// long.
func describeWatchers(s *testState) string {
	pids := scenarioWatchers(s)
	if len(pids) == 0 {
		return "no watcher of the scenario is running"
	}
	var each []string
	for _, pid := range pids {
		text := strconv.Itoa(pid)
		if age, err := exec.Command("ps", "-o", "etime=", "-p", text).Output(); err == nil {
			text += " for " + strings.TrimSpace(string(age))
		}
		each = append(each, text)
	}
	return "watcher running: process " + strings.Join(each, ", ")
}

// describeLock says whether the watcher's lifetime lock is held, by which
// process, and whether that process is still there.
func describeLock(home string) string {
	held, holder, err := filelock.ProbeFileLock(hostdir.ObserverLockPath(home))
	switch {
	case err != nil:
		return fmt.Sprintf("the lock can't be read: %v", err)
	case !held:
		return "the lock is free"
	}
	pid := observe.HolderPID(holder)
	if pid == 0 {
		return fmt.Sprintf("the lock is held, and its holder line %q names no watcher", holder)
	}
	there := "exists"
	if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
		there = "is gone"
	}
	return fmt.Sprintf("the lock is held by process %d, which %s", pid, there)
}

// describeSpawned says whether spawned is there, the file a command writes when
// it starts a watcher, and on which side of the restart its time lies.
func describeSpawned(home string, restarted, now time.Time) string {
	data, err := os.ReadFile(hostdir.ObserverSpawnedPath(home))
	if errors.Is(err, fs.ErrNotExist) {
		return "spawned is missing"
	}
	if err != nil {
		return fmt.Sprintf("spawned can't be read: %v", err)
	}
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(data)))
	if err != nil {
		return "spawned is there and holds no time"
	}
	side := "after"
	if t.Before(restarted) {
		side = "before"
	}
	return fmt.Sprintf("spawned is there, written %s the restart (%s, %s ago)", side, stamp(t), now.Sub(t).Round(time.Millisecond))
}

func describeExiting(home string) string {
	_, err := os.Lstat(hostdir.ObserverExitingPath(home))
	switch {
	case err == nil:
		return "exiting is there"
	case errors.Is(err, fs.ErrNotExist):
		return "exiting is missing"
	}
	return fmt.Sprintf("exiting can't be read: %v", err)
}

func describePasses(s *testState, before int) string {
	n, err := passesOnDisk(s)
	if err != nil {
		return fmt.Sprintf("the record held %d passes before and can't be read now: %v", before, err)
	}
	return fmt.Sprintf("the record held %d passes before the restart and holds %d now", before, n)
}

// lastPart is the end of text, at most noPassTextMax bytes of it, ending in a
// newline.
func lastPart(text string) string {
	if strings.TrimSpace(text) == "" {
		return "(empty)\n"
	}
	cut := ""
	if len(text) > noPassTextMax {
		cut = fmt.Sprintf("(the last %d of %d bytes)\n", noPassTextMax, len(text))
		text = strings.ToValidUTF8(text[len(text)-noPassTextMax:], "")
	}
	return cut + strings.TrimRight(text, "\n") + "\n"
}

// TestNoPassErrorPrintsWhatItFoundOnce holds a home's lock with a watcher's
// holder line and checks that what is printed names the lock, the files and the
// passes and holds the log cut to its limit, and that the error stays short.
func TestNoPassErrorPrintsWhatItFoundOnce(t *testing.T) {
	home := t.TempDir()
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
	release, err := filelock.TryFileLock(hostdir.ObserverLockPath(home), fmt.Sprintf("niwa observe run %d", os.Getpid()))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	restarted := time.Now()
	log := "the first line\n" + strings.Repeat("x", noPassTextMax) + "\nthe last line\n"
	for path, text := range map[string]string{
		hostdir.ObserverSpawnedPath(home):                       restarted.Add(-time.Minute).UTC().Format(time.RFC3339Nano) + "\n",
		filepath.Join(hostdir.ObserverDir(home), "watcher.log"): log,
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var out strings.Builder
	got := noPassError(&testState{homeDir: home}, watcherRestart{passesBefore: 3, at: restarted, stderr: "what the command said\n"}, 30*time.Second, &out).Error()
	text := out.String()
	for _, want := range []string{
		"no watcher of the scenario is running",
		fmt.Sprintf("the lock is held by process %d, which exists", os.Getpid()),
		"spawned is there, written before the restart",
		"exiting is missing",
		"held 3 passes before the restart and holds 0 now",
		"what the command said",
		"the last line",
	} {
		if strings.Count(text, want) != 1 {
			t.Errorf("printed, want %q once:\n%s", want, text)
		}
	}
	if strings.Contains(text, "the first line") {
		t.Errorf("the log isn't cut to its last %d bytes:\n%s", noPassTextMax, text)
	}
	if !strings.HasPrefix(got, "no pass within 30s of the restart") || len(got) > 120 || strings.Contains(got, "\n") {
		t.Errorf("the error isn't one short line:\n%s", got)
	}
}
