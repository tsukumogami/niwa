package removalpass

import (
	"fmt"
	"io"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
)

// ReportInstanceLockKept prints the line a pass that spares an instance on its
// lock prints, in the shape the removal gate's spare lines have. The instance's
// name and the reason, which carries the holder line read from the lock file,
// both pass removal.ScrubEvidence first.
func ReportInstanceLockKept(w io.Writer, instancePath string, err error) {
	fmt.Fprintf(w, "niwa: kept %s: %s: %s\n",
		removal.ScrubEvidence(filepath.Base(instancePath), 80), removal.ScrubEvidence(KeptWord(clidoc.AnswerCouldNotCheck), 20),
		removal.ScrubEvidence(instancelock.Reason(err), 200))
}
