package removal

import (
	"sort"
	"time"
)

// The keeps the hold check derives from what a unit's sessions record: a
// session a person or a recorded choice made interactive is in use, so the
// unit stays. The facts are read by the caller and arrive on Unit.Sessions;
// every rule about which of them keep, and until when, is here.

const (
	// KeepReview is how long after a mode was set a keep for it is shown
	// due, so a person looks at it again. Past it the keep still keeps.
	KeepReview = 14 * 24 * time.Hour
	// futureSlack is how far past Now a recorded time may sit before it is
	// read as untrustworthy rather than as clock skew.
	futureSlack = 5 * time.Minute
)

// The mode words a session's facts carry, as niwa records them.
const (
	modeInteractive      = "interactive"
	modeSetByNotRecorded = "not-recorded"
)

// SessionFacts is what the caller read about one session mapped to a unit.
type SessionFacts struct {
	// ID is the session id.
	ID string
	// Mode is the session's current mode.
	Mode SessionMode
}

// SessionMode is a session's current mode: its value, who set it and when.
type SessionMode struct {
	// Value is "interactive" or "auto".
	Value string
	// SetBy is "dispatch", "person", "agent" or "not-recorded".
	SetBy string
	// SetAt is when it was set: for "dispatch", the launch record's write
	// time. Zero when it isn't known.
	SetAt time.Time
}

// sessionKeeps is the unit's keeps from its sessions' facts, by session id.
// A session whose mode is interactive keeps the unit, unless nobody recorded
// the choice (set by "not-recorded").
func sessionKeeps(u Unit, p Policy) []Check {
	sessions := append([]SessionFacts(nil), u.Sessions...)
	sort.SliceStable(sessions, func(i, j int) bool { return sessions[i].ID < sessions[j].ID })
	var keeps []Check
	for _, s := range sessions {
		m := s.Mode
		if m.Value == modeInteractive && m.SetBy != modeSetByNotRecorded {
			keeps = append(keeps, datedKeep("held by session "+s.ID+": mode interactive, set by "+m.SetBy, m.SetAt, KeepReview, p.Now))
		}
	}
	return keeps
}

// datedKeep is a keep whose fact was recorded at set, looked at again span
// later. A set time that is zero, or more than futureSlack past now, can't
// come from niwa's own writers, so it gives no date and the keep is due at
// once, as is every keep when now is zero. The evidence says the same in
// words.
func datedKeep(evidence string, set time.Time, span time.Duration, now time.Time) Check {
	c := Check{Evidence: evidence}
	if set.IsZero() || now.IsZero() || set.After(now.Add(futureSlack)) {
		c.Due = true
		c.Evidence += "; no date to look again, due"
		return c
	}
	c.Review = set.Add(span).UTC()
	c.Due = now.After(c.Review)
	c.Evidence += "; look again " + c.Review.Format(time.RFC3339)
	if c.Due {
		c.Evidence += ", due"
	}
	return c
}
