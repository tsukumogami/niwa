package callerplace

import (
	"maps"
	"os"
	"slices"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/config"
)

// The evidence phrases Place records. None holds a value read from an
// environment.
const (
	EvidenceCallerKey        = "caller key"
	EvidenceUnmatchedKey     = "caller key identifies no session"
	EvidenceNoTerminal       = "no controlling terminal"
	EvidenceTerminalNoAgent  = "controlling terminal, no agent ancestor"
	evidenceOwnVariableIsSet = " is set"
)

// Seams Place reads through. Tests replace them.
var (
	lookupEnv = os.LookupEnv
	terminal  = readTerminal
)

// Terminal reports whether the process has a controlling terminal: on Linux
// /proc/self/stat's tty_nr, on macOS e_tdev from sysctl, names a device, and
// /dev/tty opens.
func Terminal() bool { return terminal() }

// OwnAgentVariable is the name of a variable an agent's session sets that this
// process's own environment holds, and "" when it holds none. No value is read
// out.
func OwnAgentVariable() string {
	for _, n := range slices.Sorted(maps.Keys(processSignals().envNames)) {
		if _, ok := lookupEnv(n); ok {
			return n
		}
	}
	return ""
}

// Place composes the caller key, the ancestor walk and the terminal check
// into an attribution for niwa's caller.
//
//   - Agent: the caller key or an agent variable is set in the caller's own
//     environment, or the walk finds an agent ancestor. With a key that
//     matches exactly one dispatch-written mapping under root, the agent is
//     identified as that mapping's session; otherwise it is unidentified.
//   - Unknown: nothing marks an agent, but an ancestor couldn't be read, or
//     the process has no controlling terminal.
//   - Person: every ancestor was read, none is an agent, and the process has
//     a controlling terminal.
//
// Unsetting variables leaves an agent an agent, since the walk reads the
// ancestors rather than the caller's own environment.
func Place(root string) attribution.Attribution {
	if key, ok := lookupEnv(config.CallerKeyEnv); ok {
		if id, _ := KeySession(root, key); id != "" {
			return attribution.Attribution{Kind: attribution.Agent, Session: id, Evidence: EvidenceCallerKey}
		}
		return attribution.Attribution{Kind: attribution.Agent, Evidence: EvidenceUnmatchedKey}
	}
	if n := OwnAgentVariable(); n != "" {
		return attribution.Attribution{Kind: attribution.Agent, Evidence: n + evidenceOwnVariableIsSet}
	}
	switch anc := Ancestry(); anc.Verdict {
	case AncestryAgent:
		return attribution.Attribution{Kind: attribution.Agent, Evidence: anc.Detail}
	case AncestryUnknown:
		return attribution.Attribution{Kind: attribution.Unknown, Evidence: anc.Detail}
	}
	if !Terminal() {
		return attribution.Attribution{Kind: attribution.Unknown, Evidence: EvidenceNoTerminal}
	}
	return attribution.Attribution{Kind: attribution.Person, Evidence: EvidenceTerminalNoAgent}
}
