package cli

import (
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/shellword"
)

// A worker whose turn is over and whose process is gone, while its job state
// still counts helpers in flight. The helpers ran inside that process, and no
// process is left to update the count (niwa#1993). niwa retask wakes such a
// worker in place. Without a stop note, no wake niwa makes by itself takes one:
// it still reads as busy to them, as it does to every other reader of the job
// state.
//
// The listing alone doesn't show that nothing runs the session, so the wake is
// sent only after the look at Claude Code's process records that a failed job
// gets too (noRecordedProcess). The command makes the same look before it wakes
// a worker with a stop note whose job state still reads busy, since the refusal
// below sends people that way.

const (
	// kindTeammate is the kind Claude Code counts a helper under that runs
	// inside the session's own process.
	kindTeammate = "in_process_teammate"
	// kindSelfWake is the kind of an armed self-wake, which is no sign of a
	// turn in any session.
	kindSelfWake = "session_cron"
)

// onlyHelpersLeft reports whether all that js, the job state of a session with
// no live process, says is under way is helpers that went with the process.
// Its turn has to read as over with nothing queued. Any other kind of task,
// and a count that names no kinds, leaves it false: a background shell, for
// one, can outlive the session's process.
func onlyHelpersLeft(js sessionlist.JobState) bool {
	if js.State != "done" || js.Tempo != "idle" || !js.InFlight.NothingQueued {
		return false
	}
	kinds := js.InFlight.Kinds
	return slices.Contains(kinds, kindTeammate) &&
		!slices.ContainsFunc(kinds, func(k string) bool { return k != kindTeammate && k != kindSelfWake })
}

// checkBusyState is the last check before the command wakes a worker whose job
// state reads busy with no live process. It refuses when a process may still
// run the session, and when the job state isn't the one classify read: whatever
// wrote it may be the session's process.
func (r *retaskRun) checkBusyState() (retaskResult, error) {
	if r.busyState == nil {
		return r.res, nil
	}
	what := "reads as in the middle of a turn"
	if onlyHelpersLeft(*r.busyState) {
		what = "still counts helpers in flight"
	}
	if res, err := r.noRecordedProcess(what); err != nil {
		return res, err
	}
	// Read after the look, though the caller has just read it too: a process
	// that starts during the look can show only in what it writes here.
	js, err := readJobStateChecked(r.jobsDir, r.v.SessionID)
	if err != nil {
		return r.refuse(retaskStateUnknown, "the job state of session %s can't be used: %v", r.v.SessionID, err)
	}
	if !reflect.DeepEqual(js, *r.busyState) {
		return r.refuse(retaskStateUnknown, "the job state of session %s changed while retask was checking it, so something may be running the session and retask didn't wake it; run it again", r.v.SessionID)
	}
	return r.res, nil
}

// refuseBusyNoProcess refuses, with word, a worker whose job state reads as
// mid-turn while Claude Code shows no process for it. There is no turn to
// interrupt and none that will end, so it names the step that does work: a
// niwa stop leaves the note that lets retask wake such a worker. One with
// helpersLeft, refused only because the caller isn't the command, needs just
// the command.
func (r *retaskRun) refuseBusyNoProcess(word string, helpersLeft bool) (retaskResult, error) {
	t := shellword.Token(r.target)
	step := fmt.Sprintf("To wake it anyway, run niwa stop %s, then niwa retask %s <prompt>; if the session left a background shell running, neither command ends it", t, t)
	if helpersLeft {
		step = fmt.Sprintf("Its turn is over and only helpers that ended with the process are still counted. To wake it, run niwa retask %s <prompt>", t)
	}
	if r.callsUnread {
		step += ". niwa couldn't read which tool calls the session has open; if one is a question to a person, the wake declines it"
	}
	res, err := r.refuse(word, "the job state of session %s reads as in the middle of a turn, but Claude Code shows no running process for it. %s", r.v.SessionID, step)
	var wr *workerRefusal
	if errors.As(err, &wr) {
		wr.NoProcess = true
	}
	return res, err
}

// refusedWithNoProcess reports whether err is refuseBusyNoProcess's refusal.
func refusedWithNoProcess(err error) bool {
	var wr *workerRefusal
	return errors.As(err, &wr) && wr.NoProcess
}
