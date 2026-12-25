package cli

import (
	"fmt"
	"io"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// reportKeptUnit prints one line for a unit the pass kept, naming the
// instance and either the first keeping check and what it saw, or the
// reason an acting step refused. The instance's contents are agent-written,
// so the name, the evidence and the reason pass through
// removal.ScrubEvidence: terminal control sequences and credentials removed,
// and the result bounded.
func reportKeptUnit(w io.Writer, k removalpass.KeptUnit) {
	if k.Reason != "" {
		fmt.Fprintf(w, "niwa: kept %s: %s\n",
			removal.ScrubEvidence(k.Name, 80),
			removal.ScrubEvidence(k.Reason, removalpass.GateReasonMax))
		return
	}
	fmt.Fprintf(w, "niwa: kept %s: %s\n",
		removal.ScrubEvidence(k.Name, 80),
		removalpass.KeptCheckLine(k.Check))
}
