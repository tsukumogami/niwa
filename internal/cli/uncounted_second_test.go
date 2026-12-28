package cli

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// The time of an entry niwa can't count is given to the second, as the two
// times beside it are, however fine the transcript's own time is.
func TestAnUncountedTurnIsGivenToTheSecond(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	want := now.Add(-time.Hour)
	at := want.Add(700 * time.Millisecond)
	f := newMarkedPass(t, 0, true)
	s := hiddenSession{f.root, passSessionID, sessionattach.TranscriptPath(f.home, f.inst, passSessionID)}
	opening := transcriptTurn(now.Add(-2*time.Hour).Format(time.RFC3339Nano), "human", "go")
	s.write(t, opening+hiddenTurns(at, now)["undated turn"].lines, now)
	facts, read := removalpass.UnitSessionFacts(context.Background(), f.root, f.inst, f.jobsDir, now, io.Discard)
	if !read || len(facts) != 1 {
		t.Fatalf("facts = %+v, read %v", facts, read)
	}
	if got := facts[0].UncountedActivity; !got.Equal(want) {
		t.Errorf("uncounted activity %v, want %v", got, want)
	}
}
