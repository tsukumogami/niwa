package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/tsukumogami/niwa"
)

// steps prints what niwa's gate decided about the session's guarded steps and
// what the authority check answered about it.
func (o options) steps() error {
	r, err := niwa.ReadGateRecord(context.Background(), o.record)
	if err != nil {
		return err
	}
	lines := []string{fmt.Sprintf("sessions %q unread %d", r.Sessions, r.Unread)}
	for _, e := range r.Entries {
		at := e.Time.Format(time.RFC3339)
		switch e.Kind {
		case niwa.GateAnswer:
			lines = append(lines, fmt.Sprintf("%s answer %s %s %s: %s %q", at, e.SessionID, e.DispatchID, e.Instance, answered(e), e.Held))
		case niwa.GateStep:
			lines = append(lines, fmt.Sprintf("%s call %s: %s in state %s, grant unread %t, by marker %t, subagent %t, more %d, disagrees on %q",
				at, e.SessionID, e.Verdict, state(e.State), e.GrantUnread, e.JudgedByMarker, e.Subagent, e.MoreSteps, disagreements(e)))
			for _, s := range e.Steps {
				lines = append(lines, fmt.Sprintf("step %s %s possible %t needs %+v: %s", s.Operation, s.Verdict, s.Possible, needs(s.Needs), s.Reason))
			}
		default:
			lines = append(lines, at+" entry unknown to this program: "+e.Kind)
		}
	}
	if err := writeLines(o.fields, lines); err != nil {
		return err
	}
	return r.WriteJSON(os.Stdout)
}

// answered is the state an answer gave, with its level or its reason.
func answered(e niwa.GateEntry) string {
	if e.State == niwa.GateAnswerUnknown {
		return "no answer"
	}
	return state(e.State) + " " + e.Level + e.Reason
}

// disagreements is what e disagrees on as this program understands it.
func disagreements(e niwa.GateEntry) []string {
	var on []string
	for _, d := range e.Disagrees {
		switch d {
		case niwa.GateDisagreesState, niwa.GateDisagreesLevel, niwa.GateDisagreesAuthority:
		default:
			d = "unknown to this program: " + d
		}
		on = append(on, d)
	}
	return on
}

// needs is each authority with whether the session held it.
func needs(all []niwa.NeededAuthority) map[string]bool {
	held := map[string]bool{}
	for _, n := range all {
		held[n.Authority] = n.Held
	}
	return held
}
