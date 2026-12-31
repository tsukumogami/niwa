package cli

import (
	"fmt"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/sessionlist"
)

// findCaller gathers what niwa can tell about the caller of niwa authority
// change, niwa watch --once, niwa watch discard and, on cron, niwa watch
// schedule install, about the sender of a niwa retask (retaskSender), and about
// one niwa stop or niwa cleanup can't place (unplacedAsPerson). They and niwa
// dispatch (dispatchCaller) all judge it with callerplace.WhoseAct: the act is
// the person's unless an agent session was detected behind the caller. The
// terminal is the one a dispatch reads, which the functional suite can set.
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

// terminalNeed says why a command needs a person at a terminal, and which
// command, without the leading niwa, a person runs there. The zero value is a
// command that doesn't.
type terminalNeed struct {
	why string
	run string
}

// unplacedAsPerson is place, the placement of the caller of niwa stop or niwa
// cleanup of c, with one it leaves unknown taken as the person's unless a sign
// of an agent is there. Every other placement comes back as it was. An unknown
// one with such a sign stays unknown, which the commands refuse, and the sign
// becomes its evidence, since that is what the refusal rests on.
//
// A person with no terminal is logged to ~/.niwa/unattended.log with what was
// asked, before the checks that follow, so a line doesn't say the command
// went through. A use that can't be logged leaves the caller unknown. When
// needs says the command needs a person at a terminal, such a person is
// refused instead, and nothing is logged.
func unplacedAsPerson(verb, target string, needs terminalNeed, c sessionlist.Candidate, place attribution.Attribution) (attribution.Attribution, error) {
	if place.Kind != attribution.Unknown {
		return place, nil
	}
	f := findCaller(c.WorkspaceRoot)
	act := callerplace.WhoseAct(f)
	if !act.IsPerson() {
		place.Evidence = act.Evidence
		return place, nil
	}
	if f.Terminal {
		return act, nil
	}
	if needs.why != "" {
		return place, workerRefuse(verb, target, clidoc.ReasonNoTerminal, "%s, and this caller has none (%s); %s; nothing was removed", needs.why, act.Evidence, personRuns(needs.run))
	}
	if err := logUnattendedUse(enginebase.HomeDir(), verb, c.InstancePath, act.Evidence); err != nil {
		place.Evidence += fmt.Sprintf("; the use couldn't be recorded in ~/.niwa/%s: %v", unattendedLogName, err)
		return place, nil
	}
	return act, nil
}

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
