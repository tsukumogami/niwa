package cli

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/watch/scheduler"
)

// ownFolder makes a folder a check passes and gives its path.
func ownFolder(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "own")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func recordFolders(t *testing.T, home string, set observe.WatcherFolders) {
	t.Helper()
	if err := observe.WriteWatcherFolders(home, set); err != nil {
		t.Fatal(err)
	}
}

func wantRecorded(t *testing.T, home string, want observe.WatcherFolders) {
	t.Helper()
	got, ok, err := observe.ReadWatcherFolders(home)
	if err != nil || ok != (want != nil) || !maps.Equal(got, want) {
		t.Fatalf("recorded %v %v %v, want %v", got, ok, err, want)
	}
}

// spawnedStamp reports whether a start was noted, which holds the next one
// off for a minute.
func spawnedStamp(home string) bool {
	_, err := os.Lstat(hostdir.ObserverSpawnedPath(home))
	return err == nil
}

// foldersCallerIs places the caller of the person-only commands and gives them this
// process's environment.
func foldersCallerIs(t *testing.T, a attribution.Attribution) {
	t.Helper()
	placeLoginCaller(t, a)
	prev := scheduleEnviron
	scheduleEnviron = os.Environ
	t.Cleanup(func() { scheduleEnviron = prev })
}

// The recorded folders are the watcher's, whatever the command that starts
// it has.
func TestARecordedFolderWinsOverTheCallers(t *testing.T) {
	home := watchedHome(t)
	started := startRealWatcherStandIn(t, home)
	own := ownFolder(t)
	recordFolders(t, home, observe.WatcherFolders{"XDG_STATE_HOME": own})
	tmp := useTemporaryFolders(t)
	if out := runRootHook(t, listCmd); out != observerRestartedLine+"\n" {
		t.Fatalf("stderr = %q", out)
	}
	env, ok := started()
	if !ok {
		t.Fatal("no watcher was started")
	}
	if strings.Contains(env, tmp) || !strings.Contains(env, "XDG_STATE_HOME="+own+"\n") || strings.Contains(env, "CLAUDE_CONFIG_DIR=") {
		t.Fatalf("the watcher was given\n%s", env)
	}
}

// The watcher gets no TMPDIR of a command's: none on Linux, and on macOS the
// system's folder for the user.
func TestTheWatchersTMPDIRIsNeverTheCallers(t *testing.T) {
	home := watchedHome(t)
	started := startRealWatcherStandIn(t, home)
	useAccountFolders(t)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	if out := runRootHook(t, listCmd); out != observerRestartedLine+"\n" {
		t.Fatalf("a changed TMPDIR alone held the start back: %q", out)
	}
	env, _ := started()
	if strings.Contains(env, tmp) {
		t.Fatalf("the watcher was given the command's TMPDIR:\n%s", env)
	}
	if has := strings.Contains(env, "TMPDIR="); has != (runtime.GOOS == "darwin") {
		t.Fatalf("on %s the watcher was given\n%s", runtime.GOOS, env)
	}
}

func TestAccountTempDirTakesOnlyADirectory(t *testing.T) {
	dir := t.TempDir()
	for name, c := range map[string]struct{ body, want string }{
		"a directory":     {"[ \"$1\" = DARWIN_USER_TEMP_DIR ] && echo '" + dir + "'", dir},
		"nothing there":   {"echo '" + filepath.Join(dir, "gone") + "'", ""},
		"a relative path": {"echo .", ""},
		"a failure":       {"echo '" + dir + "'; exit 1", ""},
	} {
		prog := filepath.Join(t.TempDir(), "getconf")
		writeExec(t, prog, "#!/bin/sh\n"+c.body+"\n")
		if got := accountTempDir(prog); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	if got := accountTempDir(filepath.Join(dir, "no-getconf")); got != "" {
		t.Errorf("no getconf: %q", got)
	}
}

// A default spelled out, by its path or by another path to it, is the same as
// one left unset.
func TestADefaultSpelledOutIsTheDefault(t *testing.T) {
	home := watchedHome(t)
	useAccountFolders(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config")+"/")
	if err := os.Mkdir(filepath.Join(home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "claude")
	if err := os.Symlink(filepath.Join(home, ".claude"), link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", link)
	if out := runRootHook(t, listCmd); out != observerRestartedLine+"\n" || observerSpawnsFor(home) != 1 {
		t.Fatalf("stderr %q, started %d", out, observerSpawnsFor(home))
	}
}

// With nothing recorded and no login item, a command with folders of its own
// starts no watcher and notes no start, so the next command on the account's
// folders starts one at once.
func TestACallerWithOtherFoldersStartsNoWatcher(t *testing.T) {
	home := watchedHome(t)
	useAccountFolders(t)
	t.Setenv("XDG_STATE_HOME", ownFolder(t))
	out := runRootHook(t, observeLogCmd)
	if !strings.HasPrefix(out, watcherNotStartedFoldersLine) || !strings.Contains(out, "(XDG_STATE_HOME)") ||
		!strings.Contains(out, "`niwa observe folders set`") || strings.Count(out, "\n") != 1 {
		t.Fatalf("stderr = %q", out)
	}
	if observerSpawnsFor(home) != 0 || spawnedStamp(home) {
		t.Fatal("a watcher was started, or a start noted")
	}
	os.Unsetenv("XDG_STATE_HOME")
	if out := runRootHook(t, listCmd); out != observerRestartedLine+"\n" || observerSpawnsFor(home) != 1 {
		t.Fatalf("the next command: stderr %q, started %d", out, observerSpawnsFor(home))
	}
}

// The same command leaves an older watcher running, and one on the defaults
// replaces it.
func TestACallerWithOtherFoldersLeavesAnOlderWatcherRunning(t *testing.T) {
	f := newReplaceFixture(t, "0.66.0", "0.59.1")
	useAccountFolders(t)
	t.Setenv("CLAUDE_CONFIG_DIR", ownFolder(t))
	out := runRootHook(t, observeLogCmd)
	if !strings.HasPrefix(out, "niwa: the session watcher is niwa 0.59.1 and niwa 0.66.0 is installed, but it wasn't replaced: ") ||
		!strings.Contains(out, "`niwa observe folders set`") || strings.Count(out, "\n") != 1 {
		t.Fatalf("stderr = %q", out)
	}
	if len(f.stopped) != 0 || observerSpawnsFor(f.home) != 0 {
		t.Fatalf("stopped %v, started %d", f.stopped, observerSpawnsFor(f.home))
	}
	os.Unsetenv("CLAUDE_CONFIG_DIR")
	out = runRootHook(t, observeLogCmd)
	if want := "niwa: replaced the session watcher from niwa 0.59.1 with niwa 0.66.0\n" + watcherDefaultedLine + "\n"; out != want {
		t.Fatalf("stderr = %q, want %q", out, want)
	}
	if len(f.stopped) != 1 || observerSpawnsFor(f.home) != 1 {
		t.Fatalf("stopped %v, started %d", f.stopped, observerSpawnsFor(f.home))
	}
}

// A choice that can't be used is found out before anything is stopped, and
// the defaults never stand in for it.
func TestAChoiceThatCantBeUsedStartsAndStopsNothing(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, home string){
		"a recorded folder is gone": func(t *testing.T, home string) {
			recordFolders(t, home, observe.WatcherFolders{"XDG_STATE_HOME": filepath.Join(home, "gone")})
		},
		"a recorded folder others can write": func(t *testing.T, home string) {
			dir := ownFolder(t)
			if err := os.Chmod(dir, 0o777); err != nil {
				t.Fatal(err)
			}
			recordFolders(t, home, observe.WatcherFolders{"XDG_STATE_HOME": dir})
		},
		"the record can't be read": func(t *testing.T, home string) {
			writeTestFile(t, hostdir.ObserverFoldersPath(home), "x")
		},
		"the login item can't be read": func(t *testing.T, home string) {
			writeTestFile(t, scheduler.LoginSystemdPath(home), "[Service]\nEnvironment=XDG_STATE_HOME=/s\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			useAccountFolders(t)
			home := watchedHome(t)
			spoil(t, home)
			// Said by any command each time, like any fault of the watcher's.
			for range 2 {
				out := runRootHook(t, listCmd)
				if !strings.HasPrefix(out, watcherNotStartedFoldersLine) || !strings.Contains(out, foldersRecordAdvice) || strings.Count(out, "\n") != 1 {
					t.Fatalf("stderr = %q", out)
				}
			}
			if observerSpawnsFor(home) != 0 || spawnedStamp(home) {
				t.Fatal("a watcher was started, or a start noted")
			}
			if out, err := runEnsure(t, false); err == nil {
				t.Fatalf("ensure passed with no watcher started: %q", out)
			}
			// No path to a watcher goes around the check.
			if err := startObserver(home); err == nil {
				t.Fatal("startObserver started a watcher")
			}

			f := newReplaceFixture(t, "0.66.0", "0.59.1")
			spoil(t, f.home)
			if out := runRootHook(t, listCmd); !strings.Contains(out, "but it wasn't replaced: ") || strings.Count(out, "\n") != 1 {
				t.Fatalf("stderr with an older watcher = %q", out)
			}
			if len(f.stopped) != 0 || observerSpawnsFor(f.home) != 0 {
				t.Fatalf("stopped %v, started %d", f.stopped, observerSpawnsFor(f.home))
			}
			// A watcher is running, so ensure has done its work.
			if out, err := runEnsure(t, false); err != nil {
				t.Fatalf("ensure with an older watcher left running: %q %v", out, err)
			}
		})
	}
}

// The folders of a login item installed before there was a record count as
// recorded, and a record wins over them.
func TestTheLoginItemsFoldersCountUntilThereIsARecord(t *testing.T) {
	home := watchedHome(t)
	useAccountFolders(t)
	item, recorded := ownFolder(t), ownFolder(t)
	writeTestFile(t, scheduler.LoginSystemdPath(home), "[Service]\nEnvironment=\"XDG_STATE_HOME="+item+"\"\n")
	t.Setenv("CLAUDE_CONFIG_DIR", ownFolder(t)) // the caller's, which don't matter
	started := startRealWatcherStandIn(t, home)
	runRootHook(t, listCmd)
	if env, _ := started(); env != "XDG_STATE_HOME="+item+"\n" && runtime.GOOS != "darwin" {
		t.Fatalf("the watcher was given\n%s", env)
	}
	recordFolders(t, home, observe.WatcherFolders{"XDG_STATE_HOME": recorded})
	a, err := readAccountFolders(home)
	if err != nil || a.set["XDG_STATE_HOME"] != recorded {
		t.Fatalf("with a record: %+v %v", a, err)
	}
}

// Any command but dispatch and observe's says a line about the folders once
// for the account, each of the two by itself; observe's say theirs each time.
func TestAnOrdinaryCommandSaysTheFoldersOnce(t *testing.T) {
	home := watchedHome(t)
	useAccountFolders(t)
	t.Setenv("XDG_STATE_HOME", ownFolder(t))
	// Dispatch says its own line, so its hook neither says one ahead of it
	// nor uses up the once.
	if out := runRootHook(t, dispatchCmd); out != "" || observe.FoldersTold(home, observe.FoldersRefused) {
		t.Fatalf("dispatch's hook said it ahead of dispatch: %q", out)
	}
	if out := runRootHook(t, listCmd); !strings.HasPrefix(out, watcherNotStartedFoldersLine) {
		t.Fatalf("the first command: %q", out)
	}
	if out := runRootHook(t, listCmd); out != "" {
		t.Fatalf("the second command: %q", out)
	}
	for range 2 {
		if out := runRootHook(t, observeLogCmd); !strings.HasPrefix(out, watcherNotStartedFoldersLine) {
			t.Fatalf("an observe command: %q", out)
		}
	}
	if !observe.FoldersTold(home, observe.FoldersRefused) {
		t.Fatal("no mark was kept")
	}

	// A replacement on the defaults is the other of the two, and a program
	// that was refused before doesn't use it up.
	f := newReplaceFixture(t, "0.66.0", "0.59.1")
	useAccountFolders(t)
	if err := observe.MarkFoldersTold(f.home, observe.FoldersRefused); err != nil {
		t.Fatal(err)
	}
	if out := runRootHook(t, listCmd); !strings.Contains(out, watcherDefaultedLine) || !observe.FoldersTold(f.home, observe.FoldersDefaulted) {
		t.Fatalf("the first replacement: %q", out)
	}
	g := newReplaceFixture(t, "0.66.0", "0.59.1")
	if err := observe.MarkFoldersTold(g.home, observe.FoldersDefaulted); err != nil {
		t.Fatal(err)
	}
	if out := runRootHook(t, listCmd); out != "niwa: replaced the session watcher from niwa 0.59.1 with niwa 0.66.0\n" {
		t.Fatalf("a replacement once told: %q", out)
	}
}

// A mark that can't be written costs a repeated line and nothing else.
func TestAMarkThatCantBeWrittenFailsNoCommand(t *testing.T) {
	prev := markFoldersTold
	t.Cleanup(func() { markFoldersTold = prev })
	markFoldersTold = func(string, observe.FoldersNotice) error { return errors.New("read-only file system") }
	watchedHome(t)
	useAccountFolders(t)
	t.Setenv("XDG_STATE_HOME", ownFolder(t))
	for range 2 {
		if out := runRootHook(t, listCmd); !strings.HasPrefix(out, watcherNotStartedFoldersLine) || strings.Count(out, "\n") != 1 {
			t.Fatalf("stderr = %q", out)
		}
	}
}

// Dispatch says it each time, in a line of its own that names the command,
// and still leaves the session's marker for the watcher that comes.
func TestDispatchSaysEachTimeThatNothingWatches(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	useAccountFolders(t)
	t.Setenv("CLAUDE_CONFIG_DIR", ownFolder(t))
	m := observerMarker(dispatchTestSessionID, "d-1", "/ws", "/ws/inst", time.Now())
	for range 2 {
		var stderr strings.Builder
		watchDispatchedSession(&stderr, home, claudeLaunchSpec(), m)
		out := stderr.String()
		if !strings.HasPrefix(out, watcherNotStartedFoldersLine) || !strings.Contains(out, "sessions aren't being watched") ||
			!strings.Contains(out, "`niwa observe folders set`") || strings.Count(out, "\n") != 1 {
			t.Fatalf("stderr = %q", out)
		}
	}
	if markers, bad := observe.ReadMarkers(hostdir.ObserverWatchedDir(home)); len(markers) != 1 || len(bad) != 0 {
		t.Fatalf("markers %v %v", markers, bad)
	}
}

func TestFoldersShowsWhatTheNextWatcherGets(t *testing.T) {
	home := watchedHome(t)
	useAccountFolders(t)
	show := func() (string, error) {
		out, _, err := runSchedule(t, observeFoldersCmd.RunE)
		return out, err
	}
	out, err := show()
	if err != nil || !strings.Contains(out, "none are recorded") || strings.Count(out, "(default)") != 3 {
		t.Fatalf("%q %v", out, err)
	}
	own := ownFolder(t)
	recordFolders(t, home, observe.WatcherFolders{"XDG_STATE_HOME": own})
	out, err = show()
	if err != nil || !strings.Contains(out, "recorded in ") || !strings.Contains(out, own+"\n") || strings.Count(out, "(default)") != 2 {
		t.Fatalf("%q %v", out, err)
	}
	if err := os.Remove(own); err != nil {
		t.Fatal(err)
	}
	if out, err = show(); err == nil || out != "" || !strings.Contains(err.Error(), foldersRecordAdvice) {
		t.Fatalf("with the folder gone: %q %v", out, err)
	}
}

func TestFoldersSetAndClear(t *testing.T) {
	home := watchedHome(t)
	useAccountFolders(t)
	foldersCallerIs(t, testPerson)
	own := ownFolder(t)
	t.Setenv("XDG_STATE_HOME", own)

	// The hook leaves the start to the command, which has the folders then.
	for _, cmd := range []*cobra.Command{observeFoldersSetCmd, observeFoldersClearCmd} {
		if out := runRootHook(t, cmd); out != "" || observerSpawnsFor(home) != 0 {
			t.Fatalf("the hook for %s: %q, started %d", cmd.Name(), out, observerSpawnsFor(home))
		}
	}
	out, _, err := runSchedule(t, observeFoldersSetCmd.RunE)
	if err != nil || !strings.Contains(out, own) || !strings.Contains(out, "Started the session watcher") || observerSpawnsFor(home) != 1 {
		t.Fatalf("set: %q %v, started %d", out, err, observerSpawnsFor(home))
	}
	wantRecorded(t, home, observe.WatcherFolders{"XDG_STATE_HOME": own})

	out, _, err = runSchedule(t, observeFoldersClearCmd.RunE)
	if err != nil || strings.Contains(out, own) || strings.Count(out, "(default)") != 3 || observerSpawnsFor(home) != 2 {
		t.Fatalf("clear: %q %v, started %d", out, err, observerSpawnsFor(home))
	}
	wantRecorded(t, home, nil)
}

// clear goes on to the running watcher with nothing recorded too, so running
// it again does what the run that was refused couldn't.
func TestClearWithNothingRecorded(t *testing.T) {
	t.Run("after a clear the watcher's act refused", func(t *testing.T) {
		f := newReplaceFixture(t, "0.66.0", "0.66.0")
		useAccountFolders(t)
		foldersCallerIs(t, testPerson)
		recordFolders(t, f.home, observe.WatcherFolders{"XDG_STATE_HOME": ownFolder(t)})
		act := func(at time.Time) {
			t.Helper()
			if err := observe.WriteUnstickState(f.home, dispatchTestSessionID, observe.UnstickState{Schema: observe.UnstickSchema, InFlight: at}); err != nil {
				t.Fatal(err)
			}
		}
		act(time.Now().UTC())
		_, _, err := runSchedule(t, observeFoldersClearCmd.RunE)
		if err == nil || !strings.Contains(err.Error(), "the record is removed, but ") || !strings.Contains(err.Error(), "run this again in a minute") || len(f.stopped) != 0 {
			t.Fatalf("clear during an act: %v, stopped %v", err, f.stopped)
		}
		wantRecorded(t, f.home, nil)

		act(time.Time{})
		out, _, err := runSchedule(t, observeFoldersClearCmd.RunE)
		if err != nil || !strings.Contains(out, "No folders were recorded.") || strings.Count(out, "(default)") != 3 || !strings.Contains(out, "Replaced the running session watcher") {
			t.Fatalf("clear again: %q %v", out, err)
		}
		if len(f.stopped) != 1 || observerSpawnsFor(f.home) != 1 {
			t.Fatalf("clear again: stopped %v, started %d; want one of each", f.stopped, observerSpawnsFor(f.home))
		}
		wantRecorded(t, f.home, nil)
	})
	t.Run("no watcher and no session watched", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		useAccountFolders(t)
		foldersCallerIs(t, testPerson)
		out, _, err := runSchedule(t, observeFoldersClearCmd.RunE)
		if err != nil || !strings.Contains(out, "No folders were recorded.") || !strings.Contains(out, "No session is watched") || observerSpawnsFor(home) != 0 {
			t.Fatalf("%q %v, started %d", out, err, observerSpawnsFor(home))
		}
		wantRecorded(t, home, nil)
	})
	t.Run("a newer niwa's watcher, then with that niwa", func(t *testing.T) {
		f := newReplaceFixture(t, "0.66.0", "0.67.0")
		useAccountFolders(t)
		foldersCallerIs(t, testPerson)
		_, _, err := runSchedule(t, observeFoldersClearCmd.RunE)
		if err == nil || !strings.Contains(err.Error(), "no folders were recorded, but ") || !strings.Contains(err.Error(), "run this with that niwa") || len(f.stopped) != 0 || observerSpawnsFor(f.home) != 0 {
			t.Fatalf("clear with the older niwa: %v, stopped %v, started %d", err, f.stopped, observerSpawnsFor(f.home))
		}
		installedNiwaVersion = func() string { return "0.67.0" }
		out, _, err := runSchedule(t, observeFoldersClearCmd.RunE)
		if err != nil || !strings.Contains(out, "Replaced the running session watcher") || len(f.stopped) != 1 || observerSpawnsFor(f.home) != 1 {
			t.Fatalf("clear with that niwa: %q %v, stopped %v, started %d", out, err, f.stopped, observerSpawnsFor(f.home))
		}
	})
}

func TestFoldersSetRefusesAFolderThatFailsItsCheck(t *testing.T) {
	home := watchedHome(t)
	useAccountFolders(t)
	foldersCallerIs(t, testPerson)
	before := observe.WatcherFolders{"XDG_STATE_HOME": ownFolder(t)}
	recordFolders(t, home, before)
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "gone"))
	if out, _, err := runSchedule(t, observeFoldersSetCmd.RunE); err == nil || !strings.Contains(err.Error(), "nothing was changed") || out != "" {
		t.Fatalf("%q %v", out, err)
	}
	wantRecorded(t, home, before)
}

func TestFoldersSetReplacesARecordItCantRead(t *testing.T) {
	home := watchedHome(t)
	useAccountFolders(t)
	foldersCallerIs(t, testPerson)
	writeTestFile(t, hostdir.ObserverFoldersPath(home), "x")
	if _, _, err := runSchedule(t, observeFoldersSetCmd.RunE); err != nil {
		t.Fatal(err)
	}
	wantRecorded(t, home, observe.WatcherFolders{})
}

func TestAnAgentSessionCantChooseTheFolders(t *testing.T) {
	home := watchedHome(t)
	useAccountFolders(t)
	foldersCallerIs(t, attribution.Attribution{Kind: attribution.Agent, Evidence: "a test"})
	before := observe.WatcherFolders{"XDG_STATE_HOME": ownFolder(t)}
	recordFolders(t, home, before)
	for _, cmd := range []*cobra.Command{observeFoldersSetCmd, observeFoldersClearCmd} {
		if _, _, err := runSchedule(t, cmd.RunE); err == nil || !strings.Contains(err.Error(), "agent session") {
			t.Errorf("%s: %v", cmd.Name(), err)
		}
	}
	wantRecorded(t, home, before)
	if observerSpawnsFor(home) != 0 {
		t.Error("a watcher was started")
	}
}

// A running watcher can't change its folders, and no other command compares
// them, so set and clear replace one of their own version too.
func TestSetAndClearReplaceARunningWatcher(t *testing.T) {
	for _, running := range []string{"0.66.0", "0.59.1"} {
		f := newReplaceFixture(t, "v0.66.0", running)
		useAccountFolders(t)
		foldersCallerIs(t, testPerson)
		// A start in the last minute doesn't hold it off.
		if err := observe.StartWatcher(f.home, time.Now(), spawnObserver); err != nil {
			t.Fatal(err)
		}
		t.Setenv("XDG_STATE_HOME", ownFolder(t))
		for i, cmd := range []*cobra.Command{observeFoldersSetCmd, observeFoldersClearCmd} {
			out, _, err := runSchedule(t, cmd.RunE)
			if err != nil || !strings.Contains(out, "Replaced the running session watcher") {
				t.Fatalf("%s over niwa %s: %q %v", cmd.Name(), running, out, err)
			}
			if len(f.stopped) != i+1 || observerSpawnsFor(f.home) != i+2 {
				t.Fatalf("%s over niwa %s: stopped %v, started %d", cmd.Name(), running, f.stopped, observerSpawnsFor(f.home))
			}
		}
	}
}

// When the running watcher isn't replaced, the folders stay recorded and the
// command fails, saying both.
func TestSetSaysWhenTheWatcherIsntReplaced(t *testing.T) {
	for name, c := range map[string]struct {
		running string
		spoil   func(t *testing.T, f *replaceFixture)
		want    string
		stopped int
	}{
		"it can't be stopped": {"0.66.0", func(t *testing.T, f *replaceFixture) { f.stopErr = errors.New("no such luck") }, "keeps the folders it has: no such luck", 1},
		"the new one can't start": {"0.66.0", func(t *testing.T, f *replaceFixture) {
			stubSpawn(t, func(string) error { return errors.New("no process for you") })
		}, "was stopped and a new one couldn't be started", 1},
		"it is a newer niwa's":            {"0.67.0", func(*testing.T, *replaceFixture) {}, "it is niwa 0.67.0 and this is niwa 0.66.0", 0},
		"it is another development build": {"dev-abc", func(*testing.T, *replaceFixture) {}, "it is niwa dev-abc", 0},
		"its version can't be told": {"", func(t *testing.T, f *replaceFixture) {
			probeWatcherVersion = func(int) (string, error) { return "", errors.New("gone") }
		}, "version can't be told; stop it (kill 4242)", 0},
		"it is acting": {"0.66.0", func(t *testing.T, f *replaceFixture) {
			if err := observe.WriteUnstickState(f.home, dispatchTestSessionID, observe.UnstickState{Schema: observe.UnstickSchema, InFlight: time.Now().UTC()}); err != nil {
				t.Fatal(err)
			}
		}, "it's acting on a session", 0},
		"an armed host's from before it waited": {"0.64.1", func(t *testing.T, f *replaceFixture) { f.touch(t, observe.ArmedPath(f.home)) }, "doesn't wait for an act to finish", 0},
		"it isn't a watcher": {"0.66.0", func(t *testing.T, f *replaceFixture) {
			readWatcherProcess = func(int) (string, []string, error) { return "/bin/x", []string{"x"}, nil }
		}, "isn't a session watcher", 0},
	} {
		t.Run(name, func(t *testing.T) {
			f := newReplaceFixture(t, "0.66.0", c.running)
			useAccountFolders(t)
			foldersCallerIs(t, testPerson)
			c.spoil(t, f)
			own := ownFolder(t)
			t.Setenv("XDG_STATE_HOME", own)
			_, _, err := runSchedule(t, observeFoldersSetCmd.RunE)
			if err == nil || !strings.Contains(err.Error(), "the folders are recorded, but ") || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("set = %v, want %q", err, c.want)
			}
			if len(f.stopped) != c.stopped || observerSpawnsFor(f.home) != 0 {
				t.Fatalf("stopped %v, started %d", f.stopped, observerSpawnsFor(f.home))
			}
			wantRecorded(t, f.home, observe.WatcherFolders{"XDG_STATE_HOME": own})
		})
	}
}

// clear with a login item in place falls back to its folders. When those
// can't be used, the running watcher isn't stopped for a new one that
// couldn't start.
func TestClearFallsBackToTheLoginItem(t *testing.T) {
	f := newReplaceFixture(t, "0.66.0", "0.66.0")
	useAccountFolders(t)
	foldersCallerIs(t, testPerson)
	item := ownFolder(t)
	writeTestFile(t, scheduler.LoginSystemdPath(f.home), "[Service]\nEnvironment=\"XDG_STATE_HOME="+item+"\"\n")
	recordFolders(t, f.home, nil)
	if out, _, err := runSchedule(t, observeFoldersClearCmd.RunE); err != nil || !strings.Contains(out, item) || !strings.Contains(out, "from the login item") {
		t.Fatalf("%q %v", out, err)
	}
	recordFolders(t, f.home, nil)
	if err := os.Remove(item); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runSchedule(t, observeFoldersClearCmd.RunE); err == nil || len(f.stopped) != 1 {
		t.Fatalf("with the item's folder gone: %v, stopped %v", err, f.stopped)
	}
}

func TestSetWithNothingWatchedStartsNothing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	useAccountFolders(t)
	foldersCallerIs(t, testPerson)
	out, _, err := runSchedule(t, observeFoldersSetCmd.RunE)
	if err != nil || !strings.Contains(out, "No session is watched") || observerSpawnsFor(home) != 0 {
		t.Fatalf("%q %v", out, err)
	}
	wantRecorded(t, home, observe.WatcherFolders{})
}

// at-login on records the folders it captured, a failed on puts the record
// back, and off leaves it.
func TestAtLogin_OnRecordsTheFolders(t *testing.T) {
	for _, driver := range loginDriverNames {
		t.Run(string(driver), func(t *testing.T) {
			e := newLoginTestEnv(t, driver)
			captured := observe.WatcherFolders{"XDG_CONFIG_HOME": filepath.Join(e.home, "xdg")}

			run := e.fake.job
			e.fake.job = func() int { return 3 }
			if _, _, err := atLogin(t, observeAtLoginOnCmd); err == nil {
				t.Fatal("on passed with a failed run")
			}
			wantRecorded(t, e.home, nil)
			before := observe.WatcherFolders{"XDG_STATE_HOME": ownFolder(t)}
			recordFolders(t, e.home, before)
			if _, _, err := atLogin(t, observeAtLoginOnCmd); err == nil {
				t.Fatal("on passed with a failed run")
			}
			wantRecorded(t, e.home, before)

			e.fake.job, e.fake.runExit = run, 0
			mustAtLogin(t, observeAtLoginOnCmd)
			wantRecorded(t, e.home, captured)
			mustAtLogin(t, observeAtLoginOffCmd)
			wantRecorded(t, e.home, captured)
		})
	}
}

// Folders that only an item installed before there was a record holds are
// recorded when off, or an on that then fails, removes that item.
func TestAtLogin_AnOlderItemsFoldersOutliveIt(t *testing.T) {
	for _, driver := range loginDriverNames {
		t.Run(string(driver), func(t *testing.T) {
			e := newLoginTestEnv(t, driver)
			captured := observe.WatcherFolders{"XDG_CONFIG_HOME": filepath.Join(e.home, "xdg")}
			olderItem := func() {
				t.Helper()
				mustAtLogin(t, observeAtLoginOnCmd)
				if _, err := observe.RemoveWatcherFolders(e.home); err != nil {
					t.Fatal(err)
				}
			}
			olderItem()
			if out := mustAtLogin(t, observeAtLoginOffCmd); !strings.Contains(out, "Its folders are recorded") {
				t.Fatalf("off = %q", out)
			}
			wantRecorded(t, e.home, captured)

			olderItem()
			e.fake.job = func() int { return 3 }
			if _, _, err := atLogin(t, observeAtLoginOnCmd); err == nil {
				t.Fatal("on passed with a failed run")
			}
			wantRecorded(t, e.home, captured)
		})
	}
}

// Folders that can't be read from such an item are lost with it, and off and a
// failed on both say so.
func TestAtLogin_SaysWhenAnOlderItemsFoldersAreLost(t *testing.T) {
	e := newLoginTestEnv(t, watch.DriverSystemd)
	damagedItem := func() {
		t.Helper()
		mustAtLogin(t, observeAtLoginOnCmd)
		if _, err := observe.RemoveWatcherFolders(e.home); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, scheduler.LoginSystemdPath(e.home), "[Service]\nEnvironment=\"XDG_STATE_HOME=/x\n")
	}
	damagedItem()
	if _, stderr, err := atLogin(t, observeAtLoginOffCmd); err != nil || !strings.Contains(stderr, "weren't recorded") {
		t.Fatalf("off: %q %v", stderr, err)
	}
	damagedItem()
	e.fake.job = func() int { return 3 }
	if _, _, err := atLogin(t, observeAtLoginOnCmd); err == nil || !strings.Contains(err.Error(), "weren't recorded") {
		t.Fatalf("on: %v", err)
	}
}

// alert set says it itself, since the root's hook leaves it to it.
func TestAlertSetSaysThatNothingWatches(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	useAccountFolders(t)
	t.Setenv("XDG_STATE_HOME", ownFolder(t))
	out, err := runAlertSet(t, testTopic+"\ntk_token1\n", true, false)
	if err != nil || !strings.Contains(out, watcherNotStartedFoldersLine) || observerSpawnsFor(home) != 0 {
		t.Fatalf("%q %v", out, err)
	}
}

func TestAtLogin_OnRefusesOverARecordItCantRead(t *testing.T) {
	e := newLoginTestEnv(t, watch.DriverSystemd)
	mustAtLogin(t, observeAtLoginOnCmd)
	writeTestFile(t, hostdir.ObserverFoldersPath(e.home), "x")
	if _, _, err := atLogin(t, observeAtLoginOnCmd); err == nil || !strings.Contains(err.Error(), "folders set") || !strings.Contains(err.Error(), "nothing was installed") {
		t.Fatalf("on = %v", err)
	}
	if items := e.items(); len(items) != 1 {
		t.Fatalf("the item already here: %v", items)
	}
}

// on with other folders than a running watcher's replaces it, and with the
// same ones leaves it.
func TestAtLogin_OnReplacesAWatcherWithOtherFolders(t *testing.T) {
	e := newLoginTestEnv(t, watch.DriverSystemd)
	if err := hostdir.EnsureObserverTree(e.home); err != nil {
		t.Fatal(err)
	}
	m := observerMarker(dispatchTestSessionID, "d-1", "/ws", "/ws/inst", time.Now())
	if err := observe.WriteMarker(hostdir.ObserverWatchedDir(e.home), m); err != nil {
		t.Fatal(err)
	}
	release, err := filelock.TryFileLock(hostdir.ObserverLockPath(e.home), "niwa observe run 4242")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
	prevInstalled, prevStop, prevRead := installedNiwaVersion, stopWatcher, readWatcherProcess
	t.Cleanup(func() { installedNiwaVersion, stopWatcher, readWatcherProcess = prevInstalled, prevStop, prevRead })
	installedNiwaVersion = func() string { return "0.66.0" }
	stops := 0
	stopWatcher = func(int) error { stops++; return nil }
	readWatcherProcess = func(int) (string, []string, error) { return "/x/niwa", []string{"niwa", "observe", "run"}, nil }
	if err := observe.WriteWatcherVersion(e.home, observe.WatcherVersion{PID: 4242, Version: "0.66.0", Self: true}); err != nil {
		t.Fatal(err)
	}
	mustAtLogin(t, observeAtLoginOnCmd)
	if stops != 1 {
		t.Fatalf("a watcher on the defaults was stopped %d times, want once", stops)
	}
	// The start above would hold a second one off by itself.
	if err := os.Remove(hostdir.ObserverSpawnedPath(e.home)); err != nil {
		t.Fatal(err)
	}
	mustAtLogin(t, observeAtLoginOnCmd)
	if stops != 1 {
		t.Fatalf("a watcher with the same folders was stopped (%d)", stops)
	}
}

// The cron line's run goes by the record when there is one, so a folder the
// item captured and the account has moved away from doesn't stop it.
func TestEnsureAtLoginLeavesTheItemsFoldersOutOnceRecorded(t *testing.T) {
	e := newLoginTestEnv(t, watch.DriverCron)
	mustAtLogin(t, observeAtLoginOnCmd)
	useAccountFolders(t)
	recordFolders(t, e.home, nil)
	rec, err := scheduler.LoadLoginRecord(e.home)
	if err != nil {
		t.Fatal(err)
	}
	rec.EnvValues["CLAUDE_CONFIG_DIR"] = filepath.Join(e.home, "gone")
	if err := scheduler.SaveLoginRecord(e.home, *rec); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"PATH", "LANG"} {
		t.Setenv(name, os.Getenv(name)) // the run sets them
	}
	if err := applyLoginEnv(e.home); err != nil {
		t.Fatal(err)
	}
	if _, err := observe.RemoveWatcherFolders(e.home); err != nil {
		t.Fatal(err)
	}
	if err := applyLoginEnv(e.home); err == nil {
		t.Fatal("with no record, a gone folder passed")
	}
}

// The version probe runs another niwa, which gets none of this command's
// folders and doesn't run in its temporary directory.
func TestTheVersionProbeHasNoneOfTheCallersFolders(t *testing.T) {
	home := watchedHome(t)
	tmp := useTemporaryFolders(t)
	prog := filepath.Join(t.TempDir(), "niwa")
	writeExec(t, prog, "#!/bin/sh\necho \"niwa version $CLAUDE_CONFIG_DIR$XDG_CONFIG_HOME$XDG_STATE_HOME$TMPDIR $(pwd -P)\"\n")
	prev := readWatcherProcess
	t.Cleanup(func() { readWatcherProcess = prev })
	readWatcherProcess = func(int) (string, []string, error) { return prog, []string{prog, "observe", "run"}, nil }
	got, err := runVersionOf(1)
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(hostdir.ObserverDir(home))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, tmp) || got != want {
		t.Fatalf("the probe ran with %q, want only the directory %q", got, want)
	}
}
