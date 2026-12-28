package callerplace

import (
	"os"

	"github.com/tsukumogami/niwa/internal/attribution"
)

// The evidence phrases Place records, and the one Narrow does. None holds a
// value read from an environment.
const (
	EvidenceCallerKey        = "caller key"
	EvidenceUnmatchedKey     = "caller key identifies no session"
	EvidenceNoTerminal       = "no controlling terminal"
	EvidenceTerminalNoAgent  = "controlling terminal, no agent ancestor"
	EvidenceNarrowedByClaim  = "narrowed by the caller's claim"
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
// process's own environment holds, even with an empty value, and "" when it
// holds none. niwa's caller key counts as one, and so does CodexThreadEnv,
// which Place doesn't look at. It never gives a value.
func OwnAgentVariable() string {
	if n := agentVariableName(lookupEnv); n != "" {
		return n
	}
	if _, ok := lookupEnv(CodexThreadEnv); ok {
		return CodexThreadEnv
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
//
// niwa dispatch, niwa authority change, niwa watch --once and niwa watch
// discard ask Find and WhoseAct instead, whose default is the person. niwa stop
// and niwa cleanup ask them about a caller Place leaves unknown.
func Place(root string) attribution.Attribution {
	if a, ok := agentVariable(sessionOfKey(root), lookupEnv); ok {
		return a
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

// Narrow applies what a caller claims to be to what niwa worked out about it.
// The order is person, agent, unknown, and a claim only ever moves placed
// along it: a claim as wide as placed's kind or wider, and an empty one, which
// claims nothing, returns placed as it is. A claim that is no Kind counts as
// Unknown.
//
// A narrowed attribution names no session, and its evidence is
// EvidenceNarrowedByClaim, which no placement records. So nothing that acts on
// a placement's own evidence, as the unattended-person key does on
// EvidenceNoTerminal, takes one for that placement.
func Narrow(placed attribution.Attribution, claim attribution.Kind) attribution.Attribution {
	if claim == "" || width(claim) >= width(placed.Kind) {
		return placed
	}
	narrowed := attribution.Attribution{Kind: attribution.Unknown, Evidence: EvidenceNarrowedByClaim}
	if claim == attribution.Agent {
		narrowed.Kind = attribution.Agent
	}
	return narrowed
}

// width orders the kinds for Narrow, the widest highest. Anything else is as
// narrow as Unknown.
func width(k attribution.Kind) int {
	switch k {
	case attribution.Person:
		return 2
	case attribution.Agent:
		return 1
	}
	return 0
}
