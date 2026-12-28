package sessionlist

import (
	"testing"
	"time"
)

// A caller with nowhere to print passes no warning at all, and gets the same
// grace as one that prints it.
func TestReapIdleGraceWithNoWarning(t *testing.T) {
	for env, want := range map[string]time.Duration{
		"":    DefaultReapIdleGrace,
		"1h":  ReapIdleGraceFloor,
		"48h": 48 * time.Hour,
	} {
		t.Setenv("NIWA_REAP_IDLE_GRACE", env)
		if got := ReapIdleGrace(nil); got != want {
			t.Errorf("with NIWA_REAP_IDLE_GRACE=%q the grace is %s, want %s", env, got, want)
		}
	}
}
