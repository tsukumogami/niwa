package removalpass

import (
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
)

// discardPolicy is what lets the rule release a unit's discarded paths. Only
// a pass that moves them into the kept set before it removes the instance
// sets it on its policy.
func discardPolicy(workspaceRoot string, cfg *config.WorkspaceConfig) *removal.DiscardPolicy {
	return &removal.DiscardPolicy{
		Ledger: removal.NewLedgerStore(enginebase.HomeDir(), workspaceRoot),
		PatchHeld: func(u removal.Unit, patch removal.DiscardPatch) bool {
			created, err := removal.InstanceCreated(u.InstancePath)
			if err != nil {
				return false
			}
			entry, err := WorkspaceKeptSet(workspaceRoot, cfg, "reap").HeldDiscard(filepath.Base(u.InstancePath), created, func(f removal.KeptEntryFile) bool {
				return f.Path == patch.Path && strings.EqualFold(f.SHA256, patch.SHA256)
			})
			return err == nil && entry != ""
		},
	}
}
