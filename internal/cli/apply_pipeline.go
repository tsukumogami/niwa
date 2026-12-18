package cli

import (
	"sync"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/config"
)

// applyPipelineAnnotation marks a niwa command whose run reaches the apply
// pipeline: it fetches the workspace config, the overlay or the personal
// config, or runs repo setup scripts. A role entry naming such a command is
// refused at load, so a role can never re-apply the workspace from config
// someone else controls. TestApplyPipelineReachersAreAnnotated finds every
// command whose run can reach workspace.NewApplier or
// workspace.ReconcileAndReloadConfig, by what it calls, and fails when one
// lacks it.
const applyPipelineAnnotation = "niwa.apply-pipeline"

// applyPipelineWalkMu serializes walks of the command tree; see
// applyPipelineCommandNames.
var applyPipelineWalkMu sync.Mutex

func init() {
	config.SetApplyPipelineCommands(applyPipelineCommandNames)
}

// applyPipelineCommandNames walks the command tree and names every command
// carrying the pipeline annotation, with its aliases. It runs when roles are
// filtered, after every command has been added. The walk holds a lock:
// cobra's Commands sorts a command's children in place on its first call, so
// two walks at once (concurrent dispatches in one process) would race on that
// sort. The names aren't cached, because tests add commands at run time.
func applyPipelineCommandNames() []string {
	applyPipelineWalkMu.Lock()
	defer applyPipelineWalkMu.Unlock()
	var out []string
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Annotations[applyPipelineAnnotation] == "true" {
			out = append(out, c.Name())
			out = append(out, c.Aliases...)
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(rootCmd)
	return out
}
