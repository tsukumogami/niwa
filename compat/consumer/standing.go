package main

import (
	"fmt"

	"github.com/tsukumogami/niwa"
)

// who prints who is running this program.
func (o options) who() error {
	s := niwa.CallerStanding(o.workspace, claim(o.claim))
	_, err := fmt.Printf("%s\nsession %q\nevidence %s\nnarrowed by the claim %t\n", kind(s), s.Session, s.Evidence, s.Narrowed)
	return err
}

// claim is the claim name stands for. One the library doesn't know goes to it
// as it is.
func claim(name string) niwa.Claim {
	switch name {
	case "none":
		return niwa.ClaimNone
	case "person":
		return niwa.ClaimPerson
	case "agent":
		return niwa.ClaimAgent
	case "unknown":
		return niwa.ClaimUnknown
	}
	return niwa.Claim(name)
}

// kind is s's kind in this program's words.
func kind(s niwa.Standing) string {
	switch s.Kind {
	case niwa.StandingPerson:
		return "a person"
	case niwa.StandingAgent:
		return "an agent in a session niwa dispatched"
	case niwa.StandingUnidentifiedAgent:
		return "an agent niwa can't identify"
	case niwa.StandingUnknown:
		return "unknown"
	}
	return "unknown to this program: " + string(s.Kind)
}
