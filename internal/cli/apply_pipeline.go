package cli

import (
	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/config"
)

// applyPipelineAnnotation marks a niwa command whose run reaches the apply
// pipeline: it fetches the workspace config, the overlay or the personal
// config, or runs repo setup scripts. A role entry naming such a command is
// refused at load, so a role can never re-apply the workspace from config
// someone else controls. TestApplyPipelineAnnotations fails when one of the
// known pipeline commands lacks it.
const applyPipelineAnnotation = "niwa.apply-pipeline"

func init() {
	config.SetApplyPipelineCommands(applyPipelineCommandNames)
}

// applyPipelineCommandNames walks the command tree and names every command
// carrying the pipeline annotation. It runs when roles are filtered, after
// every command has been added.
func applyPipelineCommandNames() []string {
	var out []string
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Annotations[applyPipelineAnnotation] == "true" {
			out = append(out, c.Name())
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(rootCmd)
	return out
}
