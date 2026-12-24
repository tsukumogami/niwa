package cli

import (
	"strings"

	"github.com/tsukumogami/niwa/internal/agentplan"
)

// dispatchModelFlagHelp is the --model help line. It names the portable
// categories, which are niwa's own vocabulary and the same three words whoever
// is launched, and leaves the versionless names to the agent -- printing one
// agent's list in help text for a flag that reaches whichever agent the
// workspace resolves to would be a lie for the other.
func dispatchModelFlagHelp() string {
	return "model for the worker's main chat loop: a capability category (" +
		strings.Join(agentplan.ModelCategories(), ", ") +
		") or a versionless model name the launched agent accepts; overrides the [global] dispatch_model default. " +
		"With neither set, no --model is passed and the worker runs on the agent's own default model"
}
