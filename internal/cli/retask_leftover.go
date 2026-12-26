package cli

import (
	"errors"
	"reflect"
	"slices"

	"github.com/tsukumogami/niwa/internal/sessionlist"
)

// A worker whose turn is over and whose process is gone, while its job state
// still counts helpers in flight. The helpers ran inside that process, and no
// process is left to update the count (niwa#1993). niwa retask wakes such a
// worker in place. No wake niwa makes by itself takes one: it still reads as
// busy to them, as it does to every other reader of the job state.
//
// The listing alone doesn't show that nothing runs the session, so the wake is
// sent only after the look at Claude Code's process records that a failed job
// gets too (noRecordedProcess).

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

// checkLeftover is the last check before the wake of a worker classify took on
// onlyHelpersLeft's word. It refuses when a process may still run the session,
// and when the job state isn't the one classify read: whatever wrote it may be
// the session's process.
func (r *retaskRun) checkLeftover() (retaskResult, error) {
	if r.leftover == nil {
		return r.res, nil
	}
	if res, err := r.noRecordedProcess("still counts helpers in flight"); err != nil {
		return res, err
	}
	js, err := readJobStateChecked(r.jobsDir, r.v.SessionID)
	if err != nil {
		return r.refuse(retaskStateUnknown, "the job state of session %s can't be used: %v", r.v.SessionID, err)
	}
	if !reflect.DeepEqual(js, *r.leftover) {
		return r.refuse(retaskStateUnknown, "the job state of session %s changed while retask was checking it, so something may be running the session and retask didn't wake it; run it again", r.v.SessionID)
	}
	return r.res, nil
}

// refuseBusyNoProcess refuses, with word, a worker whose job state reads as
// mid-turn while Claude Code shows no process for it. There is no turn to
// interrupt and none that will end, so it names the step that does work: a
// niwa stop leaves the note that lets retask wake such a worker.
func (r *retaskRun) refuseBusyNoProcess(word string) (retaskResult, error) {
	t := shellToken(r.target)
	res, err := r.refuse(word, "the job state of session %s reads as in the middle of a turn, but Claude Code shows no running process for it. To wake it anyway, run niwa stop %s, then niwa retask %s <prompt>; if the session left a background shell running, neither command ends it", r.v.SessionID, t, t)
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
