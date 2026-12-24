package enginebase

import (
	"os"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
)

// DispatchLaunchSpec resolves an agent's launch description. It is a package
// variable so a test can substitute a description for an agent niwa does not
// ship, which is the only way to tell "the dispatch reads the resolved agent's
// spec" apart from "the dispatch reads a spec". Asserting against the one real
// agent's spec proves the second and not the first, and the difference between
// them is the whole feature.
var DispatchLaunchSpec = func(ag agent.Agent) (agentplan.LaunchSpec, bool) {
	return agentplan.For(ag).LaunchSpec()
}

// HomeDir returns the developer's home directory, or "" when it cannot be
// resolved. A reader of session records treats "" as "no session records",
// which is the same fail-safe the jobs-directory resolution has always taken:
// without a home there is no evidence either way, and a reader with no evidence
// must not answer. The exception is an agent whose own directory variable is
// set: removal.RecordStoreRoot finds its records there with no home.
//
// It is a package variable so a test can point every record-store lookup at a
// fixture home, which is what keeps the reaper's guards from reading -- and
// being slowed by -- whatever the developer running the suite happens to have
// on disk.
var HomeDir = func() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}
