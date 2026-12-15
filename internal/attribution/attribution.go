// Package attribution holds the record of who did something: a person, an
// agent session, or a caller niwa couldn't place. It imports only the
// standard library, so any package that records or reads a fact can embed it
// without pulling in the placement code that produces it
// (internal/callerplace).
package attribution

// Kind is how niwa placed the caller.
type Kind string

const (
	// Person: every ancestor was read, none is an agent, and the process has
	// a controlling terminal.
	Person Kind = "person"
	// Agent: the caller runs in an agent session. Session names it when its
	// caller key identified it.
	Agent Kind = "agent"
	// Unknown: nothing marks an agent, but niwa couldn't place the caller as
	// a person either (an ancestor it couldn't read, no controlling
	// terminal).
	Unknown Kind = "unknown"
)

// Attribution is who did something and what placed them there.
type Attribution struct {
	Kind Kind `json:"kind"`
	// Session is the identified agent session. Empty for a person, an
	// unknown caller and an agent whose caller key identified no session.
	Session string `json:"session,omitempty"`
	// Evidence is one short phrase naming what placed the caller. It never
	// holds a value read from an environment.
	Evidence string `json:"evidence"`
}

// IsPerson reports whether a is a person placement.
func (a Attribution) IsPerson() bool { return a.Kind == Person }

// Identified reports whether a is an agent its caller key identified.
func (a Attribution) Identified() bool { return a.Kind == Agent && a.Session != "" }
