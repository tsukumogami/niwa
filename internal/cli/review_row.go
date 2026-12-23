package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// This file holds the review facts the watch pass writes onto a staged
// review's record and the row niwa sessions builds from them. The pass is the
// one writer: staging sets the first values (setStagedReviewFacts), each
// prune updates the head, the drafted commit and the need
// (reviewFactsPass.apply), and a continuation that delivers refreshes the
// title and stamps when it delivered. niwa sessions only reads the record,
// plus a no-follow look at the draft file; it makes no koto call and no
// network call.

// setStagedReviewFacts writes the facts a new review starts with: its role,
// its cleaned title, the staged head as both the drafted and the seen head
// (there is no earlier draft to be out of date against), the mode watch runs
// it in, and no need.
func setStagedReviewFacts(rec *watch.StagedRecord, title, head string) {
	rec.SessionRole = watch.SessionRolePRReviewer
	rec.Title = watch.CleanTitle(title)
	rec.DraftedCommit = head
	rec.HeadCommit = head
	rec.Mode = watch.ModeAuto
	rec.ModeSetBy = watch.ModeSetByWatch
	rec.Need = watch.NeedNone
	rec.NeedReason = ""
}

// reviewDraftDigestLimit bounds how much of a draft is hashed. A draft is a
// page of review text; a file larger than this is hashed no further, which
// still tells two different drafts apart in practice.
const reviewDraftDigestLimit = 8 << 20

// reviewDraftDigest is the SHA-256 (hex) of rec's draft file's bytes, read
// through the same no-follow open as has_draft (sessionlist.OpenReviewDraftFile), or ""
// with a nil error when there is no draft: no file, a link at any part of its
// path, a file that isn't regular or is empty. A draft that is there but
// can't be read is "" with an error wrapping sessionlist.ErrDraftUnreadable, so a caller
// never takes it for no draft.
func reviewDraftDigest(rec watch.StagedRecord) (string, error) {
	f, _, err := sessionlist.OpenReviewDraftFile(rec)
	if err != nil || f == nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(sessionlist.ReviewDraftReader(f), reviewDraftDigestLimit)); err != nil {
		return "", fmt.Errorf("%w: %w", sessionlist.ErrDraftUnreadable, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// reviewFactsPass is one prune's reading of what it needs for every review's
// facts. The koto version, the process listing and Claude Code's session
// listing are each read at most once a pass, and only when some review needs
// them.
type reviewFactsPass struct {
	ctx     context.Context
	root    string
	jobsDir string

	kotoRead bool
	kotoOK   bool

	procsRead bool
	procs     *removal.Listing

	rows *sessionRows
}

func newReviewFactsPass(ctx context.Context, root, jobsDir string) *reviewFactsPass {
	return &reviewFactsPass{ctx: ctx, root: root, jobsDir: jobsDir, rows: newSessionRows(ctx, root)}
}

// reviewKotoMeetsFunc is the seam over watch.KotoMeetsReviewNeedVersion.
var reviewKotoMeetsFunc = watch.KotoMeetsReviewNeedVersion

// reviewProcessListingFunc is the seam over the process listing a pass takes
// to judge a review that has no session id.
var reviewProcessListingFunc = func(ctx context.Context, root string) *removal.Listing {
	return removal.NewProcessEnv(os.Getenv("PATH"), root).ListProcesses(ctx)
}

func (p *reviewFactsPass) kotoMeets() bool {
	if !p.kotoRead {
		p.kotoRead = true
		p.kotoOK = reviewKotoMeetsFunc(p.ctx)
	}
	return p.kotoOK
}

func (p *reviewFactsPass) listing() *removal.Listing {
	if !p.procsRead {
		p.procsRead = true
		p.procs = reviewProcessListingFunc(p.ctx, p.root)
	}
	return p.procs
}

// sessionIdle reports whether rec's session has finished its turn. A review
// with a session id is idle as reviewSessionIdle reads it. One without has no
// job state niwa can name, so it is idle when no process has its working
// directory in the instance; a listing that can't be read counts as a process
// still working. Nothing is stopped or woken on this answer.
func (p *reviewFactsPass) sessionIdle(rec watch.StagedRecord) bool {
	if workspace.ValidSessionID(rec.SessionID) {
		return reviewSessionIdle(recordJobActivity(p.jobsDir, rec), func() removalpass.ClaudeSessionRow { return p.rows.row(rec.SessionID) })
	}
	if rec.InstancePath == "" {
		return false
	}
	procs := p.listing()
	if procs == nil || procs.Err != nil {
		return false
	}
	return len(procs.CwdWithin(rec.InstancePath)) == 0
}

// apply brings rec's review facts up to date and returns the result. head is
// the pull request's head this prune's freshness check read, or "" when it
// read none, which leaves the recorded head as it was.
//
// The drafted commit moves to the delivered head once the resumed turn has
// finished: the session idle and a draft written after the delivery. The
// need is none until the draft is finished (a draft on disk, the session
// idle and the drafted commit at the delivered head); a finished draft with
// no session id reads unavailable with no-session-id, and one whose session
// can't raise a need through the installed koto reads unavailable with
// koto-version.
func (p *reviewFactsPass) apply(rec watch.StagedRecord, head string) watch.StagedRecord {
	if rec.IsDocument() {
		return rec
	}
	if head != "" && head != watch.RecordHeadCommit(rec) {
		rec.HeadCommit = head
	}
	// A draft that is there but can't be read is not a finished draft: it
	// reads as not present here, so the drafted commit doesn't move and the
	// need stays none until a later pass can read it.
	draft, err := sessionlist.ReadReviewDraft(rec)
	if err != nil {
		draft = sessionlist.ReviewDraftInfo{}
	}
	var idle, idleRead bool
	isIdle := func() bool {
		if !idleRead {
			idleRead, idle = true, p.sessionIdle(rec)
		}
		return idle
	}
	// An empty drafted commit is a record from before review facts that no
	// continuation has delivered on: it already reads its dispatched head, so
	// there is nothing to move. A delivery pins it first (stampDelivery), and
	// from then on the resumed turn's draft moves it here.
	if rec.DraftedCommit != "" && rec.DraftedCommit != rec.DispatchedSHA && draft.Present && draftWrittenSinceDelivery(rec, draft) && isIdle() {
		rec.DraftedCommit = rec.DispatchedSHA
	}
	finished := draft.Present && watch.RecordDraftedCommit(rec) == rec.DispatchedSHA && isIdle()
	needFields := sessionlist.HasReviewNeedFields(rec)
	switch {
	case !finished && !needFields:
		setReviewNeed(&rec, watch.NeedNone, "")
	case needFields && watch.ValidateReviewNeedFields(rec) != nil:
		// A record whose need fields niwa didn't write is never acted on.
		rec = reviewNeedFailed(rec, watch.NeedOutcomeInvalidRecord)
	case !workspace.ValidSessionID(rec.SessionID):
		setReviewNeed(&rec, watch.NeedUnavailable, watch.NeedReasonNoSessionID)
	case !p.kotoMeets():
		setReviewNeed(&rec, watch.NeedUnavailable, watch.NeedReasonKotoVersion)
	default:
		// The raise hook: a finished draft's need, and the wait on the open
		// needs (watch_need.go).
		rec = p.reviewNeeds(rec, finished, isIdle())
	}
	return rec
}

// setReviewNeed records need and reason, leaving a record that already reads
// the same alone: an older record's empty need reads as none, so a pass that
// finds nothing to say doesn't rewrite it.
func setReviewNeed(rec *watch.StagedRecord, need, reason string) {
	if n, r := watch.RecordNeed(*rec); n == need && r == reason {
		return
	}
	rec.Need, rec.NeedReason = need, reason
}

// draftWrittenSinceDelivery reports whether the draft on disk is the resumed
// turn's, written after the last delivery. A record no continuation delivered
// on has no delivery to be after.
//
// The test is the draft's bytes, not its modification time: the delivery
// recorded the digest of the draft as it stood just before the wake
// (DeliveredDraftDigest, "" when there was none), and a draft whose bytes
// hash, and hash differently, was written since. That holds on a filesystem
// whose timestamps are coarser than the time between the delivery and the
// rewrite, and it never takes an old draft the resumed turn left alone for a
// new one. A draft that can't be hashed now (the digest's read fails, an
// error wrapping sessionlist.ErrDraftUnreadable) proves nothing, so it falls to the clock
// explicitly, like identical bytes do: a resumed turn that rewrites the draft
// with the very same bytes changes no digest, so a modification time strictly
// after the delivery counts too. If the clock can't tell either (same bytes,
// same second), the review keeps reading stale, the safe side: it never reads
// fresh on a draft nobody can show was written for the new head.
func draftWrittenSinceDelivery(rec watch.StagedRecord, draft sessionlist.ReviewDraftInfo) bool {
	if rec.DeliveredAt == "" {
		return true
	}
	d, err := reviewDraftDigest(rec)
	if err == nil && d != "" && d != rec.DeliveredDraftDigest {
		return true
	}
	// Here the bytes are the delivered ones, there is no draft to hash, or
	// the digest's read failed: the clock decides.
	t, err := time.Parse(time.RFC3339Nano, rec.DeliveredAt)
	if err != nil {
		return false
	}
	return draft.ModTime.After(t)
}

// stampDelivery records that a continuation delivered its prompt for head:
// the review's dispatched and head commits move to head, the title is
// refreshed from the context the wake fetched, and at and draftDigest are
// kept as the delivery's time and draft. The caller reads both just before
// the wake (draftDigest is reviewDraftDigest's answer then), so a resumed turn
// that drafts before this record is written still reads as a new draft, and a
// later pass can tell the resumed turn's draft from the one it was given.
// The drafted commit stays where the last finished turn left it; a record
// from before review facts were kept has none, so it is pinned to the head
// the review was dispatched on, and the row reads stale until the resumed
// turn finishes a draft.
func stampDelivery(rec *watch.StagedRecord, head, title string, at time.Time, draftDigest string) {
	if rec.DraftedCommit == "" {
		rec.DraftedCommit = rec.DispatchedSHA
	}
	rec.DispatchedSHA = head
	rec.HeadCommit = head
	rec.DeliveredAt = at.UTC().Format(time.RFC3339Nano)
	rec.DeliveredDraftDigest = draftDigest
	rec.Title = watch.CleanTitle(title)
}
