package cli

import (
	"context"
	"fmt"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/watch"
)

// This file ends a niwa watch review's koto wait just before the review is
// given a turn. A review idle with a need open waits on koto; a turn that
// reaches it while the wait stands would leave a wake behind it that the
// turn already made needless. So the hook that runs last before the wake
// (PreDeliver), under the instance lock, ends the wait, and a wait that
// can't be ended refuses the turn with nothing sent.

// reviewWaitClearFailed is the word of a turn refused because the review's
// wait couldn't be ended, or read, before it.
const reviewWaitClearFailed = clidoc.ReasonWaitClearFailed

// reviewClearRefusal is why clearReviewWaitBeforeTurn refused the turn: Word
// is retaskNotDispatched, retaskInvalidRecord or reviewWaitClearFailed, and
// Detail says why without quoting anything koto or the record holds.
type reviewClearRefusal struct {
	Word, Detail string
	// After is what the read after a failed clear found: clearAfterSame when
	// the same wait still stands, clearAfterOther when another wait does, and
	// clearAfterUnknown when koto couldn't say. Empty for any other refusal.
	After string
}

// What the read after a failed clear found, in reviewClearRefusal.After.
const (
	clearAfterSame    = "same"
	clearAfterOther   = "other"
	clearAfterUnknown = "unknown"
)

func (e *reviewClearRefusal) Error() string { return e.Word + ": " + e.Detail }

// clearReviewWaitBeforeTurn ends the wait koto holds on rec's anchor before
// the turn kind sends, and returns the record as it stands after and whether
// a wait was ended. The caller holds the review's instance lock, passes the
// record it read again under that lock, and keeps the record returned for
// its later writes.
//
// Only the kinds that may send a review a turn clear its wait: the wake, a
// review follow-up and a watch continuation. Any other kind is refused
// not-dispatched with nothing cleared.
//
// A record with no koto session and no needs or wait makes no koto call and
// is returned as it is. One whose need fields niwa didn't write is refused
// invalid-record. Otherwise the anchor's needs and wait are read; no wait in
// effect leaves nothing to end. A wait that names a need a person answered
// gets the clear note in the record, saved before the clear, since that
// answer's wake won't come once the wait is gone. A clear that fails, or
// doesn't finish, is followed by a second read of the wait: a wait gone is
// a wait ended. Anything else refuses wait-clear-failed, and a note this call
// wrote is taken back while the same wait still stands.
func clearReviewWaitBeforeTurn(ctx context.Context, kind, root string, rec watch.StagedRecord) (watch.StagedRecord, bool, error) {
	switch kind {
	case retaskCallerWake, retaskCallerReviewFollowup, retaskCallerWatch:
	default:
		return rec, false, &reviewClearRefusal{Word: retaskNotDispatched,
			Detail: "it is a niwa watch review, and only a follow-up, a watch continuation or the wake pass gives one a turn"}
	}
	if rec.KotoSession == "" && len(rec.Needs) == 0 && len(rec.WaitNames) == 0 && rec.WaitID == "" {
		return rec, false, nil
	}
	if err := watch.ValidateReviewNeedFields(rec); err != nil {
		return rec, false, &reviewClearRefusal{Word: retaskInvalidRecord,
			Detail: "the review's staged record holds koto need fields niwa didn't write, so its wait can't be ended before the turn"}
	}
	refuse := func(format string, args ...any) error {
		return &reviewClearRefusal{Word: reviewWaitClearFailed, Detail: fmt.Sprintf(format, args...)}
	}
	run, scratch, cleanup, err := reviewNeedKotoFunc(ctx, root)
	if err != nil {
		return rec, false, refuse("koto can't be run (%s), so the review's wait can't be ended before the turn", watch.SanitizeErrorLine(err.Error()))
	}
	defer cleanup()
	r := &needRun{
		ctx:  ctx,
		root: root,
		rec:  watch.CloneReviewNeedFields(rec),
		c:    watch.NeedClient{Run: run, Anchor: watch.ReviewAnchor(rec.SessionID), ScratchDir: scratch},
	}
	if err := r.read(); err != nil {
		return rec, false, refuse("the review's needs and wait can't be read from koto (%s), so its wait can't be ended before the turn", watch.SanitizeErrorLine(err.Error()))
	}
	if !r.wait.InEffect {
		if r.rec.WaitID != rec.WaitID {
			// koto shows no wait the record still names; the record follows
			// koto. A failed write leaves the next read to do the same.
			_ = r.save()
		}
		return r.rec, false, nil
	}
	noted := false
	if n := r.settledInWait(); n != "" {
		r.rec.NeedNote = &watch.NeedNote{Cause: watch.NoteCauseClear, WaitID: r.wait.ID, Need: n, At: reviewNeedStamp(), By: kind}
		if err := r.save(); err != nil {
			return rec, false, refuse("the note that the review's wait names an answered need couldn't be saved, so the wait wasn't ended")
		}
		noted = true
	}
	if err := r.c.ClearWait(ctx); err != nil {
		w, rerr := r.c.Wait(ctx)
		if rerr != nil || w.InEffect {
			// The record is handed back as the caller passed it, unless the
			// note this call saved stays on disk.
			back := rec
			if noted {
				back = r.rec
				if rerr == nil && w.ID == r.wait.ID && saveStagedRecordFunc(root, rec) == nil {
					// The same wait still stands, so its answer's wake can
					// still come: the note goes back to what the record held.
					back = rec
				}
			}
			why, after := "koto still holds it", clearAfterSame
			switch {
			case rerr != nil:
				why, after = "and koto can't say whether it still holds it", clearAfterUnknown
			case w.ID != r.wait.ID:
				why, after = "and koto now holds another wait", clearAfterOther
			}
			ref := refuse("ending the review's koto wait failed (%s), %s", watch.SanitizeErrorLine(err.Error()), why)
			ref.(*reviewClearRefusal).After = after
			return back, false, ref
		}
		// The clear went through, or something else ended the wait.
	}
	r.setWait(watch.KotoWait{})
	// The wait is gone whatever this write does; a later write of the record
	// carries it, and a pass reads koto again before it acts.
	_ = r.save()
	return r.rec, true, nil
}
