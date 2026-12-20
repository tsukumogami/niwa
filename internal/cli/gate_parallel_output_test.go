package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// TestGateParallelOutputOnProtectedPaths: a file parallel writes itself is a
// gate write when it is a protected one, its own configuration included, and
// an output path holding a replace string is unresolved, protected directory
// or not.
func TestGateParallelOutputOnProtectedPaths(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		"parallel --results ~/.parallel/{} echo ::: config",
		"parallel --results .claude/{} echo ::: settings.json",
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictDeny, "unresolved")
	}
	for c, own := range map[string]bool{
		"parallel --joblog .claude/settings.json echo ::: a":    false,
		"parallel --joblog +.claude/settings.json echo ::: a":   false,
		"parallel --joblog ~/.parallel/config echo ::: a":       true,
		"parallel --joblog ~/.parallel/jobs.log echo ::: a":     true,
		"parallel --results ~/.parallel/out echo ::: a":         true,
		"parallel -q --joblog ~/.parallel/config echo {} ::: a": true,
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		if doc.Verdict != gate.VerdictDeny || !slices.Contains(doc.Operations, "gate-write") {
			t.Errorf("%s: verdict %q operations %v, want a gate-write deny", c, doc.Verdict, doc.Operations)
		}
		if got := strings.Contains(doc.Reason, "GNU parallel's configuration"); got != own {
			t.Errorf("%s: reason %q names parallel's configuration: %v, want %v", c, doc.Reason, got, own)
		}
	}
}
