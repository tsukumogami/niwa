package cli

import (
	"errors"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// retaskNoticeDelivered is the core's refusal for an authority-change wake
// whose notice is no longer pending: another wake delivered it first. It is
// internal to niwa authority change, which reports it as "notice delivered",
// so it is not among the published state words (retaskStateWords) and never
// reaches a document.
const retaskNoticeDelivered = "notice-already-delivered"

// errNothingPending ends takeNotice's change function with nothing written.
var errNothingPending = errors.New("no authority change notice is pending")

// rewriteAuthorityRecordFunc is the rewrite the notice step runs, a variable
// so a test can fail it.
var rewriteAuthorityRecordFunc = workspace.RewriteAuthorityRecord

// noticeDispatchID is the dispatch whose record the wake reads a pending
// notice from: the launch record's. A watch review has no launch record and
// no root copy, so it never carries a notice.
func (r *retaskRun) noticeDispatchID() string {
	if r.v.Record == nil || !authority.ValidDispatchID(r.v.Record.DispatchID) {
		return ""
	}
	return r.v.Record.DispatchID
}

// noticePending reports whether the worker's record holds a change it hasn't
// been told of, read from the root copy without the record's lock. niwa
// authority change's wake checks it before anything is stopped, so a notice
// another wake already delivered stops nothing.
func (r *retaskRun) noticePending() bool {
	id := r.noticeDispatchID()
	if id == "" {
		return false
	}
	rec, found, err := workspace.ReadAuthorityCopy(r.v.Root, id)
	return err == nil && found && authority.Pending(rec) > 0
}

// takeNotice is the core's notice step: under the record's lock (taken
// inside the instance lock the core holds, the one lock order every writer
// uses), it composes the notice of every change the worker hasn't been told
// of and advances change.noticed past them in both copies of the record. The
// notice is "" when nothing is pending, when the record can't be read or
// rewritten (err says why; the notice then stays pending for a later wake),
// or when the notice and the caller's prompt together wouldn't fit one
// argument (maxLen), which leaves it pending too.
//
// undo puts noticed back where it was, and is nil when nothing was taken. It
// only moves noticed back if no other writer moved it since, so a rollback
// never hides a change made after the advance.
func (r *retaskRun) takeNotice(maxLen int) (notice string, undo func(), err error) {
	id := r.noticeDispatchID()
	if id == "" {
		return "", nil, nil
	}
	prev, advanced := 0, 0
	// The notice names what the session holds now as the live resolver
	// reads it, so an authority a role grants is named after a removal has
	// taken role sources off the record's top level. A policy that can't be
	// read leaves the notice to the record's own grant. It is loaded only
	// once a notice is known to be pending, so a plain retask reads no
	// config.
	err = rewriteAuthorityRecordFunc(r.v.Root, r.v.InstancePath, id, func(rec *authority.Record) error {
		if authority.Pending(*rec) == 0 {
			return errNothingPending
		}
		now := authority.HeldAuthorities(rec.Grant)
		if policy, _, perr := loadAuthorityPolicy(r.v.Root); perr == nil {
			now = authority.HeldAuthorities(grantResolver{root: r.v.Root, policy: policy}.grant(*rec))
		}
		text := authority.Notice(*rec, now)
		if len(text) > maxLen {
			return errNothingPending
		}
		notice = text
		prev = rec.Change.Noticed
		advanced = authority.NoticeTotal(*rec)
		rec.Change.Noticed = advanced
		return nil
	})
	if errors.Is(err, errNothingPending) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	undo = func() {
		_ = rewriteAuthorityRecordFunc(r.v.Root, r.v.InstancePath, id, func(rec *authority.Record) error {
			if rec.Change == nil || rec.Change.Noticed != advanced {
				return errNothingPending
			}
			rec.Change.Noticed = prev
			return nil
		})
	}
	return notice, undo, nil
}

// noticeTask is the task a wake carries: for niwa authority change's wake
// the notice alone, and for every other caller the notice ahead of the
// caller's prompt when one was taken, or the prompt unchanged.
func noticeTask(kind, notice, prompt string) string {
	switch {
	case kind == retaskCallerAuthorityChange:
		return notice
	case notice == "":
		return prompt
	}
	return notice + "\n\n" + prompt
}
