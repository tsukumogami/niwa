package cli

import (
	"context"
	"fmt"
	"slices"

	"github.com/tsukumogami/niwa/internal/removalpass"
)

// sessionOpenElsewhere reports whether a program other than Claude Code's own
// background job has the session sessionID open: the listing has a row for it
// with a running process that isn't the job shortID. Claude Code lists such a
// session twice, the job's row with no process and the other program's own, in
// no promised order, and answers a wake of it by starting a copy.
//
// A session whose own job is running isn't open elsewhere: that job may well
// be the process the other row shows. A caller that stops the job asks again
// after the stop. One running row alone, under another short id, isn't either:
// the mapped short id may be out of date. Each caller refuses that row itself,
// except discard once its stop took the job off the listing, where the
// instance's own removal checks decide. One running row alone with no short id
// is open elsewhere, since a job always has one.
func sessionOpenElsewhere(rows []removalpass.ClaudeSessionRow, sessionID, shortID string) bool {
	if sessionID == "" {
		return false
	}
	other, stopped := false, false
	for _, r := range rows {
		switch {
		case r.SessionID != sessionID:
		case !r.Running():
			stopped = true
		case shortID != "" && r.ID == shortID:
			return false
		default:
			other = true
			stopped = stopped || r.ID == ""
		}
	}
	return other && stopped
}

// runsBesideJob reports whether the session sessionID has a running row that
// isn't the job shortID's. While the job runs too, the listing doesn't say
// whether that row is another program or the job's own process.
func runsBesideJob(rows []removalpass.ClaudeSessionRow, sessionID, shortID string) bool {
	return slices.ContainsFunc(rows, func(r removalpass.ClaudeSessionRow) bool {
		return r.SessionID == sessionID && r.Running() && r.ID != shortID
	})
}

// jobListed reports whether the listing has the job shortID's own row for the
// session sessionID, running or not.
func jobListed(rows []removalpass.ClaudeSessionRow, sessionID, shortID string) bool {
	return slices.ContainsFunc(rows, func(r removalpass.ClaudeSessionRow) bool {
		return r.SessionID == sessionID && r.ID == shortID
	})
}

// openElsewhereReason is why a session open elsewhere is left alone, and what
// frees it. It names no program: the listing doesn't say which one it is.
func openElsewhereReason(sessionID string) string {
	return fmt.Sprintf("another program has session %s open, and waking it would start a copy beside it; closing the session in that program frees it", sessionID)
}

// listJobRow is the listing with, for the session sessionID, only the row of
// its job shortID when that is listed. A wait for the job to stop reads one
// row for the session, and another program's row could come first.
func listJobRow(sessionID, shortID string) func(context.Context) ([]removalpass.ClaudeSessionRow, error) {
	return func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		rows, err := removalpass.ListClaudeSessionsFunc(ctx)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if r.SessionID == sessionID && r.ID == shortID {
				return []removalpass.ClaudeSessionRow{r}, nil
			}
		}
		return rows, nil
	}
}

// refuseBesideJob refuses a worker runsBesideJob found, before any stop.
func (r *retaskRun) refuseBesideJob() (retaskResult, error) {
	return r.refuse(retaskOpenElsewhere, "%s. niwa didn't stop the session's background job", openElsewhereReason(r.v.running()))
}

// refuseOpenElsewhere refuses a worker another program has open. After a stop
// it says so, so nobody takes the refusal for nothing having happened.
func (r *retaskRun) refuseOpenElsewhere(rows []removalpass.ClaudeSessionRow) (retaskResult, error) {
	id := r.v.running()
	if !sessionOpenElsewhere(rows, id, r.v.ShortID) {
		return r.res, nil
	}
	reason := openElsewhereReason(id)
	if r.res.Stopped {
		reason += ". niwa had already stopped the session's background job, and the session is still open in the other program" + r.stoppedSuffix()
	}
	return r.refuse(retaskOpenElsewhere, "%s", reason)
}
