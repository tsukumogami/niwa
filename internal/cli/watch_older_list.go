package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/watch"
)

// A review staged by an older niwa keeps the list of withheld variables it was
// staged with. When Claude Code sets a variable that list lacks, the review can
// use no tool and ends its turn without a draft. niwa doesn't wake such a
// review, and once it is removed a head it has no draft for is staged again.

// missingFromList returns the names every session this niwa stages has on its
// list and listed doesn't.
func missingFromList(listed []string) []string {
	return slices.DeleteFunc(namesWithheldFromCommands(nil), func(n string) bool { return slices.Contains(listed, n) })
}

// hasOlderList reports whether rec is a review staged with a list that lacks
// one of those names. A record with no list at all is errStagedEarlier's. A
// halted review isn't one either: its last wake may have gone out, so which
// commit its draft is for can't be told, and it is never woken as it is.
func hasOlderList(rec watch.StagedRecord) bool {
	return !rec.IsDocument() && rec.ContinuationHalted == "" && rec.ReadPlaces != nil && len(missingFromList(rec.ReadPlaces.Withheld)) > 0
}

// olderReview is what niwa can tell of the draft of a review with an older list.
type olderReview struct {
	// drafted is the head the draft is for, "" when there is no draft.
	drafted string
	// unread is why it can't be told whether there is a draft, "" when it can.
	unread string
}

// readOlderReview reads rec's draft, and returns nil for a session without an
// older list. Call it before anything of the review is removed.
func readOlderReview(rec watch.StagedRecord) *olderReview {
	if !hasOlderList(rec) {
		return nil
	}
	if rec.DispatchedSHA == "" {
		return &olderReview{unread: "its record names no commit"}
	}
	present, unread := draftPresence(rec)
	if unread != "" || !present {
		return &olderReview{unread: unread}
	}
	drafted := watch.RecordDraftedCommit(rec)
	if draft, err := sessionlist.ReadReviewDraft(rec); err != nil || draftWrittenSinceDelivery(rec, draft) {
		drafted = rec.DispatchedSHA
	}
	return &olderReview{drafted: drafted}
}

// draftPresence reports whether rec's draft is there, or why that can't be
// told. No draft is an instance that is there and holds no file at the draft's
// path, or an empty one; anything else niwa can't read as a draft is unread.
func draftPresence(rec watch.StagedRecord) (present bool, unread string) {
	digest, err := reviewDraftDigest(rec)
	if err != nil {
		return false, watch.SanitizeErrorLine(err.Error())
	}
	if digest != "" {
		return true, ""
	}
	if fi, err := os.Lstat(rec.InstancePath); err != nil || !fi.IsDir() {
		return false, "its instance is gone or can't be read"
	}
	path := filepath.Join(rec.InstancePath, watch.DefaultDraftRelPath)
	if rec.DraftPath != "" && filepath.Clean(rec.DraftPath) != path {
		return false, "its record names another place for the draft, and there's none niwa can read there"
	}
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) || err == nil && fi.Mode().IsRegular() && fi.Size() == 0 {
		return false, ""
	}
	return false, "something at its draft's path can't be read as one"
}

// settle brings the pull request's handled mark in line with o. Call it only
// once the review's record is gone: a pull request with no mark is staged even
// beside a review that is still there. The caller holds the workspace's pass
// lock, as the handled list is read, changed and written whole.
func (o *olderReview) settle(out io.Writer, root string, rec watch.StagedRecord) {
	if o == nil {
		return
	}
	pr := fmt.Sprintf("%s/%s#%d", rec.Owner, rec.Repo, rec.Number)
	head := watch.RecordHeadCommit(rec)
	if o.unread != "" {
		fmt.Fprintf(out, "niwa watch: %s stays recorded as reviewed at the commit its review was last given: whether that review had a draft couldn't be read (%s)\n", pr, o.unread)
		return
	}
	if o.drafted == head {
		return
	}
	changed, err := watch.ForgetHandled(root, rec.Owner, rec.Repo, rec.Number, rec.DispatchedSHA, o.drafted)
	if err != nil {
		fmt.Fprintf(out, "niwa watch: warning: %s stays recorded as reviewed, though its review had no draft for %s: %s\n",
			pr, shortSHA(head), watch.SanitizeErrorLine(err.Error()))
		return
	}
	if !changed {
		return // a later step recorded another commit, and that stands
	}
	fmt.Fprintf(out, "niwa watch: the review of %s had no draft for %s, so niwa stages it again while its review is still requested\n", pr, shortSHA(head))
}

// olderListText says why niwa doesn't wake rec, a review with an older list,
// and what to do about it.
func olderListText(rec watch.StagedRecord) string {
	o := readOlderReview(rec)
	head := watch.RecordHeadCommit(rec)
	draft := "It has no draft. Have"
	switch {
	case o.unread != "":
		draft = fmt.Sprintf("Whether it has a draft couldn't be read (%s), so look in %s first. Then have", o.unread, rec.InstancePath)
	case o.drafted != "":
		draft = fmt.Sprintf("Its draft in %s is for %s. Read it and copy what you want to keep, but leave the file there: discarding the review removes it. Then have",
			rec.InstancePath, shortSHA(o.drafted))
	}
	next := freshReviewAfterDiscard
	if head != rec.DispatchedSHA || o.unread == "" && o.drafted != head {
		next = "a later pass stages the pull request again at its current commit"
	}
	return fmt.Sprintf("an older niwa staged this review without %s among the variables it keeps from commands. "+
		"Where Claude Code sets one of those, the review can use no tool, so niwa doesn't wake it. %s a person run niwa watch discard %s from a terminal. Once it's gone, %s",
		strings.Join(missingFromList(rec.ReadPlaces.Withheld), ", "), draft, rec.Handle, next)
}

// sayOlderList prints olderListText once per review, when its session is idle
// and it has no draft for the pull request's head. The record is read again,
// as recordPruneState has just written it. The caller holds the instance's
// lock.
func sayOlderList(out io.Writer, root, handle string, facts *reviewFactsPass) {
	rec, err := watch.LoadStagedRecord(root, handle)
	if err != nil || rec.StagedEarlierSaid {
		return
	}
	o := readOlderReview(rec)
	if o == nil || o.unread == "" && o.drafted == watch.RecordHeadCommit(rec) || !facts.sessionIdle(rec) {
		return
	}
	fmt.Fprintf(out, "niwa watch: kept %s (handle %s): %s\n", stagedLabel(rec), handle, olderListText(rec))
	rec.StagedEarlierSaid = true
	// A note that can't be written means the next pass says it again.
	_ = saveStagedRecordFunc(root, rec)
}
