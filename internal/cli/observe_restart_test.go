package cli

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
)

// watchedHome is a home of its own, set as HOME, with one session watched
// and no watcher running.
func watchedHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
	m := observerMarker(dispatchTestSessionID, "d-1", "/ws", "/ws/inst", time.Now())
	if err := observe.WriteMarker(hostdir.ObserverWatchedDir(home), m); err != nil {
		t.Fatal(err)
	}
	return home
}

// runRootHook runs the root's hook for cmd with its error output captured.
func runRootHook(t *testing.T, cmd *cobra.Command) string {
	t.Helper()
	var stderr bytes.Buffer
	cmd.SetErr(&stderr)
	t.Cleanup(func() { cmd.SetErr(nil) })
	t.Setenv(niwaResponseFileEnv, filepathJoinTemp(t))
	prevColor, prevFile := noColor, niwaResponseFile
	t.Cleanup(func() { noColor, niwaResponseFile = prevColor, prevFile })
	if err := rootPersistentPreRun(cmd, nil); err != nil {
		t.Fatalf("the root hook failed for %s: %v", cmd.Name(), err)
	}
	return stderr.String()
}

func TestAnyCommandRestartsAKilledWatcher(t *testing.T) {
	home := watchedHome(t)
	if out := runRootHook(t, observeLogCmd); out != observerRestartedLine+"\n" {
		t.Fatalf("stderr = %q, want the one line %q", out, observerRestartedLine)
	}
	if n := observerSpawnsFor(home); n != 1 {
		t.Fatalf("the watcher was started %d times, want once", n)
	}
	// The next command, inside the minute the start holds off others for,
	// starts no second one while the first is still coming up, and says
	// nothing about it.
	if out := runRootHook(t, listCmd); out != "" {
		t.Fatalf("stderr of the second command = %q, want nothing", out)
	}
	if n := observerSpawnsFor(home); n != 1 {
		t.Fatalf("the watcher was started %d times after a second command, want once", n)
	}
}

// TestTheWatcherNeverRestartsItself runs the root's hook for observe run on a
// host where every other command would start a watcher: it starts none and
// leaves no spawned file. The watcher runs no niwa command of its own (its
// runner wrapper runs only the listing and the version query), so this is the
// only way it could reach the check.
func TestTheWatcherNeverRestartsItself(t *testing.T) {
	home := watchedHome(t)
	runRootHook(t, observeRunCmd)
	if n := observerSpawnsFor(home); n != 0 {
		t.Fatalf("observe run started %d watchers", n)
	}
	if _, err := os.Lstat(hostdir.ObserverSpawnedPath(home)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("observe run wrote the spawned file: %v", err)
	}
}

func TestNoCommandStartsASecondWatcher(t *testing.T) {
	home := watchedHome(t)
	release, err := filelock.TryFileLock(hostdir.ObserverLockPath(home), "niwa observe run 1")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	for _, cmd := range []*cobra.Command{observeLogCmd, listCmd, observeLogCmd} {
		if out := runRootHook(t, cmd); out != "" {
			t.Fatalf("stderr with a watcher holding the lock = %q, want nothing", out)
		}
	}
	if n := observerSpawnsFor(home); n != 0 {
		t.Fatalf("%d watchers were started while one held the lock", n)
	}
}

func TestNoCommandStartsAWatcherWithNothingWatched(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
	if out := runRootHook(t, listCmd); out != "" {
		t.Fatalf("stderr with nothing watched = %q, want nothing", out)
	}
	if n := observerSpawnsFor(home); n != 0 {
		t.Fatalf("%d watchers were started with nothing watched", n)
	}
	if _, err := os.Lstat(hostdir.ObserverLockPath(home)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the check opened the lock with nothing watched: %v", err)
	}
	// A host where no watcher has ever run has no observer tree at all, and
	// the check makes none.
	bare := t.TempDir()
	t.Setenv("HOME", bare)
	runRootHook(t, listCmd)
	if _, err := os.Lstat(hostdir.ObserverDir(bare)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the check made the observer tree: %v", err)
	}
}

func TestAFailedRestartIsOneLineAndTheCommandGoesOn(t *testing.T) {
	watchedHome(t)
	stubSpawn(t, func(string) error { return errors.New("exec format error\nand a second line") })
	out := runRootHook(t, listCmd)
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 1 || !strings.HasPrefix(lines[0], observerRestartFailedLine) || !strings.Contains(lines[0], "exec format error and a second line") {
		t.Fatalf("stderr = %q, want one line starting %q", out, observerRestartFailedLine)
	}
}
