package enginebase

import (
	"errors"
	"fmt"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
)

// A reason only the library gives comes back as it is and stays out of the
// commands' closed set; any other word outside that set reads as failed.
func TestReason(t *testing.T) {
	for _, r := range clidoc.LibraryReasons() {
		if got := Reason(fmt.Errorf("wrapped: %w", Refuse(r, "no"))); got != r {
			t.Errorf("Reason gives %s for the library's %s", got, r)
		}
		if clidoc.ReasonWord(r) == r {
			t.Errorf("%s is one of the commands' reasons too", r)
		}
	}
	for want, err := range map[string]error{
		clidoc.ReasonWorkspaceUnknown: Refuse(clidoc.ReasonWorkspaceUnknown, "no"),
		clidoc.ReasonFailed:           Refuse("no-such-word", "no"),
	} {
		if got := Reason(err); got != want {
			t.Errorf("Reason(%v) = %s, want %s", err, got, want)
		}
	}
	if got := Reason(errors.New("no")); got != clidoc.ReasonFailed {
		t.Errorf("Reason gives %s for an error with none", got)
	}
}
