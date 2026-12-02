package cli

import (
	"fmt"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/config"
)

// The dispatch mode is how a worker was dispatched: interactive, a session a
// person will talk to, or auto, one that works alone. `niwa dispatch
// --interactive` marks the first; every other dispatch is the second. The
// mode reaches the worker as NIWA_DISPATCH_MODE (config.DispatchModeEnv) in
// its launch settings env and its process environment, goes on its launch
// record and session mapping beside the profile name, and comes back with it
// on resume and retask. Tools in the worker read it: a question guard lets a
// session's opening turn open a question prompt only when it is exactly
// "interactive".

const dispatchInteractiveFlagUsage = "mark the worker as a session a person will talk to: it launches with NIWA_DISPATCH_MODE=interactive in its settings env and environment, where every other dispatch gets NIWA_DISPATCH_MODE=auto, so a question guard can let its first turn ask. It applies to this launch, is kept on resume and retask, and combines with any --profile and with --detach. It refuses, before anything is provisioned, for an agent whose launch takes no settings document"

// resolveDispatchMode returns the NIWA_DISPATCH_MODE value a dispatch of ag
// launches with: interactive when the flag was given, auto otherwise. The
// flag refuses for an agent whose launch spec has no settings flag, since the
// settings env is the channel the mark has to reach the worker's hooks by,
// and a mark asked for must never be dropped without a word. auto needs no
// settings document: it is the mode every dispatch had before the flag, and
// an agent without one still gets it in its process environment.
func resolveDispatchMode(interactive bool, spec agentplan.LaunchSpec, ag agent.Agent) (string, error) {
	if !interactive {
		return config.DispatchModeAuto, nil
	}
	if spec.Flags.Settings == "" {
		return "", fmt.Errorf("--interactive does not apply to the %q agent: its launch takes no settings document, so %s can't reach its hooks. Dispatch it without --interactive", ag, config.DispatchModeEnv)
	}
	return config.DispatchModeInteractive, nil
}
