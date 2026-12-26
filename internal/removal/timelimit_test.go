package removal

import (
	"context"
	"strings"
	"testing"
	"time"
)

// A remote that lists its refs and never delivers the commits ends the
// instance's time. The remote was reachable, so the reason says that the time
// ran out and how long it was, not how the git process ended.
func TestAFetchCutOffForTimeSaysHowLongItHad(t *testing.T) {
	f := newSeedFixture(t)
	f.feature(t)
	f.squash(t)
	f.stall.Store(true)

	const limit = 3 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	v := Evaluate(ctx, f.unit(), f.seedPolicy(t))
	if v.Kind != Keep {
		t.Fatalf("verdict %v; want the instance kept", v.Kind)
	}
	var said []string
	for _, c := range v.Checks {
		if c.Name == CheckRepository {
			said = append(said, c.Evidence)
			if c.Class != KeepCouldNotCheck {
				t.Errorf("%q is class %v; want could-not-check", c.Evidence, c.Class)
			}
		}
	}
	got := strings.Join(said, "\n")
	if !strings.Contains(got, "fetching its history") {
		t.Fatalf("the repository check says:\n%s\nwant it to name the fetch", got)
	}
	if strings.Contains(got, "signal: killed") || !strings.Contains(got, "timed out") {
		t.Errorf("the repository check says:\n%s\nwant it to say that the time ran out", got)
	}
}
