// Package attribution holds the record of who did something: a person, an
// agent session, or a caller niwa couldn't place. It imports only the
// standard library, so any package that records or reads a fact can embed it
// without pulling in the placement code that produces it
// (internal/callerplace).
package attribution

import (
	"errors"
	"fmt"
	"unicode"
	"unicode/utf8"
)

// Kind is how niwa placed the caller.
type Kind string

const (
	// Person: every ancestor was read, none is an agent, and the process has
	// a controlling terminal. For a launch or a grant change, whose default
	// is the person, no agent was detected, and Evidence says what was missing.
	// For the sender of a niwa retask, a terminal isn't needed.
	Person Kind = "person"
	// Agent: the caller runs in an agent session. Session names it when its
	// caller key identified it.
	Agent Kind = "agent"
	// Unknown: nothing marks an agent, but niwa couldn't place the caller as
	// a person either (an ancestor it couldn't read, no controlling
	// terminal). For the sender of a niwa retask, only the first counts.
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

// MaxEvidenceBytes bounds an attribution's evidence phrase.
const MaxEvidenceBytes = 256

// Check reports why a can't stand in a record, or nil when it can. The kind
// is one of the three; only an agent names a session, and validSession must
// accept it; the evidence is a non-empty phrase of printable text no longer
// than MaxEvidenceBytes. Every record that carries an attribution is held to
// this when it is written and when it is read, so a reader can show the
// fields without escaping them.
func (a Attribution) Check(validSession func(string) bool) error {
	switch a.Kind {
	case Person, Unknown:
		if a.Session != "" {
			return fmt.Errorf("the attribution names a session for a %s", a.Kind)
		}
	case Agent:
		if a.Session != "" && (validSession == nil || !validSession(a.Session)) {
			return errors.New("the attribution's session is not a session id")
		}
	default:
		return errors.New("the attribution's kind is not person, agent or unknown")
	}
	if a.Evidence == "" {
		return errors.New("the attribution has no evidence")
	}
	if len(a.Evidence) > MaxEvidenceBytes || !utf8.ValidString(a.Evidence) {
		return errors.New("the attribution's evidence is not a short phrase")
	}
	for _, r := range a.Evidence {
		if !unicode.IsPrint(r) {
			return errors.New("the attribution's evidence holds a character that isn't printable")
		}
	}
	return nil
}

// IsPerson reports whether a is a person placement.
func (a Attribution) IsPerson() bool { return a.Kind == Person }

// Identified reports whether a is an agent its caller key identified.
func (a Attribution) Identified() bool { return a.Kind == Agent && a.Session != "" }
