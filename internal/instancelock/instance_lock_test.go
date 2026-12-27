package instancelock

import (
	"errors"
	"fmt"
	"testing"

	"github.com/tsukumogami/niwa/internal/filelock"
)

// A held lock's reason is true whoever holds it, and names the holder only
// when the holder wrote its line.
func TestReasonOfAHeldLock(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"a niwa command": {
			err:  &filelock.HeldError{Holder: "niwa resume (pid 7)", Line: "niwa resume (pid 7)"},
			want: "another command or program is acting on it (instance lock is held by niwa resume (pid 7))",
		},
		"a program that uses the library": {
			err:  fmt.Errorf("taking it: %w", &filelock.HeldError{Holder: "bunki (pid 7)", Line: "bunki (pid 7)"}),
			want: "another command or program is acting on it (instance taking it: lock is held by bunki (pid 7))",
		},
		"a holder with no line yet": {
			err:  &filelock.HeldError{Holder: "another niwa command"},
			want: "another command or program is acting on it (instance lock is held)",
		},
		"another error": {
			err:  errors.New("no home"),
			want: "could not take its instance lock: no home",
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := Reason(c.err); got != c.want {
				t.Errorf("Reason = %q, want %q", got, c.want)
			}
		})
	}
}
