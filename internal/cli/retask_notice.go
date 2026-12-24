package cli

import (
	"errors"

	"github.com/tsukumogami/niwa/internal/authcheck"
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
	return authorityNoticePending(r.v.Root, id)
}

// authorityNoticePending reports whether the dispatch's record, read from
// the workspace root's copy without the record's lock, holds a change its
// session hasn't been told of. A record that is missing or can't be read
// holds none.
func authorityNoticePending(root, dispatchID string) bool {
	rec, found, err := workspace.ReadAuthorityCopy(root, dispatchID)
	return err == nil && found && authority.Pending(rec) > 0
}

// takeNotice is the core's notice step: takeAuthorityNotice for the
// worker's launch record, under the instance lock the core holds.
func (r *retaskRun) takeNotice(maxLen int) (notice string, undo func(), err error) {
	return takeAuthorityNotice(r.v.Root, r.v.InstancePath, r.noticeDispatchID(), maxLen)
}

// takeAuthorityNotice takes the notice of every change a dispatch's session
// hasn't been told of. The caller holds the instance lock: the record's lock
// is taken inside it, the one lock order every writer uses. Under it, the
// notice is composed and change.noticed advances past those changes in both
// copies of the record. The retask core (retask, watch, the observer and
// authority change's own wake) and niwa resume are the wakes that call it.
// The notice is "" when dispatchID is empty, when nothing is pending, when
// the record can't be read or rewritten (err says why; the notice then
// stays pending for a later wake), or when the notice and the caller's
// prompt together wouldn't fit one argument (maxLen), which leaves it
// pending too.
//
// undo puts noticed back where it was, and is nil when nothing was taken. It
// only moves noticed back if no other writer moved it since, so a rollback
// never hides a change made after the advance. A wake calls it when its
// launch doesn't happen or can't be confirmed: telling a session twice is
// safer than losing a change.
func takeAuthorityNotice(root, instancePath, dispatchID string, maxLen int) (notice string, undo func(), err error) {
	if dispatchID == "" {
		return "", nil, nil
	}
	prev, advanced := 0, 0
	// The notice names what the session holds now as the live resolver
	// reads it, so an authority a role grants is named after a removal has
	// taken role sources off the record's top level. A policy that can't be
	// read leaves the notice to the record's own grant. It is loaded only
	// once a notice is known to be pending, so a wake with nothing pending
	// reads no config.
	err = rewriteAuthorityRecordFunc(root, instancePath, dispatchID, func(rec *authority.Record) error {
		if authority.Pending(*rec) == 0 {
			return errNothingPending
		}
		now := authority.HeldAuthorities(rec.Grant)
		// The passable set is the resolver's, read from the workspace-root
		// copy the change has already written; a policy that can't be read
		// names none, never the stored member.
		var passable []authority.Authority
		if policy, _, perr := loadAuthorityPolicy(root); perr == nil {
			resolver := authcheck.GrantResolver{Root: root, Policy: policy}
			now = authority.HeldAuthorities(resolver.Grant(*rec))
			passable = resolver.Passable(dispatchID, map[string]bool{})
		}
		text := authority.Notice(*rec, now, passable)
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
	// A rewrite that reached the root copy and not the instance's advanced
	// noticed where every later wake reads it, so the notice is taken: the
	// session is told now, and the instance copy catches up at the next
	// write that reaches it.
	var instanceErr *workspace.InstanceCopyError
	if err != nil && !errors.As(err, &instanceErr) {
		return "", nil, err
	}
	undo = func() {
		_ = rewriteAuthorityRecordFunc(root, instancePath, dispatchID, func(rec *authority.Record) error {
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
