package cli

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
)

// Two passes at once each print to their own writer and warn through their own
// grace warning, and nothing reaches the command's streams.
func TestPassRun_EachPassKeepsItsOwnOutput(t *testing.T) {
	f := newPassFixture(t)
	f.commitUnpushed(t, "never-pushed")
	t.Setenv("NIWA_REAP_IDLE_GRACE", "1s")
	var shared bytes.Buffer
	prev := idleGraceWarning
	idleGraceWarning = &sessionlist.GraceWarning{Out: &shared}
	t.Cleanup(func() { idleGraceWarning = prev })

	const passes = 2
	var outs, warns [passes]bytes.Buffer
	var errs [passes]error
	var wg sync.WaitGroup
	for i := range passes {
		wg.Go(func() {
			_, errs[i] = removalpass.Run(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{
				JobsDir: f.jobsDir, Now: time.Now(),
				Out: &outs[i], Grace: &sessionlist.GraceWarning{Out: &warns[i]},
			})
		})
	}
	wg.Wait()
	for i := range passes {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		if n := strings.Count(warns[i].String(), "NIWA_REAP_IDLE_GRACE"); n != 1 {
			t.Errorf("pass %d warned %d times; want once:\n%s", i, n, warns[i].String())
		}
		if n := strings.Count(outs[i].String(), "niwa: kept"); n != 1 {
			t.Errorf("pass %d printed %d kept lines; want one:\n%s", i, n, outs[i].String())
		}
	}
	if f.stderr.Len() != 0 || shared.Len() != 0 {
		t.Errorf("the command's streams got %q and %q; want neither used", f.stderr.String(), shared.String())
	}
}
