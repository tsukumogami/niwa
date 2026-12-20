package cli

import (
	"context"
	"errors"
	"os"

	"github.com/tsukumogami/niwa/internal/wake"
)

// The wake's stop of a live idle session. A dispatched session whose turn is
// over and whose process Claude Code keeps up is listed idle; once its koto
// wait comes true, the wake pass stops it and resumes it with its turn, the
// way niwa retask does, but only when every one of these holds:
//
//   - the switch is on under terms that allow it (wake.TermsStopIdle), and
//     no unconfirmed stop blocks stops on the host (wake.StopsAllowed);
//   - the session isn't a niwa watch review;
//   - the job state states both counts, tasks and queued, and each is 0
//     (jobstate.InFlight.Empty): a missing or unreadable count holds it, and
//     so does a self-wake, which counts as a task;
//   - every limit passes, the quiet period included;
//   - all of it still reads so right before the stop, under the instance
//     lock (retaskCore's guard and the PreStopFinal hook).
//
// Anything else holds the wake running, as before, and stops nothing. A stop
// whose turn can't be confirmed blocks further stops of live sessions on the
// host until a person runs niwa wake on again, and alerts a person.

// wakeStopIdleAllowed reads the switch and the stops block under home, a
// variable so a test can answer it: the switch, whether it reads on, and
// whether stops are allowed under it, with the block that stands if one does.
var wakeStopIdleAllowed = func(home string) (sw wake.Switch, on, allowed bool, block *wake.StopsBlocked) {
	sw, err := wake.ReadSwitch(home)
	if err != nil {
		return wake.Switch{}, false, false, nil
	}
	allowed, block = wake.StopsAllowed(home, sw)
	return sw, true, allowed, block
}

// wakeBlockStops writes the stops block, a variable so a test can make the
// write fail.
var wakeBlockStops = wake.BlockStops

// wakeStopIdleRefusal is retaskCore's own check before it stops a live idle
// session for the wake: nil when it may, and otherwise the refusal. It holds
// what no hook may loosen: no review, the switch on under terms that allow
// it, no block, and both counts stated and 0 in the read snap carries.
func wakeStopIdleRefusal(v workerView, snap workerSnapshot) *retaskHookRefusal {
	if v.Staged != nil {
		return &retaskHookRefusal{Reason: wakeReasonRunning, Detail: "the session is a niwa watch review; the wake pass never stops a review"}
	}
	_, on, allowed, block := wakeStopIdleAllowed(userHomeDir())
	switch {
	case !on:
		// With the switch off nothing is stopped, as before the stop of an
		// idle session existed: it reads as running, woken once it ends.
		return &retaskHookRefusal{Reason: wakeReasonRunning, Detail: "the session is still running, and the wake pass is off on this host; it never stops a session while off"}
	case block != nil:
		return &retaskHookRefusal{Reason: wakeReasonStopsBlocked, Detail: stopsBlockedDetail}
	case !allowed:
		return &retaskHookRefusal{Reason: wakeReasonRunning, Detail: olderTermsDetail}
	case !snap.InFlight.Empty:
		return &retaskHookRefusal{Reason: wakeReasonRunning, Detail: inFlightDetail}
	}
	if attached, why := wakeAttachedFunc(v, snap); attached {
		return &retaskHookRefusal{Reason: wakeReasonAttached, Detail: attachedDetail(why)}
	}
	return nil
}

const (
	stopsBlockedDetail = "niwa stopped a session on this host and couldn't confirm it took its turn, so the wake pass stops no more running sessions here until a person runs niwa wake on again; sessions that have ended are still woken"
	stopsHaltedDetail  = "niwa stopped a session in this pass and couldn't confirm it took its turn, and the stops block couldn't be written, so this pass stops no more running sessions; a later pass may, so turn the wake pass off with niwa wake off until the block can be written"
	olderTermsDetail   = "the session is still running, and the wake pass is on under older terms that don't let it stop an idle session; run niwa wake on again to accept the current terms. It wakes the session once its process ends"
	inFlightDetail     = "the session is still running, and its job state doesn't say it has nothing running and nothing queued; the wake pass never stops it, and wakes it once its process ends"
)

// idleStopHold is the hold PreStop gives a live idle session it won't stop,
// or nil when the session may go on to the limits: a review, a switch whose
// terms don't allow the stop, a block, or counts that aren't both 0 hold it
// running (or running-overdue), or stops-blocked.
func (w *wakeRun) idleStopHold(s workerSnapshot, rec *wake.Record) *heldFor {
	now := w.now().UTC()
	running := w.runningHold(rec, now)
	if w.review != nil {
		return &running
	}
	sw, err := w.readSw(w.home)
	if err != nil {
		// The switch off holds the session running, as before: the switch
		// is read again below for a session that goes on.
		return &running
	}
	if !sw.StopsIdle() {
		if running.reason == wakeReasonRunning {
			running.detail = olderTermsDetail
		}
		return &running
	}
	if allowed, block := wake.StopsAllowed(w.home, sw); !allowed && block != nil {
		return &heldFor{reason: wakeReasonStopsBlocked, detail: stopsBlockedDetail}
	}
	if w.slots.stopsHalted() {
		return &heldFor{reason: wakeReasonStopsBlocked, detail: stopsHaltedDetail}
	}
	if !s.InFlight.Empty {
		if running.reason == wakeReasonRunning {
			running.detail = inFlightDetail
		}
		return &running
	}
	if attached, why := wakeAttachedFunc(s.View, s); attached {
		// A hold that has stood as long as a running one is marked
		// running-overdue, which alerts a person; the attached hold itself
		// alerts nobody.
		if running.reason == wakeReasonRunningOverdue {
			running.detail = attachedDetail(why) + "; " + running.detail
			return &running
		}
		return &heldFor{reason: wakeReasonAttached, detail: attachedDetail(why)}
	}
	return nil
}

// preStopFinal is the wake's last read right before the stop of a live idle
// session, under the instance lock: the record, the wait, the wake limit and
// the quiet period from a fresh read of the person's last turn, and the
// switch and the block. Any of them failing refuses, and holds where PreStop
// would hold; nothing has been stopped.
func (w *wakeRun) preStopFinal(_ context.Context, s workerSnapshot) error {
	rec, err := w.readRecord()
	if err != nil {
		return err
	}
	if rec != nil && rec.WaitID == w.target.WaitID && wake.Woken(rec.State) {
		return wakeRefusal(wakeReasonAlreadyWoken, "wait %s was %s already", w.target.WaitID, rec.State)
	}
	met, err := w.checkWait(s)
	if err != nil {
		return err
	}
	if h := w.idleStopHold(s, rec); h != nil {
		w.readCount(s, rec, w.now().UTC())
		return w.hold(s, rec, met, *h)
	}
	h, err := w.limits(s, rec, w.now())
	if err != nil {
		return err
	}
	if h != nil {
		return w.hold(s, rec, met, *h)
	}
	if !w.switchOn() {
		return w.hold(s, rec, met, switchOffHold)
	}
	// The send slot is taken now, before the stop, so a full pass never
	// leaves a session this run stopped unresumed.
	return w.takeSlot(w.now().UTC(), met)
}

// wakeStuckReasons are the refusals retaskCore makes before any stop that a
// later pass can't clear on its own: the transcript's directory is gone, or
// the session can only be continued in a directory where the workspace's
// hooks wouldn't run or that Claude Code doesn't trust. The wake is held
// with that reason, and a person is alerted.
var wakeStuckReasons = map[string]bool{
	retaskTranscriptDirGone: true,
	retaskHooksMissing:      true,
	retaskDirNotTrusted:     true,
}

// settleStuck records the hold for a wake retaskCore refused with one of
// wakeStuckReasons before any stop and before any hook ran. As settleKeptUp
// does, it takes the instance lock itself, reads the record and the wait
// again, and holds. It returns the reason it recorded, or "".
func (w *wakeRun) settleStuck(v workerView, reason string, res retaskResult) string {
	if !wakeStuckReasons[reason] || res.Stopped || w.logged != "" || w.claimed {
		return ""
	}
	release, err := tryInstanceLockFunc(v.InstancePath, retaskCaller{Kind: retaskCallerWake}.lockHolder())
	if err != nil {
		return ""
	}
	if release != nil {
		defer release()
	}
	s := workerSnapshot{View: v}
	rec, err := w.readRecord()
	if err != nil {
		return ""
	}
	if rec != nil && rec.State == wake.StateClaimed {
		_ = w.spend(s, *rec)
		return ""
	}
	met, err := w.checkWait(s)
	if err != nil {
		return ""
	}
	w.readCount(s, rec, w.now().UTC())
	h := heldFor{reason: reason, detail: stuckDetail[reason]}
	var hr *retaskHookRefusal
	if err := w.hold(s, rec, met, h); errors.As(err, &hr) && hr.Reason == reason {
		return reason
	}
	return ""
}

// stuckDetail is what each stuck hold says.
var stuckDetail = map[string]string{
	retaskTranscriptDirGone: "the session's transcript belongs to a directory that is gone, and Claude Code finds a session only from its own directory; put that directory back",
	retaskHooksMissing:      "the session can only be continued in a directory where niwa can't tell the workspace's hooks would run",
	retaskDirNotTrusted:     "the session can only be continued in a directory Claude Code doesn't trust, and niwa doesn't grant that trust by itself",
}

// wakeStopsOut is where deliverWake says a block couldn't be written.
var wakeStopsOut = os.Stderr
