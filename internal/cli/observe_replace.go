package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/buildinfo"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
)

// Replacing a watcher an upgrade left behind.
//
// A watcher keeps running the niwa binary that started it until it has
// nothing left to watch, which on a host that keeps dispatching can be days.
// When the check most commands make finds a watcher running, it also asks
// which niwa that watcher is. A watcher older than the installed niwa is
// stopped and a new one started from the installed binary, with one line
// saying so, unless:
//
//   - it is acting on a session right now (observe.ActInFlight): a later
//     command replaces it;
//   - it predates acting (observe.ActsSinceVersion) and the host is armed, or
//     predates alerting (observe.AlertsSinceVersion) and an alert route is
//     set: the new watcher would start acting or alerting the moment it ran,
//     so that is left to a person;
//   - the folders the new watcher should work in can't be told
//     (foldersForStart). That is found out before the old one is stopped.
//
// An older niwa never replaces a newer watcher, and a build with no release
// version on either side (a development build) replaces nothing. Every
// failure is a line on stderr and nothing more: the watcher is never a reason
// for a command to fail.

// installedNiwaVersion is the version of the niwa running this command. A
// variable so a test can give its binary a release version.
var installedNiwaVersion = buildinfo.Version

// probeWatcherVersion learns the version of a watcher that wrote no version
// file (one from before it existed): it runs the watcher's own program with
// --version. A variable so a test needn't run a process.
var probeWatcherVersion = runVersionOf

// stopWatcher sends the watcher process pid the signal it exits on. A
// variable so a test needn't signal a process.
var stopWatcher = func(pid int) error { return syscall.Kill(pid, syscall.SIGTERM) }

// readWatcherProcess reads process pid's program and argument vector. A
// variable so a test can describe a process.
var readWatcherProcess = watcherProcess

// versionProbeTimeout bounds the --version run of an old watcher's binary.
const versionProbeTimeout = 5 * time.Second

// versionProbeMax bounds what that run may print.
const versionProbeMax = 4 << 10

// releaseVersion matches a release version, with or without its leading v.
var releaseVersion = regexp.MustCompile(`^v?([0-9]{1,6})\.([0-9]{1,6})\.([0-9]{1,6})$`)

// parseRelease reads a release version into its three numbers; ok is false
// for anything else (a development build, a pre-release, an unknown).
func parseRelease(v string) (n [3]int, ok bool) {
	m := releaseVersion.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil {
		return n, false
	}
	for i := range n {
		n[i], _ = strconv.Atoi(m[i+1])
	}
	return n, true
}

// olderRelease reports whether a is a release before b.
func olderRelease(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// bareVersion is v without a leading v, for lines a person reads.
func bareVersion(v string) string { return strings.TrimPrefix(strings.TrimSpace(v), "v") }

// isWatcherArgv reports whether argv is a watcher's command line: a program
// followed by exactly observe run, the line startObserver gives it.
func isWatcherArgv(argv []string) bool {
	return len(argv) == 3 && argv[1] == "observe" && argv[2] == "run"
}

// runningWatcherVersion is what is known of the running watcher pid's
// niwa version: the version file when it is that watcher's, or else what its
// binary says, kept in the file for the commands that follow. An empty
// Version is one that couldn't be learned, with Error saying why.
func runningWatcherVersion(home string, pid int) observe.WatcherVersion {
	if v, ok, err := observe.ReadWatcherVersion(home); err == nil && ok && v.PID == pid {
		return v
	}
	v := observe.WatcherVersion{PID: pid}
	ver, err := probeWatcherVersion(pid)
	if err != nil {
		v.Error = oneLineErr(err)
	} else {
		v.Version = ver
	}
	// Kept even when empty, so a watcher whose version can't be learned
	// isn't asked again by every command.
	_ = observe.WriteWatcherVersion(home, v)
	return v
}

// runVersionOf runs the program of process pid, a watcher of the current
// user's, as `<program> --version`, and reads the version from its
// "niwa version <v>" line. --version is answered before any command's hook,
// so the run starts no watcher and changes nothing. It runs with the
// watcher's own environment allowlist and none of this command's folders,
// from the observer directory, with its output capped and a timeout.
func runVersionOf(pid int) (string, error) {
	exe, argv, err := readWatcherProcess(pid)
	if err != nil {
		return "", err
	}
	if !isWatcherArgv(argv) {
		return "", fmt.Errorf("process %d isn't a session watcher", pid)
	}
	ctx, cancel := context.WithTimeout(context.Background(), versionProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "--version")
	cmd.Env = observerEnv(watcherEnviron(os.Environ(), nil, ""))
	cmd.Dir = hostdir.ObserverDir(enginebase.HomeDir())
	if _, err := os.Stat(cmd.Dir); err != nil {
		cmd.Dir = "/"
	}
	var out bytes.Buffer
	cmd.Stdout = &limitedWriter{w: &out, n: versionProbeMax}
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("asking process %d's niwa for its version: %w", pid, err)
	}
	line, _, _ := strings.Cut(out.String(), "\n")
	v, ok := strings.CutPrefix(strings.TrimSpace(line), "niwa version ")
	if !ok {
		return "", fmt.Errorf("process %d's niwa printed no version", pid)
	}
	return strings.TrimSpace(v), nil
}

// limitedWriter keeps the first n bytes written to it and drops the rest.
type limitedWriter struct {
	w io.Writer
	n int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.n > 0 {
		k := min(len(p), l.n)
		l.n -= k
		_, _ = l.w.Write(p[:k])
	}
	return len(p), nil
}

// The lines the replacement prints.
const (
	watcherReplacedLine = "niwa: replaced the session watcher from niwa %s with niwa %s"
	watcherBlockedLine  = "niwa: the session watcher is niwa %s and niwa %s is installed, %s"
)

// watcherUnknownLine is the line for a running watcher whose version
// couldn't be learned (its program gone, or not a niwa that answers
// --version).
const watcherUnknownLine = "niwa: the session watcher's niwa version can't be told (%s) and niwa %s is installed, so it's left running; stop it (kill %d) and, once it has ended, run niwa observe ensure to start one from niwa %s"

// replaceOldWatcher replaces the running watcher pid when it is older than
// this niwa and nothing above forbids it. The outcome's note is the one line
// to print, "" for none, and started whether it started a new watcher. A
// replacement not made on account of the folders is in refusedLine instead,
// for sayFolders. The error is a new watcher that couldn't be started once the
// old one was stopped, which leaves none running; anything that leaves the old
// one running is a line.
func replaceOldWatcher(home string, pid int, now time.Time) (watcherOutcome, error) {
	installedV := installedNiwaVersion()
	installed, ok := parseRelease(installedV)
	if !ok || pid <= 0 {
		return watcherOutcome{}, nil
	}
	to := bareVersion(installedV)
	v := runningWatcherVersion(home, pid)
	if v.Version == "" {
		why := v.Error
		if why == "" {
			why = "it didn't say"
		}
		return watcherOutcome{note: fmt.Sprintf(watcherUnknownLine, why, to, pid, to)}, nil
	}
	running, ok := parseRelease(v.Version)
	if !ok || !olderRelease(running, installed) {
		return watcherOutcome{}, nil
	}
	from := bareVersion(v.Version)
	blocked := func(why string) (watcherOutcome, error) {
		return watcherOutcome{note: fmt.Sprintf(watcherBlockedLine, from, to, why)}, nil
	}
	if why := replacementBlock(home, pid, v); why != "" {
		return blocked(why)
	}
	if busy, err := observe.ActInFlight(home); busy {
		why := "and it's acting on a session, so a later command will replace it"
		if err != nil {
			why = "and whether it's acting on a session can't be told (" + oneLineErr(err) + "), so it's left running"
		}
		return blocked(why)
	}
	folders, refused := foldersForStart(home)
	if refused != nil {
		return watcherOutcome{
			refusedLine:   fmt.Sprintf(watcherBlockedLine, from, to, "but it wasn't replaced: "+refused.why),
			refusedCaller: refused.caller,
		}, nil
	}
	stopped, err := swapWatcher(home, pid, now)
	switch {
	case err != nil && !stopped:
		return blocked("and it couldn't be replaced: " + oneLineErr(err))
	case err != nil:
		return watcherOutcome{}, fmt.Errorf("the one from niwa %s was stopped to start niwa %s's: %w", from, to, err)
	}
	return watcherOutcome{started: true, note: fmt.Sprintf(watcherReplacedLine, from, to), defaulted: !folders.chosen}, nil
}

// replacementBlock is why the running watcher pid, whose version is v, isn't
// to be replaced by this niwa's, "" when nothing forbids it. An act in flight
// is the caller's to check.
//
// A watcher that wrote its own version file (Self) waits for an act it is in
// the middle of before it stops. One from before that can't be told to, so
// on an armed host, the only host any watcher acts on, it is never stopped:
// the in-flight check would leave a moment between reading no act and the
// signal in which the watcher could start one.
func replacementBlock(home string, pid int, v observe.WatcherVersion) string {
	running, released := parseRelease(v.Version)
	acts, _ := parseRelease(observe.ActsSinceVersion)
	alerts, _ := parseRelease(observe.AlertsSinceVersion)
	armed := observe.ArmedFileThere(home)
	switch {
	case released && olderRelease(running, acts) && armed:
		return fmt.Sprintf("and it can't act on sessions, but this host is armed (%s), so a new one would start acting at once; stop it (kill %d) when that's what you want", observe.ArmedPath(home), pid)
	case released && olderRelease(running, alerts) && observe.AlertRouteThere(home):
		return fmt.Sprintf("and it can't send alerts, but an alert route is set (%s), so a new one would start alerting at once; stop it (kill %d) when that's what you want", hostdir.ObserverAlertRoutePath(home), pid)
	case !v.Self && armed:
		return fmt.Sprintf("and this host is armed (%s), but that watcher doesn't wait for an act to finish before it stops, so stopping it could cut one off; stop it (kill %d) when no act is running", observe.ArmedPath(home), pid)
	}
	return ""
}

// swapWatcher stops the running watcher pid and starts another. stopped says
// whether the old one was: an error with it false leaves the old one running,
// and with it true leaves none.
func swapWatcher(home string, pid int, now time.Time) (stopped bool, err error) {
	_, argv, err := readWatcherProcess(pid)
	if err == nil && !isWatcherArgv(argv) {
		err = fmt.Errorf("process %d isn't a session watcher", pid)
	}
	if err == nil {
		err = stopWatcher(pid)
	}
	if err != nil {
		return false, err
	}
	// The new watcher waits for the lock the old one lets go of as it exits.
	return true, observe.StartWatcher(home, now, spawnObserver)
}

// listingUnreadableLine is the line a command prints while the running
// watcher's session listing has been unreadable for several passes.
const listingUnreadableLine = "niwa: the session watcher hasn't been able to read the session listing since %s (%d passes): %s"

// unreadableNote is that line for the running watcher pid, "" when its
// listing reads (or the file is another watcher's).
func unreadableNote(home string, pid int) string {
	u, ok, err := observe.ReadListingUnreadable(home)
	if err != nil || !ok || u.PID != pid {
		return ""
	}
	return fmt.Sprintf(listingUnreadableLine, u.Since.Local().Format(time.RFC3339), u.Passes, u.Error)
}

// oneLineErr is err's message on one line.
func oneLineErr(err error) string {
	if err == nil {
		return ""
	}
	return strings.Join(strings.Fields(err.Error()), " ")
}
