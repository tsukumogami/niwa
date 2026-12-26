package sessionlist

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// ReviewDraftInfo is what a no-follow look at a review's draft file found.
type ReviewDraftInfo struct {
	// Present is true when the draft is a regular file larger than zero
	// bytes beneath the review's instance, with no link at any component; a
	// link, a FIFO, a directory, an empty file, a path outside the instance
	// or no file is no draft.
	Present bool
	ModTime time.Time
}

// ReadReviewDraft looks at rec's draft file through the same open niwa watch
// draft reads it with (OpenReviewDraft), keeping none of its bytes, so the
// listing's has_draft and the command never disagree about a draft. A draft
// that is there but can't be read is an error wrapping ErrDraftUnreadable,
// with Present false.
func ReadReviewDraft(rec watch.StagedRecord) (ReviewDraftInfo, error) {
	d, err := OpenReviewDraft(rec, false)
	if err != nil {
		return ReviewDraftInfo{}, err
	}
	return ReviewDraftInfo{Present: d.Present, ModTime: d.ModTime}, nil
}

// StagedReviewRecords returns the review records staged under root, ordered
// by handle. A store that can't be listed, and a record that can't be read,
// give no row.
func StagedReviewRecords(root string) []watch.StagedRecord {
	return slices.DeleteFunc(StagedSessionRecords(root), watch.StagedRecord.IsDocument)
}

// StagedSessionRecords is StagedReviewRecords with the document sessions'
// records too.
func StagedSessionRecords(root string) []watch.StagedRecord {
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

// ReadStagedReviewRecords is StagedReviewRecords for a caller that decides on
// the answer whether something may go: a store that can't be read is an error
// instead of no records. A single record that is damaged, or gone since the
// listing, still gives no row; removalpass.ReadReviewKeeps answers for those.
func ReadStagedReviewRecords(root string) ([]watch.StagedRecord, error) {
	handles, err := watch.ListStagedHandles(root)
	if err != nil {
		return nil, fmt.Errorf("listing the staged review records: %w", err)
	}
	var recs []watch.StagedRecord
	for _, h := range handles {
		rec, err := watch.LoadStagedRecord(root, h)
		if errors.Is(err, config.ErrConfigDirMissing) || errors.Is(err, config.ErrConfigDirBusy) {
			return nil, err
		}
		if err != nil || rec.IsDocument() {
			continue
		}
		recs = append(recs, rec)
	}
	sort.Slice(recs, func(i, j int) bool { return recs[i].Handle < recs[j].Handle })
	return recs, nil
}

// ReviewSessionRow is the niwa sessions row of one staged review, built from
// its record and a look at its draft file. Its agent is ObservedAgent: niwa
// watch reads a review's liveness from that agent's job state, the same read
// the session watcher makes, so the row names the agent that read is for.
func ReviewSessionRow(root string, rec watch.StagedRecord, now time.Time, warn *GraceWarning) Row {
	row := Row{
		Exists:       SessionExistsUnknown,
		DispatchRole: clidoc.DispatchRoleNone,
		SessionRole:  watch.RecordSessionRole(rec),
	}
	if enginebase.ValidSessionID(rec.SessionID) {
		row.Session.SessionID = rec.SessionID
		row.Exists = sessionExists(workspace.SessionMapping{
			SessionID:    rec.SessionID,
			Agent:        ObservedAgent,
			InstancePath: rec.InstancePath,
		}, now, warn)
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
	row.Session.Agent = ObservedAgent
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
	draft, draftErr := ReadReviewDraft(rec)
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
	if HasReviewNeedFields(rec) && watch.ValidateReviewNeedFields(rec) != nil {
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
		review.Note = joinNoteTexts(ReviewNeedNoteText(rec), ReviewAnswerNoteText(rec))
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

// HasReviewNeedFields reports whether rec holds any of the koto side of a
// review's needs.
func HasReviewNeedFields(rec watch.StagedRecord) bool {
	return rec.KotoSession != "" || len(rec.Needs) > 0 || len(rec.WaitNames) > 0 || rec.WaitID != "" ||
		rec.PendingRaise != nil || rec.LastAttempt != nil || rec.NeedNote != nil
}

// ReviewNeedNoteText is what niwa sessions says about rec's need note, or ""
// when it says nothing. A clear note says nothing while the wait it names is
// still the one the pass last saw in effect: the answer's wake can still
// come. A replace note shows though the shared wait is in effect.
func ReviewNeedNoteText(rec watch.StagedRecord) string {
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

// ReviewAnswerNoteText is what niwa sessions says about rec's answer note,
// or "" when it has none.
func ReviewAnswerNoteText(rec watch.StagedRecord) string {
	n := rec.AnswerNote
	if n == nil {
		return ""
	}
	handle, ok := clidoc.Clean(rec.Handle)
	if !ok || !watch.IsSafeHandle(handle) {
		handle = "<handle>"
	}
	need := "A need"
	if watch.ValidNeedIdentity(n.Need) {
		need = "Need " + n.Need
	}
	cmd := "niwa retask -- " + handle + " <text>"
	switch n.Cause {
	case watch.AnswerCauseOwnWords:
		return need + " was answered in a person's own words, which niwa doesn't pass on, so the review didn't get them. Send them as a follow-up: " + cmd + "."
	case watch.AnswerCauseMismatch:
		return need + " was answered, but its question or option isn't in the form niwa raised it, so the review didn't get the answer. Tell it in a follow-up: " + cmd + "."
	}
	return ""
}

// joinNoteTexts joins the non-empty notes with a space.
func joinNoteTexts(notes ...string) string {
	var out []string
	for _, n := range notes {
		if n != "" {
			out = append(out, n)
		}
	}
	return strings.Join(out, " ")
}
