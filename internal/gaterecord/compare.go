package gaterecord

import (
	"slices"

	"github.com/tsukumogami/niwa/internal/authority"
)

// What a step can disagree on with the last answer before it.
const (
	DisagreesState     = "state"
	DisagreesLevel     = "level"
	DisagreesAuthority = "authority"
)

// mark sets Disagrees on each step of entries, which are in time order. A
// step is compared with the last answer before it from the same instance, on
// what the two read and never on the verdict: a step refused although its
// authority is held is no disagreement. An answer that couldn't be given is
// passed over, and a step whose grant wasn't read isn't compared. After an
// entry of a version this niwa doesn't know, which may be an answer, a step
// waits for the next answer.
func mark(entries []Read) {
	last := map[string]Entry{}
	for i := range entries {
		e := &entries[i]
		if e.V != Version {
			delete(last, e.Instance)
			continue
		}
		switch e.Kind {
		case KindAnswer:
			if e.State != "" && e.State != StateUnknown {
				last[e.Instance] = e.Entry
			}
		case KindStep:
			if a, ok := last[e.Instance]; ok && e.State != "" && e.Failure == "" {
				e.Disagrees = disagrees(e.Entry, a)
			}
		}
	}
}

func disagrees(step, answer Entry) []string {
	if step.State != answer.State {
		return []string{DisagreesState}
	}
	if step.State != string(authority.StateBound) {
		return nil
	}
	var out []string
	if step.Level != answer.Level {
		out = append(out, DisagreesLevel)
	}
	for _, s := range step.Steps {
		if slices.ContainsFunc(s.Needs, func(n Need) bool { return n.Held != slices.Contains(answer.Authorities, n.Authority) }) {
			return append(out, DisagreesAuthority)
		}
	}
	return out
}
