package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strconv"
	"time"

	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/shellword"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The hold check. A session that can't move until a person answers records a
// hold with niwa wait set, and retask leaves it alone: it refuses with
// held-for-person before it stops anything, and once more after a stop
// settles, since the session can set a hold between the two. A hold record
// that is there but can't be read refuses the same way, because waking a
// session that asked not to be woken is the one thing a retask can't undo.

// holdClear is the sentence that names both ways to lift a hold: the session's
// own, and a person's from outside any session.
func holdClear(sessionID, shortID string) string {
	return fmt.Sprintf("The session lifts it with niwa wait clear; a person answers it in the session itself (short id %s), or lifts it with niwa wait clear --session %s", shortID, sessionID)
}

// holdAge is how long ago a hold was set, as a short phrase. A time in the
// future reads as zero.
func holdAge(setAt, now time.Time) string {
	d := now.Sub(setAt)
	if d < 0 {
		d = 0
	}
	unit := func(n int64, name string) string {
		if n == 1 {
			return fmt.Sprintf("1 %s", name)
		}
		return fmt.Sprintf("%d %ss", n, name)
	}
	switch {
	case d < time.Minute:
		return unit(int64(d/time.Second), "second")
	case d < time.Hour:
		return unit(int64(d/time.Minute), "minute")
	case d < 48*time.Hour:
		return unit(int64(d/time.Hour), "hour")
	default:
		return unit(int64(d/(24*time.Hour)), "day")
	}
}

// holdVerdict is a caller's AdmitHeld verdict on a session that set a
// readable hold: admit it, or refuse it with a reason word ("" for a plain
// held-for-person).
type holdVerdict struct {
	Admit  bool
	Reason string
}

// openCalls is the calls a held session leaves open for AdmitHeld: those its
// transcript leaves open now, and those the read before the stop found (none
// yet at the first check).
func (r *retaskRun) openCalls() ([]sources.PendingCall, error) {
	now, err := readPendingCallsFunc(r.transcript)
	if err != nil {
		return nil, err
	}
	return append(now, r.pending...), nil
}

// admitNoQuestion is the AdmitHeld verdict for a held session on a permission
// prompt where nothing tells which question blocks: admit it when no open call
// puts a question to a person, since the hold is for a question and a
// permission prompt beside it can be declined. Open calls that can't be read
// are not admitted, since a question may be among them.
func admitNoQuestion(open []sources.PendingCall, readErr error) holdVerdict {
	if readErr != nil {
		return holdVerdict{}
	}
	for _, c := range open {
		if isPersonPromptTool(c.Name) {
			return holdVerdict{}
		}
	}
	return holdVerdict{Admit: true}
}

// checkHold refuses held-for-person when the session has a hold, and
// hold-unreadable when it has a hold record that can't be read. after is true
// for the check that follows the stop, whose refusal says the session was
// stopped and is left stopped. A caller that sets AdmitHeld passes a readable
// hold its verdict admits.
func (r *retaskRun) checkHold(after bool) (retaskResult, error) {
	// A session sets its hold under the id it runs under, which for a
	// session its agent resumed under a new id isn't the recorded one, so
	// the holds under both are read, and either one refuses unless it is
	// admitted on its own.
	ids := []string{r.v.SessionID}
	if r.v.running() != r.v.SessionID {
		ids = append(ids, r.v.running())
	}
	for _, id := range ids {
		if res, err := r.checkHoldUnder(id, after); err != nil {
			return res, err
		}
	}
	return r.res, nil
}

// checkHoldUnder is checkHold for the hold recorded under holdID.
func (r *retaskRun) checkHoldUnder(holdID string, after bool) (retaskResult, error) {
	v := r.v
	hold, err := sessionlist.ReadHoldFunc(v.Root, holdID)
	if err != nil && errors.Is(err, fs.ErrNotExist) {
		return r.res, nil
	}
	left := ""
	if after {
		left = fmt.Sprintf("; retask stopped the session and left it stopped, and niwa retask %s <prompt> wakes it once the hold is lifted", shellword.Token(r.target))
	}
	if err != nil {
		path := filepath.Join(workspace.HoldDir(v.Root), holdID+".json")
		r.res.State, r.res.Reason = retaskHoldUnreadable, retaskHoldUnreadable
		return r.res, &workerRefusal{
			Verb:   verbRetask,
			Target: r.target,
			State:  retaskHoldUnreadable,
			Detail: fmt.Sprintf("the session's hold record %s can't be read (%v), so retask can't tell whether it asked not to be woken. %s%s.",
				path, err, holdClear(holdID, v.ShortID), left),
			DocDetail: "the session's hold record can't be read, so retask can't tell whether it asked not to be woken",
		}
	}
	// The reason is session-written text. It passed the hold's own check when
	// it was read, and it is quoted as data all the same: escaped, in quotes,
	// and cut.
	reason := strconv.Quote(removalpass.SanitizeRemovalGateText(hold.Reason, workspace.MaxHoldReasonBytes))
	setAt := hold.SetAt.UTC().Format(time.RFC3339)
	if r.c.AdmitHeld != nil {
		verdict := r.c.AdmitHeld(r.openCalls())
		if verdict.Admit {
			return r.res, nil
		}
		r.res.Reason = verdict.Reason
		if verdict.Reason == retaskHoldUnreadable {
			return r.refuse(retaskHoldUnreadable, "the session set a hold at %s (%s ago): %s, and what its dialog asks couldn't be read, so retask can't tell whether the hold is for it. %s%s.",
				setAt, holdAge(hold.SetAt, time.Now()), reason, holdClear(holdID, v.ShortID), left)
		}
	}
	return r.refuse(retaskHeldForPerson, "the session set a hold at %s (%s ago): %s. %s%s.",
		setAt, holdAge(hold.SetAt, time.Now()), reason, holdClear(holdID, v.ShortID), left)
}
