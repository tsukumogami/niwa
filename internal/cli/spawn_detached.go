package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
)

// spawnObserver starts the host's session watcher, detached. It is a variable
// so the package's tests replace it: a test dispatch must not leave a
// watcher behind.
var spawnObserver = startObserver

// observerExecutable is the niwa binary the watcher runs as, with symlinks
// resolved, so the watcher's command line names the real file rather than a
// link someone can repoint while it lives.
var observerExecutable = func() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(exe)
}

// observerEnvKeys is everything the watcher's environment carries. The
// watcher reads the runner's listing and writes its own record; it needs to
// find its home, the runner binary and the runner's configuration, and
// nothing a dispatch was given for its worker. In particular it never gets
// the shell wrapper's response file or a session id of the session that
// dispatched it, so nothing it starts can pass for that session.
var observerEnvKeys = []string{
	"HOME", "PATH", "USER", "LOGNAME", "TMPDIR",
	"LANG", "LC_ALL", "LC_CTYPE",
	"CLAUDE_CONFIG_DIR", "XDG_CONFIG_HOME", "XDG_STATE_HOME",
}

// observerLogName is the file in the observer directory the watcher's own
// output goes to.
const observerLogName = "watcher.log"

// observerArgv is the watcher's whole command line.
func observerArgv(exe string) []string {
	return []string{exe, "observe", "run"}
}

// observerEnv keeps the allowlisted variables that are set in environ, in the
// allowlist's order. A variable set more than once keeps its last value,
// which is the one a lookup would see.
func observerEnv(environ []string) []string {
	values := map[string]string{}
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok {
			values[k] = v
		}
	}
	var env []string
	for _, k := range observerEnvKeys {
		if v, ok := values[k]; ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// openObserverLog opens the watcher's log for appending, creating it 0600.
// It is not followed through a symlink and must be a regular file of the
// user's that no one else can reach, since the watcher writes paths into it.
func openObserverLog(dir string) (*os.File, error) {
	path := filepath.Join(dir, observerLogName)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening %s: %w", path, err)
	}
	info, err := f.Stat()
	switch {
	case err != nil:
		err = fmt.Errorf("inspecting %s: %w", path, err)
	case !info.Mode().IsRegular():
		err = fmt.Errorf("%s is not a regular file", path)
	case !hostdir.OwnedByUser(info):
		err = fmt.Errorf("%s is not owned by the current user", path)
	case info.Mode().Perm()&0o077 != 0:
		err = fmt.Errorf("%s has mode %04o, which others can reach", path, info.Mode().Perm())
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// buildObserverCmd prepares the watcher's process without starting it. The
// observer tree is made private first, because the watcher's working
// directory is the observer directory: it holds no workspace, instance or
// session directory open, so it never keeps one from being removed. The
// returned close function releases the files the command was given once it
// has started (the child keeps its own copies).
func buildObserverCmd(exe, home string, environ []string) (*exec.Cmd, func(), error) {
	if err := hostdir.EnsureObserverTree(home); err != nil {
		return nil, nil, err
	}
	dir := hostdir.ObserverDir(home)
	devNull, err := os.OpenFile(os.DevNull, os.O_RDONLY, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("opening %s: %w", os.DevNull, err)
	}
	log, err := openObserverLog(dir)
	if err != nil {
		devNull.Close()
		return nil, nil, err
	}
	argv := observerArgv(exe)
	cmd := &exec.Cmd{
		Path:   exe,
		Args:   argv,
		Dir:    dir,
		Env:    observerEnv(environ),
		Stdin:  devNull,
		Stdout: log,
		Stderr: log,
		// Its own session, so a signal sent to the dispatch's process group
		// (a closed terminal, a Ctrl-C) doesn't reach it.
		SysProcAttr: &syscall.SysProcAttr{Setsid: true},
	}
	return cmd, func() { devNull.Close(); log.Close() }, nil
}

// startObserver starts the session watcher detached and returns once it has
// started. It doesn't wait for it: the watcher outlives this process by
// design. When another watcher already holds the host's lock, the new one
// exits at once by itself.
//
// The watcher gets the account's folders, looked up here as well as by the
// callers that decide whether to start one, so that no path to a watcher can
// hand it this process's own.
func startObserver(home string) error {
	exe, err := observerExecutable()
	if err != nil {
		return fmt.Errorf("finding the niwa binary: %w", err)
	}
	folders, err := readAccountFolders(home)
	if err != nil {
		return err
	}
	cmd, closeFiles, err := buildObserverCmd(exe, home, watcherEnviron(os.Environ(), folders.set, observerTempDir()))
	if err != nil {
		return err
	}
	defer closeFiles()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting %s: %w", strings.Join(cmd.Args, " "), err)
	}
	return cmd.Process.Release()
}

// observerNotStartedLine is the one line a dispatch or a resume prints when it
// couldn't hand its session to the watcher. The session is running by then, so
// this is the only sign of the failure.
const observerNotStartedLine = "niwa: the session watcher didn't start: "

// watchDispatchedSession hands a dispatched session to the host's session
// watcher: it writes the session's marker and starts a watcher unless one is
// already running. Every failure, and a watcher left unstarted on account of
// the folders, is reported as one line on stderr and nothing else, since the
// dispatch it follows has already succeeded.
//
// Only a session of the agent whose listing the watcher reads is handed
// over: the one claudeLaunchSpec describes. That listing never shows another
// agent's session, so a marker for one would read can't tell on every pass
// and keep the watcher alive for nothing. The launched agent is known here by
// its launch description's binary, the same data the dispatch path threads,
// so the dispatch path stays neutral about which agent it launched.
func watchDispatchedSession(stderr io.Writer, home string, launched agentplan.LaunchSpec, m observe.Marker) {
	handOver(stderr, home, launched, func(watchedDir string) error { return observe.WriteMarker(watchedDir, m) })
}

// watchResumedSession hands a session niwa resume brought back to the watcher,
// as watchDispatchedSession does a dispatched one: the pass that found it gone
// removed its marker. One that still has a marker, because no pass has run
// since it ended, gets no second one. recordedID is the id niwa's records had
// for the session before the resume.
func watchResumedSession(stderr io.Writer, home string, launched agentplan.LaunchSpec, m observe.Marker, recordedID string) {
	handOver(stderr, home, launched, func(watchedDir string) error { return observe.WriteResumedMarker(watchedDir, m, recordedID) })
}

// handOver is what the two share: write writes the session's marker.
func handOver(stderr io.Writer, home string, launched agentplan.LaunchSpec, write func(watchedDir string) error) {
	if launched.Binary == "" || launched.Binary != claudeLaunchSpec().Binary {
		return
	}
	out, err := handToObserver(home, write)
	if err != nil {
		reason := strings.Join(strings.Fields(err.Error()), " ")
		fmt.Fprintln(stderr, observerNotStartedLine+reason)
	}
	sayFolders(stderr, home, out, foldersEachTime)
}

func handToObserver(home string, write func(watchedDir string) error) (watcherOutcome, error) {
	if home == "" {
		return watcherOutcome{}, errors.New("can't find your home directory")
	}
	if err := hostdir.EnsureObserverTree(home); err != nil {
		return watcherOutcome{}, err
	}
	if err := write(hostdir.ObserverWatchedDir(home)); err != nil {
		return watcherOutcome{}, err
	}
	return ensureWatcher(home)
}

// observerRestartedLine is the one line a command that makes restartWatcher's
// check prints when it found a watched session and no watcher, and started
// one.
const observerRestartedLine = "niwa: started the session watcher again"

// observerRestartFailedLine is the one line such a command prints when it
// found a watched session and no watcher, and couldn't start one. The command
// goes on: the watcher is never a reason for a command to fail.
const observerRestartFailedLine = "niwa: the session watcher isn't running and couldn't be restarted: "

// watcherCheckHelp is in the help of a command that only reads or changes
// nothing itself, but that niwa makes the watcher check before. Programs and
// people take "changes nothing" for the whole run, so the help says what the run
// may do.
const watcherCheckHelp = `Before it runs, niwa checks that the session watcher is up, and may start or
replace it.`

// restartWatcher is the check niwa's commands run from the root's hook, all
// but the few rootPersistentPreRun leaves out: a watched session with no watcher gets one, and a
// running watcher from an older niwa is replaced (observe_replace.go). A host
// with nothing watched pays one directory read. It prints one line, on
// stderr, for each thing it did or found: a watcher started or replaced, a
// start or replacement that failed, a running watcher whose session listing
// hasn't been readable for several passes. A line about the folders goes by
// voice.
func restartWatcher(stderr io.Writer, home string, voice foldersVoice) {
	out, err := checkWatcher(stderr, home)
	if err != nil {
		fmt.Fprintln(stderr, observerRestartFailedLine+oneLineErr(err))
	}
	sayFolders(stderr, home, out, voice)
}

// checkWatcher is restartWatcher's check, with a failure and the line about
// the folders returned instead of printed: niwa observe ensure is that check
// as a command, and says with its exit status whether it went through.
func checkWatcher(stderr io.Writer, home string) (watcherOutcome, error) {
	out, err := ensureWatcher(home)
	if err == nil && out.started && out.note == "" {
		fmt.Fprintln(stderr, observerRestartedLine)
	}
	for _, l := range []string{out.note, out.unreadable} {
		if l != "" {
			fmt.Fprintln(stderr, l)
		}
	}
	return out, err
}

// watcherOutcome is what ensureWatcher did and found. started says it started
// a watcher; running, that it left one running; note is the replacement's
// line when it found an older watcher running ("" otherwise); unreadable is
// the line for a running watcher whose listing hasn't read for several passes.
//
// The rest is about the folders (observe_folders.go), which sayFolders
// prints. refusedLine is the line for a start or a replacement not made on
// their account, and refusedCaller says the command's own folders were why.
// defaulted says a watcher was replaced by one on the defaults because
// nothing is recorded.
type watcherOutcome struct {
	started       bool
	running       bool
	note          string
	unreadable    string
	refusedLine   string
	refusedCaller bool
	defaulted     bool
}

// ensureWatcher starts a watcher when observe.CheckWatcher says one is
// missing: a marker, and no watcher holding the lifetime lock (or one that has
// said it is exiting), and no start in the last observe.SpawnedFresh. When a
// watcher is running, it replaces it if it is from an older niwa, unless a
// start in the last observe.SpawnedFresh may already be replacing it. It does
// neither while the account's folders can't be told (foldersForStart).
// Dispatch, resume and restartWatcher go through this same check. Two commands
// checking at once may both start one; the watchers' own exclusive lock keeps
// one of them and the other exits.
func ensureWatcher(home string) (watcherOutcome, error) {
	now := time.Now()
	c, err := observe.CheckWatcher(home, now)
	if err != nil {
		return watcherOutcome{}, err
	}
	if c.Running {
		var out watcherOutcome
		if !c.SpawnedRecently {
			var err error
			if out, err = replaceOldWatcher(home, c.PID, now); err != nil {
				return watcherOutcome{}, err
			}
		}
		if !out.started {
			out.running = true
			out.unreadable = unreadableNote(home, c.PID)
		}
		return out, nil
	}
	if !c.Need {
		return watcherOutcome{}, nil
	}
	if _, refused := foldersForStart(home); refused != nil {
		return watcherOutcome{refusedLine: watcherNotStartedFoldersLine + refused.why, refusedCaller: refused.caller}, nil
	}
	if err := observe.StartWatcher(home, now, spawnObserver); err != nil {
		return watcherOutcome{}, err
	}
	return watcherOutcome{started: true}, nil
}

// observerMarker is the marker a dispatch or a resume writes for its session.
func observerMarker(sessionID, dispatchID, workspaceRoot, instancePath string, now time.Time) observe.Marker {
	return observe.Marker{
		SessionID:     sessionID,
		DispatchID:    dispatchID,
		WorkspaceRoot: workspaceRoot,
		Instance:      instancePath,
		DispatchedAt:  now.UTC(),
	}
}
