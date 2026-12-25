package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// watcherFolderNames are the variables that name the folders a watcher works
// in.
var watcherFolderNames = []string{"CLAUDE_CONFIG_DIR", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "TMPDIR"}

// startRealWatcherStandIn has niwa start watchers for real, with a script in
// place of the niwa binary. The script writes the folders it was given beside
// the watcher's own files and ends. The returned function gives them, one
// NAME=value line each for those that were set; ok is false when no watcher
// was started.
func startRealWatcherStandIn(t *testing.T, home string) (started func() (env string, ok bool)) {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "niwa")
	out := filepath.Join(hostdir.ObserverDir(home), "given")
	script := "#!/bin/sh\n{\n"
	for _, name := range watcherFolderNames {
		script += "[ -z \"${" + name + "+x}\" ] || echo \"" + name + "=$" + name + "\"\n"
	}
	script += "echo end\n} > '" + out + ".tmp'\nmv '" + out + ".tmp' '" + out + "'\n"
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	prevSpawn, prevExe := spawnObserver, observerExecutable
	t.Cleanup(func() { spawnObserver, observerExecutable = prevSpawn, prevExe })
	spawnObserver = startObserver
	observerExecutable = func() (string, error) { return exe, nil }
	return func() (string, bool) {
		t.Helper()
		// A start writes the spawned stamp before it runs anything.
		if _, err := os.Lstat(hostdir.ObserverSpawnedPath(home)); err != nil {
			return "", false
		}
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if data, err := os.ReadFile(out); err == nil {
				return strings.TrimSuffix(string(data), "end\n"), true
			}
		}
		t.Fatal("a watcher was started and never said which folders it was given")
		return "", false
	}
}

// useAccountFolders leaves the folder variables as they are on an account
// that keeps every folder at its default.
func useAccountFolders(t *testing.T) {
	t.Helper()
	for _, name := range watcherFolderNames {
		t.Setenv(name, "") // so the test's end puts the old value back
		os.Unsetenv(name)
	}
}

// useTemporaryFolders points the folder variables into a directory of the
// command's own, the way a test harness does, and leaves HOME alone.
func useTemporaryFolders(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	for _, name := range watcherFolderNames {
		dir := filepath.Join(tmp, name)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv(name, dir)
	}
	return tmp
}

// A niwa command run with changed folders and the account's own HOME never
// leaves the account's watcher running with those folders, whether an older
// watcher is running or none is. The next command run with the account's own
// folders gets a watcher that has them.
func TestAWatcherNeverGetsACallersTemporaryFolders(t *testing.T) {
	for name, setup := range map[string]func(t *testing.T) string{
		"older watcher running": func(t *testing.T) string { return newReplaceFixture(t, "0.66.0", "0.59.1").home },
		"no watcher running":    watchedHome,
	} {
		t.Run(name, func(t *testing.T) {
			home := setup(t)
			started := startRealWatcherStandIn(t, home)

			tmp := useTemporaryFolders(t)
			runRootHook(t, listCmd)
			if env, ok := started(); ok && strings.Contains(env, tmp) {
				t.Fatalf("the watcher a command with changed folders left carries the temporary folders:\n%s", env)
			}

			useAccountFolders(t)
			runRootHook(t, listCmd)
			env, ok := started()
			if !ok {
				t.Fatal("a command with the account's own folders started no watcher")
			}
			for _, name := range []string{"CLAUDE_CONFIG_DIR", "XDG_CONFIG_HOME", "XDG_STATE_HOME"} {
				if strings.Contains(env, name+"=") {
					t.Errorf("the watcher was given %s, want the account's default:\n%s", name, env)
				}
			}
		})
	}
}
