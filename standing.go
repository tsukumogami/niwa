package niwa

import (
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/enginebase"
)

// Claim is what a program says about who is running it. It can only narrow
// what CallerStanding works out. A value that is none of these constants counts
// as ClaimUnknown.
type Claim string

const (
	// ClaimNone claims nothing, so the answer is the one niwa works out.
	ClaimNone Claim = ""
	// ClaimPerson is the widest claim, so it never changes an answer: it
	// makes no caller a person that niwa doesn't place as one.
	ClaimPerson Claim = "person"
	// ClaimAgent makes a person an agent niwa can't identify.
	ClaimAgent Claim = "agent"
	// ClaimUnknown makes any answer unknown.
	ClaimUnknown Claim = "unknown"
)

// StandingKind is who niwa takes a caller for. A later release may add a kind,
// so take one you don't know for something less than a person. The constants
// say what each means when Standing.Narrowed is false; when it is true, the
// kind is only what the claim left.
type StandingKind string

const (
	// StandingPerson: niwa checked every process above the caller, as far as
	// the system shows it, and found no agent, and the caller has a
	// controlling terminal.
	StandingPerson StandingKind = "person"
	// StandingAgent: the caller runs in the agent session Standing.Session
	// names, which niwa dispatched.
	StandingAgent StandingKind = "agent"
	// StandingUnidentifiedAgent: the caller runs under an agent, and niwa
	// can't say in which session.
	StandingUnidentifiedAgent StandingKind = "unidentified-agent"
	// StandingUnknown: nothing marks an agent, and something a person has is
	// missing: a controlling terminal, or an ancestor niwa could read.
	StandingUnknown StandingKind = "unknown"
)

// Standing is who niwa takes the calling process for, and why. It is niwa's
// reading of the process, not proof that a person is there.
type Standing struct {
	Kind StandingKind
	// Session is the session's id when Kind is StandingAgent, and empty
	// otherwise.
	Session string
	// Evidence is one short phrase for a person to read, such as "no
	// controlling terminal". For a StandingAgent it says what named the
	// session: "caller key", or "Claude Code session record of process" and the
	// process's id. The second is the weaker, since any program of the same
	// account can write that record.
	Evidence string
	// Narrowed is true when the claim changed the answer. Kind is then the
	// claim's, Session is empty, and Evidence says no more than that a claim
	// narrowed it.
	Narrowed bool
}

// CallerStanding works out who is running the calling process, a person, an
// agent session or neither, as niwa retire and niwa destroy work it out for
// theirs, and then narrows the answer by claim. niwa stop and niwa cleanup work
// it out so too, and then take as a person an unknown caller with no sign of an
// agent, which stays StandingUnknown here. The order is person,
// agent, unknown, and a claim only moves an answer along it, so a program can
// say it acts for less than a person and can't say it acts for more.
//
// workspaceRoot is the absolute path of the workspace whose sessions the
// caller may be one of. With any other path the answer has the kind it would
// have with none, and names no session.
//
// It reads the process's environment, its ancestors, whether it has a
// controlling terminal, and niwa's records in the workspace, and writes
// nothing. What it can't read makes the answer narrower and is no error: a
// workspace whose configuration a refresh has moved aside, for one, names no
// session. The setting that lets a niwa command run with no terminal as a
// person would, unattended_person_commands, doesn't count here.
//
// Several goroutines may call it at once.
func CallerStanding(workspaceRoot string, claim Claim) Standing {
	absolute := filepath.IsAbs(workspaceRoot)
	if !absolute {
		workspaceRoot = ""
	}
	placed := callerplace.PlaceWithSessionRecord(workspaceRoot)
	if !absolute && placed.Identified() {
		// With no root, the caller key was looked up in the working directory.
		placed.Session, placed.Evidence = "", callerplace.EvidenceUnmatchedKey
	}
	a := callerplace.Narrow(placed, attribution.Kind(claim))
	s := Standing{
		Kind:     StandingUnknown,
		Session:  a.Session,
		Evidence: enginebase.Text(a.Evidence),
		Narrowed: a.Evidence == callerplace.EvidenceNarrowedByClaim,
	}
	switch {
	case a.IsPerson():
		s.Kind = StandingPerson
	case a.Identified():
		s.Kind = StandingAgent
	case a.Kind == attribution.Agent:
		s.Kind = StandingUnidentifiedAgent
	}
	return s
}
