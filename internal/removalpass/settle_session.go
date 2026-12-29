package removalpass

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionhold"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// SettleWait is how long SettleSession waits when its caller sets no limit.
const SettleWait = 10 * time.Second

// settleWait is SettleWait, and settlePoll how often SettleSession looks.
// Variables so a test can shorten them.
var (
	settleWait = SettleWait
	settlePoll = 250 * time.Millisecond
)

// SessionOwnsProcessFunc is removal.SessionOwnsProcess. Tests replace it.
var SessionOwnsProcessFunc = removal.SessionOwnsProcess

// SettleQuestion is what SettleSession is asked about: a session that was
// stopped, and what is about to be deleted with it.
type SettleQuestion struct {
	// Open is the question asked last. Its Instance is one of the two folders
	// looked at, and its Sessions are those whose processes are waited for. The
	// records are always read anew, so Records and Now are ignored.
	Open OpenQuestion
	// JobDir is the session's job directory, empty when the caller doesn't
	// delete it.
	JobDir string
	// Own are processes the caller knows to be the session's, such as its
	// background worker, recorded before the stop. One counts only with both its
	// process id and its start time.
	Own []removal.Process
	// Judge, if set, is asked once the wait is over and before Open. Its reason
	// to keep is returned as it is.
	Judge func() KeepWhy
	// Until ends the wait, so that several calls can share one limit. Zero is
	// SettleWait from now. Once it is past, the call looks once without waiting.
	Until time.Time
}

// SettleSession is the last question before a stopped session's folders are
// deleted: why to keep them, or an empty reason to go on. In order, it
//
//   - waits for the session's own processes to leave the instance and the job
//     directory,
//   - asks Judge, so what they wrote meanwhile is judged too,
//   - asks who has the session open (OpenHold).
//
// A process that isn't known to be the session's own keeps the folders without
// a wait. In the instance it counts by its working directory, as in the removal
// rule, and one of the session's own by its open files too. In the job directory
// each counts by both, and the registered helpers of the instance are left out,
// as in the check before claude rm. A terminal attached to the session is waited
// for like a process of its own.
//
// open is true when the folders are kept because a program has the session open,
// or may have. When a process keeps them, only a program found to have the
// session open counts: the reason is then that program's, and otherwise the
// process's, with open false.
//
// The session's own open files count because deleting a file under a process that
// is still writing it loses what it writes. Another process's don't, as in the
// rule.
//
// It stops nothing. An ended ctx, or processes that can't be listed, answer
// that niwa couldn't check. A registered helper that works in the instance keeps
// the folders like any process that isn't known to be the session's, and Judge
// isn't asked then, so this isn't for a removal that goes on past one.
//
// Two things it doesn't say, so a caller that needs them asks for itself, in
// Judge for example: whether a background worker of the session runs outside the
// two folders, and what the system doesn't let niwa see, such as where another
// user's process works on Linux.
func SettleSession(ctx context.Context, q SettleQuestion) (why KeepWhy, open bool) {
	q.Open.Records, q.Open.Now = nil, time.Now()
	if why := waitForSession(ctx, q); why.Reason != "" {
		if held := OpenHold(q.Open); strings.HasPrefix(held.Reason, sessionhold.ReasonOpenElsewhere+": ") {
			return held, true
		}
		return why, false
	}
	if q.Judge != nil {
		if why := q.Judge(); why.Reason != "" {
			return why, false
		}
	}
	if err := ctx.Err(); err != nil {
		return settleCutShort(err), false
	}
	q.Open.Records, q.Open.Now = nil, time.Now()
	why = OpenHold(q.Open)
	return why, why.Reason != ""
}

func settleCutShort(err error) KeepWhy {
	return FailedWhy("the look for processes of its session was cut short: " + err.Error())
}

func waitForSession(ctx context.Context, q SettleQuestion) KeepWhy {
	start := time.Now()
	until := q.Until
	if until.IsZero() {
		until = start.Add(settleWait)
	}
	env := removal.NewProcessEnv(os.Getenv("PATH"), q.Open.Root)
	helpers := q.helpers()
	again := true
	for {
		l := ListProcessesFunc(ctx, env)
		if err := ctx.Err(); err != nil {
			return settleCutShort(err)
		}
		if l == nil || l.Err != nil {
			reason := "the running processes could not be listed, so whether one still uses it is unknown"
			if l != nil {
				reason += ": " + removal.ScrubEvidence(l.Err.Error(), 400)
			}
			return FailedWhy(reason)
		}
		own, gone, foreign := q.using(l, helpers)
		if foreign != "" {
			return HeldWhy(foreign)
		}
		left := time.Until(until)
		if len(own) > 0 {
			again = true
		}
		switch {
		case len(own) == 0 && gone && again:
			// A process that runs can read as gone while it starts another
			// program, so one that is still listed gets a second look.
			again, left = false, max(left, time.Millisecond)
		case len(own) == 0:
			return KeepWhy{}
		case left <= 0:
			return HeldWhy(own[0].outlasted(time.Since(start)))
		}
		select {
		case <-ctx.Done():
			return settleCutShort(ctx.Err())
		case <-time.After(min(left, settlePoll)):
		}
	}
}

// helpers are the registered helpers the check before claude rm leaves out
// (ClaudeCalls.helpers), or none when no job directory is asked about.
func (q SettleQuestion) helpers() []removal.PidRecord {
	if q.JobDir == "" {
		return nil
	}
	var all []removal.PidRecord
	for _, s := range q.Open.Sessions {
		all = append(all, (&ClaudeCalls{Root: q.Open.Root}).helpers(s.ID)...)
	}
	return all
}

// settling is a process that is waited for.
type settling struct {
	pid   int
	where string
	// attached is a terminal that shows the session.
	attached bool
}

func (s settling) outlasted(waited time.Duration) string {
	who, step := "a process of its own session", "wait for it to end, or end it"
	if s.attached {
		who, step = "a terminal attached to its session", "close the terminal"
	}
	after := ""
	if waited >= time.Second {
		after = fmt.Sprintf(" after %d seconds", int(waited.Seconds()))
	}
	return fmt.Sprintf("process %d, %s, still uses %s%s: %s", s.pid, who, s.where, after, step)
}

// using sorts the processes of l that use q's folders: own are the ones to wait
// for, and foreign is the reason to keep for the first that isn't known to be
// the session's. One that has exited since it was listed is neither, and sets
// gone.
func (q SettleQuestion) using(l *removal.Listing, helpers []removal.PidRecord) (own []settling, gone bool, foreign string) {
	seen, works := map[int]bool{}, map[int]bool{}
	look := func(p removal.Process, dir, name string, keeps bool) {
		if seen[p.PID] || foreign != "" {
			return
		}
		s := settling{pid: p.PID, where: placeIn(dir, name, p.Cwd)}
		o, why := SessionOwnsProcessFunc(p, q.sessionIDs())
		switch {
		case o == removal.OwnedBySession || q.recordedOwn(p):
		case o == removal.ProcessGone:
			gone = true
			return
		case q.attached(p.PID):
			s.attached = true
		case keeps:
			does := "uses"
			if works[p.PID] {
				does = "works in"
			}
			foreign = fmt.Sprintf("process %d %s %s and isn't known to be its session's (%s): wait for it to end, or end it",
				p.PID, does, s.where, removal.ScrubEvidence(why, 200))
			return
		default:
			return
		}
		seen[p.PID], own = true, append(own, s)
	}
	if dir := q.Open.Instance; dir != "" {
		for _, p := range l.CwdWithin(dir) {
			works[p.PID] = true
		}
		for _, p := range l.Within(dir) {
			look(p, dir, "the instance", works[p.PID])
		}
	}
	if q.JobDir != "" {
		for _, p := range l.CwdWithin(q.JobDir) {
			works[p.PID] = true
		}
		for _, p := range l.WithoutHelpers(helpers).Within(q.JobDir) {
			look(p, q.JobDir, "its session's job directory", true)
		}
	}
	return own, gone, foreign
}

// recordedOwn reports whether p is one of q.Own.
func (q SettleQuestion) recordedOwn(p removal.Process) bool {
	return slices.ContainsFunc(q.Own, func(o removal.Process) bool {
		return o.PID > 0 && o.PID == p.PID && !o.Start.IsZero() && o.Start.Equal(p.Start)
	})
}

func (q SettleQuestion) sessionIDs() []string {
	var ids []string
	for _, s := range q.Open.Sessions {
		if workspace.ValidSessionID(s.ID) {
			ids = append(ids, s.ID)
		}
	}
	return ids
}

func (q SettleQuestion) attached(pid int) bool {
	return slices.ContainsFunc(q.Open.Sessions, func(s OpenSession) bool { return removal.AttachedTo(pid, s.ShortID) })
}

// placeIn is where in dir, which a message calls name, a process works. One that
// only holds a file open there gets the name alone.
func placeIn(dir, name, cwd string) string {
	for _, base := range []string{dir, workspace.CanonicalPath(dir)} {
		rel, err := filepath.Rel(base, cwd)
		if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, "../") {
			return removal.ScrubEvidence(rel, 200) + " of " + name
		}
	}
	return name
}
