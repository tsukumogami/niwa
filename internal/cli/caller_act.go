package cli

import (
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
)

// findCaller gathers what niwa can tell about the caller of niwa authority
// change, niwa watch --once, niwa watch discard and, on cron, niwa watch
// schedule install. They and niwa dispatch (dispatchCaller) all judge it with
// callerplace.WhoseAct: the act is the person's unless an agent session was
// detected behind the caller. The terminal is the one a dispatch reads, which
// the functional suite can set.
func findCaller(root string) callerplace.Found {
	f := callerplace.Find(root)
	f.Terminal = callerHasTerminal()
	return f
}

// dispatchCaller is findCaller for niwa dispatch, which matches the caller key
// itself with the session records it goes by (placedAct). A variable so tests
// can fix the caller.
var dispatchCaller = func(string) callerplace.Found {
	f := callerplace.FindWithoutKeyLookup()
	f.Terminal = callerHasTerminal()
	return f
}

// authorityChangeCaller is findCaller for niwa authority change, a variable
// for the same reason.
var authorityChangeCaller = findCaller

// watchCaller is findCaller for niwa watch --once, niwa watch discard and the
// first pass of niwa watch schedule install, a variable for the same reason.
var watchCaller = findCaller

// watchAgent says whether an agent session, identified or not, is behind the
// caller, and what shows it. It names no workspace to look the caller up in:
// which session it is changes nothing.
func watchAgent() (evidence string, agent bool) {
	a := callerplace.WhoseAct(watchCaller(""))
	if a.Kind != attribution.Agent {
		return "", false
	}
	if a.Evidence == callerplace.EvidenceUnmatchedKey {
		// No workspace was named, so that the key identifies no session isn't
		// something this lookup shows.
		return callerplace.EvidenceCallerKey, true
	}
	return a.Evidence, true
}

// refuseAgentCaller refuses command to an agent session, identified or not,
// and returns nil for anyone else, with or without a terminal. runBy says
// where the command is run from and undone what the refusal left undone.
func refuseAgentCaller(command, runBy, undone string) error {
	evidence, agent := watchAgent()
	if !agent {
		return nil
	}
	return waitRefuse(command, clidoc.ReasonPersonOnly,
		"this runs in an agent session (%s), and niwa %s is run %s; %s", evidence, command, runBy, undone)
}

// personActor is the person's entry in an authority record's history. A
// change made from a terminal, with every process above it read, is recorded
// as it always was. Any other names what niwa found: evidence is the one
// WhoseAct gave.
func personActor(f callerplace.Found, evidence string) authority.Actor {
	by := authority.Actor{Kind: authority.ActorPerson, Via: authority.ViaTerminal}
	if !f.Terminal {
		by.Via = authority.ViaNoTerminal
	}
	if evidence != callerplace.EvidenceTerminalNoAgent {
		by.Evidence = evidence
	}
	return by
}
