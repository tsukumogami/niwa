package launchplan

import (
	"slices"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

// wakeTable is WakePermissionMode written out by hand, one row for each
// recorded mode and one cell for each mode current policy can give, in the
// order of wakeColumns. "keeps" is a worker that goes on in its recorded mode;
// any other cell is the mode it is brought back in instead.
var (
	wakeColumns = []string{"", "default", "plan", "acceptEdits", "auto", "dontAsk", "bypassPermissions"}
	wakeTable   = map[string][]string{
		"":                  {"keeps", "keeps", "plan", "keeps", "keeps", "dontAsk", "keeps"},
		"default":           {"keeps", "keeps", "plan", "keeps", "keeps", "dontAsk", "keeps"},
		"plan":              {"keeps", "keeps", "keeps", "keeps", "keeps", "keeps", "keeps"},
		"acceptEdits":       {"default", "default", "plan", "keeps", "default", "dontAsk", "keeps"},
		"auto":              {"default", "default", "plan", "default", "keeps", "dontAsk", "keeps"},
		"dontAsk":           {"keeps", "keeps", "plan", "keeps", "keeps", "keeps", "keeps"},
		"bypassPermissions": {"default", "default", "plan", "acceptEdits", "auto", "dontAsk", "keeps"},
	}
)

func TestWakePermissionMode_EveryPair(t *testing.T) {
	for _, mode := range append([]string{""}, config.DispatchPermissionModes...) {
		if _, ok := wakeTable[mode]; !ok || !slices.Contains(wakeColumns, mode) {
			t.Errorf("the table has no row or no column for %q, a mode dispatch launches in", mode)
		}
	}
	for recorded, cells := range wakeTable {
		for i, current := range wakeColumns {
			mode, kept := WakePermissionMode(recorded, current)
			want, wantKept := cells[i], cells[i] == "keeps"
			if wantKept {
				want = recorded
				if recorded == "" && current == "auto" {
					// Spelled out, so the agent's own settings can't
					// name a looser one.
					want = "default"
				}
			}
			if mode != want || kept != wantKept {
				t.Errorf("recorded %q under %q: %q, kept %v; want %q, kept %v", recorded, current, mode, kept, want, wantKept)
			}
		}
	}
}
