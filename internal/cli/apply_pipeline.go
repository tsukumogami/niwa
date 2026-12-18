package cli

import (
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

func init() {
	config.SetApplyPipelineCommands(applyPipelineCommandNames)
}

// applyPipelineCommandNames walks the command tree and names every command
// carrying the pipeline annotation, with its aliases. It runs when roles are
// filtered, after every command has been added.
func applyPipelineCommandNames() []string {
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
