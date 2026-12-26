package removalpass

import (
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
)

// A unit whose time ran out says whether the pass started on it, what ran out
// and how long it had.
func TestVerdictLabelSaysWhatRanOutAndHowLongItWas(t *testing.T) {
	instance := &removal.TimeLimit{D: 15 * time.Second, Scope: removal.LimitInstance}
	pass := &removal.TimeLimit{D: 30 * time.Second, Scope: removal.LimitPass}
	for _, tc := range []struct {
		ran   string
		limit *removal.TimeLimit
		want  string
	}{
		{"repository", instance, "not finished: the repository check timed out: the checks of this instance have 15s together"},
		{"repository", pass, "not finished: the repository check timed out: the pass's 30s ran out"},
		{"repository", nil, "not finished: the repository check ran out of time"},
		{outOfTimeSessionFacts, instance, "not finished: reading its sessions' facts timed out: the checks of this instance have 15s together"},
		{outOfTimeSessionFacts, nil, "not reached: its sessions' facts could not be read"},
		{outOfTimeAfterChecks, instance, "not finished: its time ran out after its checks; they have 15s together"},
		{outOfTimeAfterChecks, pass, "not finished: the pass's 30s ran out after its checks"},
		{OutOfTimePass, pass, "not reached: the pass's 30s ran out before its turn"},
		{OutOfTimePass, nil, "not reached: the pass's time ran out before its turn"},
	} {
		if got := (UnitVerdict{OutOfTime: tc.ran, Limit: tc.limit}).VerdictLabel(); got != tc.want {
			t.Errorf("label %q; want %q", got, tc.want)
		}
	}
}
