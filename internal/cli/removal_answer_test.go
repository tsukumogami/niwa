package cli

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// The verdicts document and the list document give one answer for one
// instance: the answer of a verdict and of the unit record built from it
// agree for every mix of keeps.
func TestVerdictAndRecordAnswersAgree(t *testing.T) {
	held := removal.Check{Name: removal.CheckHold, Class: removal.KeepHeld, Evidence: "held"}
	failed := removal.Check{Name: removal.CheckOutside, Class: removal.KeepCouldNotCheck, Evidence: "unreadable"}
	unset := removal.Check{Name: removal.CheckRepository, Evidence: "no class"}
	for name, tc := range map[string]struct {
		checks []removal.Check
		want   string
	}{
		"held":            {[]removal.Check{held}, clidoc.AnswerHeld},
		"could-not-check": {[]removal.Check{failed}, clidoc.AnswerCouldNotCheck},
		"mixed":           {[]removal.Check{failed, held}, clidoc.AnswerHeld},
		"unset":           {[]removal.Check{unset}, clidoc.AnswerHeld},
	} {
		t.Run(name, func(t *testing.T) {
			v := removal.Verdict{Kind: removal.Keep, Checks: tc.checks}
			rec := &removal.UnitRecord{Verdict: removal.Keep.String()}
			for _, c := range tc.checks {
				rec.KeptBy = append(rec.KeptBy, removal.UnitKeepOf(c))
			}
			if got := removalpass.VerdictAnswer(v); got != tc.want {
				t.Errorf("verdict answer %q, want %q", got, tc.want)
			}
			if got := recordAnswer(rec); got != tc.want {
				t.Errorf("record answer %q, want %q", got, tc.want)
			}
		})
	}
	if got := removalpass.VerdictAnswer(removal.Verdict{Kind: removal.Reap}); got != clidoc.AnswerRemoved {
		t.Errorf("a reap answers %q", got)
	}
	if got := recordAnswer(&removal.UnitRecord{Verdict: removal.Reap.String()}); got != clidoc.AnswerRemoved {
		t.Errorf("a reaped record answers %q", got)
	}
}

// A refusal wrapped with an answer keeps its text and its cause, and its
// document carries the answer.
func TestAnsweredRefusalCarriesItsAnswer(t *testing.T) {
	base := errors.New("nothing was destroyed: the instance is locked")
	err := removalpass.WithAnswer(base, clidoc.AnswerCouldNotCheck)
	if err.Error() != base.Error() || !errors.Is(err, base) {
		t.Fatalf("wrapped error %q lost its text or cause", err)
	}
	var out strings.Builder
	_ = emitRefusalIfJSON(true, &out, "destroy", nil, err)
	if !strings.Contains(out.String(), `"removal_answer":"could-not-check"`) {
		t.Errorf("document lacks the answer: %s", out.String())
	}
	if removalpass.WithAnswer(nil, clidoc.AnswerHeld) != nil {
		t.Error("withAnswer(nil) is not nil")
	}
}

// A plain error whose reason the table doesn't map carries no answer.
func TestRefusalWithAnUnmappedReasonHasNoAnswer(t *testing.T) {
	err := fmt.Errorf("plain")
	var out strings.Builder
	_ = emitRefusalIfJSON(true, &out, "destroy", nil, err)
	if strings.Contains(out.String(), "removal_answer") {
		t.Errorf("an unmapped reason answered: %s", out.String())
	}
}

// More than 20 held items name the first 20 and count the rest.
func TestRefusalTextCapsHeldItems(t *testing.T) {
	var checks []removal.Check
	for i := 0; i < maxRefusalItems+5; i++ {
		checks = append(checks, removal.Check{
			Name: removal.CheckOutside, Class: removal.KeepHeld,
			Evidence: fmt.Sprintf("unique files outside every repository: file%02d.txt", i),
		})
	}
	r := &handRefusal{name: "inst", verdict: removal.Verdict{Kind: removal.Keep, Checks: checks}}
	text := r.Text(false)
	if !strings.Contains(text, "and 5 more held items") {
		t.Errorf("text lacks the count of the rest:\n%s", text)
	}
	if strings.Contains(text, "file24.txt") || !strings.Contains(text, "file19.txt") {
		t.Errorf("text names the wrong items:\n%s", text)
	}
}
