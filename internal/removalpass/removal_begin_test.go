package removalpass

import (
	"errors"
	"fmt"
	"testing"
)

// detailedRefusal is a refusal whose document says less than its text.
type detailedRefusal struct{}

func (detailedRefusal) Error() string         { return "kept: loose.txt, and the next steps" }
func (detailedRefusal) RefusalDetail() string { return "kept: loose.txt" }

// The document of a refusal whose marker stayed behind says so after the
// refusal's own detail, or after its text when it has no detail.
func TestMarkerLeftErrorSaysWhatStateTheInstanceIsIn(t *testing.T) {
	refusal := detailedRefusal{}
	for _, c := range []struct {
		name         string
		err          error
		text, detail string
	}{
		{"a refusal with its own detail", fmt.Errorf("niwa: %w", refusal),
			"niwa: kept: loose.txt, and the next steps; it reads as half-removed", "kept: loose.txt; it reads as half-removed"},
		{"a plain error", errors.New("kept"),
			"kept; it reads as half-removed", "kept; it reads as half-removed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := &MarkerLeftError{Err: c.err, Left: "it reads as half-removed"}
			if got := e.Error(); got != c.text {
				t.Errorf("text %q; want %q", got, c.text)
			}
			if got := e.RefusalDetail(); got != c.detail {
				t.Errorf("detail %q; want %q", got, c.detail)
			}
			if !errors.Is(e, c.err) {
				t.Error("the refusal it wraps can't be reached")
			}
		})
	}
}
