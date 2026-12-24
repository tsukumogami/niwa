package cli

import (
	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
)

// claudeLaunchSpec is Claude Code's own launch description, for the paths
// that drive Claude Code specifically rather than whichever agent a
// workspace resolves to. It reads the same table the dispatch path reads, so
// there is still exactly one place that says how Claude Code is launched and
// what its management verbs are.
func claudeLaunchSpec() agentplan.LaunchSpec {
	spec, _ := agentplan.For(agent.AgentClaude).LaunchSpec()
	return spec
}
