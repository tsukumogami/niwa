package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/wake"
)

// The wake pass's alerts. After every wake of a pass has been delivered,
// outside every instance lock and only while the pass holds the pass lock,
// the pass reads each candidate's wake record and sends the alerts the
// records make due: a running-overdue hold, a wake-limit hold, and a wait
// spent outcome-lost; for a niwa watch review also a wait spent
// wait-cleared-unsent or wait-clear-unknown, a koto-unreadable hold past six
// minutes, and an answer note in its staged record (own-words or
// answer-mismatch). The hooks write nothing for an alert; the records they
// wrote are what makes one due, so a lost wake, which the hooks spend once,
// is still sent on a later pass, or once a route is set.
//
// Each alert goes out once per session, kind and key, and is never repeated
// or cleared. The key is the wait id, or for the wake limit the time the
// count began, so one alert covers a run of ten wakes until a person's turn
// starts the count again. The marks of what was sent are the wake's own,
// under ~/.niwa/wake/alerts/, never the session watcher's alert store.

// Seams a test can replace: the send, shared with the session watcher and
// niwa observe alert test; the host the alerts name; and the send budgets.
var (
	wakeAlertSend    = observerSend
	wakeAlertHost    = func() string { h, _ := os.Hostname(); return h }
	wakeAlertBudget  = observe.AlertSendBudget
	wakeAlertSendMax = observe.AlertSendMax
)

// wakeAlertDue is one alert a record makes due, with the marks it is kept in
// and how many tries were already made for its key.
type wakeAlertDue struct {
	c      wakeCandidate
	kind   string
	key    string
	waitID string
	marks  wake.AlertMarks
	tries  int
	// handle is a niwa watch review's staged handle, which its alerts' follow-up
	// command names; empty for any other session.
	handle string
}

// wakeAlertNow is the clock the koto-unreadable alert is judged by, a seam a
// test can move.
var wakeAlertNow = time.Now

// wakeAlertFor is the alert rec makes due, if any: its kind and key. A
// review's answer note makes its own alert due (wakeAlertsDue), never its
// held record, so one answer raises one alert.
func wakeAlertFor(rec wake.Record) (kind, key string, ok bool) {
	switch {
	case rec.State == wake.StateHeld && rec.Reason == wakeReasonRunningOverdue:
		return observe.WakeAlertRunningOverdue, rec.WaitID, true
	case rec.State == wake.StateHeld && rec.Reason == wakeReasonKeptUpOverdue:
		return observe.WakeAlertKeptUpOverdue, rec.WaitID, true
	case rec.State == wake.StateHeld && rec.Reason == wakeReasonAttachedOverdue && rec.HeldSince != nil:
		// Keyed by the hold's start, so each hold alerts once and a later
		// hold for the same wait is a new one.
		return observe.WakeAlertAttachedOverdue, rec.HeldSince.UTC().Format(time.RFC3339), true
	case rec.State == wake.StateHeld && rec.Reason == wakeReasonAttachUnknownOverdue && rec.HeldSince != nil:
		return observe.WakeAlertAttachUnknownOverdue, rec.HeldSince.UTC().Format(time.RFC3339), true
	case rec.State == wake.StateHeld && rec.Reason == wakeReasonWakeLimit && rec.WakesSince != nil:
		return observe.WakeAlertWakeLimit, rec.WakesSince.UTC().Format(time.RFC3339), true
	case rec.State == wake.StateSpent && rec.Reason == wakeReasonOutcomeLost:
		return observe.WakeAlertOutcomeLost, rec.WaitID, true
	case rec.State == wake.StateSpent && rec.Reason == wakeReasonWaitClearedUnsent:
		return observe.WakeAlertWaitClearedUnsent, rec.WaitID, true
	case rec.State == wake.StateSpent && rec.Reason == wakeReasonWaitClearUnknown:
		return observe.WakeAlertWaitClearUnknown, rec.WaitID, true
	case rec.State == wake.StateHeld && rec.Reason == wakeReasonKotoUnreadable && rec.HeldSince != nil &&
		wakeAlertNow().Sub(*rec.HeldSince) >= wakeRunningOverdue:
		// The usual overdue alert's six minutes, with koto's reason.
		return observe.WakeAlertKotoUnreadable, rec.WaitID, true
	case rec.StoppedLive && rec.BlockFailed && (rec.State == wake.StateSentUnconfirmed || rec.State == wake.StateHeld && rec.Reason == wakeReasonTurnUnconfirmed):
		return observe.WakeAlertBlockUnwritten, rec.WaitID, true
	case rec.StoppedLive && rec.State == wake.StateSentUnconfirmed && rec.Reason == retaskDirNotTrusted:
		return observe.WakeAlertTurnSaved, rec.WaitID, true
	case rec.StoppedLive && (rec.State == wake.StateSentUnconfirmed || rec.State == wake.StateHeld && rec.Reason == wakeReasonTurnUnconfirmed):
		return observe.WakeAlertTurnUnconfirmed, rec.WaitID, true
	case rec.State == wake.StateHeld && rec.Reason == wakeReasonTranscriptDirGone:
		return observe.WakeAlertTranscriptDirGone, rec.WaitID, true
	case rec.State == wake.StateHeld && rec.Reason == wakeReasonHooksMissing:
		return observe.WakeAlertHooksMissing, rec.WaitID, true
	case rec.State == wake.StateHeld && rec.Reason == wakeReasonDirNotTrusted:
		return observe.WakeAlertDirNotTrusted, rec.WaitID, true
	}
	return "", "", false
}

// wakeAlertText is the alert of kind for sessionID's wait, naming handle in a
// review's follow-up command.
func wakeAlertText(kind, sessionID, waitID, handle, host string) (observe.Alert, bool) {
	if a, ok := observe.WakeAlert(kind, sessionID, waitID, host); ok {
		return a, true
	}
	return observe.WakeReviewAlert(kind, sessionID, waitID, handle, host)
}

// wakeAlertSwitchOffKinds are the alerts that go out with the wake switch
// off. Each reports something that has already happened and that a person
// must act on whatever the switch says now: a lost wake was claimed while the
// switch was on, a session stopped live was stopped while it was on, a
// review's wait was ended with no turn sent or niwa can't tell whether it
// was, and a person's answer didn't reach a review.
var wakeAlertSwitchOffKinds = []string{
	observe.WakeAlertOutcomeLost,
	observe.WakeAlertTurnUnconfirmed,
	observe.WakeAlertTurnSaved,
	observe.WakeAlertBlockUnwritten,
	observe.WakeAlertWaitClearedUnsent,
	observe.WakeAlertWaitClearUnknown,
	observe.WakeAlertOwnWords,
	observe.WakeAlertAnswerMismatch,
}

// wakeAlertNeedsSwitch reports whether an alert of kind goes out only while
// the wake switch is on: every kind not in wakeAlertSwitchOffKinds. The
// overdue, wake-limit, held and koto-unreadable alerts tell a person a wake
// is waiting on them, which means nothing on a host where nobody turned the
// wake pass on, and a kind added later stays quiet with the switch off until
// someone places it.
func wakeAlertNeedsSwitch(kind string) bool {
	for _, k := range wakeAlertSwitchOffKinds {
		if k == kind {
			return false
		}
	}
	return true
}

// wakeSwitchOn reports whether the wake switch reads on, strictly.
func wakeSwitchOn(home string) bool {
	_, err := wake.ReadSwitch(home)
	return err == nil
}

// wakeAlertKey is one alert a candidate makes due, before its marks are read.
type wakeAlertKey struct{ kind, key, waitID string }

// wakeAlertsDue are the alerts the candidates' records make due that their
// marks don't show sent or failed, in the candidates' order. With the switch
// off only the alerts wakeAlertNeedsSwitch lets through are due. The records
// are read without a lock: each is replaced whole by a rename. A niwa watch
// review's staged answer note makes its own alert due at once, keyed by its
// wait. A candidate whose marks can't be read is skipped, said on errOut when
// it isn't nil, since niwa can't tell whether its alert was sent.
func wakeAlertsDue(home string, cands []wakeCandidate, errOut io.Writer) []wakeAlertDue {
	var due []wakeAlertDue
	on := wakeSwitchOn(home)
	for _, c := range cands {
		var found []wakeAlertKey
		rec, err := wake.ReadRecord(home, c.SessionID)
		if err == nil {
			if kind, key, ok := wakeAlertFor(rec); ok && (on || !wakeAlertNeedsSwitch(kind)) {
				found = append(found, wakeAlertKey{kind, key, rec.WaitID})
			}
		}
		handle := ""
		if c.Review {
			if v, err := wakeResolveReview(c.Root, c.SessionID, c.Instance); err == nil && v.Staged != nil {
				handle = v.Staged.Handle
				if n := v.Staged.AnswerNote; n != nil && wake.ValidWaitID(n.WaitID) && (on || !wakeAlertNeedsSwitch(n.Cause)) {
					found = append(found, wakeAlertKey{n.Cause, n.WaitID, n.WaitID})
				}
			}
		}
		if len(found) == 0 {
			continue
		}
		marks, err := readAlertMarks(home, c.SessionID)
		if err != nil {
			if errOut != nil {
				fmt.Fprintf(errOut, "niwa wake: no %s alert is sent for session %s: its alert marks can't be read: %s\n", found[0].kind, c.SessionID, safeText(err.Error()))
			}
			continue
		}
		for _, f := range found {
			d := wakeAlertDue{c: c, kind: f.kind, key: f.key, waitID: f.waitID, marks: marks, handle: handle}
			if m, ok := marks.Marks[f.kind]; ok && m.Key == f.key {
				if m.State != wake.AlertRetry {
					continue
				}
				d.tries = m.Tries
			}
			due = append(due, d)
		}
	}
	return due
}

// readAlertMarks is sessionID's alert marks, empty ones when it has none.
func readAlertMarks(home, sessionID string) (wake.AlertMarks, error) {
	m, err := wake.ReadAlertMarks(home, sessionID)
	if errors.Is(err, os.ErrNotExist) {
		return wake.AlertMarks{SessionID: sessionID, Marks: map[string]wake.AlertMark{}}, nil
	}
	return m, err
}

// sendWakeAlerts sends the due alerts, one at a time, each within
// wakeAlertSendMax and all within wakeAlertBudget: once the budget is spent
// no more are started, and the rest wait for the next pass. With no route
// set nothing is sent or marked. Each try is marked and logged as one
// alerted line naming the kind, the wait and the outcome: sent, or the fault
// word, never the route's URL or token.
func sendWakeAlerts(ctx context.Context, home string, lock wake.PassLock, cands []wakeCandidate, errOut io.Writer) {
	due := wakeAlertsDue(home, cands, errOut)
	if len(due) == 0 || !observe.AlertRouteConfigured(home) {
		return
	}
	host := wakeAlertHost()
	ctx, cancel := context.WithTimeout(ctx, wakeAlertBudget)
	defer cancel()
	send := wakeAlertSend(home)
	for _, d := range due {
		if ctx.Err() != nil {
			break
		}
		a, ok := wakeAlertText(d.kind, d.c.SessionID, d.waitID, d.handle, host)
		if !ok {
			// Never silent: the alert is what reaches a person about a lost
			// wake. TestWakeAlertEveryDueKindHasText keeps this unreached.
			fmt.Fprintf(errOut, "niwa wake: no %s alert is sent for session %s: niwa has no alert text for that kind\n", d.kind, d.c.SessionID)
			continue
		}
		sendCtx, cancelSend := context.WithTimeout(ctx, wakeAlertSendMax)
		fault := send(sendCtx, a)
		cancelSend()
		now := time.Now().UTC()
		mark := wakeAlertMark(d, fault, now)
		d.marks.SessionID = d.c.SessionID
		d.marks.Marks[d.kind] = mark
		if err := wake.WriteAlertMarks(home, lock, d.marks); err != nil {
			fmt.Fprintf(errOut, "niwa wake: the %s alert mark of session %s couldn't be written: %s\n", d.kind, d.c.SessionID, safeText(err.Error()))
		}
		outcome := wake.AlertSent
		if fault != observe.FaultNone {
			outcome = string(fault)
		}
		logWake(home, wake.Entry{At: now, Event: wake.EventAlerted, WaitID: d.waitID, SessionID: d.c.SessionID, Workspace: d.c.Root, Reason: d.kind, Outcome: outcome})
	}
}

// wakeAlertMark is the mark one try of d leaves: sent when the route took
// it; retry, with the fault, when it ended unreachable or timed out with
// tries left; failed, with the fault, once the tries are used up or on any
// other fault, after which no pass tries it again.
func wakeAlertMark(d wakeAlertDue, fault observe.Fault, now time.Time) wake.AlertMark {
	m := wake.AlertMark{Key: d.key, Tries: d.tries + 1, At: now}
	switch {
	case fault == observe.FaultNone:
		m.State = wake.AlertSent
	case (fault == observe.FaultUnreachable || fault == observe.FaultTimedOut) && m.Tries < wake.AlertTries:
		m.State, m.Fault = wake.AlertRetry, string(fault)
	default:
		m.State, m.Fault = wake.AlertFailed, string(fault)
	}
	return m
}

// wakeAlertStatus is what niwa wake status says of the alert rec makes due,
// as the end of its line: whether it was sent, failed and with which fault,
// is to be tried again, or wasn't sent because the switch is off or no route
// is set. Empty for a record that makes no alert due.
func wakeAlertStatus(home, sessionID string, rec wake.Record) string {
	kind, key, ok := wakeAlertFor(rec)
	if !ok {
		return ""
	}
	marks, err := readAlertMarks(home, sessionID)
	if err != nil {
		return "; niwa can't tell whether the alert was sent: its alert marks can't be read"
	}
	if m, ok := marks.Marks[kind]; ok && m.Key == key {
		switch m.State {
		case wake.AlertSent:
			return "; alert sent at " + m.At.UTC().Format(time.RFC3339)
		case wake.AlertFailed:
			return "; alert failed (" + safeText(m.Fault) + "), and isn't tried again"
		case wake.AlertRetry:
			return fmt.Sprintf("; alert to be tried again (%d of %d tries, %s)", m.Tries, wake.AlertTries, safeText(m.Fault))
		}
	}
	if wakeAlertNeedsSwitch(kind) && !wakeSwitchOn(home) {
		return "; no alert sent: the wake pass is off on this host"
	}
	if !observe.AlertRouteConfigured(home) {
		return "; no alert sent: no alert route is set"
	}
	return "; alert not sent yet: the next pass sends it"
}
