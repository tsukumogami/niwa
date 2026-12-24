package cli

import (
	"fmt"
	"io"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// reportReviewKeeps prints, once per acting pass, the instances on disk a
// staged review keeps: one line naming the staged reviews, and one line per
// reason for the instances kept because niwa couldn't check. A pass with
// none prints nothing. Names and reasons come from records and instances,
// so each passes removal.ScrubEvidence where it is printed.
func reportReviewKeeps(w io.Writer, root string, k removalpass.ReviewKeeps) {
	if len(k.ByPath) == 0 && k.Unreadable == "" {
		return
	}
	records, err := workspace.EnumerateInstanceRecords(root)
	if err != nil {
		return
	}
	var spared []removalpass.SparedInstance
	for _, rec := range records {
		keep, ok := k.Keeps(rec.Path)
		if !ok {
			continue
		}
		spared = append(spared, removalpass.SparedInstance{Name: filepath.Base(rec.Path), Reason: keep.Reason, Answer: keep.Answer})
	}
	var held, failed []removalpass.SparedInstance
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
	removalpass.ReportSparedInstances(w, failed)
}
