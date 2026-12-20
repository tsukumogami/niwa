package watch

import (
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// This file holds the staged record's koto side of a review's needs: the
// anchor the needs are raised on, each need niwa raised, the wait niwa last
// saw, a raise in progress, the last failed attempt and the note a settled
// need's answer leaves. Only the watch pass writes them (internal/cli
// watch_need.go); niwa sessions reads them without a koto call.

// ReviewNeedRecord is one need niwa raised on a review's anchor, as the pass
// last read it from koto.
type ReviewNeedRecord struct {
	// Lane is LaneReview or LanePrompt.
	Lane string `json:"lane"`
	// Digest and DraftedCommit are the draft's SHA-256 and the commit it
	// covered, for a review need.
	Digest        string `json:"digest,omitempty"`
	DraftedCommit string `json:"drafted_commit,omitempty"`
	// Identity is koto's need identity, <koto session uuid>/<decision id>.
	Identity string `json:"identity"`
	// State is the need's state as koto last listed it.
	State string `json:"state"`
}

// PendingRaise is a raise the pass saved just before it raised, so a pass
// after a crash adopts the need by its digest instead of raising a second.
type PendingRaise struct {
	Digest string `json:"digest"`
}

// NeedAttempt is the pass's last failed attempt on a review's needs: when it
// was and one of the NeedOutcome words.
type NeedAttempt struct {
	At      string `json:"at"`
	Outcome string `json:"outcome"`
}

// NeedNote is written when a person's answer to a need may not reach the
// review: Cause says how (NoteCauseClear or NoteCauseReplace), WaitID is
// the wait that named the need and Need the need's identity.
type NeedNote struct {
	Cause  string `json:"cause"`
	WaitID string `json:"wait_id,omitempty"`
	Need   string `json:"need"`
	At     string `json:"at"`
	// By is the turn kind whose clear wrote a clear note (wake,
	// review-followup or watch), empty for a note a pass wrote.
	By string `json:"by,omitempty"`
}

// The kinds of turn a clear note names in By.
const (
	NoteByWake           = "wake"
	NoteByReviewFollowup = "review-followup"
	NoteByWatch          = "watch"
)

// The causes of an answer note: a person's answer the wake doesn't pass to
// the review. The words are the wake's hold reasons for the same case.
const (
	// AnswerCauseOwnWords: the need was answered in the person's own words,
	// with no option.
	AnswerCauseOwnWords = "own-words"
	// AnswerCauseMismatch: the need's question, or its answer's option,
	// isn't in the form niwa raised it.
	AnswerCauseMismatch = "answer-mismatch"
)

// NeedOpen is the need word of a review with a review need open to a person.
const NeedOpen = "open"

// The words a failed attempt records, and the reason an unavailable need
// gives for it.
const (
	NeedOutcomeAnchorForeign  = "anchor-foreign"
	NeedOutcomeInvalidRecord  = "invalid-record"
	NeedOutcomeTooManyNeeds   = "too-many-needs"
	NeedOutcomeRaiseFailed    = "raise-failed"
	NeedOutcomeWithdrawFailed = "withdraw-failed"
	NeedOutcomeWaitFailed     = "wait-failed"
	NeedOutcomeClearFailed    = "clear-failed"
)

// NeedOutcomes lists every word a failed attempt records.
func NeedOutcomes() []string {
	return []string{NeedOutcomeAnchorForeign, NeedOutcomeInvalidRecord, NeedOutcomeTooManyNeeds,
		NeedOutcomeRaiseFailed, NeedOutcomeWithdrawFailed, NeedOutcomeWaitFailed, NeedOutcomeClearFailed}
}

// The causes of a need note.
const (
	// NoteCauseClear: the pass was about to end a wait that names a settled
	// need, so the answer's wake won't come.
	NoteCauseClear = "clear"
	// NoteCauseReplace: the pass went to withdraw a replaced need and found
	// a person had answered it.
	NoteCauseReplace = "replace"
)

// waitIDForm is a koto wait id as the record keeps it.
var waitIDForm = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// ValidateReviewNeedFields checks the koto side of rec. A record that holds
// none of it passes. One that holds any needs a session id of the UUID form
// and, once it names an anchor, exactly ReviewAnchor of that id; every need,
// name, id, digest, word and note must have the shape niwa writes. A record
// that fails is never acted on: the pass records NeedOutcomeInvalidRecord
// and makes no koto call.
func ValidateReviewNeedFields(rec StagedRecord) error {
	if rec.KotoSession == "" && len(rec.Needs) == 0 && len(rec.WaitNames) == 0 && rec.WaitID == "" &&
		rec.PendingRaise == nil && rec.LastAttempt == nil && rec.NeedNote == nil && rec.AnswerNote == nil {
		return nil
	}
	if !workspace.ValidSessionID(rec.SessionID) {
		return errors.New("the record holds koto need fields but no session id of the UUID form")
	}
	if rec.KotoSession != "" && rec.KotoSession != ReviewAnchor(rec.SessionID) {
		return fmt.Errorf("the record's koto session isn't %s", ReviewAnchor(rec.SessionID))
	}
	if rec.KotoSession == "" && (len(rec.Needs) > 0 || len(rec.WaitNames) > 0 || rec.WaitID != "") {
		return errors.New("the record holds needs or a wait but names no koto session")
	}
	seen := map[string]bool{}
	for _, n := range rec.Needs {
		if !ValidNeedIdentity(n.Identity) || seen[n.Identity] {
			return errors.New("the record holds a need with no usable identity, or one twice")
		}
		seen[n.Identity] = true
		switch n.State {
		case KotoNeedOpen, KotoNeedSettled, KotoNeedSettledOnIntent, KotoNeedWithdrawn, KotoNeedMoot:
		default:
			return errors.New("the record holds a need in a state niwa doesn't know")
		}
		switch n.Lane {
		case LaneReview:
			if !draftDigestPattern.MatchString(n.Digest) || !needCommitPattern.MatchString(n.DraftedCommit) {
				return errors.New("the record holds a review need with no usable digest or commit")
			}
		case LanePrompt:
			if n.Digest != "" || n.DraftedCommit != "" {
				return errors.New("the record holds a prompt need with a draft's digest or commit")
			}
		default:
			return errors.New("the record holds a need in a lane niwa doesn't know")
		}
	}
	if len(rec.WaitNames) > MaxWaitItems*MaxNeedsPerItem {
		return errors.New("the record's wait names more needs than koto takes")
	}
	for _, n := range rec.WaitNames {
		if !ValidNeedIdentity(n) {
			return errors.New("the record's wait names a need with no usable identity")
		}
	}
	if rec.WaitID != "" && !waitIDForm.MatchString(rec.WaitID) {
		return errors.New("the record's wait id isn't one koto gives")
	}
	if rec.WaitID == "" && len(rec.WaitNames) > 0 {
		return errors.New("the record names a wait's needs but no wait")
	}
	if p := rec.PendingRaise; p != nil && !draftDigestPattern.MatchString(p.Digest) {
		return errors.New("the record's pending raise has no usable digest")
	}
	if a := rec.LastAttempt; a != nil && (!slices.Contains(NeedOutcomes(), a.Outcome) || !timestampForm.MatchString(a.At)) {
		return errors.New("the record's last attempt isn't one niwa writes")
	}
	if n := rec.NeedNote; n != nil {
		if n.Cause != NoteCauseClear && n.Cause != NoteCauseReplace {
			return errors.New("the record's need note has a cause niwa doesn't know")
		}
		if !ValidNeedIdentity(n.Need) || (n.WaitID != "" && !waitIDForm.MatchString(n.WaitID)) || !timestampForm.MatchString(n.At) {
			return errors.New("the record's need note isn't one niwa writes")
		}
		switch n.By {
		case "", NoteByWake, NoteByReviewFollowup, NoteByWatch:
		default:
			return errors.New("the record's need note names a turn kind niwa doesn't know")
		}
	}
	if n := rec.AnswerNote; n != nil {
		if n.Cause != AnswerCauseOwnWords && n.Cause != AnswerCauseMismatch {
			return errors.New("the record's answer note has a cause niwa doesn't know")
		}
		// A need whose identity didn't pass its check is noted with none.
		if (n.Need != "" && !ValidNeedIdentity(n.Need)) || !waitIDForm.MatchString(n.WaitID) || !timestampForm.MatchString(n.At) || n.By != "" {
			return errors.New("the record's answer note isn't one niwa writes")
		}
	}
	return nil
}

// timestampForm is an RFC 3339 time in UTC as the pass writes one.
var timestampForm = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?Z$`)

// CloneReviewNeedFields returns rec with its need slices and pointers copied,
// so a change to the copy never reaches rec.
func CloneReviewNeedFields(rec StagedRecord) StagedRecord {
	rec.Needs = slices.Clone(rec.Needs)
	rec.WaitNames = slices.Clone(rec.WaitNames)
	if rec.PendingRaise != nil {
		p := *rec.PendingRaise
		rec.PendingRaise = &p
	}
	if rec.LastAttempt != nil {
		a := *rec.LastAttempt
		rec.LastAttempt = &a
	}
	if rec.NeedNote != nil {
		n := *rec.NeedNote
		rec.NeedNote = &n
	}
	if rec.AnswerNote != nil {
		n := *rec.AnswerNote
		rec.AnswerNote = &n
	}
	return rec
}

// ReviewNeedOpen reports whether rec holds a review need koto last listed
// open.
func ReviewNeedOpen(rec StagedRecord) bool {
	for _, n := range rec.Needs {
		if n.Lane == LaneReview && n.State == KotoNeedOpen {
			return true
		}
	}
	return false
}
