package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// refusingDocStaging sets up a document source whose every staging is
// refused after its instance is provisioned: the workspace declares a
// plugin, but not the workflow plugin the session's prompt needs. It returns
// the source, the document's key, a pointer to the count of provisioned
// instances and a pointer to the clock the stage reads.
func refusingDocStaging(t *testing.T) (*documentSource, string, *int, *time.Time) {
	t.Helper()
	root, home := setupWatchCharEnv(t)
	installWatchCharFakes(t)
	stubWatchTrust(t, home, false)
	stubKotoVersion(t, "koto 0.49.0 (b37fa68 2026-12-13T19:20:57Z)")
	setReviewCallerEnv(t)
	provisioned := new(int)
	prev := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, root, cwd, namePrefix, sep string, workers int) (provisionResult, error) {
		res, err := prev(ctx, root, cwd, namePrefix, sep, workers)
		if err != nil {
			return res, err
		}
		*provisioned++
		other := placeDocPlugin(t, res.Path, "other", docPluginCommand)
		writeDocLaunchPlugins(t, res.Path, []workspace.LaunchPlugin{{Name: "other", Root: other}}, nil)
		return res, nil
	}
	t.Cleanup(func() { provisionInstanceFunc = prev })
	destroyInstanceFunc = func(string) error { return nil } // installWatchCharFakes restores the original

	now := new(time.Time)
	*now = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	prevNow := timeNow
	timeNow = func() time.Time { return *now }
	t.Cleanup(func() { timeNow = prevNow })

	s, key := newTestDocumentSource(t, root, true)
	return s, key, provisioned, now
}

// runDocPass runs one pass's worth of the document source: it plans the
// pending documents and runs the plans with room to stage.
func runDocPass(t *testing.T, s *documentSource) (string, docPassResult, *watchPassResult) {
	t.Helper()
	plans, err := s.Decide(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	res := &watchPassResult{}
	dr := runDocumentPlans(context.Background(), &out, s, plans, &passStaging{root: s.root, budget: 5}, res)
	return out.String(), dr, res
}

// TestDocumentStaging_ARefusedStagingBacksOff is the report in #1008: a
// document whose staging is refused after its instance is provisioned (here,
// the workflow plugin isn't declared) must not be provisioned again on every
// pass. As a refused review launch does, the first refusal is retried by the
// next pass, the second at the same accepted commit holds the document for
// the backoff, a pass inside the wait provisions nothing and says when the
// retry is due, and a pass after the wait provisions again. A new acceptance
// starts over.
func TestDocumentStaging_ARefusedStagingBacksOff(t *testing.T) {
	s, key, provisioned, now := refusingDocStaging(t)

	// Pass 1 is refused; pass 2, one minute later, retries and is refused
	// again.
	for i := 1; i <= 2; i++ {
		out, dr, _ := runDocPass(t, s)
		if !dr.failed {
			t.Fatalf("pass %d: the refused staging didn't fail the source\nout:\n%s", i, out)
		}
		if *provisioned != i {
			t.Fatalf("after pass %d: %d instance(s) provisioned, want %d", i, *provisioned, i)
		}
		if e := s.state.Documents[key]; e.State != watch.DocPending {
			t.Fatalf("after pass %d: entry state %s, want pending", i, e.State)
		}
		*now = now.Add(time.Minute)
	}
	retryAt := now.Add(-time.Minute).Add(watch.LaunchRetryBase)

	// Pass 3, inside the wait: nothing provisioned, the source didn't fail,
	// and the pass says when the retry is due.
	out, dr, res := runDocPass(t, s)
	if *provisioned != 2 {
		t.Fatalf("pass 3 provisions a fresh instance for the same document and hits the same refusal: %d instance(s) provisioned, want 2 while the backoff runs\nout:\n%s", *provisioned, out)
	}
	if dr.failed {
		t.Errorf("pass 3 inside the backoff failed the document source\nout:\n%s", out)
	}
	if res.launchRetryWaiting != 1 {
		t.Errorf("pass 3 counted %d waiting to retry; want 1", res.launchRetryWaiting)
	}
	if !strings.Contains(out, "the next retry is after "+retryAt.Format(time.RFC3339)) {
		t.Errorf("pass 3 doesn't say when the retry is due (%s)\nout:\n%s", retryAt.Format(time.RFC3339), out)
	}
	if e := s.state.Documents[key]; e.State != watch.DocPending {
		t.Errorf("after pass 3: entry state %s, want pending", e.State)
	}

	// Pass 4, once the wait ran out: provisioned and refused again.
	*now = retryAt
	if out, dr, _ := runDocPass(t, s); !dr.failed || *provisioned != 3 {
		t.Fatalf("pass 4 after the backoff: failed %v, %d instance(s) provisioned; want a third refused staging\nout:\n%s", dr.failed, *provisioned, out)
	}

	// A new acceptance of the document starts over: staged at once.
	s.state.Documents[key].Commit = strings.Repeat("e", 40)
	*now = now.Add(time.Minute)
	if out, _, _ := runDocPass(t, s); *provisioned != 4 {
		t.Fatalf("pass after a new acceptance: %d instance(s) provisioned, want 4\nout:\n%s", *provisioned, out)
	}
}
