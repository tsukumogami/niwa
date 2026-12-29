package cli

import (
	"os"
	"slices"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionhold"
	"github.com/tsukumogami/niwa/internal/watch"
)

// Discard deletes twice: claude rm takes the session's job directory, and the
// destroy takes the instance. Right before each it waits for the processes of
// the session it stopped, asks the removal rule, and asks who has the session
// open (removalpass.SettleSession).

// sessionHookWait bounds how long discard waits for one review's processes,
// both times together. A variable so a test can shorten it.
var sessionHookWait = 10 * time.Second

// rerunDiscard ends the reason of a review kept for a process or an open
// session.
const rerunDiscard = "; then run discard again"

// openQuestion asks who has rec's session open. A review whose record holds no
// session id is asked about by its instance alone, and that record is then no
// reason to keep it.
func (d *discarder) openQuestion(rec watch.StagedRecord, records *removalpass.OpenRecords) removalpass.OpenQuestion {
	q := removalpass.OpenQuestion{
		Root: d.root, Instance: rec.InstancePath, JobsDir: defaultJobsDir(),
		Sessions: d.sessions, Now: time.Now(), Records: records,
	}
	if withoutSessionID(rec) {
		q.Unnamed = d.handle
	}
	return q
}

// learnSessions adds every id Claude Code's job entry gives the review's session
// to d.sessions. A session that was resumed runs under a second id, and claude rm
// deletes the entry that leads to it.
func (d *discarder) learnSessions(rec watch.StagedRecord, records *removalpass.OpenRecords) {
	if rec.SessionID == "" {
		return
	}
	for _, s := range records.KnownAs(removalpass.OpenSession{ID: rec.SessionID, ShortID: rec.ShortID}) {
		if !slices.Contains(d.sessions, s) {
			d.sessions = append(d.sessions, s)
		}
	}
}

// openNow is why the review is kept for a program that has its session open, or
// for not being able to tell. It is asked before anything of the review is
// changed, and again right before its records go when its instance was gone at
// the start (present is false), since nothing else asks then.
//
// A review whose instance is gone can pass although niwa can't tell, on the terms
// of goneReviewHold, and d.untold is then set. One with no session id can't:
// OpenHold already excuses the missing id, so what it can't tell is something
// else, which its reason names: a damaged record, or a session that another
// record gives for the instance.
func (d *discarder) openNow(rec watch.StagedRecord, present bool) removalpass.KeepWhy {
	records := removalpass.NewOpenRecords(d.root, defaultJobsDir())
	d.learnSessions(rec, records)
	d.untold = false
	why := removalpass.OpenHold(d.openQuestion(rec, records))
	if why.Answer == clidoc.AnswerCouldNotCheck && !present && !withoutSessionID(rec) {
		d.untold = true
		return d.goneReviewHold(rec)
	}
	if why.Reason != "" {
		why.Reason = programHoldText(why) + rerunDiscard
	}
	return why
}

// goneReviewHold is why the record of a review whose instance is gone stays,
// where niwa couldn't tell whether its session is open. Without Claude Code's
// process records nobody could ever clear such a record, so a person who asks
// for it may (removalpass.GoneReviewHold has the conditions).
func (d *discarder) goneReviewHold(rec watch.StagedRecord) removalpass.KeepWhy {
	q := d.openQuestion(rec, nil)
	q.Sessions = []removalpass.OpenSession{{ID: rec.SessionID, ShortID: rec.ShortID}}
	why, wake := removalpass.GoneReviewHold(q)
	if why.Reason == "" {
		return why
	}
	why.Reason = programHoldText(why)
	if wake {
		why.Reason += "; a person can resume the session so that its work goes on"
	}
	why.Reason += rerunDiscard
	return why
}

// noteWorker records the session's background worker before the stop, by its
// process id and start time. A worker that can't be read is no exception later.
func (d *discarder) noteWorker(pid int) {
	p, err := removal.NewProcessEnv(os.Getenv("PATH"), d.root).ReadProcess(d.ctx, pid)
	if err == nil && p.PID > 0 && !p.Start.IsZero() {
		d.worker = []removal.Process{{PID: p.PID, Start: p.Start}}
	}
}

// settle is the last question before a delete: of the job directory jobDir with
// the session, or of the instance when jobDir is empty. judge asks the removal
// rule once the wait is over. done ends the reason of a review kept for a process
// or an open session with what discard did to it before. open is true when the
// review is kept because a program has the session open, or may have.
//
// Only the time spent waiting comes off the limit, so a slow claude rm doesn't
// use up the second wait.
func (d *discarder) settle(rec watch.StagedRecord, jobDir, done string, judge func() removalpass.KeepWhy) (why removalpass.KeepWhy, open bool) {
	until := time.Now().Add(d.waitLeft)
	judged, ruled := false, false
	why = removalpass.SettleSession(d.ctx, removalpass.SettleQuestion{
		Open: d.openQuestion(rec, nil), JobDir: jobDir, Own: d.worker, Until: until,
		Judge: func() removalpass.KeepWhy {
			judged, d.waitLeft = true, max(0, time.Until(until))
			kept := judge()
			ruled = kept.Reason != ""
			return kept
		},
	})
	if why.Reason == "" || ruled {
		return why, false
	}
	// After the rule only the open question is left. Before it, a process keeps
	// the review, or the program that has the session open does.
	open = judged || strings.HasPrefix(why.Reason, sessionhold.ReasonOpenElsewhere+": ")
	if open {
		why.Reason = programHoldText(why)
	}
	why.Reason += rerunDiscard + done
	return why, open
}

// settleBeforeRm is settle before claude rm, over the instance and the session's
// job directory. stopped is whether discard itself stopped the session.
func (d *discarder) settleBeforeRm(rec watch.StagedRecord, stopped bool) removalpass.KeepWhy {
	d.learnSessions(rec, removalpass.NewOpenRecords(d.root, defaultJobsDir()))
	// A jobs root that can't be found gives no directory here, and keeps the
	// review in keptBeforeRemoval.
	jobDir, _ := removal.FindJobDir(defaultJobsDir(), rec.SessionID)
	done := ""
	if stopped {
		done = " (discard has already stopped its session)"
	}
	why, _ := d.settle(rec, jobDir, done, func() removalpass.KeepWhy { return d.keptBeforeRemoval(rec) })
	return why
}

// settleBeforeDestroy is settle before the instance goes. A kept instance loses
// its Claude trust grants, as a destroy would have withdrawn them: no session is
// left to need them, and it holds the pull request's content. One kept only for a
// program that has the session open keeps them, since that program works there.
func (d *discarder) settleBeforeDestroy(rec watch.StagedRecord) removalpass.KeepWhy {
	const gone = "its session is gone"
	why, open := d.settle(rec, "", " ("+gone+"; its instance and record stay)", func() removalpass.KeepWhy {
		kept := d.keptAfterSession(rec)
		if kept.Reason != "" {
			kept.Reason = gone + ", but the removal rule kept its instance, so its record stays: " + kept.Reason
		}
		return kept
	})
	if why.Reason != "" && !open {
		withdrawKeptReviewTrust(rec.InstancePath)
	}
	return why
}
