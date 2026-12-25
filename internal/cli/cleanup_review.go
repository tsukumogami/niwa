package cli

import (
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// cleanupReviewRefusal refuses a cleanup target that names a review niwa
// watch staged, since only niwa watch discard also settles its staged record.
// The target may be the review's handle, session id or short id, or name its
// instance. A review whose staged record can't be read is refused too, on the
// reason removalpass.ReadReviewKeeps gives. It returns nil for every other target, and
// for a session store that can't be listed, which resolveSessionTarget
// refuses. It writes nothing.
func cleanupReviewRefusal(root, target string) error {
	m, found, err := resolveReview([]string{root}, verbCleanup, target)
	if err != nil {
		return err
	}
	if found {
		return workerRefuse(verbCleanup, target, clidoc.ReasonNotDispatched,
			"it is the staged review for %s; have a person run niwa watch discard %s from a terminal to remove it",
			removal.ScrubEvidence(removalpass.StagedReviewLabel(m.Record), removalpass.UnitEvidenceMax), m.Record.Handle)
	}
	mappings, err := workspace.ListSessionMappings(root)
	if err != nil {
		return nil
	}
	canonRoot := workspace.CanonicalPath(root)
	var paths []string
	if enginebase.ValidInstanceName(target) {
		paths = append(paths, filepath.Join(canonRoot, target))
	} else if filepath.IsAbs(target) {
		paths = append(paths, filepath.Join(workspace.CanonicalPath(filepath.Dir(filepath.Clean(target))), filepath.Base(target)))
	}
	candidates := sessionlist.JoinCandidates(canonRoot, mappings, nil)
	for _, i := range matchSessionCandidates(canonRoot, candidates, target) {
		if p := candidates[i].InstancePath; p != "" {
			paths = append(paths, p)
		}
	}
	keeps := removalpass.ReadReviewKeeps(root, mappings)
	for _, p := range paths {
		if keep, kept := keeps.Keeps(p); kept {
			return workerRefuse(verbCleanup, target, clidoc.ReasonNotDispatched, "%s", removal.ScrubEvidence(keep.Reason, removalpass.UnitEvidenceMax))
		}
	}
	return nil
}
