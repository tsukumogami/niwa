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
	"github.com/tsukumogami/niwa/internal/testutil/ownargs"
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
	fmt.Fprintf(out, "\n=== no pass after the restart at %s (read one after another)\n%s\n--- standard error of the command that restarts the watcher\n%s--- the watcher's log\n%s=== end\n",
		stamp(r.at), facts, lastPart(r.stderr), logText)
	return fmt.Errorf("no pass within %s of the restart (why is printed once, under \"=== no pass after the restart\")", waited)
}

func stamp(t time.Time) string { return t.UTC().Format("15:04:05.000Z") }

// describeWatchers says which of the scenario's own watchers it found, and for
// how long they have run. It looks for itself, by the rule of scenarioWatchers:
// that one returns nothing for a failed look too, and here "none" and "can't
// tell" have to stay apart.
func describeWatchers(s *testState) string {
	dir := observerDir(s)
	if processSandboxRoot == "" || !strings.HasPrefix(dir, processSandboxRoot+string(filepath.Separator)) {
		return "the scenario's watchers can't be looked up: its home is outside the test sandbox"
	}
	out, err := exec.Command("pgrep", "-f", "observe run").Output()
	var exit *exec.ExitError
	if err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 1) {
		// pgrep exits 1 when nothing matches.
		return fmt.Sprintf("the scenario's watchers can't be looked up: pgrep: %v", err)
	}
	var found []string
	unread := 0
	for _, text := range strings.Fields(string(out)) {
		pid, err := strconv.Atoi(text)
		if err != nil || pid == os.Getpid() {
			continue
		}
		switch processCwd(pid) {
		case dir:
			age, err := exec.Command("ps", "-o", "etime=", "-p", text).Output()
			if err != nil {
				found = append(found, text+" (its age can't be read; it may just have ended)")
				continue
			}
			found = append(found, text+" for "+strings.TrimSpace(string(age)))
		case "":
			unread++
		}
	}
	line := "found no watcher of the scenario"
	if len(found) > 0 {
		line = "watcher running: process " + strings.Join(found, ", ")
	}
	if unread > 0 {
		line += fmt.Sprintf(" (but %d possible watchers have a working directory that can't be read)", unread)
	}
	return line
}

// describeLock says whether the watcher's lifetime lock is held, which process
// its holder line names, and whether a process with that id is there. The two
// are read one after the other, so the holder can end in between.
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
	there := "a process with that id exists"
	if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
		there = "no process with that id exists now"
	}
	return fmt.Sprintf("the lock is held, its holder line names process %d, and %s", pid, there)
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
	home, err := os.MkdirTemp(processSandboxRoot, "no-pass-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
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
		"found no watcher of the scenario",
		fmt.Sprintf("the lock is held, its holder line names process %d, and a process with that id exists", os.Getpid()),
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

// TestDescribeWatchersTellsNoneFromCantTell checks the three answers a look for
// the scenario's watcher can give: one runs, none does, and it can't tell.
func TestDescribeWatchersTellsNoneFromCantTell(t *testing.T) {
	home, err := os.MkdirTemp(processSandboxRoot, "watchers-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
	s := &testState{homeDir: home}

	// A stand-in with a watcher's words on its command line and a watcher's
	// working directory. It ends when its standard input closes.
	standIn := exec.Command("sh", "-c", "read line", "niwa observe run")
	standIn.Dir = observerDir(s)
	stdin, err := standIn.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := standIn.Start(); err != nil {
		t.Fatal(err)
	}
	ownargs.Wait(t, standIn)
	want := fmt.Sprintf("watcher running: process %d for ", standIn.Process.Pid)
	if got := describeWatchers(s); !strings.HasPrefix(got, want) {
		t.Errorf("with a watcher: got %q, want it to start with %q", got, want)
	}
	_ = stdin.Close()
	_ = standIn.Wait()

	if got, want := describeWatchers(s), "found no watcher of the scenario"; !strings.HasPrefix(got, want) {
		t.Errorf("without one: got %q, want it to start with %q", got, want)
	}
	if got, want := describeWatchers(&testState{homeDir: t.TempDir()}), "can't be looked up"; !strings.Contains(got, want) {
		t.Errorf("outside the sandbox: got %q, want it to say %q", got, want)
	}
	t.Setenv("PATH", t.TempDir())
	if got, want := describeWatchers(s), "can't be looked up: pgrep"; !strings.Contains(got, want) {
		t.Errorf("without pgrep: got %q, want it to say %q", got, want)
	}
}
