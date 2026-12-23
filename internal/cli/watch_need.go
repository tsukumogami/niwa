package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// This file is the watch pass's side of a review's needs: raising a need for
// a finished draft on the review's own koto anchor, and keeping the one wait
// koto holds for the anchor in step with the needs that are open. It runs
// from reviewFactsPass.apply, under the review's instance lock, and is the
// only writer of the record's need fields.
//
// On an idle review the pass records the wait; on one positively working it
// clears it. A review niwa can't read, or one waiting on a permission
// prompt, gets neither. koto is the source of truth for every need and the
// wait: the record holds what the pass last read, and a pass reads koto
// again before it acts.

// reviewNeedKotoFunc is the seam over the koto a pass's need calls run: it
// returns a runner over the person's own koto store, the scratch directory
// the need file is written under, and a cleanup the caller runs once done.
var reviewNeedKotoFunc = defaultReviewNeedKoto

// reviewNeedNow is the seam over the clock the need fields are stamped with.
var reviewNeedNow = time.Now

// defaultReviewNeedKoto runs koto by its absolute path with exactly HOME,
// the person's KOTO_HOME and a workflows directory of its own under the
// workspace's scratch directory, which the cleanup removes.
func defaultReviewNeedKoto(_ context.Context, root string) (watch.KotoRunner, string, func(), error) {
	bin, err := lookKoto()
	if err != nil {
		return nil, "", nil, errors.New("koto isn't on PATH")
	}
	if !filepath.IsAbs(bin) {
		return nil, "", nil, fmt.Errorf("koto resolves to %s, not an absolute path", bin)
	}
	home, err := watchHomeDir()
	if err != nil {
		return nil, "", nil, err
	}
	scratch := watch.ScratchDir(home, root)
	if err := os.MkdirAll(scratch, 0o700); err != nil {
		return nil, "", nil, fmt.Errorf("creating %s: %w", scratch, err)
	}
	wf, err := os.MkdirTemp(scratch, "workflows-")
	if err != nil {
		return nil, "", nil, fmt.Errorf("creating koto's workflows directory: %w", err)
	}
	env := kotoEnv{Home: home, KotoHome: watch.DeveloperKotoHome(os.Getenv, home), WorkflowsDir: wf}
	run := func(ctx context.Context, args ...string) ([]byte, int, error) {
		return runKotoFixed(ctx, bin, env, args...)
	}
	return run, scratch, func() { _ = os.RemoveAll(wf) }, nil
}

// hasReviewNeedFields reports whether rec holds any of the koto side of a
// review's needs.
func hasReviewNeedFields(rec watch.StagedRecord) bool {
	return rec.KotoSession != "" || len(rec.Needs) > 0 || len(rec.WaitNames) > 0 || rec.WaitID != "" ||
		rec.PendingRaise != nil || rec.LastAttempt != nil || rec.NeedNote != nil
}

// reviewNeedReapKey is the observed key a review's anchor is opened with:
// the reap key the review was launched with, or its session id for a record
// written before the key was kept.
func reviewNeedReapKey(rec watch.StagedRecord) string {
	if validReapKey(rec.ReapKey) {
		return rec.ReapKey
	}
	return rec.SessionID
}

// reviewPositivelyWorking reports whether the job state says the review is
// in the middle of a turn: busy to the classifier, and not a job state that
// only lags a turn that ended.
func reviewPositivelyWorking(act watch.JobActivity) bool {
	return watch.ClassifySessionActivity(act) == watch.ActivityBusy && !act.EndedWorking()
}

// setReviewNeedWord writes the need word the record's need fields give: a
// failed last attempt is unavailable with its outcome, an open review need
// is open, anything else none.
func setReviewNeedWord(rec *watch.StagedRecord) {
	switch {
	case rec.LastAttempt != nil:
		setReviewNeed(rec, watch.NeedUnavailable, rec.LastAttempt.Outcome)
	case watch.ReviewNeedOpen(*rec):
		setReviewNeed(rec, watch.NeedOpen, "")
	default:
		setReviewNeed(rec, watch.NeedNone, "")
	}
}

// reviewNeedFailed records outcome as rec's last attempt.
func reviewNeedFailed(rec watch.StagedRecord, outcome string) watch.StagedRecord {
	rec.LastAttempt = &watch.NeedAttempt{At: reviewNeedStamp(), Outcome: outcome}
	setReviewNeedWord(&rec)
	return rec
}

func reviewNeedStamp() string { return reviewNeedNow().UTC().Format(time.RFC3339) }

// reviewNeeds brings rec's needs and wait up to date and returns the record.
// finished says the review's draft is finished; idle is reviewSessionIdle's
// answer. It makes no koto call for a review with no anchor and no finished
// draft, for one niwa can't read and for one on a permission prompt.
func (p *reviewFactsPass) reviewNeeds(rec watch.StagedRecord, finished, idle bool) watch.StagedRecord {
	if err := watch.ValidateReviewNeedFields(rec); err != nil {
		return reviewNeedFailed(rec, watch.NeedOutcomeInvalidRecord)
	}
	busy := !idle && workspace.ValidSessionID(rec.SessionID) && reviewPositivelyWorking(recordJobActivity(p.jobsDir, rec))
	digest := ""
	if idle && finished {
		// A draft that can't be hashed raises nothing this pass.
		digest, _ = reviewDraftDigest(rec)
	}
	switch {
	case !idle && !busy,
		busy && rec.KotoSession == "",
		idle && rec.KotoSession == "" && digest == "":
		setReviewNeedWord(&rec)
		return rec
	}
	run, scratch, cleanup, err := reviewNeedKotoFunc(p.ctx, p.root)
	if err != nil {
		word := watch.NeedOutcomeWaitFailed
		switch {
		case busy:
			word = watch.NeedOutcomeClearFailed
		case rec.KotoSession == "":
			word = watch.NeedOutcomeRaiseFailed
		}
		return reviewNeedFailed(rec, word)
	}
	defer cleanup()
	r := &needRun{
		ctx:  p.ctx,
		root: p.root,
		rec:  watch.CloneReviewNeedFields(rec),
		c:    watch.NeedClient{Run: run, Anchor: watch.ReviewAnchor(rec.SessionID), ScratchDir: scratch},
	}
	var outcome string
	if busy {
		outcome = r.working()
	} else {
		outcome = r.idle(digest)
	}
	if outcome != "" {
		return reviewNeedFailed(r.rec, outcome)
	}
	r.rec.LastAttempt = nil
	setReviewNeedWord(&r.rec)
	return r.rec
}

// needRun is one review's need calls in one pass.
type needRun struct {
	ctx  context.Context
	root string
	rec  watch.StagedRecord
	c    watch.NeedClient
	// raised and wait are koto's, as last read.
	raised []watch.KotoNeed
	wait   watch.KotoWait
}

// save writes the record as it stands, before the koto call that follows
// depends on it.
func (r *needRun) save() error { return saveStagedRecordFunc(r.root, r.rec) }

// read reads the anchor's needs and wait, and brings the record's copy in
// line with koto's: koto wins.
func (r *needRun) read() error {
	raised, err := r.c.Raised(r.ctx)
	if err != nil {
		return err
	}
	r.raised = raised
	r.syncNeeds()
	return r.readWait()
}

func (r *needRun) readWait() error {
	w, err := r.c.Wait(r.ctx)
	if err != nil {
		return err
	}
	r.setWait(w)
	return nil
}

// setWait keeps w as the anchor's wait, in the record as well.
func (r *needRun) setWait(w watch.KotoWait) {
	r.wait = w
	if w.InEffect {
		r.rec.WaitID, r.rec.WaitNames = w.ID, slices.Clone(w.Names)
	} else {
		r.rec.WaitID, r.rec.WaitNames = "", nil
	}
}

// syncNeeds gives every need the record holds koto's state, and drops one
// koto no longer lists.
func (r *needRun) syncNeeds() {
	byID := map[string]watch.KotoNeed{}
	for _, n := range r.raised {
		byID[n.Identity] = n
	}
	var kept []watch.ReviewNeedRecord
	for _, n := range r.rec.Needs {
		if k, ok := byID[n.Identity]; ok {
			n.State = k.State
			kept = append(kept, n)
		}
	}
	r.rec.Needs = kept
}

// stateOf is koto's state for the need identity, "" when koto lists none.
func (r *needRun) stateOf(identity string) string {
	for _, n := range r.raised {
		if n.Identity == identity {
			return n.State
		}
	}
	return ""
}

// settledInWait is the first need the wait in effect names that a person
// answered, or "".
func (r *needRun) settledInWait() string {
	if !r.wait.InEffect {
		return ""
	}
	for _, n := range r.wait.Names {
		if watch.NeedAnswered(r.stateOf(n)) {
			return n
		}
	}
	return ""
}

// adoptPending takes the need a raise saved just before a crash into the
// record, found by the digest its question carries, so no second need is
// raised. A pending raise koto shows no need for was never raised.
func (r *needRun) adoptPending() {
	p := r.rec.PendingRaise
	if p == nil {
		return
	}
	r.rec.PendingRaise = nil
	suffix := "(sha256:" + p.Digest + ")"
	for _, n := range r.raised {
		if n.Kind != "review" || !strings.HasSuffix(n.Question, suffix) {
			continue
		}
		if slices.ContainsFunc(r.rec.Needs, func(x watch.ReviewNeedRecord) bool { return x.Identity == n.Identity }) {
			return
		}
		r.rec.Needs = append(r.rec.Needs, watch.ReviewNeedRecord{Lane: watch.LaneReview, Digest: p.Digest,
			DraftedCommit: watch.RecordDraftedCommit(r.rec), Identity: n.Identity, State: n.State})
		return
	}
}

// openNeeds are the record's needs koto lists open, in the order koto raised
// them, split into review needs and the rest.
func (r *needRun) openNeeds() (review, other []string) {
	for _, k := range r.raised {
		for _, n := range r.rec.Needs {
			if n.Identity != k.Identity || n.State != watch.KotoNeedOpen {
				continue
			}
			if n.Lane == watch.LaneReview {
				review = append(review, n.Identity)
			} else {
				other = append(other, n.Identity)
			}
		}
	}
	return review, other
}

// setItems records the wait with items, then reads it back.
func (r *needRun) setItems(items [][]string) error {
	if err := r.c.SetWait(r.ctx, items); err != nil {
		return err
	}
	return r.readWait()
}

// settleWait records one item per open need, or clears the wait when none is
// open. A wait already naming exactly the open needs is left alone.
func (r *needRun) settleWait() string {
	review, other := r.openNeeds()
	open := slices.Concat(review, other)
	if len(open) == 0 {
		if !r.wait.InEffect {
			return ""
		}
		if err := r.c.ClearWait(r.ctx); err != nil {
			return watch.NeedOutcomeClearFailed
		}
		r.setWait(watch.KotoWait{})
		return ""
	}
	if r.wait.InEffect && sameNames(r.wait.Names, open) {
		return ""
	}
	items := make([][]string, 0, len(open))
	for _, n := range open {
		items = append(items, []string{n})
	}
	if err := r.setItems(items); err != nil {
		return watch.NeedOutcomeWaitFailed
	}
	return ""
}

// sameNames reports whether a and b name the same needs.
func sameNames(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(slices.Compact(x), slices.Compact(y))
}

// sharedItems is the wait while older review needs are replaced by newest:
// the old and the new in one item, so a withdrawal can't read as met, and
// every other open need in an item of its own.
func sharedItems(older []string, newest string, other []string) [][]string {
	shared := append(slices.Clone(older), newest)
	items := [][]string{shared}
	for _, n := range other {
		items = append(items, []string{n})
	}
	return items
}

// withdrawOlder withdraws each older review need. stop is true when a person
// answered one first: the replace note is written and the wait left as it
// is, so the answer's wake still comes when the new need closes.
func (r *needRun) withdrawOlder(older []string) (stop bool, outcome string) {
	for _, id := range older {
		n, ok := r.koto(id)
		if !ok {
			continue
		}
		if err := r.c.Withdraw(r.ctx, n, "replaced by a newer draft"); err == nil {
			r.markState(id, watch.KotoNeedWithdrawn)
			continue
		}
		// The withdrawal failed: read again, since an answer may have closed
		// the need first.
		raised, err := r.c.Raised(r.ctx)
		if err != nil {
			return false, watch.NeedOutcomeWithdrawFailed
		}
		r.raised = raised
		r.syncNeeds()
		switch st := r.stateOf(id); {
		case watch.NeedAnswered(st):
			r.rec.NeedNote = &watch.NeedNote{Cause: watch.NoteCauseReplace, WaitID: r.wait.ID, Need: id, At: reviewNeedStamp()}
			if err := r.save(); err != nil {
				return true, watch.NeedOutcomeWithdrawFailed
			}
			return true, ""
		case st == watch.KotoNeedOpen:
			return false, watch.NeedOutcomeWithdrawFailed
		}
		// Closed some other way: nothing left to withdraw.
	}
	return false, ""
}

func (r *needRun) koto(id string) (watch.KotoNeed, bool) {
	for _, n := range r.raised {
		if n.Identity == id {
			return n, true
		}
	}
	return watch.KotoNeed{}, false
}

func (r *needRun) markState(id, state string) {
	for i := range r.raised {
		if r.raised[i].Identity == id {
			r.raised[i].State = state
		}
	}
	for i := range r.rec.Needs {
		if r.rec.Needs[i].Identity == id {
			r.rec.Needs[i].State = state
		}
	}
}

// replace puts the wait on newest with the older review needs in one item,
// withdraws the older ones, and records the wait again without them.
func (r *needRun) replace(older []string, newest string, other []string) (stop bool, outcome string) {
	if !r.wait.InEffect || !slices.Contains(r.wait.Names, newest) {
		if err := r.setItems(sharedItems(older, newest, other)); err != nil {
			return true, watch.NeedOutcomeWaitFailed
		}
	}
	if stop, outcome := r.withdrawOlder(older); stop || outcome != "" {
		return true, outcome
	}
	if outcome := r.settleWait(); outcome != "" {
		return true, outcome
	}
	return false, ""
}

// idle is the pass on an idle review: it reconciles the wait with the open
// needs, and raises a need for a finished draft whose digest is new.
func (r *needRun) idle(digest string) string {
	if r.rec.KotoSession != "" {
		if err := r.read(); err != nil {
			return watch.NeedOutcomeWaitFailed
		}
		r.adoptPending()
		// A wait naming a need a person answered is left for the turn that
		// ends it, and nothing is raised beside it.
		if r.settledInWait() != "" {
			return ""
		}
		review, other := r.openNeeds()
		if len(review) > 1 {
			if stop, outcome := r.replace(review[:len(review)-1], review[len(review)-1], other); stop {
				return outcome
			}
		} else if outcome := r.settleWait(); outcome != "" {
			return outcome
		}
	} else {
		// No anchor was opened, so a pending raise never reached koto.
		r.rec.PendingRaise = nil
	}
	if digest == "" || slices.ContainsFunc(r.rec.Needs, func(n watch.ReviewNeedRecord) bool {
		return n.Lane == watch.LaneReview && n.Digest == digest
	}) {
		return ""
	}
	return r.raise(digest)
}

// raise raises the finished draft's need and puts the wait on it, replacing
// the review need open before it.
func (r *needRun) raise(digest string) string {
	review, other := r.openNeeds()
	if len(review)+len(other) >= watch.MaxOpenPersonNeeds {
		return watch.NeedOutcomeTooManyNeeds
	}
	need := watch.ReviewNeed{Handle: r.rec.Handle, Owner: r.rec.Owner, Repo: r.rec.Repo, Number: r.rec.Number,
		DraftedCommit: watch.RecordDraftedCommit(r.rec), Digest: digest}
	r.rec.PendingRaise = &watch.PendingRaise{Digest: digest}
	if err := r.save(); err != nil {
		r.rec.PendingRaise = nil
		return watch.NeedOutcomeRaiseFailed
	}
	if r.rec.KotoSession == "" {
		err := r.c.Open(r.ctx, r.rec.SessionID, reviewNeedReapKey(r.rec), r.root)
		if err != nil {
			r.rec.PendingRaise = nil
			if errors.Is(err, watch.ErrAnchorForeign) {
				return watch.NeedOutcomeAnchorForeign
			}
			return watch.NeedOutcomeRaiseFailed
		}
		r.rec.KotoSession = r.c.Anchor
		if err := r.save(); err != nil {
			return watch.NeedOutcomeRaiseFailed
		}
	}
	id, err := r.c.Raise(r.ctx, need)
	if err != nil {
		if errors.Is(err, watch.ErrTooManyNeeds) {
			r.rec.PendingRaise = nil
			return watch.NeedOutcomeTooManyNeeds
		}
		// The pending raise stays: a raise that went through before the
		// error is adopted by the next pass, and one that didn't is raised.
		return watch.NeedOutcomeRaiseFailed
	}
	r.rec.PendingRaise = nil
	r.rec.Needs = append(r.rec.Needs, watch.ReviewNeedRecord{Lane: watch.LaneReview, Digest: digest,
		DraftedCommit: need.DraftedCommit, Identity: id, State: watch.KotoNeedOpen})
	r.raised = append(r.raised, watch.KotoNeed{Identity: id, Kind: "review", Question: need.Question(), State: watch.KotoNeedOpen})
	if err := r.save(); err != nil {
		return watch.NeedOutcomeRaiseFailed
	}
	if len(review) == 0 {
		return r.settleWait()
	}
	_, outcome := r.replace(review, id, other)
	return outcome
}

// working is the pass on a review positively working: its wait is cleared,
// and when the wait names a need a person answered, the clear note is
// written first, since that answer's wake won't come.
func (r *needRun) working() string {
	if err := r.read(); err != nil {
		return watch.NeedOutcomeClearFailed
	}
	if !r.wait.InEffect {
		return ""
	}
	if n := r.settledInWait(); n != "" {
		r.rec.NeedNote = &watch.NeedNote{Cause: watch.NoteCauseClear, WaitID: r.wait.ID, Need: n, At: reviewNeedStamp()}
		if err := r.save(); err != nil {
			return watch.NeedOutcomeClearFailed
		}
	}
	if err := r.c.ClearWait(r.ctx); err != nil {
		return watch.NeedOutcomeClearFailed
	}
	r.setWait(watch.KotoWait{})
	return ""
}

// reviewNeedNoteText is what niwa sessions says about rec's need note, or ""
// when it says nothing. A clear note says nothing while the wait it names is
// still the one the pass last saw in effect: the answer's wake can still
// come. A replace note shows though the shared wait is in effect.
func reviewNeedNoteText(rec watch.StagedRecord) string {
	n := rec.NeedNote
	if n == nil || !watch.ValidNeedIdentity(n.Need) {
		return ""
	}
	handle, ok := clidoc.Clean(rec.Handle)
	if !ok || !watch.IsSafeHandle(handle) {
		handle = "<handle>"
	}
	followUp := "To tell it sooner, include the answer in a follow-up: niwa retask -- " + handle + " <text>."
	switch n.Cause {
	case watch.NoteCauseReplace:
		return "A person answered need " + n.Need + " before niwa withdrew it for a newer draft. " +
			"The review hasn't been told of that answer; the wake after the new need is answered will carry it. " + followUp
	case watch.NoteCauseClear:
		if n.WaitID != "" && rec.WaitID == n.WaitID {
			return ""
		}
		return "A person answered need " + n.Need + ", and the wait on it ended before the review was woken. " +
			"The review hasn't been told of that answer, and no wake will carry it. Include the answer in a follow-up: niwa retask -- " + handle + " <text>."
	}
	return ""
}
