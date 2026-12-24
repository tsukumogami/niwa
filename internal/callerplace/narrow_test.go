package callerplace

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/attribution"
)

// A claim moves a kind only towards unknown, and one that changes nothing
// returns the placement as it was.
func TestNarrow(t *testing.T) {
	person := attribution.Attribution{Kind: attribution.Person, Evidence: EvidenceTerminalNoAgent}
	session := attribution.Attribution{Kind: attribution.Agent, Session: placeSession, Evidence: EvidenceCallerKey}
	unidentified := attribution.Attribution{Kind: attribution.Agent, Evidence: EvidenceUnmatchedKey}
	unknown := attribution.Attribution{Kind: attribution.Unknown, Evidence: EvidenceNoTerminal}
	toAgent := attribution.Attribution{Kind: attribution.Agent, Evidence: EvidenceNarrowedByClaim}
	toUnknown := attribution.Attribution{Kind: attribution.Unknown, Evidence: EvidenceNarrowedByClaim}
	claims := []attribution.Kind{"", attribution.Person, attribution.Agent, attribution.Unknown, "operator"}
	for _, c := range []struct {
		placed attribution.Attribution
		want   [5]attribution.Attribution // for each of claims
	}{
		{person, [5]attribution.Attribution{person, person, toAgent, toUnknown, toUnknown}},
		{session, [5]attribution.Attribution{session, session, session, toUnknown, toUnknown}},
		{unidentified, [5]attribution.Attribution{unidentified, unidentified, unidentified, toUnknown, toUnknown}},
		{unknown, [5]attribution.Attribution{unknown, unknown, unknown, unknown, unknown}},
	} {
		for i, claim := range claims {
			if got := Narrow(c.placed, claim); got != c.want[i] {
				t.Errorf("%+v with the claim %q became %+v, want %+v", c.placed, claim, got, c.want[i])
			}
		}
	}
}
