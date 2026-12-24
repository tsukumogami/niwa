package removalpass

import (
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/reviewhead"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// LoadReviewHeads reads the review-head record of the instance at
// instancePath from niwa's host store, bound to the creation time its state
// records, for the removal rule's Unit. An instance that isn't a review
// instance has none. A review instance whose record, or creation time,
// can't be read gets the reason back, which keeps it.
func LoadReviewHeads(workspaceRoot, instancePath string) ([]removal.ReviewHead, string) {
	if !workspace.IsReviewInstance(instancePath) {
		return nil, ""
	}
	created, err := removal.InstanceCreated(instancePath)
	if err != nil {
		return nil, reviewhead.ErrUnreadable.Error() + ": the instance's creation time can't be read: " + err.Error()
	}
	heads, err := reviewhead.Load(enginebase.HomeDir(), workspaceRoot, filepath.Base(instancePath), created)
	if err != nil {
		return nil, err.Error()
	}
	out := make([]removal.ReviewHead, 0, len(heads))
	for _, h := range heads {
		out = append(out, removal.ReviewHead{Repo: h.Repo, Commit: h.Commit})
	}
	return out, ""
}
