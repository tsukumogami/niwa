package cli

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// errNoStagedReview is a watch mapping that no staged review record names.
// The pass skips it: a mapping alone isn't trusted, so a session is acted on
// only with the record niwa watch wrote when it staged the review.
var errNoStagedReview = errors.New("no staged review record names this session")

// wakeResolveReview builds the view of one niwa watch review from the staged
// record that names sessionID, a variable so a test can stand in for it. The
// view is the one niwa watch's continuation builds: Staged set, no launch
// record, the Claude launch spec, the dispatch unset list, and credentials
// withheld. The record's ids and instance path are checked as the
// continuation checks them, and the instance must be the one the mapping
// names.
var wakeResolveReview = resolveWakeReview

func resolveWakeReview(root, sessionID, mappedInstance string) (workerView, error) {
	handles, err := watch.ListStagedHandles(root)
	if err != nil {
		return workerView{}, fmt.Errorf("the staged reviews can't be listed: %w", err)
	}
	for _, h := range handles {
		rec, err := watch.LoadStagedRecord(root, h)
		if err != nil || rec.IsDocument() || rec.SessionID != sessionID {
			continue
		}
		if !workspace.ValidSessionID(rec.SessionID) || !watch.IsSafeHandle(rec.ShortID) {
			return workerView{}, fmt.Errorf("the staged review's session id or short id isn't one niwa passes to a command")
		}
		if rec.InstancePath == "" || !filepath.IsAbs(rec.InstancePath) {
			return workerView{}, fmt.Errorf("the staged review has no absolute instance path")
		}
		inst := filepath.Clean(rec.InstancePath)
		if mappedInstance != "" && filepath.Clean(mappedInstance) != inst {
			return workerView{}, fmt.Errorf("the review's watch mapping names another instance than its staged record")
		}
		_, unset := loadDispatchEnvLists(root)
		staged := rec
		return workerView{
			SessionID:           rec.SessionID,
			ShortID:             rec.ShortID,
			InstancePath:        inst,
			Staged:              &staged,
			Root:                root,
			Spec:                claudeLaunchSpec(),
			Unset:               unset,
			WithholdCredentials: true,
		}, nil
	}
	return workerView{}, errNoStagedReview
}

// dispatchID is the dispatch id of v's launch record, empty for a view with
// none, as a review's.
func (v workerView) dispatchID() string {
	if v.Record == nil {
		return ""
	}
	return v.Record.DispatchID
}
