package removalpass

import (
	"errors"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Callers cut a reason at 400 characters or at 200, some with an answer's word before
// it. Whatever a damaged record is said to mean, the first cut keeps the last step. The
// second keeps the file and what to do with it, and the guide's name too where no word
// comes first.
func TestDamagedRecord_TheWayOutSurvivesTheCuts(t *testing.T) {
	const file = "11111111-2222-4333-8444-555555555555.json"
	recs := []*workspace.UnreadRecordError{{File: file, Err: errors.New("unexpected end of JSON input")}}
	for _, means := range []string{
		" and may name this instance",
		anywhereByHand,
		anywhereInPass,
		" (its age can't be told) and may name any instance",
		" (its instance is undated) and may name any instance",
		" (older than its instance) and may name any instance",
	} {
		for _, before := range []string{"", "open-elsewhere-unknown: "} {
			said := before + damagedStep(recs, means)
			if cut := removal.ScrubEvidence(said, UnitEvidenceMax); !strings.Contains(cut, "then moves the file out") {
				t.Errorf("cut at %d, %q loses the last step", UnitEvidenceMax, cut)
			}
			want := []string{file + " is damaged", "; repair it in .niwa/sessions as niwa's guide "}
			if before == "" {
				want = append(want, "ephemeral-session-instances")
			}
			cut := removal.ScrubEvidence(said, 200)
			for _, w := range want {
				if !strings.Contains(cut, w) {
					t.Errorf("cut at 200, %q loses %q", cut, w)
				}
			}
		}
	}
}
