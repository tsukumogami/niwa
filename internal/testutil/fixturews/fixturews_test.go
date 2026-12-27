package fixturews

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
)

// watcherHome names, to a copy of this test program, the home it stands in as
// the session watcher of.
const watcherHome = "NIWA_FIXTUREWS_TEST_WATCHER_HOME"

func TestMain(m *testing.M) {
	if home := os.Getenv(watcherHome); home != "" {
		if err := standInWatcher(home); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// standInWatcher takes the watcher's lock and removes the spawned file, as the
// watcher does, and then stays for a minute.
func standInWatcher(home string) error {
	holder := fmt.Sprintf("niwa observe run %d", os.Getpid())
	if _, err := filelock.WaitFileLock(context.Background(), hostdir.ObserverLockPath(home), holder, 5*time.Second); err != nil {
		return err
	}
	if err := os.Remove(hostdir.ObserverSpawnedPath(home)); err != nil {
		return err
	}
	time.Sleep(time.Minute)
	return nil
}

// A watcher that was started and doesn't hold the lock yet is waited for and
// ended before the fixture's directory goes.
func TestAStartingWatcherIsEnded(t *testing.T) {
	var watcher *exec.Cmd
	var home string
	t.Run("the fixture", func(t *testing.T) {
		w := New(t)
		home = w.Home
		must(t, hostdir.EnsureObserverTree(home))
		must(t, os.WriteFile(hostdir.ObserverSpawnedPath(home), nil, 0o600))
		watcher = exec.Command(os.Args[0])
		watcher.Env = append(os.Environ(), watcherHome+"="+home)
		watcher.Stderr = os.Stderr
		must(t, watcher.Start())
	})
	if err := watcher.Wait(); err == nil || err.Error() != "signal: killed" {
		t.Errorf("the watcher ended with %v, want it killed", err)
	}
	if _, err := os.Stat(filepath.Dir(home)); !os.IsNotExist(err) {
		t.Errorf("the fixture's directory is still there: %v", err)
	}
}

// Use leaves CI as the caller has it, set or not, and nothing else of the
// caller's environment.
func TestUseKeepsCIAlone(t *testing.T) {
	const callers = "NIWA_FIXTUREWS_TEST_OF_THE_CALLER"
	for name, set := range map[string][]string{"true": {"CI=true"}, "empty": {"CI="}, "unset": nil} {
		t.Run(name, func(t *testing.T) {
			// Setenv first, so that the test's end puts the variable back.
			t.Setenv("CI", "true")
			if set == nil {
				must(t, os.Unsetenv("CI"))
			} else {
				t.Setenv("CI", set[0][len("CI="):])
			}
			t.Setenv(callers, "x")
			t.Setenv("GITHUB_TOKEN", "x")
			w := &Workspace{Home: t.TempDir()}
			want := append(w.Env(), set...)
			w.Use(t)
			got := os.Environ()
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("after Use the environment is %q, want %q", got, want)
			}
		})
	}
}

// The home for session records is the test's own, or none.
func TestRecordsHomeIsNeverTheAccounts(t *testing.T) {
	account, err := callerplace.AccountHome()
	must(t, err)
	for _, home := range []string{"", account, account + "/"} {
		t.Run(home, func(t *testing.T) {
			t.Setenv("HOME", home)
			defer func() {
				if recover() == nil {
					t.Error("the test got a home that isn't its own")
				}
			}()
			RecordsHome()
		})
	}
	own := t.TempDir()
	t.Setenv("HOME", own)
	if got := RecordsHome(); got != own {
		t.Errorf("RecordsHome() = %q, want %q", got, own)
	}
}
