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
	// With the folders recorded there's nothing more to say about them.
	if err := observe.WriteWatcherFolders(f.home, nil); err != nil {
		t.Fatal(err)
	}
	out := runRootHook(t, observeLogCmd)
	if want := "niwa: replaced the session watcher from niwa 0.59.1 with niwa 0.66.0\n"; out != want {
		t.Fatalf("stderr = %q, want %q", out, want)
	}
	if len(f.stopped) != 1 || f.stopped[0] != 4242 || observerSpawnsFor(f.home) != 1 {
		t.Fatalf("stopped %v, started %d; want 4242 stopped and one started", f.stopped, observerSpawnsFor(f.home))
	}
	v, ok, err := observe.ReadWatcherVersion(f.home)
	if err != nil || !ok || v.PID != 4242 || v.Version != "0.59.1" || v.Self {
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
	if err := observe.WriteWatcherVersion(f.home, observe.WatcherVersion{PID: 4242, Version: "0.66.0", Self: true}); err != nil {
		t.Fatal(err)
	}
	if out := runRootHook(t, observeLogCmd); out != "" || f.probes != 0 {
		t.Fatalf("stderr %q, probes %d; want the file's version, current, and no probe", out, f.probes)
	}
	if err := observe.WriteWatcherVersion(f.home, observe.WatcherVersion{PID: 999, Version: "0.66.0", Self: true}); err != nil {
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
// replaced. On an armed host only a watcher that wrote its own version file,
// and so waits for an act in flight before it stops, is replaced: one from
// before that is left running with a line saying why.
func TestReplacementNeverTurnsActingOrAlertingOn(t *testing.T) {
	cases := []struct {
		name, running string
		self          bool
		file          func(home string) string
		blocked       string
	}{
		{"armed before acting", "0.48.2", false, observe.ArmedPath, "it can't act on sessions, but this host is armed"},
		{"route before alerting", "0.53.0", false, hostdir.ObserverAlertRoutePath, "it can't send alerts, but an alert route is set"},
		{"armed, watcher that doesn't wait for acts", "0.64.1", false, observe.ArmedPath, "doesn't wait for an act to finish before it stops"},
		{"armed, watcher that waits for acts", "0.64.1", true, observe.ArmedPath, ""},
		{"route after alerting", "0.53.1", false, hostdir.ObserverAlertRoutePath, ""},
		{"no files before both", "0.48.2", false, nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newReplaceFixture(t, "0.66.0", c.running)
			if c.self {
				if err := observe.WriteWatcherVersion(f.home, observe.WatcherVersion{PID: 4242, Version: c.running, Self: true}); err != nil {
					t.Fatal(err)
				}
			}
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

// A wake switch (~/.niwa/wake/on) holds no replacement back: the wake pass
// runs as niwa wake run, its own process, and no watcher reads the switch.
func TestTheWakeSwitchHoldsNoReplacementBack(t *testing.T) {
	f := newReplaceFixture(t, "0.66.0", "0.59.1")
	f.touch(t, hostdir.WakeOnPath(f.home))
	if out := runRootHook(t, observeLogCmd); !strings.HasPrefix(out, "niwa: replaced the session watcher") {
		t.Fatalf("stderr = %q", out)
	}
}

// A watcher whose version can't be learned is left running, with one line
// saying so and why, and its binary isn't asked again.
func TestAWatcherOfUnknownVersionIsLeftWithOneLine(t *testing.T) {
	f := newReplaceFixture(t, "0.66.0", "")
	probeWatcherVersion = func(int) (string, error) {
		f.probes++
		return "", errors.New("fork/exec /opt/niwa-0.59.1/niwa: no such file or directory")
	}
	for i := 0; i < 2; i++ {
		out := runRootHook(t, observeLogCmd)
		want := "niwa: the session watcher's niwa version can't be told (fork/exec /opt/niwa-0.59.1/niwa: no such file or directory) and niwa 0.66.0 is installed, so it's left running; stop it (kill 4242) and, once it has ended, run niwa observe ensure to start one from niwa 0.66.0\n"
		if out != want {
			t.Fatalf("stderr = %q, want %q", out, want)
		}
	}
	if f.probes != 1 || len(f.stopped) != 0 || observerSpawnsFor(f.home) != 0 {
		t.Fatalf("probes %d, stopped %v, started %d", f.probes, f.stopped, observerSpawnsFor(f.home))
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

// An old watcher that was stopped with no new one started leaves none running:
// any other command says so in one line, and ensure fails.
func TestAReplacementThatStopsButCannotStart(t *testing.T) {
	prev := spawnObserver
	spawnObserver = func(string) error { return errors.New("no process for you") }
	t.Cleanup(func() { spawnObserver = prev })

	f := newReplaceFixture(t, "0.66.0", "0.59.1")
	want := observerRestartFailedLine + "the one from niwa 0.59.1 was stopped to start niwa 0.66.0's: no process for you\n"
	if out := runRootHook(t, observeLogCmd); out != want || len(f.stopped) != 1 {
		t.Fatalf("stderr = %q, stopped %v, want %q", out, f.stopped, want)
	}

	g := newReplaceFixture(t, "0.66.0", "0.59.1")
	if _, err := runEnsure(t, false); err == nil || !strings.Contains(err.Error(), "no process for you") || len(g.stopped) != 1 {
		t.Fatalf("ensure = %v, stopped %v, want the start's failure", err, g.stopped)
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

// A watcher whose program path no longer exists, as kern.procargs2 gives
// on macOS after an upgrade removed the old version's directory, can't be
// asked its version: it counts as unknown, is left running and one line
// says so.
func TestAWatcherWhoseProgramIsGoneCountsAsUnknown(t *testing.T) {
	f := newReplaceFixture(t, "0.66.0", "")
	gone := filepath.Join(t.TempDir(), "niwa-0.59.1", "bin", "niwa")
	readWatcherProcess = func(int) (string, []string, error) { return gone, []string{gone, "observe", "run"}, nil }
	probeWatcherVersion = runVersionOf
	out := runRootHook(t, observeLogCmd)
	if !strings.HasPrefix(out, "niwa: the session watcher's niwa version can't be told (asking process 4242's niwa for its version: ") ||
		!strings.Contains(out, "no such file or directory") || strings.Count(out, "\n") != 1 {
		t.Fatalf("stderr = %q", out)
	}
	if len(f.stopped) != 0 || observerSpawnsFor(f.home) != 0 {
		t.Fatalf("stopped %v, started %d", f.stopped, observerSpawnsFor(f.home))
	}
}

// markingProgram writes a stand-in niwa that, if it were run, would leave a
// mark file and print a version. It returns the program and the mark's path.
func markingProgram(t *testing.T) (prog, mark string) {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	prog = filepath.Join(dir, "niwa")
	mark = filepath.Join(dir, "ran")
	body := "#!" + sh + "\n: > '" + mark + "'\necho 'niwa version 0.59.1'\n"
	if err := os.WriteFile(prog, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return prog, mark
}

// The probe is where niwa runs another program, so it runs nothing for a
// process whose command line isn't <prog> observe run.
func TestRunVersionOfRunsNothingForAProcessThatIsntAWatcher(t *testing.T) {
	prog, mark := markingProgram(t)
	prev := readWatcherProcess
	t.Cleanup(func() { readWatcherProcess = prev })
	for _, argv := range [][]string{
		{prog, "dispatch"},
		{prog, "observe"},
		{prog, "observe", "log"},
		{prog, "observe", "run", "--extra"},
		{prog, "run", "observe"},
		{prog},
		nil,
	} {
		readWatcherProcess = func(int) (string, []string, error) { return prog, argv, nil }
		if v, err := runVersionOf(4242); err == nil || v != "" {
			t.Errorf("argv %q: version %q, err %v; want a refusal", argv, v, err)
		}
		if _, err := os.Stat(mark); err == nil {
			t.Fatalf("argv %q: the program was run", argv)
		}
	}
	// The stand-in does leave its mark when it is a watcher, so the check
	// above can see a run.
	readWatcherProcess = func(int) (string, []string, error) { return prog, []string{prog, "observe", "run"}, nil }
	if v, err := runVersionOf(4242); err != nil || v != "0.59.1" {
		t.Fatalf("version %q, err %v", v, err)
	}
	if _, err := os.Stat(mark); err != nil {
		t.Fatalf("the stand-in left no mark when run: %v", err)
	}
}

// A process that isn't the user's is refused when it is read, and the probe
// runs nothing for it.
func TestRunVersionOfRunsNothingForAnotherUsersProcess(t *testing.T) {
	_, mark := markingProgram(t)
	prev := readWatcherProcess
	t.Cleanup(func() { readWatcherProcess = prev })
	readWatcherProcess = func(pid int) (string, []string, error) {
		return "", nil, fmt.Errorf("process %d isn't yours", pid)
	}
	if v, err := runVersionOf(4242); err == nil || v != "" || !strings.Contains(err.Error(), "isn't yours") {
		t.Fatalf("version %q, err %v; want the refusal", v, err)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Fatal("the program was run")
	}
	// The real reader refuses a process another user owns. Process 1 is
	// root's on a normal host; where it is this user's (a container, or
	// running as root) there is no other user's process to read.
	if os.Getuid() == 0 {
		return
	}
	readWatcherProcess = prev
	if _, _, err := watcherProcess(1); err == nil {
		t.Skip("process 1 is readable as this user's here")
	} else if !strings.Contains(err.Error(), "isn't yours") {
		t.Skipf("process 1 can't be read here: %v", err)
	}
	if _, err := runVersionOf(1); err == nil || !strings.Contains(err.Error(), "isn't yours") {
		t.Fatalf("err %v; want the refusal", err)
	}
}
