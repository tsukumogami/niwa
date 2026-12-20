package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
)

// replaceFixture is a watched home with a watcher holding the lock as pid
// 4242, the installed niwa at installed, and the process reads, the version
// probe and the stop stubbed. stopped records each pid signalled.
type replaceFixture struct {
	home    string
	stopped []int
	probes  int
	stopErr error
}

func newReplaceFixture(t *testing.T, installed, running string) *replaceFixture {
	t.Helper()
	f := &replaceFixture{home: watchedHome(t)}
	release, err := filelock.TryFileLock(hostdir.ObserverLockPath(f.home), "niwa observe run 4242")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
	prevInstalled, prevProbe, prevStop, prevRead := installedNiwaVersion, probeWatcherVersion, stopWatcher, readWatcherProcess
	t.Cleanup(func() {
		installedNiwaVersion, probeWatcherVersion, stopWatcher, readWatcherProcess = prevInstalled, prevProbe, prevStop, prevRead
	})
	installedNiwaVersion = func() string { return installed }
	probeWatcherVersion = func(pid int) (string, error) {
		f.probes++
		if pid != 4242 {
			return "", fmt.Errorf("probed pid %d", pid)
		}
		return running, nil
	}
	stopWatcher = func(pid int) error {
		f.stopped = append(f.stopped, pid)
		return f.stopErr
	}
	readWatcherProcess = func(pid int) (string, []string, error) {
		return "/proc/4242/exe", []string{"/opt/niwa-" + running + "/niwa", "observe", "run"}, nil
	}
	return f
}

func (f *replaceFixture) touch(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A command from a newer niwa replaces an older watcher, says so in one
// line, and learns the old watcher's version once: the next command reads it
// from the version file.
func TestANewerNiwaReplacesAnOlderWatcher(t *testing.T) {
	f := newReplaceFixture(t, "v0.66.0", "0.59.1")
	out := runRootHook(t, observeLogCmd)
	if want := "niwa: replaced the session watcher from niwa 0.59.1 with niwa 0.66.0\n"; out != want {
		t.Fatalf("stderr = %q, want %q", out, want)
	}
	if len(f.stopped) != 1 || f.stopped[0] != 4242 || observerSpawnsFor(f.home) != 1 {
		t.Fatalf("stopped %v, started %d; want 4242 stopped and one started", f.stopped, observerSpawnsFor(f.home))
	}
	v, ok, err := observe.ReadWatcherVersion(f.home)
	if err != nil || !ok || v.PID != 4242 || v.Version != "0.59.1" {
		t.Fatalf("version file %+v %v %v", v, ok, err)
	}
	// The next command, with the start still fresh, leaves it to the
	// watcher on its way and asks nothing.
	if out := runRootHook(t, listCmd); out != "" || len(f.stopped) != 1 || f.probes != 1 {
		t.Fatalf("second command: stderr %q, stopped %v, probes %d", out, f.stopped, f.probes)
	}
}

// An older or the same niwa never replaces the running watcher, and a
// development build on either side replaces nothing. None of them says
// anything.
func TestNoReplacementUnlessTheWatcherIsOlder(t *testing.T) {
	for _, c := range []struct{ installed, running string }{
		{"0.59.1", "0.64.1"},
		{"0.64.1", "0.64.1"},
		{"dev-abc123", "0.59.1"},
		{"0.66.0", "dev-abc123"},
		{"0.66.0", ""},
		{"0.66.0-rc.1", "0.59.1"},
	} {
		t.Run(c.installed+"_"+c.running, func(t *testing.T) {
			f := newReplaceFixture(t, c.installed, c.running)
			if out := runRootHook(t, observeLogCmd); out != "" {
				t.Fatalf("stderr = %q, want nothing", out)
			}
			if len(f.stopped) != 0 || observerSpawnsFor(f.home) != 0 {
				t.Fatalf("stopped %v, started %d", f.stopped, observerSpawnsFor(f.home))
			}
		})
	}
}

// The version file a watcher wrote for itself is read instead of asking its
// binary; one written for another pid isn't.
func TestTheVersionFileIsReadForItsOwnPidOnly(t *testing.T) {
	f := newReplaceFixture(t, "0.66.0", "0.59.1")
	if err := observe.WriteWatcherVersion(f.home, 4242, "0.66.0"); err != nil {
		t.Fatal(err)
	}
	if out := runRootHook(t, observeLogCmd); out != "" || f.probes != 0 {
		t.Fatalf("stderr %q, probes %d; want the file's version, current, and no probe", out, f.probes)
	}
	if err := observe.WriteWatcherVersion(f.home, 999, "0.66.0"); err != nil {
		t.Fatal(err)
	}
	runRootHook(t, observeLogCmd)
	if f.probes != 1 || len(f.stopped) != 1 {
		t.Fatalf("probes %d, stopped %v; want the binary asked and the watcher replaced", f.probes, f.stopped)
	}
}

// A watcher in the middle of an act is never stopped: the command says
// which versions it found and goes on, and a later command replaces it.
func TestAWatcherActingIsNotReplaced(t *testing.T) {
	f := newReplaceFixture(t, "0.66.0", "0.59.1")
	st := observe.UnstickState{Schema: observe.UnstickSchema, InFlight: time.Now().UTC()}
	if err := observe.WriteUnstickState(f.home, dispatchTestSessionID, st); err != nil {
		t.Fatal(err)
	}
	out := runRootHook(t, observeLogCmd)
	if !strings.HasPrefix(out, "niwa: the session watcher is niwa 0.59.1 and niwa 0.66.0 is installed, and it's acting on a session") || strings.Count(out, "\n") != 1 {
		t.Fatalf("stderr = %q", out)
	}
	if len(f.stopped) != 0 || observerSpawnsFor(f.home) != 0 {
		t.Fatalf("stopped %v, started %d", f.stopped, observerSpawnsFor(f.home))
	}
	st.InFlight = time.Time{}
	if err := observe.WriteUnstickState(f.home, dispatchTestSessionID, st); err != nil {
		t.Fatal(err)
	}
	if out := runRootHook(t, observeLogCmd); !strings.HasPrefix(out, "niwa: replaced the session watcher") {
		t.Fatalf("stderr once the act is done = %q", out)
	}
}

// Replacing never turns acting or alerting on: a watcher from before acting
// on an armed host, or from before alerting with a route set, is left to a
// person, with a line naming the file. A watcher that already could is
// replaced.
func TestReplacementNeverTurnsActingOrAlertingOn(t *testing.T) {
	cases := []struct {
		name, running string
		file          func(home string) string
		blocked       string
	}{
		{"armed before acting", "0.48.2", observe.ArmedPath, "it can't act on sessions, but this host is armed"},
		{"route before alerting", "0.53.0", hostdir.ObserverAlertRoutePath, "it can't send alerts, but an alert route is set"},
		{"armed after acting", "0.49.0", observe.ArmedPath, ""},
		{"route after alerting", "0.53.1", hostdir.ObserverAlertRoutePath, ""},
		{"no files before both", "0.48.2", nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newReplaceFixture(t, "0.66.0", c.running)
			if c.file != nil {
				f.touch(t, c.file(f.home))
			}
			out := runRootHook(t, observeLogCmd)
			if c.blocked == "" {
				if !strings.HasPrefix(out, "niwa: replaced the session watcher") || len(f.stopped) != 1 {
					t.Fatalf("stderr %q, stopped %v; want it replaced", out, f.stopped)
				}
				return
			}
			if !strings.Contains(out, c.blocked) || !strings.Contains(out, "kill 4242") || strings.Count(out, "\n") != 1 {
				t.Fatalf("stderr = %q, want one line holding %q", out, c.blocked)
			}
			if len(f.stopped) != 0 || observerSpawnsFor(f.home) != 0 {
				t.Fatalf("stopped %v, started %d", f.stopped, observerSpawnsFor(f.home))
			}
		})
	}
}

// A replacement that fails is one line naming both versions, and the
// command goes on; so is a lock holder that isn't a watcher.
func TestAFailedReplacementIsOneLine(t *testing.T) {
	f := newReplaceFixture(t, "0.66.0", "0.59.1")
	f.stopErr = errors.New("operation not permitted")
	out := runRootHook(t, observeLogCmd)
	if out != "niwa: the session watcher is niwa 0.59.1 and niwa 0.66.0 is installed, and it couldn't be replaced: operation not permitted\n" {
		t.Fatalf("stderr = %q", out)
	}
	if observerSpawnsFor(f.home) != 0 {
		t.Fatal("a watcher was started though the old one wasn't stopped")
	}

	g := newReplaceFixture(t, "0.66.0", "0.59.1")
	readWatcherProcess = func(int) (string, []string, error) { return "/bin/sleep", []string{"sleep", "100"}, nil }
	if out := runRootHook(t, observeLogCmd); !strings.Contains(out, "isn't a session watcher") || len(g.stopped) != 0 {
		t.Fatalf("stderr %q, stopped %v", out, g.stopped)
	}
}

// A running watcher whose listing hasn't read for several passes is named
// by every command in one line; a file another watcher left says nothing.
func TestAnUnreadableListingIsOneLine(t *testing.T) {
	home := watchedHome(t)
	release, err := filelock.TryFileLock(hostdir.ObserverLockPath(home), "niwa observe run 4242")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	write := func(pid int) {
		data := fmt.Sprintf(`{"schema":%q,"pid":%d,"since":"2026-12-20T10:00:00Z","passes":7,"error":"claude agents --json --all: fork/exec /v/2.1.346: no such file or directory"}`, observe.ListingUnreadableSchema, pid)
		if err := os.WriteFile(hostdir.ObserverListingUnreadablePath(home), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(4242)
	out := runRootHook(t, observeLogCmd)
	if !strings.HasPrefix(out, "niwa: the session watcher hasn't been able to read the session listing since ") ||
		!strings.Contains(out, "(7 passes): claude agents --json --all: fork/exec /v/2.1.346: no such file or directory") || strings.Count(out, "\n") != 1 {
		t.Fatalf("stderr = %q", out)
	}
	write(5000)
	if out := runRootHook(t, observeLogCmd); out != "" {
		t.Fatalf("stderr for another watcher's file = %q", out)
	}
}

// The version probe runs a watcher's program with --version and reads its
// version line. Run against this host's shell standing in for the program.
func TestRunVersionOfReadsTheVersionLine(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	prog := filepath.Join(dir, "niwa")
	if err := os.WriteFile(prog, []byte("#!"+sh+"\necho 'niwa version 0.59.1'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	prev := readWatcherProcess
	t.Cleanup(func() { readWatcherProcess = prev })
	readWatcherProcess = func(int) (string, []string, error) { return prog, []string{prog, "observe", "run"}, nil }
	if v, err := runVersionOf(1); err != nil || v != "0.59.1" {
		t.Fatalf("version %q, err %v", v, err)
	}
	readWatcherProcess = func(int) (string, []string, error) { return prog, []string{prog, "dispatch"}, nil }
	if _, err := runVersionOf(1); err == nil {
		t.Fatal("a process that isn't a watcher was asked for its version")
	}
}

// watcherProcess reads this test's own process: its program runs and its
// command line is its own.
func TestWatcherProcessReadsAProcess(t *testing.T) {
	exe, argv, err := watcherProcess(os.Getpid())
	if err != nil {
		t.Skipf("can't read processes here: %v", err)
	}
	if len(argv) == 0 || argv[0] != os.Args[0] {
		t.Fatalf("argv %q, want this process's %q", argv, os.Args)
	}
	if _, err := os.Stat(exe); err != nil {
		t.Fatalf("program %q: %v", exe, err)
	}
}
