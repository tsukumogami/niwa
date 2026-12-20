package cli

import (
	"fmt"
	"io"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// reviewKeep is why a reap or a retire leaves a niwa watch review's
// instance in place: the staged review record that names it, or a reason
// niwa can't tell whether one does. Answer is clidoc.AnswerHeld for a review
// its record names and clidoc.AnswerCouldNotCheck for the two fail-closed
// cases.
type reviewKeep struct {
	Reason string
	Answer string
}

// reviewKeeps is every instance a staged review keeps from the reap and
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
// Document records are not reviews and add no keep.
type reviewKeeps struct {
	byPath map[string]reviewKeep
	// unreadable is the reason every review instance is kept, empty when
	// every staged record read.
	unreadable string
}

// readReviewKeeps reads the staged records under root and the mappings
// given, and returns the keeps. It writes nothing.
func readReviewKeeps(root string, mappings []workspace.SessionMapping) reviewKeeps {
	k := reviewKeeps{byPath: map[string]reviewKeep{}}
	handles, err := watch.ListStagedHandles(root)
	if err != nil {
		// The error goes last: the printed reason is cut at 200 characters,
		// and a path in it mustn't push out what the line asks of a person.
		k.unreadable = fmt.Sprintf("the staged review records can't be listed, so niwa can't tell which review instances they name; niwa watch discard removes a review (%v)", err)
		handles = nil
	}
	recorded := map[string]bool{}
	for _, h := range handles {
		rec, err := watch.LoadStagedRecord(root, h)
		if err != nil {
			if k.unreadable == "" {
				k.unreadable = fmt.Sprintf("staged review record %s can't be read, so niwa can't tell which review instance it names; niwa watch discard removes a review (%v)", h, err)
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
			if k.unreadable == "" {
				k.unreadable = fmt.Sprintf("staged review record %s names no absolute instance path, so niwa can't tell which review instance it names; niwa watch discard removes a review", h)
			}
			continue
		}
		// The record's path as its readers list the instance. One that can't
		// be resolved might name any of them, so it fails closed the same way.
		path, err := workspace.PathUnderRoot(root, rec.InstancePath)
		if err != nil {
			if k.unreadable == "" {
				k.unreadable = fmt.Sprintf("the instance path staged review record %s names can't be resolved, so niwa can't tell which review instance it names; niwa watch discard removes a review (%v)", h, err)
			}
			continue
		}
		recorded[h] = true
		if workspace.ValidSessionID(rec.SessionID) {
			recorded[rec.SessionID] = true
		}
		k.byPath[filepath.Clean(path)] = reviewKeep{
			Reason: fmt.Sprintf("it is the staged review for %s (handle %s); niwa watch discard %s removes it", stagedReviewLabel(rec), rec.Handle, rec.Handle),
			Answer: clidoc.AnswerHeld,
		}
	}
	for _, m := range mappings {
		if m.Origin != workspace.MappingOriginWatch || m.InstancePath == "" {
			continue
		}
		path := filepath.Clean(m.InstancePath)
		if _, ok := k.byPath[path]; ok || recorded[m.SessionID] {
			continue
		}
		if k.unreadable != "" {
			k.byPath[path] = reviewKeep{Reason: k.unreadable, Answer: clidoc.AnswerCouldNotCheck}
			continue
		}
		k.byPath[path] = reviewKeep{
			Reason: fmt.Sprintf("its watch mapping names session %s, but no staged review record names that session, so niwa can't tell whether the review was discarded", m.SessionID),
			Answer: clidoc.AnswerCouldNotCheck,
		}
	}
	return k
}

// passReviewKeeps reads the keeps for a reap pass. A mapping store that
// can't be listed ends the pass, as it does at selection.
func passReviewKeeps(root string) (reviewKeeps, error) {
	mappings, err := workspace.ListSessionMappings(root)
	if err != nil {
		return reviewKeeps{}, fmt.Errorf("listing session mappings: %w", err)
	}
	return readReviewKeeps(root, mappings), nil
}

// reportReviewKeeps prints, once per acting pass, the instances on disk a
// staged review keeps: one line naming the staged reviews, and one line per
// reason for the instances kept because niwa couldn't check. A pass with
// none prints nothing. Names and reasons come from records and instances,
// so each passes removal.ScrubEvidence where it is printed.
func reportReviewKeeps(w io.Writer, root string, k reviewKeeps) {
	if len(k.byPath) == 0 && k.unreadable == "" {
		return
	}
	records, err := workspace.EnumerateInstanceRecords(root)
	if err != nil {
		return
	}
	var spared []sparedInstance
	for _, rec := range records {
		keep, ok := k.keeps(rec.Path)
		if !ok {
			continue
		}
		spared = append(spared, sparedInstance{Name: filepath.Base(rec.Path), Reason: keep.Reason, Answer: keep.Answer})
	}
	var held, failed []sparedInstance
	for _, s := range spared {
		if s.Answer == clidoc.AnswerCouldNotCheck {
			failed = append(failed, s)
		} else {
			held = append(held, s)
		}
	}
	for _, s := range held {
		fmt.Fprintf(w, "niwa: kept %s: %s\n", removal.ScrubEvidence(s.Name, 80), removal.ScrubEvidence(s.Reason, 200))
	}
	reportSparedInstances(w, failed)
}

// stagedReviewLabel is the pull request a review record stages, as
// owner/repo#number.
func stagedReviewLabel(rec watch.StagedRecord) string {
	return fmt.Sprintf("%s/%s#%d", rec.Owner, rec.Repo, rec.Number)
}

// keeps reports whether the instance at path is kept, and why. With a
// staged record unread, every instance recorded as a review instance is
// kept on that reason.
func (k reviewKeeps) keeps(path string) (reviewKeep, bool) {
	path = filepath.Clean(path)
	if keep, ok := k.byPath[path]; ok {
		return keep, true
	}
	if k.unreadable != "" && workspace.IsReviewInstance(path) {
		return reviewKeep{Reason: k.unreadable, Answer: clidoc.AnswerCouldNotCheck}, true
	}
	return reviewKeep{}, false
}
