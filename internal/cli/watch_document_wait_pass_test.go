package cli

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/watch"
)

// TestDocumentPass1019_AWaitingPassFailsSoTheNoticeFires is the report in
// #1019: a document whose staging fails at the same accepted commit on every
// try. Pass 2 fails, pass 3 retries and fails, and pass 4 waits out the
// backoff. Pass 4 fails too, naming the document, so the failure streak
// reaches the notice's three. Pass 5 waits again but stages a review, so it
// succeeded for that review and ends ok with the wait still counted.
func TestDocumentPass1019_AWaitingPassFailsSoTheNoticeFires(t *testing.T) {
	e := newDocPassEnv(t, 5, "alpha")
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	prevNow := timeNow
	timeNow = func() time.Time { return now }
	t.Cleanup(func() { timeNow = prevNow })
	e.mustRun(t)
	e.accept("alpha")

	// No PR is requested until pass 5, so every launch before it is the
	// document's, and each one fails.
	docLaunches := 0
	prevLaunch := dispatchLaunch
	dispatchLaunch = func(context.Context, launchRequest) error { // installWatchCharFakes restores the original
		docLaunches++
		return errors.New("dispatch: launching claude: exit status 1: Workspace not trusted")
	}

	for i := 2; i <= 3; i++ {
		if out, errOut, err := e.run(t); err == nil {
			t.Fatalf("pass %d returned no error after a failed document staging\nstdout:\n%s\nstderr:\n%s", i, out, errOut)
		}
		now = now.Add(time.Minute)
	}
	retryAt := now.Add(-time.Minute).Add(watch.LaunchRetryBase)

	out, errOut, err := e.run(t)
	if docLaunches != 2 {
		t.Fatalf("pass 4 launched the document during the backoff: %d launch(es), want 2\nstdout:\n%s", docLaunches, out)
	}
	want := "niwa watch: documents: staging still fails for 1 document(s) at the same accepted commit: " +
		docPassRepo + ":" + docPassBrief("alpha") + " (failed 2 time(s), next retry after " + retryAt.Format(time.RFC3339) + ")"
	if err == nil || err.Error() != want {
		t.Fatalf("pass 4 waiting out the backoff returned %v; want %q\nstdout:\n%s\nstderr:\n%s", err, want, out, errOut)
	}
	st, serr := watch.LoadPassStatus(e.home, e.root)
	if serr != nil || st == nil {
		t.Fatalf("pass outcome record: %v, %v", st, serr)
	}
	if st.Outcome != watch.OutcomeFailed || st.ConsecutiveFailures != 3 || st.LaunchRetryWaiting != 1 || st.Error != want {
		t.Errorf("pass 4 outcome record %+v; want failed, the third in a row, one document waiting, and the error %q", st, want)
	}
	if line, ok := watchFailureNoticeLine(st); !ok || !strings.Contains(line, docPassBrief("alpha")) {
		t.Errorf("notice after three passes: %q (fires %v); want it to fire naming the document", line, ok)
	}

	// Pass 5 still waits on the document, but stages a review, whose launch
	// goes through.
	dispatchLaunch = prevLaunch
	now = now.Add(time.Minute)
	e.gh.setPRs(1)
	out = e.mustRun(t)
	if got := stagedInPass(out); len(got) != 1 {
		t.Fatalf("pass 5 staged reviews %v; want one\n%s", got, out)
	}
	if !strings.Contains(out, "the next retry is after "+retryAt.Format(time.RFC3339)) {
		t.Errorf("pass 5 doesn't say the document still waits\n%s", out)
	}
	st, serr = watch.LoadPassStatus(e.home, e.root)
	if serr != nil || st == nil || st.Outcome != watch.OutcomeOK || st.LaunchRetryWaiting != 1 {
		t.Errorf("pass 5 outcome record %+v (%v); want ok with the document's wait counted", st, serr)
	}
}
