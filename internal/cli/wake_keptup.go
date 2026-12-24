package cli

import (
	"context"
	"os"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A dispatched session whose turn is over but that a background shell or a
// Monitor keeps up is listed busy by Claude Code for as long as that task
// runs, so retaskCore refuses its wake busy before any hook runs (or
// state-unknown, for a listing status of shell). The wake pass then reads the
// session again under the instance lock, and when every read below agrees
// the turn is over and only such tasks are left, it holds the wake kept-up,
// and kept-up-overdue once that has stood for wakeRunningOverdue. It never
// stops the session: the stop would kill the task.

// wakeKeptUpKinds are the in-flight task kinds a kept-up session may hold: a
// background shell and a Monitor. Any other kind, or none listed, reads as a
// session that may still be in a turn.
var wakeKeptUpKinds = map[string]bool{"local_bash": true, "monitor": true}

// wakeKeptUpStatuses are the listing statuses a kept-up session shows.
var wakeKeptUpStatuses = map[string]bool{"busy": true, "shell": true}

// wakeKeptUpRead reports whether the session v names is kept up by a
// background task alone once its turn is over. A variable so a test can
// answer it.
var wakeKeptUpRead = readWakeKeptUp

// readWakeKeptUp reads the listing, the job state and the transcript, and
// reports true only when every one of them can be read and says so:
//
//   - Claude Code lists the session under its mapped short id, with a live
//     process, status busy or shell, and no other session under that id;
//   - its job state is readable, reads tempo idle and nothing awaiting a
//     person, and lists at least one task in flight, every listed kind a
//     background shell or a Monitor, with none queued;
//   - its transcript's last main-chain turn ended cleanly, with no call left
//     open.
//
// Anything it can't read, or that reads otherwise, is false: the session
// stays refused busy, as before.
func readWakeKeptUp(ctx context.Context, v workerView) bool {
	cc := newClaudeCalls(v.Root)
	defer cc.Close()
	rows, err := removalpass.ListClaudeSessionsFunc(removalpass.WithClaudeCalls(ctx, cc))
	if err != nil {
		return false
	}
	home := enginebase.HomeDir()
	jobsDir := removal.RecordStoreRoot(v.Spec.Records, home, os.Getenv)
	if jobsDir == "" {
		return false
	}
	js, jsErr := readJobStateChecked(jobsDir, v.SessionID)
	obs := observeWorker(rows, jobStateRead{State: js, Err: jsErr}, workspace.SessionMapping{
		SessionID:    v.running(),
		Handle:       v.ShortID,
		InstancePath: v.InstancePath,
	})
	if !keptUpObserved(obs, js) {
		return false
	}
	found, err := findWorkerTranscript(verbRetask, v.SessionID, home, v.InstancePath, v.running(), v.SessionID)
	if err != nil {
		return false
	}
	end, err := sources.ReadTurnEnd(found.Path, v.InstancePath)
	if err != nil || end != sources.TurnEndClean {
		return false
	}
	pending, err := readPendingCallsFunc(found.Path)
	return err == nil && len(pending) == 0
}

// keptUpObserved is the listing and job state half of readWakeKeptUp.
func keptUpObserved(obs workerObservation, js sessionlist.JobState) bool {
	if !obs.Listed || !obs.ShortIDMatches || obs.SharedShortID || !obs.LiveProcess {
		return false
	}
	if obs.JobStateKind != jobStateReadable || obs.JobStopped {
		return false
	}
	if !wakeKeptUpStatuses[obs.Row.Status] {
		return false
	}
	act := obs.JobActivity
	if act.AwaitingInput || act.Asked || act.Tempo != "idle" {
		return false
	}
	if js.InFlight.Tasks < 1 || len(js.InFlight.Kinds) == 0 || !js.InFlight.NothingQueued {
		return false
	}
	for _, k := range js.InFlight.Kinds {
		if !wakeKeptUpKinds[k] {
			return false
		}
	}
	return true
}
