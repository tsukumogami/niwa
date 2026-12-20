package cli

import (
	"errors"
	"fmt"
	"os/exec"

	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/watch"
)

// The wake stops a live session only when Claude Code's status record for
// its process reads "unwatched": true and no `claude attach <short>` process
// is found; anything else, a check that fails included, counts as attached
// and holds wakeReasonAttached (wake_hooks.go).

// attachedDetail is the attached hold's text, with why the pass couldn't
// rule a terminal out.
func attachedDetail(why string) string {
	return "a terminal may be attached to the session (" + why + "), and the wake pass never stops a session with one attached; it stops and resumes it once the terminal is gone, or wakes it once its process ends"
}

// wakeAttachedFunc is the attach check, a seam so tests can say what a
// terminal does; the real check reads the status record and the process
// table.
var wakeAttachedFunc = wakeAttached

// attachProcessFunc says whether a `claude attach <short>` process is alive.
var attachProcessFunc = attachProcessFound

// wakeAttached reports whether a terminal may be attached to the live session
// s shows, and why. It says not attached only when the status record of the
// listed process reads, names the running session, and holds unwatched as
// exactly true, and the process table shows no `claude attach <short>`.
// Every failure to tell counts as attached.
func wakeAttached(v workerView, s workerSnapshot) (bool, string) {
	if err := sources.ReadUnwatched(statusRecordsDirFor(userHomeDir()), s.Row.PID, v.running()); err != nil {
		return true, "Claude Code's status record doesn't say no viewer is attached: " + err.Error()
	}
	found, err := attachProcessFunc(v.ShortID)
	switch {
	case err != nil:
		return true, "the process table can't be read for an attach: " + err.Error()
	case found:
		return true, "a claude attach process for " + v.ShortID + " is running"
	}
	return false, ""
}

// attachProcessFound looks for a `claude attach <short>` process with the
// system's pgrep, matching the end of the command line at the handle. pgrep
// exits 1 when nothing matches; anything else that isn't a match is an
// error, which the caller counts as attached.
func attachProcessFound(short string) (bool, error) {
	if !watch.IsSafeHandle(short) {
		return false, fmt.Errorf("the handle %q isn't one niwa matches on", short)
	}
	bin := lookPathIn("pgrep", "/usr/bin:/bin")
	if bin == "" {
		return false, errors.New("pgrep isn't installed")
	}
	err := exec.Command(bin, "-f", "--", "(^|/)claude attach "+short+"( |$)").Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &ee) && ee.ExitCode() == 1:
		return false, nil
	}
	return false, fmt.Errorf("pgrep: %w", err)
}
