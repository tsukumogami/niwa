package cli

import (
	"errors"
	"fmt"
	"os/exec"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/watch"
)

// The wake stops a live idle session only when no `claude attach <short>`
// process is found and Claude Code's status record for its process reads
// "unwatched": true. An attach process holds the wake attached. Anything
// else holds it attach-unknown: Claude Code drops unwatched while a terminal
// is attached, so an absent field can't be told apart from an attached
// terminal, another viewer, an older Claude Code or a failed read.

// attachRead is what the attach check found: reason is "" when the session
// may be stopped, else wakeReasonAttached or wakeReasonAttachUnknown; read
// says what was read, in niwa's fixed words.
type attachRead struct {
	reason string
	read   string
}

// wakeAttachedFunc is the attach check, a seam so tests can say what a
// terminal does; the real check reads the process table and the status
// record.
var wakeAttachedFunc = wakeAttached

// attachProcessFunc says whether a `claude attach <short>` process is alive.
var attachProcessFunc = attachProcessFound

// errAttachSearch is the process search's failure, in fixed words.
var errAttachSearch = errors.New("the process table can't be searched for a claude attach process")

// wakeAttached reads whether a terminal may be attached to the live session
// s shows. An attach process found is attached. With none found, the session
// may be stopped only when the listed process's status record names the
// running session and holds unwatched as exactly true; any other read, a
// failed search included, is attach-unknown.
func wakeAttached(v workerView, s workerSnapshot) attachRead {
	if a := searchAttach(v.ShortID); a.reason != "" {
		return a
	}
	if err := sources.ReadUnwatched(statusRecordsDirFor(enginebase.HomeDir()), s.Row.PID, v.running()); err != nil {
		return attachRead{reason: wakeReasonAttachUnknown, read: err.Error()}
	}
	return attachRead{}
}

// searchAttach is the search for an attach process alone, the half of the check
// the observer's last look shares: it takes unwatched from the read of the
// status record it judges the prompt by (observe.ReadPrompt).
func searchAttach(short string) attachRead {
	switch found, err := attachProcessFunc(short); {
	case err != nil:
		return attachRead{reason: wakeReasonAttachUnknown, read: errAttachSearch.Error()}
	case found:
		return attachRead{reason: wakeReasonAttached, read: "a claude attach process for the session is running"}
	}
	return attachRead{}
}

// attachDetail is the hold's text for a.
func attachDetail(a attachRead) string {
	if a.reason == wakeReasonAttached {
		return "a terminal is attached to the session (" + a.read + "); the wake pass never stops a session with one attached, and sends its turn once the terminal closes"
	}
	return "niwa can't tell whether a terminal is attached to the session (" + a.read + "); the wake pass doesn't stop it, and sends its turn once the status record reads unwatched true, or once its process ends"
}

// attachProcessFound looks for a `claude attach <short>` process with the
// system's pgrep, matching the end of the command line at the handle. pgrep
// exits 1 when nothing matches; anything else that isn't a match is an
// error, which the caller holds attach-unknown.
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
