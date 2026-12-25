package cli

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// reapGuardPattern is the pattern the host's reap guard matches process
// command lines against: a process matching it is taken for one that is
// still creating, applying or dispatching, and every reap on the host waits
// for it to go. The watcher lives as long as the host has sessions, so a
// match would block every reap on the host while the watcher lives.
var reapGuardPattern = regexp.MustCompile(`niwa (dispatch|apply|create|instance|worktree)|dispatch-worker|reapw`)

func TestObserverCommandLine(t *testing.T) {
	for _, exe := range []string{
		"/usr/local/bin/niwa",
		"/Users/someone/dev/ws/inst+task-1/.niwa/worktrees/niwa-cf8cdd8b/bin/niwa",
		"/home/someone/ws/public/niwa/worktree/niwa",
	} {
		argv := observerArgv(exe)
		if !slices.Equal(argv, []string{exe, "observe", "run"}) {
			t.Fatalf("argv = %q", argv)
		}
		if line := strings.Join(argv, " "); reapGuardPattern.MatchString(line) {
			t.Errorf("the watcher's command line %q matches the reap guard's pattern; every reap on the host would wait on it", line)
		}
	}
}

func TestObserverCommand(t *testing.T) {
	home := t.TempDir()
	environ := []string{
		"HOME=" + home,
		"PATH=/usr/bin:/bin",
		"LANG=C.UTF-8",
		"CLAUDE_CONFIG_DIR=/cfg",
		"NIWA_RESPONSE_FILE=/tmp/response",
		"CLAUDE_CODE_SESSION_ID=11111111-2222",
		"OTEL_RESOURCE_ATTRIBUTES=niwa.dispatch=x",
		"SECRET_TOKEN=abc",
		"PATH=/opt/bin:/usr/bin",
	}
	cmd, closeFiles, err := buildObserverCmd("/usr/local/bin/niwa", home, environ)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFiles()

	if cmd.Path != "/usr/local/bin/niwa" || !slices.Equal(cmd.Args, []string{"/usr/local/bin/niwa", "observe", "run"}) {
		t.Fatalf("path %q args %q", cmd.Path, cmd.Args)
	}
	if cmd.Dir != hostdir.ObserverDir(home) {
		t.Fatalf("Dir = %q, want the observer directory %q", cmd.Dir, hostdir.ObserverDir(home))
	}
	wantEnv := []string{"HOME=" + home, "PATH=/opt/bin:/usr/bin", "LANG=C.UTF-8", "CLAUDE_CONFIG_DIR=/cfg"}
	if !slices.Equal(cmd.Env, wantEnv) {
		t.Fatalf("Env = %q, want %q", cmd.Env, wantEnv)
	}
	for _, kv := range cmd.Env {
		if strings.HasPrefix(kv, "NIWA_RESPONSE_FILE=") || strings.HasPrefix(kv, "CLAUDE_CODE_SESSION_ID=") {
			t.Fatalf("the watcher inherits %q", kv)
		}
	}
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setsid {
		t.Fatal("the watcher must get its own session")
	}
	stdin, ok := cmd.Stdin.(*os.File)
	if !ok || stdin.Name() != os.DevNull {
		t.Fatalf("stdin = %v, want %s", cmd.Stdin, os.DevNull)
	}
	logPath := filepath.Join(hostdir.ObserverDir(home), observerLogName)
	for name, w := range map[string]any{"stdout": cmd.Stdout, "stderr": cmd.Stderr} {
		f, ok := w.(*os.File)
		if !ok || f.Name() != logPath {
			t.Fatalf("%s = %v, want %s", name, w, logPath)
		}
	}
	info, err := os.Stat(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("watcher.log mode %v, want 0600", info.Mode().Perm())
	}
	for _, d := range []string{hostdir.ObserverDir(home), hostdir.ObserverWatchedDir(home), hostdir.ObserverRecordDir(home)} {
		if info, err := os.Stat(d); err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("%s: %v %v", d, info, err)
		}
	}
}

func TestObserverCommandRefusesAnUnsafeLog(t *testing.T) {
	home := t.TempDir()
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(hostdir.ObserverDir(home), observerLogName)
	if err := os.Symlink(filepath.Join(home, "elsewhere"), logPath); err != nil {
		t.Fatal(err)
	}
	if _, _, err := buildObserverCmd("/usr/local/bin/niwa", home, nil); err == nil {
		t.Fatal("the watcher's log was opened through a symlink")
	}
	if _, err := os.Lstat(filepath.Join(home, "elsewhere")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the symlink's target was created")
	}
}

// stubSpawn replaces spawnObserver for one test.
func stubSpawn(t *testing.T, fn func(string) error) {
	t.Helper()
	prev := spawnObserver
	spawnObserver = fn
	t.Cleanup(func() { spawnObserver = prev })
}

func TestDispatchHandsTheSessionToTheWatcher(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	f := installDispatchFakes(t, root)
	dispatchDetach = true
	// The fakes keep Claude Code's folder outside this home.
	if err := observe.WriteWatcherFolders(home, nil); err != nil {
		t.Fatal(err)
	}

	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("dispatch failed: %v", err)
	}
	if strings.Contains(stderr, observerNotStartedLine) {
		t.Fatalf("stderr = %q", stderr)
	}
	markers, bad := observe.ReadMarkers(hostdir.ObserverWatchedDir(home))
	if len(bad) != 0 || len(markers) != 1 {
		t.Fatalf("markers %+v, errors %v", markers, bad)
	}
	m := markers[0]
	if m.SessionID != dispatchTestSessionID || m.WorkspaceRoot != root || m.Instance != f.instancePath || m.DispatchID == "" || m.DispatchedAt.IsZero() {
		t.Fatalf("marker = %+v", m)
	}
	if n := observerSpawnsFor(home); n != 1 {
		t.Fatalf("the watcher was started %d times, want once", n)
	}
}

func TestOnlyAClaudeSessionIsWatched(t *testing.T) {
	home := t.TempDir()
	var stderr strings.Builder
	m := observerMarker(dispatchTestSessionID, "d-1", "/ws", "/ws/inst", time.Now())
	codex, _ := enginebase.DispatchLaunchSpec(agent.AgentCodex)
	watchDispatchedSession(&stderr, home, codex, m)
	if stderr.Len() != 0 || observerSpawnsFor(home) != 0 {
		t.Fatalf("a Codex session was handed to the watcher: stderr %q, spawns %d", stderr.String(), observerSpawnsFor(home))
	}
	if _, err := os.Lstat(hostdir.ObserverDir(home)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a Codex dispatch made the observer tree: %v", err)
	}
	watchDispatchedSession(&stderr, home, claudeLaunchSpec(), m)
	if stderr.Len() != 0 || observerSpawnsFor(home) != 1 {
		t.Fatalf("a Claude session wasn't handed over: stderr %q, spawns %d", stderr.String(), observerSpawnsFor(home))
	}
}

func TestDispatchStartsNoWatcherWhileOneRuns(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	release, err := filelock.TryFileLock(hostdir.ObserverLockPath(home), "niwa observe run 1")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	installDispatchFakes(t, root)
	dispatchDetach = true

	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("dispatch failed: %v", err)
	}
	if strings.Contains(stderr, observerNotStartedLine) {
		t.Fatalf("stderr = %q", stderr)
	}
	if n := observerSpawnsFor(home); n != 0 {
		t.Fatalf("a watcher was started %d times while one held the lock", n)
	}
	if _, err := os.Stat(filepath.Join(hostdir.ObserverWatchedDir(home), dispatchTestSessionID+".json")); err != nil {
		t.Fatalf("the marker wasn't written: %v", err)
	}
}

func TestDispatchSucceedsWhenTheWatcherDoesnt(t *testing.T) {
	for name, setup := range map[string]func(t *testing.T, home string){
		"the spawn fails": func(t *testing.T, home string) {
			stubSpawn(t, func(string) error { return errors.New("exec format error\nand a second line") })
			// The fakes keep Claude Code's folder outside this home.
			if err := observe.WriteWatcherFolders(home, nil); err != nil {
				t.Fatal(err)
			}
		},
		"the observer directory is a file": func(t *testing.T, home string) {
			if err := os.MkdirAll(filepath.Join(home, ".niwa"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(hostdir.ObserverDir(home), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			setup(t, home)
			root := setupDispatchWorkspace(t)
			chdir(t, root)
			installDispatchFakes(t, root)
			dispatchDetach = true

			_, stderr, err := runDispatchCmd(t, "do a thing")
			if err != nil {
				t.Fatalf("the dispatch failed with the watcher: %v", err)
			}
			if _, err := workspace.ReadSessionMapping(root, dispatchTestSessionID); err != nil {
				t.Fatalf("the mapping wasn't written: %v", err)
			}
			var hits []string
			for _, l := range strings.Split(stderr, "\n") {
				if strings.Contains(l, "session watcher") {
					hits = append(hits, l)
				}
			}
			if len(hits) != 1 || !strings.HasPrefix(hits[0], observerNotStartedLine) || len(hits[0]) == len(observerNotStartedLine) {
				t.Fatalf("want exactly one %q line with its reason; stderr:\n%s", observerNotStartedLine, stderr)
			}
			if strings.Contains(stderr, "and a second line") && !strings.Contains(hits[0], "error and a second line") {
				t.Fatal("the reason was split over lines")
			}
		})
	}
}

// TestObserverEnvCarriesNoAlertTransport pins the watcher's launch
// environment against the alert route: the certificate and proxy settings
// ride the route file, read at each send, so the environment is the same
// with a route as without one and a later route needs no restart.
func TestObserverEnvCarriesNoAlertTransport(t *testing.T) {
	environ := []string{"HOME=/h", "PATH=/bin", "SSL_CERT_FILE=/ca.pem", "SSL_CERT_DIR=/certs", "HTTPS_PROXY=http://p:1", "https_proxy=http://p:1", "NO_PROXY=x", "no_proxy=x"}
	for _, kv := range observerEnv(environ) {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "SSL_CERT_FILE", "SSL_CERT_DIR", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy":
			t.Errorf("the watcher's environment carries %s", k)
		}
	}
	home := t.TempDir()
	before := observerEnv(append(environ, "HOME="+home))
	if err := observe.WriteAlertRoute(home, observe.AlertRoute{Kind: observe.AlertKindNtfy, URL: "https://ntfy.example.test/t-1", WithholdText: true}); err != nil {
		t.Fatal(err)
	}
	after := observerEnv(append(environ, "HOME="+home))
	if strings.Join(before, "\n") != strings.Join(after, "\n") {
		t.Errorf("the environment changed with a route:\n%v\n%v", before, after)
	}
}
