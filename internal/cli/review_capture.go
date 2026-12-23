package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"golang.org/x/sys/unix"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/reviewdraft"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// reviewRefusal refuses a niwa watch review command. It exits 1, and under
// --json its reason is the document's.
type reviewRefusal struct {
	reason string
	detail string
}

func (e *reviewRefusal) Error() string { return "niwa: error: " + e.detail }

// RefusalReason is the word emitRefusalIfJSON puts in the document.
func (e *reviewRefusal) RefusalReason() string { return e.reason }

func refuseReview(reason, format string, args ...any) error {
	return &reviewRefusal{reason: reason, detail: fmt.Sprintf(format, args...)}
}

// reviewDraftOwned is hostdir.OwnedByUser, a seam: a test can't make a file
// another user owns.
var reviewDraftOwned = hostdir.OwnedByUser

// checkReviewCurrent refuses a review whose draft may be for another commit
// than the one under review: one staged before niwa recorded the draft's
// commit, one whose continuation is pending, and one a continuation moved to
// a newer commit. None of them can be captured again as they are, so none
// suggests --recapture.
func checkReviewCurrent(rec watch.StagedRecord) error {
	const again = "the review has to be staged again before its draft can be opened"
	switch {
	case rec.DraftEpochSHA == "":
		return refuseReview(clidoc.ReasonDraftNotCurrent, "the review %s was staged by an older niwa, which didn't record the commit its draft is for; %s", rec.Handle, again)
	case rec.ContinuationHalted != "":
		return refuseReview(clidoc.ReasonDraftNotCurrent, "the review %s has a continuation pending, so its draft may be for an older commit; %s", rec.Handle, again)
	case rec.DraftEpochSHA != rec.DispatchedSHA:
		return refuseReview(clidoc.ReasonDraftNotCurrent, "the review %s was continued at a newer commit, so its draft may be for the older one; %s", rec.Handle, again)
	case !reviewdraft.ValidCommit(rec.DraftEpochSHA):
		return refuseReview(clidoc.ReasonDraftNotCurrent, "the staged record of %s names no full commit; %s", rec.Handle, again)
	}
	return nil
}

// checkReviewQuiet refuses a review whose session may still be writing its
// draft. The session is quiet when its turn is over, as its job state or
// Claude Code's listing reads it, or when nothing of it runs: Claude Code's
// listing was read and shows no running session of this review, and the
// process listing was read and shows no process in its instance. A session
// that isn't listed, or a listing that failed, shows nothing on its own.
func checkReviewQuiet(ctx context.Context, root, jobsDir, instance string, rec watch.StagedRecord) error {
	cantTell := func(why string) error {
		return refuseReview(clidoc.ReasonDraftNotCurrent, "niwa can't tell whether the session of %s is still working on the draft (%s); try again once it has finished or stopped", rec.Handle, why)
	}
	act := recordJobActivity(jobsDir, rec)
	cc := newClaudeCalls(root)
	defer cc.Close()
	rows, err := removalpass.ListClaudeSessionsFunc(removalpass.WithClaudeCalls(ctx, cc))
	if err != nil {
		if watch.ClassifySessionActivity(act) == watch.ActivityDetachedIdle {
			return nil
		}
		return cantTell("Claude Code's session list can't be read")
	}
	var row removalpass.ClaudeSessionRow
	if workspace.ValidSessionID(rec.SessionID) {
		row, _ = findSessionRow(rows, rec.SessionID)
	}
	activity := activityOf(row, act)
	if activity == activityIdle {
		return nil
	}
	if row.Running() {
		switch activity {
		case activityBusy:
			return refuseReview(clidoc.ReasonDraftNotCurrent, "the session of %s is in the middle of a turn and may still be writing the draft; try again once it finishes", rec.Handle)
		case activityAwaitingInput, activityAttached:
			return refuseReview(clidoc.ReasonDraftNotCurrent, "the session of %s is waiting on a person and may still change the draft; answer or stop it, then try again", rec.Handle)
		}
		return cantTell("it is running in a state niwa doesn't know")
	}
	for _, r := range removalpass.SessionsRootedAtInstance(rows, instance, rec.SessionID) {
		if r.Running() {
			return refuseReview(clidoc.ReasonDraftNotCurrent, "another session is running in the instance of %s and may change the draft; stop it, then try again", rec.Handle)
		}
	}
	procs := reviewProcessListingFunc(ctx, root)
	if procs == nil || procs.Err != nil {
		return cantTell("it isn't listed as running, and the running processes can't be read")
	}
	if in := procs.Within(instance); len(in) > 0 {
		return refuseReview(clidoc.ReasonDraftNotCurrent, "process %d still runs in the instance of %s and may change the draft; try again once it exits", in[0].PID, rec.Handle)
	}
	return nil
}

// captureReviewDraft reads the JSON draft in instance and returns it parsed,
// with what identifies the file it came from. It writes nothing. The refusals:
//
//   - no file: draft-missing;
//   - a link at any part of the path, a hard link, anything but a regular
//     file, another user's file or one over sessionlist.ReviewDraftReadLimit:
//     draft-unsafe-path;
//   - a file that opened but can't be read: draft-unreadable, exit 8;
//   - a document that isn't a draft, or one for another commit: draft-invalid;
//   - any other failure to open: an error naming the cause.
func captureReviewDraft(instance string, rec watch.StagedRecord) (reviewdraft.Draft, reviewdraft.Source, error) {
	fail := func(err error) (reviewdraft.Draft, reviewdraft.Source, error) {
		return reviewdraft.Draft{}, reviewdraft.Source{}, err
	}
	f, fi, err := openCapturableDraft(instance, rec.Handle)
	if err != nil {
		return fail(err)
	}
	defer f.Close()
	// One byte past the cap tells a file that grew since the fstat.
	data, err := io.ReadAll(io.LimitReader(sessionlist.ReviewDraftReader(f), sessionlist.ReviewDraftReadLimit+1))
	if err != nil {
		return fail(newDraftUnreadableRefusal(rec.Handle))
	}
	if len(data) > sessionlist.ReviewDraftReadLimit {
		return fail(draftTooLarge(rec.Handle))
	}
	d, err := reviewdraft.Parse(data)
	if err != nil {
		return fail(refuseReview(clidoc.ReasonDraftInvalid, "the draft of %s can't be used: %v", rec.Handle, err))
	}
	if d.ReviewedCommit != rec.DraftEpochSHA {
		return fail(refuseReview(clidoc.ReasonDraftInvalid, "the draft of %s can't be used: reviewed_commit: it is %s, and the review was staged at %s", rec.Handle, d.ReviewedCommit, rec.DraftEpochSHA))
	}
	return d, reviewdraft.SourceOf(fi), nil
}

func draftTooLarge(handle string) error {
	return refuseReview(clidoc.ReasonDraftUnsafePath, "the draft of %s is larger than %d MiB; nothing was captured", handle, sessionlist.ReviewDraftReadLimit>>20)
}

// openCapturableDraft opens the JSON draft in instance and refuses every file
// niwa must not copy, judged on the open handle.
func openCapturableDraft(instance, handle string) (*os.File, os.FileInfo, error) {
	f, fi, err := sessionlist.OpenInstanceFile(instance, reviewdraft.DraftFileName)
	if err != nil {
		return nil, nil, classifyDraftOpen(handle, err)
	}
	unsafe := ""
	switch {
	case !fi.Mode().IsRegular():
		unsafe = "isn't a regular file"
	case !hostdir.SingleLink(fi):
		unsafe = "has more than one hard link"
	case !reviewDraftOwned(fi):
		unsafe = "belongs to another user"
	case fi.Size() > sessionlist.ReviewDraftReadLimit:
		f.Close()
		return nil, nil, draftTooLarge(handle)
	}
	if unsafe != "" {
		f.Close()
		return nil, nil, refuseReview(clidoc.ReasonDraftUnsafePath, "the draft of %s %s; nothing was captured", handle, unsafe)
	}
	return f, fi, nil
}

// classifyDraftOpen turns sessionlist.OpenInstanceFile's error into the capture's answer.
// Only a missing file is a missing draft: an instance that can't be opened,
// and a cause niwa doesn't expect, such as a file it may not read or too many
// open files, stay errors.
func classifyDraftOpen(handle string, err error) error {
	link := errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR)
	switch {
	case errors.Is(err, sessionlist.ErrDraftUnreadable):
		return newDraftUnreadableRefusal(handle)
	case errors.Is(err, sessionlist.ErrInstanceDir) && link:
		return refuseReview(clidoc.ReasonDraftUnsafePath, "the instance of %s is a link or isn't a directory; nothing was captured", handle)
	case errors.Is(err, sessionlist.ErrInstanceDir):
		return fmt.Errorf("niwa: error: the instance of %s can't be opened: %w", handle, err)
	case errors.Is(err, fs.ErrNotExist):
		return refuseReview(clidoc.ReasonDraftMissing, "the review %s has no %s yet", handle, reviewdraft.DraftFileName)
	case link, errors.Is(err, unix.EXDEV), errors.Is(err, unix.ENXIO), errors.Is(err, sessionlist.ErrDraftNotBeneath):
		return refuseReview(clidoc.ReasonDraftUnsafePath, "the draft of %s is a link, or isn't a regular file inside its instance; nothing was captured", handle)
	}
	return fmt.Errorf("niwa: error: the draft of %s can't be opened: %w", handle, err)
}

// instanceDraftState says how the file in instance now compares with the one
// captured, from fstat alone: the file isn't read again.
func instanceDraftState(instance string, captured reviewdraft.Source) string {
	f, fi, err := sessionlist.OpenInstanceFile(instance, reviewdraft.DraftFileName)
	switch {
	case errors.Is(err, fs.ErrNotExist) && !errors.Is(err, sessionlist.ErrInstanceDir):
		return clidoc.InstanceDraftGone
	case err != nil:
		return clidoc.InstanceDraftUnreadable
	}
	defer f.Close()
	if captured.Same(reviewdraft.SourceOf(fi)) {
		return clidoc.InstanceDraftCaptured
	}
	return clidoc.InstanceDraftNewer
}
