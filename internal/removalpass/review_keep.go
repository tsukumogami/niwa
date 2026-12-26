package removalpass

import (
	"fmt"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/testfault"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// reviewKeep is why a reap or a retire leaves a niwa watch review's
// instance in place: the staged review record that names it, or a reason
// niwa can't tell whether one does. Answer is clidoc.AnswerHeld for a review
// its record names and clidoc.AnswerCouldNotCheck for the two fail-closed
// cases. StoreUnread is true when the staged records as a whole can't be read,
// so that nothing is known about this instance in particular.
type reviewKeep struct {
	Reason      string
	Answer      string
	StoreUnread bool
}

// ReviewKeeps is every instance a staged review keeps from the reap and
// retire, read once from the staged records and the session mappings.
//
// A review's instance stays while its staged record is in place, whether or
// not a session mapping names it and whether or not its Claude Code session
// still exists: niwa watch discard is the one way to remove a review. The
// keep fails closed in two cases. A staged record that can't be read or
// decoded (or a record store that can't be listed) could name any review
// instance, so every instance recorded as a review instance and every
// instance a watch mapping names is kept. A watch mapping whose staged
// record is missing keeps the instance it names, since niwa can't tell
// whether that review was discarded or its record lost.
//
// While the store as a whole can't be read (config.StoreUnread), which reviews
// are staged isn't known at all, and every instance is kept.
//
// Document records are not reviews and add no keep.
type ReviewKeeps struct {
	ByPath map[string]reviewKeep
	// unreadable is the reason every review instance is kept, empty when
	// every staged record read.
	Unreadable string
	// storeErr is the config.StoreUnread error of the staged records' store,
	// nil when it could be read.
	storeErr error
}

// ReadReviewKeeps reads the staged records under root and the mappings
// given, and returns the keeps. It writes nothing.
func ReadReviewKeeps(root string, mappings []workspace.SessionMapping) ReviewKeeps {
	k := ReviewKeeps{ByPath: map[string]reviewKeep{}}
	handles, err := watch.ListStagedHandles(root)
	if config.StoreUnread(err) {
		return ReviewKeeps{storeErr: err}
	}
	if err != nil {
		// The error goes last: the printed reason is cut at 200 characters,
		// and a path in it mustn't push out what the line asks of a person.
		k.Unreadable = fmt.Sprintf("the staged review records can't be listed, so niwa can't tell which review instances they name; a person runs niwa watch discard from a terminal (%v)", err)
		handles = nil
	}
	recorded := map[string]bool{}
	for _, h := range handles {
		rec, err := watch.LoadStagedRecord(root, h)
		if config.StoreUnread(err) {
			return ReviewKeeps{storeErr: err}
		}
		if err != nil {
			if k.Unreadable == "" {
				k.Unreadable = fmt.Sprintf("staged review record %s can't be read, so niwa can't tell which review instance it names; a person runs niwa watch discard from a terminal (%v)", h, err)
			}
			continue
		}
		if rec.IsDocument() {
			continue
		}
		// A review record that names no absolute instance can't say which
		// instance it keeps: it fails closed like an unreadable one, and
		// its session counts as unrecorded so its watch mapping keeps too.
		if rec.InstancePath == "" || !filepath.IsAbs(rec.InstancePath) {
			if k.Unreadable == "" {
				k.Unreadable = fmt.Sprintf("staged review record %s names no absolute instance path, so niwa can't tell which review instance it names; a person runs niwa watch discard from a terminal", h)
			}
			continue
		}
		// The record's path as its readers list the instance. One that can't
		// be resolved might name any of them, so it fails closed the same way.
		path, err := workspace.PathUnderRoot(root, rec.InstancePath)
		if err != nil {
			if k.Unreadable == "" {
				k.Unreadable = fmt.Sprintf("the instance path staged review record %s names can't be resolved, so niwa can't tell which review instance it names; a person runs niwa watch discard from a terminal (%v)", h, err)
			}
			continue
		}
		recorded[h] = true
		if workspace.ValidSessionID(rec.SessionID) {
			recorded[rec.SessionID] = true
		}
		k.ByPath[filepath.Clean(path)] = reviewKeep{
			Reason: fmt.Sprintf("it is the staged review for %s (handle %s); a person removes it with niwa watch discard %s, from a terminal", StagedReviewLabel(rec), rec.Handle, rec.Handle),
			Answer: clidoc.AnswerHeld,
		}
	}
	for _, m := range mappings {
		if m.Origin != workspace.MappingOriginWatch || m.InstancePath == "" {
			continue
		}
		path := filepath.Clean(m.InstancePath)
		if _, ok := k.ByPath[path]; ok || recorded[m.SessionID] {
			continue
		}
		if k.Unreadable != "" {
			k.ByPath[path] = reviewKeep{Reason: k.Unreadable, Answer: clidoc.AnswerCouldNotCheck}
			continue
		}
		k.ByPath[path] = reviewKeep{
			Reason: fmt.Sprintf("its watch mapping names session %s, but no staged review record names that session, so niwa can't tell whether the review was discarded", m.SessionID),
			Answer: clidoc.AnswerCouldNotCheck,
		}
	}
	return k
}

// PassReviewKeeps reads the keeps for a reap pass. A mapping store that can't
// be listed ends the pass, as it does at selection, and so does a store of
// staged records that can't be read as a whole.
func PassReviewKeeps(root string) (ReviewKeeps, error) {
	mappings, err := workspace.ListSessionMappings(root)
	if err != nil {
		return ReviewKeeps{}, fmt.Errorf("listing session mappings: %w", err)
	}
	_ = testfault.Maybe("reap-staged-reviews")
	keeps := ReadReviewKeeps(root, mappings)
	if keeps.storeErr != nil {
		return ReviewKeeps{}, fmt.Errorf("listing staged review records: %w", keeps.storeErr)
	}
	return keeps, nil
}

// StagedReviewLabel is the pull request a review record stages, as
// owner/repo#number.
func StagedReviewLabel(rec watch.StagedRecord) string {
	return fmt.Sprintf("%s/%s#%d", rec.Owner, rec.Repo, rec.Number)
}

// keeps reports whether the instance at path is kept, and why. With a
// staged record unread, every instance recorded as a review instance is
// kept on that reason, and with the whole store unread every instance is.
func (k ReviewKeeps) Keeps(path string) (reviewKeep, bool) {
	path = filepath.Clean(path)
	if keep, ok := k.ByPath[path]; ok {
		return keep, true
	}
	if k.storeErr != nil {
		return reviewKeep{Reason: fmt.Sprintf("the staged review records can't be read now, so niwa can't tell whether one names it (%v)", k.storeErr), Answer: clidoc.AnswerCouldNotCheck, StoreUnread: true}, true
	}
	if k.Unreadable != "" && workspace.IsReviewInstance(path) {
		return reviewKeep{Reason: k.Unreadable, Answer: clidoc.AnswerCouldNotCheck}, true
	}
	return reviewKeep{}, false
}
