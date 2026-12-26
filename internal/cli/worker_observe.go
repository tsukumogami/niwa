package cli

import (
	"context"
	"errors"
	"io/fs"
	"time"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// jobStateRead is one read of a session's job state: what
// readJobStateChecked returned for it.
type jobStateRead struct {
	State sessionlist.JobState
	Err   error
}

// jobStateReadKind is how a job state read turned out.
type jobStateReadKind int

const (
	// jobStateReadable: the job state was read and names the session.
	jobStateReadable jobStateReadKind = iota
	// jobStateMissing: the job entry is gone.
	jobStateMissing
	// jobStateUnreadable: a job entry is there but can't be trusted or
	// decoded.
	jobStateUnreadable
)

// workerActivity is what a worker is doing, as its listing row and job state
// read together.
type workerActivity int

const (
	// activityUnread: the job state couldn't be read, so no activity was.
	activityUnread workerActivity = iota
	// activityAwaitingInput: the job state holds a pending block or a need
	// for an answer.
	activityAwaitingInput
	// activityUnknownStatus: Claude Code's listing reports a status that is
	// neither busy nor idle.
	activityUnknownStatus
	// activityBusy: the worker is in the middle of a turn, by the listing's
	// status or by its job state.
	activityBusy
	// activityAttached: the job state reads blocked, the classifier's
	// awaiting-a-human class.
	activityAttached
	// activityIdle: the job state reads detached and idle, or it reads
	// working with the turn over and the session's own live row reads idle.
	activityIdle
	// activityUnrecognized: the job state's fields read as none of the
	// above.
	activityUnrecognized
)

// workerObservation is what one listing and one job state read say about a
// worker. It holds facts only: what each verb does about them is the verb's
// own policy.
type workerObservation struct {
	// Listed is whether Claude Code lists the session, and Row its row when
	// it does.
	Listed bool
	Row    removalpass.ClaudeSessionRow
	// SharedShortID is whether Claude Code lists the mapped short id for a
	// session other than this one, so a verb taking that id could reach
	// another session.
	SharedShortID bool
	// ShortIDMatches is whether the session is listed under the mapped short
	// id.
	ShortIDMatches bool
	// LiveProcess is whether the listing reports a live process for the
	// session: a pid or a status.
	LiveProcess bool
	// JobStateKind is how the job state read turned out, and JobStateErr the
	// read's error when it isn't readable.
	JobStateKind jobStateReadKind
	JobStateErr  error
	// JobStopped is whether the job state reads stopped, so a caller can tell
	// a stopped job from one whose state can't be read.
	JobStopped bool
	// JobFailed is whether the job state reads failed. It says how the job
	// ended, not that its process has: a live idle session can read failed.
	JobFailed bool
	// JobActivity is the job state projected for the activity classifier,
	// set when the job state is readable.
	JobActivity watch.JobActivity
	// Activity is what the worker is doing, from the listing's status and the
	// job state; activityUnread when the job state isn't readable.
	Activity workerActivity
	// EndedWorking is whether Activity is activityIdle on the strength of the
	// listing, over a job state that still reads working (niwa#1136).
	EndedWorking bool
	// Strays are the other sessions rooted at the instance.
	Strays []removalpass.ClaudeSessionRow
}

// observeWorker reads what rows and js say about the session m names. m's
// SessionID and Handle name the session and its short id, and its
// InstancePath, which must be one niwa derived, is where stray sessions are
// looked for. It refuses nothing and names no verb.
func observeWorker(rows []removalpass.ClaudeSessionRow, js jobStateRead, m workspace.SessionMapping) workerObservation {
	var obs workerObservation
	for _, x := range rows {
		if x.ID == m.Handle && x.SessionID != m.SessionID {
			obs.SharedShortID = true
			break
		}
	}
	obs.Row, obs.Listed = findSessionRow(rows, m.SessionID)
	obs.ShortIDMatches = obs.Listed && obs.Row.ID == m.Handle
	obs.LiveProcess = obs.Listed && obs.Row.Running()

	switch {
	case js.Err == nil:
		obs.JobStateKind = jobStateReadable
		obs.JobStopped = js.State.State == "stopped"
		obs.JobFailed = js.State.State == jobStateFailed
		obs.JobActivity = jobActivityFromState(js.State)
		obs.Activity = activityOf(obs.Row, obs.JobActivity)
		obs.EndedWorking = obs.Activity == activityIdle && obs.JobActivity.EndedWorking()
	case errors.Is(js.Err, fs.ErrNotExist):
		obs.JobStateKind = jobStateMissing
		obs.JobStateErr = js.Err
	default:
		obs.JobStateKind = jobStateUnreadable
		obs.JobStateErr = js.Err
	}

	obs.Strays = removalpass.SessionsRootedAtInstance(rows, m.InstancePath, m.SessionID)
	return obs
}

// activityOf is the one answer to what a session is doing, from its own
// listing row and its job state. Retask, review follow-ups, watch
// continuations and the wake pass all decide through it. row is the row listed
// under the session's full id, or the zero row when there is none.
//
// A pending question in the job state comes first, and a row Claude
// Code lists as waiting (on a person's answer) reads the same. The listing's
// own status counts on its own after that: a worker Claude Code reports busy
// is busy even when its job state reads idle, and a status other than busy or
// idle is reported as such. Only an empty or idle status leaves the answer to
// the job state's classifier.
//
// One job state the classifier reads as busy is idle here: state working with
// the turn otherwise over (EndedWorking), when the row itself reads idle and
// its process is running. Both have to say so. An empty status, a row with no
// pid and a pid with no process behind it each leave the session busy.
func activityOf(row removalpass.ClaudeSessionRow, act watch.JobActivity) workerActivity {
	status := row.Status
	if act.AwaitingInput || status == "waiting" {
		return activityAwaitingInput
	}
	switch {
	case status == "busy":
		return activityBusy
	case status != "" && status != "idle":
		return activityUnknownStatus
	}
	if act.EndedWorking() && status == "idle" && observeWorkerProcessFunc(row.PID).pid > 0 {
		return activityIdle
	}
	switch watch.ClassifySessionActivity(act) {
	case watch.ActivityDetachedIdle:
		return activityIdle
	case watch.ActivityAttached:
		return activityAttached
	case watch.ActivityBusy:
		return activityBusy
	}
	return activityUnrecognized
}

// sessionRows is a Claude Code listing read at most once, and only when a
// reader needs it, so a pass over many reviews runs one listing at most.
type sessionRows struct {
	ctx  context.Context
	root string // the workspace root, whose scratch the listing runs from
	read bool
	rows []removalpass.ClaudeSessionRow
}

func newSessionRows(ctx context.Context, root string) *sessionRows {
	return &sessionRows{ctx: ctx, root: root}
}

// row is sessionID's row, or the zero row when it isn't listed, the listing
// can't be read or s is nil.
func (s *sessionRows) row(sessionID string) removalpass.ClaudeSessionRow {
	if s == nil {
		return removalpass.ClaudeSessionRow{}
	}
	if !s.read {
		s.read = true
		cc := newClaudeCalls(s.root)
		defer cc.Close()
		if rows, err := removalpass.ListClaudeSessionsFunc(removalpass.WithClaudeCalls(s.ctx, cc)); err == nil {
			s.rows = rows
		}
	}
	row, _ := findSessionRow(s.rows, sessionID)
	return row
}

// reviewSessionIdle reports whether a review session is detached and idle. A
// job state the classifier reads that way needs no listing, as before. One
// that reads working with the turn over is settled by activityOf over the row
// rowOf returns; rowOf isn't called otherwise.
func reviewSessionIdle(act watch.JobActivity, rowOf func() removalpass.ClaudeSessionRow) bool {
	if watch.ClassifySessionActivity(act) == watch.ActivityDetachedIdle {
		return true
	}
	return act.EndedWorking() && activityOf(rowOf(), act) == activityIdle
}

// The outcomes of waiting for a stopped session's row to settle.
type waitResult int

const (
	waitSettled waitResult = iota
	waitGone
	waitTimedOut
)

// waitSessionStopped polls list until the row for sessionID, under shortID,
// shows no pid and no status (settled), is gone or listed under another short
// id (gone), or bound passes or ctx ends (timed out). A listing that fails is
// polled again. It sleeps poll between listings.
func waitSessionStopped(ctx context.Context, list func(context.Context) ([]removalpass.ClaudeSessionRow, error), sessionID, shortID string, bound, poll time.Duration) waitResult {
	deadline := time.Now().Add(bound)
	for {
		if rows, err := list(ctx); err == nil {
			row, ok := findSessionRow(rows, sessionID)
			if !ok || row.ID != shortID {
				return waitGone
			}
			if !row.Running() {
				return waitSettled
			}
		}
		if !time.Now().Before(deadline) || retaskSleep(ctx, poll) != nil {
			return waitTimedOut
		}
	}
}

// workerProcess is a worker's own process, as the listing showed it before a
// stop: its pid and its start time, so a pid the system hands to another
// process later doesn't read as the worker.
type workerProcess struct {
	pid   int
	start int64
}

// observeWorkerProcess records the process behind a listed pid. It must run
// before the stop: once stopped, the row no longer carries the pid. A pid of
// 0 or less records none, and so does a pid whose start time can't be read:
// on Linux and Darwin that means the process is already gone, and waiting on
// a bare pid could wait on whatever process takes it next.
func observeWorkerProcess(pid int) workerProcess {
	if pid <= 0 {
		return workerProcess{}
	}
	start, err := worktree.PIDStartTime(pid)
	if err != nil || start == 0 {
		return workerProcess{}
	}
	return workerProcess{pid: pid, start: start}
}

// observeWorkerProcessFunc is observeWorkerProcess as activityOf and retask's
// checks before the stop read it. Tests replace it, since a stub's pids have
// no process behind them.
var observeWorkerProcessFunc = observeWorkerProcess

// workerProcessAlive reports whether the process with pid, started at start,
// still runs. Tests replace it.
var workerProcessAlive = worktree.IsPIDAlive

// waitWorkerExited polls until the worker's own process has exited, or bound
// passes or ctx ends, and reports whether it exited. A worker with no
// recorded process counts as exited. The bound is its own, on top of the
// listing's and the job state's, so a retask can wait up to three bounds
// before it refuses settle-timeout.
//
// Claude Code drops a stopped session's pid from the listing, and its job
// state reads done or stopped, while the worker's process is still writing
// its exit hand-off (adopt.json, for a worker with background shells): seen
// taking close to 3 seconds on Claude Code 2.1.337. Its daemon counts the
// session as running until that process exits, and a wake before then starts
// a copy ("session ... is already running in the background").
func waitWorkerExited(ctx context.Context, p workerProcess, bound, poll time.Duration) bool {
	if p.pid <= 0 {
		return true
	}
	deadline := time.Now().Add(bound)
	for {
		if !workerProcessAlive(p.pid, p.start) {
			return true
		}
		if !time.Now().Before(deadline) || retaskSleep(ctx, poll) != nil {
			return false
		}
	}
}
