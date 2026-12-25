package cli

import (
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
)

// findCaller gathers what niwa can tell about the caller of niwa dispatch and
// niwa authority change. Both judge it with callerplace.WhoseAct: the act is
// the person's unless an agent session was detected behind the caller. The
// terminal is the one a dispatch reads, which the functional suite can set.
func findCaller(root string) callerplace.Found {
	f := callerplace.Find(root)
	f.Terminal = callerHasTerminal()
	return f
}

// dispatchCaller is findCaller for niwa dispatch. A variable so tests can fix
// the caller.
var dispatchCaller = findCaller

// authorityChangeCaller is findCaller for niwa authority change, a variable
// for the same reason.
var authorityChangeCaller = findCaller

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
