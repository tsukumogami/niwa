package cli

import (
	"context"
	"fmt"
	"io"
	"slices"

	"github.com/tsukumogami/niwa/internal/watch"
)

// This file is what removing a staged review does with its koto needs, for
// niwa watch discard and for every automatic removal (discardStagedRecord):
// before anything of the review is removed, every need open on its anchor is
// withdrawn, in both lanes, and koto is asked to confirm none is left open,
// so a person isn't left with a question no review will act on. Then the
// wait is ended. A record with no koto session makes no koto call.

// discardWithdrawReason is the reason koto records on a need withdrawn
// because its review was removed.
const discardWithdrawReason = "the review was removed"

// reviewNeedsWithdrawal is what withdrawReviewNeeds found and did.
type reviewNeedsWithdrawal struct {
	// rec is the record as it stands after: the needs' states as koto last
	// listed them, and the wait.
	rec watch.StagedRecord
	// answered are the needs a person answered whose answer the review was
	// never given: each one the wait names, and each found answered when
	// niwa went to withdraw it. None is withdrawn.
	answered []string
	// invalid is set when the record's need fields aren't ones niwa writes.
	invalid bool
	// failure says why the needs couldn't all be withdrawn, or "".
	failure string
}

// withdrawReviewNeeds withdraws every need koto lists open on rec's anchor,
// then reads the needs again and confirms none is open. It makes no koto call
// for a record with no koto session, or a document session's.
//
// A record whose need fields niwa didn't write is refused: niwa can't trust
// the needs it would withdraw. A need found answered when its withdrawal
// failed isn't withdrawn, and is reported. A withdrawal that fails with the
// need still open, after others succeeded, records the wait again without
// the withdrawn needs before it returns, so a withdrawn need can't read as
// met to the wake; a run that dies in between may cost the review one
// needless wake.
func withdrawReviewNeeds(ctx context.Context, root string, rec watch.StagedRecord) reviewNeedsWithdrawal {
	res := reviewNeedsWithdrawal{rec: rec}
	if rec.KotoSession == "" || rec.IsDocument() {
		return res
	}
	if err := watch.ValidateReviewNeedFields(rec); err != nil {
		res.invalid = true
		res.failure = watch.NeedOutcomeInvalidRecord + ": its record holds koto need fields niwa didn't write, so niwa can't trust the needs it would withdraw"
		return res
	}
	run, scratch, cleanup, err := reviewNeedKotoFunc(ctx, root)
	if err != nil {
		res.failure = "koto can't be run (" + watch.SanitizeErrorLine(err.Error()) + "), so its open needs can't be withdrawn"
		return res
	}
	defer cleanup()
	r := &needRun{
		ctx:  ctx,
		root: root,
		rec:  watch.CloneReviewNeedFields(rec),
		c:    watch.NeedClient{Run: run, Anchor: watch.ReviewAnchor(rec.SessionID), ScratchDir: scratch},
	}
	if err := r.read(); err != nil {
		res.failure = "its needs and wait can't be read from koto (" + watch.SanitizeErrorLine(err.Error()) + "), so its open needs can't be withdrawn"
		return res
	}
	note := func(id string) {
		if !slices.Contains(res.answered, id) {
			res.answered = append(res.answered, id)
		}
	}
	for _, id := range r.wait.Names {
		if watch.NeedAnswered(r.stateOf(id)) {
			note(id)
		}
	}
	var withdrawn []string
	for _, n := range slices.Clone(r.raised) {
		if n.State != watch.KotoNeedOpen {
			continue
		}
		werr := r.c.Withdraw(ctx, n, discardWithdrawReason)
		if werr == nil {
			r.markState(n.Identity, watch.KotoNeedWithdrawn)
			withdrawn = append(withdrawn, n.Identity)
			continue
		}
		// The withdrawal failed: read again, since a person's answer may
		// have closed the need first.
		raised, rerr := r.c.Raised(ctx)
		if rerr == nil {
			r.raised = raised
			r.syncNeeds()
		}
		switch st := r.stateOf(n.Identity); {
		case rerr != nil || st == watch.KotoNeedOpen:
			r.rerecordWithout(withdrawn)
			_ = r.save()
			res.rec = r.rec
			res.failure = "withdrawing need " + n.Identity + " failed (" + watch.SanitizeErrorLine(werr.Error()) + ")"
			if len(withdrawn) > 0 {
				res.failure += fmt.Sprintf(", after %d other need(s) were withdrawn", len(withdrawn))
			}
			return res
		case watch.NeedAnswered(st):
			note(n.Identity)
		}
		// Closed some other way: nothing left to withdraw.
	}
	raised, err := r.c.Raised(ctx)
	if err != nil {
		_ = r.save()
		res.rec = r.rec
		res.failure = "koto can't confirm that no need is left open (" + watch.SanitizeErrorLine(err.Error()) + ")"
		return res
	}
	r.raised = raised
	r.syncNeeds()
	for _, n := range r.raised {
		if n.State == watch.KotoNeedOpen {
			r.rerecordWithout(withdrawn)
			_ = r.save()
			res.rec = r.rec
			res.failure = "koto still lists need " + n.Identity + " open after the withdrawals"
			return res
		}
	}
	_ = r.save()
	res.rec = r.rec
	return res
}

// rerecordWithout records the wait again without the needs withdrawn, one
// item per need it named that koto still lists open. With none left, a wait
// that names no answered need is ended; one that does is left, so that
// answer's wake can still come.
func (r *needRun) rerecordWithout(withdrawn []string) {
	if len(withdrawn) == 0 || !r.wait.InEffect {
		return
	}
	var items [][]string
	answered := false
	for _, id := range r.wait.Names {
		switch st := r.stateOf(id); {
		case slices.Contains(withdrawn, id):
		case st == watch.KotoNeedOpen:
			items = append(items, []string{id})
		case watch.NeedAnswered(st):
			answered = true
		}
	}
	switch {
	case len(items) > 0:
		_ = r.setItems(items)
	case !answered:
		if r.c.ClearWait(r.ctx) == nil {
			r.setWait(watch.KotoWait{})
		}
	}
}

// clearRemovedReviewWait ends the wait on rec's anchor once its needs are
// withdrawn. A clear that fails is followed by a read of the wait: one gone
// is ended. It returns the record and why the wait couldn't be ended, or "".
// It makes no koto call for a record with no koto session.
func clearRemovedReviewWait(ctx context.Context, root string, rec watch.StagedRecord) (watch.StagedRecord, string) {
	if rec.KotoSession == "" || rec.IsDocument() {
		return rec, ""
	}
	run, scratch, cleanup, err := reviewNeedKotoFunc(ctx, root)
	if err != nil {
		return rec, "koto can't be run (" + watch.SanitizeErrorLine(err.Error()) + "), so its koto wait can't be ended"
	}
	defer cleanup()
	c := watch.NeedClient{Run: run, Anchor: watch.ReviewAnchor(rec.SessionID), ScratchDir: scratch}
	if err := c.ClearWait(ctx); err != nil {
		if w, rerr := c.Wait(ctx); rerr != nil || w.InEffect {
			return rec, "ending its koto wait failed (" + watch.SanitizeErrorLine(err.Error()) + ")"
		}
	}
	if rec.WaitID == "" && len(rec.WaitNames) == 0 {
		return rec, ""
	}
	nr := watch.CloneReviewNeedFields(rec)
	nr.WaitID, nr.WaitNames = "", nil
	_ = saveStagedRecordFunc(root, nr)
	return nr, ""
}

// sayAnsweredNeeds prints one line for each need a person answered that the
// review being removed was never told of, so the answer isn't dropped
// without a word. The identities have the shape ValidNeedIdentity checks.
func sayAnsweredNeeds(out io.Writer, rec watch.StagedRecord, handle string, answered []string) {
	for _, id := range answered {
		fmt.Fprintf(out, "niwa watch: %s (handle %s): need %s was answered by a person, so it isn't withdrawn; the review being removed was never told of the answer\n",
			stagedLabel(rec), safeText(handle), id)
	}
}
