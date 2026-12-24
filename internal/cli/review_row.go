package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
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

// reviewDraftInfo is what a no-follow look at a review's draft file found.
type reviewDraftInfo struct {
	// Present is true when the draft is a regular file larger than zero
	// bytes beneath the review's instance, with no link at any component; a
	// link, a FIFO, a directory, an empty file, a path outside the instance
	// or no file is no draft.
	Present bool
	ModTime time.Time
}

// readReviewDraft looks at rec's draft file through the same open niwa watch
// draft reads it with (openReviewDraft), keeping none of its bytes, so the
// listing's has_draft and the command never disagree about a draft. A draft
// that is there but can't be read is an error wrapping errDraftUnreadable,
// with Present false.
func readReviewDraft(rec watch.StagedRecord) (reviewDraftInfo, error) {
	d, err := openReviewDraft(rec, false)
	if err != nil {
		return reviewDraftInfo{}, err
	}
	return reviewDraftInfo{Present: d.Present, ModTime: d.ModTime}, nil
}

// reviewDraftDigestLimit bounds how much of a draft is hashed. A draft is a
// page of review text; a file larger than this is hashed no further, which
// still tells two different drafts apart in practice.
const reviewDraftDigestLimit = 8 << 20

// reviewDraftDigest is the SHA-256 (hex) of rec's draft file's bytes, read
// through the same no-follow open as has_draft (openReviewDraftFile), or ""
// with a nil error when there is no draft: no file, a link at any part of its
// path, a file that isn't regular or is empty. A draft that is there but
// can't be read is "" with an error wrapping errDraftUnreadable, so a caller
// never takes it for no draft.
func reviewDraftDigest(rec watch.StagedRecord) (string, error) {
	f, _, err := openReviewDraftFile(rec)
	if err != nil || f == nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(reviewDraftReader(f), reviewDraftDigestLimit)); err != nil {
		return "", fmt.Errorf("%w: %w", errDraftUnreadable, err)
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
		return reviewSessionIdle(recordJobActivity(p.jobsDir, rec), func() claudeSessionRow { return p.rows.row(rec.SessionID) })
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
	draft, err := readReviewDraft(rec)
	if err != nil {
		draft = reviewDraftInfo{}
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
	needFields := hasReviewNeedFields(rec)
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
// error wrapping errDraftUnreadable) proves nothing, so it falls to the clock
// explicitly, like identical bytes do: a resumed turn that rewrites the draft
// with the very same bytes changes no digest, so a modification time strictly
// after the delivery counts too. If the clock can't tell either (same bytes,
// same second), the review keeps reading stale, the safe side: it never reads
// fresh on a draft nobody can show was written for the new head.
func draftWrittenSinceDelivery(rec watch.StagedRecord, draft reviewDraftInfo) bool {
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

// stagedReviewRecords returns the review records staged under root, ordered
// by handle. A store that can't be listed, and a record that can't be read,
// give no row.
func stagedReviewRecords(root string) []watch.StagedRecord {
	return slices.DeleteFunc(stagedSessionRecords(root), watch.StagedRecord.IsDocument)
}

// stagedSessionRecords is stagedReviewRecords with the document sessions'
// records too.
func stagedSessionRecords(root string) []watch.StagedRecord {
	handles, err := watch.ListStagedHandles(root)
	if err != nil {
		return nil
	}
	var recs []watch.StagedRecord
	for _, h := range handles {
		rec, err := watch.LoadStagedRecord(root, h)
		if err != nil {
			continue
		}
		recs = append(recs, rec)
	}
	sort.Slice(recs, func(i, j int) bool { return recs[i].Handle < recs[j].Handle })
	return recs
}

// reviewSessionRow is the niwa sessions row of one staged review, built from
// its record and a look at its draft file. Its agent is observedAgent: niwa
// watch reads a review's liveness from that agent's job state, the same read
// the session watcher makes, so the row names the agent that read is for.
func reviewSessionRow(root string, rec watch.StagedRecord, now time.Time) sessionListRow {
	row := sessionListRow{
		Exists:       sessionExistsUnknown,
		DispatchRole: clidoc.DispatchRoleNone,
		SessionRole:  watch.RecordSessionRole(rec),
	}
	if workspace.ValidSessionID(rec.SessionID) {
		row.Session.SessionID = rec.SessionID
		row.Exists = sessionExists(workspace.SessionMapping{
			SessionID:    rec.SessionID,
			Agent:        observedAgent,
			InstancePath: rec.InstancePath,
		}, now)
	}
	if watch.IsSafeHandle(rec.ShortID) {
		row.Session.ShortID = rec.ShortID
	}
	if cleaned, ok := clidoc.Clean(rec.Handle); ok {
		row.Session.SessionName = cleaned
	}
	if rec.InstancePath != "" && filepath.IsAbs(rec.InstancePath) {
		if cleaned, ok := clidoc.Clean(rec.InstancePath); ok {
			row.Session.InstancePath = cleaned
			row.Session.InstanceName = filepath.Base(cleaned)
		}
		if _, err := os.Lstat(rec.InstancePath); err == nil {
			row.HasInstance = true
		}
	}
	if cleaned, ok := clidoc.Clean(root); ok {
		row.Session.WorkspaceRoot = cleaned
	}
	row.Session.Agent = observedAgent
	// The mode readers give only the documented words, whatever the record
	// holds; the clean is a second guard on what reaches the MODE column.
	mode := &clidoc.ModeFact{}
	if v, ok := clidoc.Clean(watch.RecordMode(rec)); ok {
		mode.Value = v
	}
	if v, ok := clidoc.Clean(watch.RecordModeSetBy(rec)); ok {
		mode.SetBy = v
	}
	row.Mode = mode

	// A draft that is there but can't be read is no has_draft, and the
	// review says so with draft_unreadable rather than reading as no draft.
	draft, draftErr := readReviewDraft(rec)
	review := &clidoc.Review{
		Handle:          row.Session.SessionName,
		State:           watch.ReviewRowState(rec),
		DraftedCommit:   watch.RecordDraftedCommit(rec),
		HeadCommit:      watch.RecordHeadCommit(rec),
		HasDraft:        draftErr == nil && draft.Present,
		DraftUnreadable: draftErr != nil,
	}
	// The record's own words are checked again here: an edited record
	// names nothing the listing would print as is.
	if title, ok := clidoc.Clean(watch.CleanTitle(rec.Title)); ok {
		review.Title = title
	}
	// The request and its URL are built only from an owner and repository with
	// GitHub's shape and a positive number; anything else leaves both empty,
	// and so does a built value the clean rejects.
	if watch.ValidGitHubOwner(rec.Owner) && watch.ValidGitHubRepo(rec.Repo) && rec.Number > 0 {
		r, rok := clidoc.Clean(fmt.Sprintf("%s/%s#%d", rec.Owner, rec.Repo, rec.Number))
		u, uok := clidoc.Clean(fmt.Sprintf("https://github.com/%s/%s/pull/%d", rec.Owner, rec.Repo, rec.Number))
		if rok && uok {
			review.Request, review.URL = r, u
		}
	}
	review.Need, review.NeedReason = watch.RecordNeed(rec)
	if hasReviewNeedFields(rec) && watch.ValidateReviewNeedFields(rec) != nil {
		// Need fields niwa didn't write say nothing about the review's needs.
		review.Need, review.NeedReason = clidoc.ReviewNeedUnavailable, clidoc.ReviewNeedReasonInvalidRecord
	}
	switch {
	case review.Need == clidoc.ReviewNeedOpen:
		review.NeedReason = ""
	case review.Need != clidoc.ReviewNeedUnavailable:
		review.Need, review.NeedReason = clidoc.ReviewNeedNone, ""
	case !slices.Contains(clidoc.ReviewNeedReasons(), review.NeedReason) || review.NeedReason == clidoc.ReviewNeedReasonUnknown:
		// An unavailable need always names a reason; one this niwa doesn't
		// know is printed as unknown, never as the record's own word.
		review.NeedReason = clidoc.ReviewNeedReasonUnknown
	}
	if review.NeedReason != clidoc.ReviewNeedReasonInvalidRecord {
		review.Note = joinNoteTexts(reviewNeedNoteText(rec), reviewAnswerNoteText(rec))
	}
	if !validCommit(review.DraftedCommit) {
		review.DraftedCommit = ""
	}
	if !validCommit(review.HeadCommit) {
		review.HeadCommit = ""
	}
	row.Review = review
	return row
}

// validCommit reports whether s is a hex commit id.
func validCommit(s string) bool {
	if len(s) < 7 || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
