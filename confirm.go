package niwa

import (
	"context"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// composed is what ComposeLaunch keeps in the Launch it returns. ConfirmHooks
// tells such a launch by it from one put together by hand or read from a file.
type composed struct {
	made                         *made
	sessionID, startID, settings string
	// answered is set by the first ConfirmHooks. Copies of a Launch share it.
	answered atomic.Bool
}

// confirmEvery is how often ConfirmHooks looks for the hooks' marks.
const confirmEvery = 50 * time.Millisecond

// confirmWithin is how long it waits for them. Only a test changes it. The
// message (notConfirmed), the call's documentation and the guide say it too.
var confirmWithin = 30 * time.Second

// ConfirmHooks returns nil once niwa's start hooks have run in the session
// started from l. There are two: one in the settings of the folder the session
// starts in, and one in the settings file of the launch. It waits for both, up to
// 30 seconds or until ctx ends.
//
// Call it once, right after each start and before sending the session anything. On any
// error, end the process: the session may be running without niwa's hooks. Then
// compose again for the next start.
//
// A launch is for one start and gets one answer, whatever that is. A call that
// ctx cut short has used it up too. Copies of a Launch share the one answer.
//
// The answer is about the launch, not about a process. Of two processes started
// from one launch, either one's hooks confirm it, and so does one hook from each.
// It doesn't show that each hook did its work, or that hooks stay on for the rest
// of the session.
//
// Every error is an *Error. The reasons are hooks-not-confirmed (a hook didn't
// report in time, or ctx ended first, and then the error matches ctx's error
// too), launch-not-composed (l isn't one niwa composed in this process),
// launch-answered (an earlier call has given this launch's answer), hold-ended
// (the session's hold has ended), hold-unreadable (the record of that can't be
// read) and failed.
func ConfirmHooks(ctx context.Context, l *Launch) error {
	if l == nil || l.composed == nil {
		return newError(enginebase.Refuse(clidoc.ReasonLaunchNotComposed, "this start can't be confirmed: the launch isn't one niwa composed in this process. End the session's process and compose a new launch"))
	}
	c := l.composed
	if c.answered.Swap(true) {
		return newError(enginebase.Refuse(clidoc.ReasonLaunchAnswered, "this start was already confirmed or refused, and each launch gets one answer. End every process started from it and compose a new launch"))
	}
	limit := time.NewTimer(confirmWithin)
	defer limit.Stop()
	again := time.NewTicker(confirmEvery)
	defer again.Stop()
	var ended error // ctx's
	for last := false; ; {
		missing, err := launchreg.MissingMarks(c.made.root, c.made.path, c.sessionID, c.made.dispatchID, c.startID)
		if err != nil {
			return newError(err)
		}
		if len(missing) == 0 {
			return nil
		}
		if last {
			// A hook that couldn't write its mark ran all the same.
			if err := launchreg.TryMark(c.made.root, c.sessionID, c.startID); err != nil {
				return newError(err)
			}
			return c.notConfirmed(missing, ended)
		}
		// However the wait ends, there is one more look after it.
		select {
		case <-ctx.Done():
			last, ended = true, ctx.Err()
		case <-limit.C:
			last = true
		case <-again.C:
		}
	}
}

// notConfirmed is the error that names the hooks that didn't report. A person
// who may not know niwa reads it, so what they can do comes first and what only
// the program can have caused last.
func (c *composed) notConfirmed(missing []launchreg.Place, ended error) error {
	within := "within 30 seconds"
	if ended != nil {
		within = "before the program stopped waiting"
	}
	folder, niwa := c.made.path, ""
	inFolder := "the one in the settings of the folder it started in (" + folder + ")"
	inLaunch := "the one in the settings file niwa wrote for this start (" + c.settings + ")"
	exact := []string{folder, c.settings}
	say := "niwa couldn't confirm that its start hooks ran in this Claude Code session, so the session shouldn't be used. "
	switch {
	case len(missing) > 1:
		if path, err := os.Readlink(workspace.HookNiwaLink(c.made.root, c.made.name())); err == nil {
			niwa, exact = " ("+path+")", append(exact, path)
		}
		say += "Neither reported " + within + ": not " + inFolder + ", and not " + inLaunch + ". " +
			"Most likely the niwa this session uses" + niwa + " is missing or too old, or hooks are turned off: look for disableAllHooks or allowManagedHooksOnly in Claude Code's settings, and for CLAUDE_CODE_SAFE_MODE in the environment. " +
			"Fix that, then start the session again. " +
			"If none of that applies, the program that started the session may have passed --bare or --safe-mode; report it to that program."
	case missing[0] == launchreg.PlaceFolder:
		say += upper(inFolder) + " didn't report " + within + "; the other one did. " +
			"Most likely the hook is no longer in that folder's settings, or Claude Code didn't read them. " +
			"Run \"niwa apply\" in the folder, then start the session again. " +
			"If it happens again, report it to the program that started the session: it may have passed --restricted or --setting-sources."
	default:
		say += upper(inLaunch) + " didn't report " + within + "; the other one did. " +
			"Start the session again. " +
			"If it happens again, report it to the program that started it: it may have passed another --settings, or the settings file was changed."
	}
	// The paths stay whole: a person has to find them.
	return &Error{Reason: clidoc.ReasonHooksNotConfirmed, Err: &explained{cleanFor(nil, nil, exact)(say), ended}}
}

// upper is s, which starts with "the", as the start of a sentence.
func upper(s string) string { return strings.Replace(s, "t", "T", 1) }
