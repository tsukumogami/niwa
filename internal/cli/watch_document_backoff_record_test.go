package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// TestDocumentStaging_RecordsTheFailureAtTheAcceptedCommit pins what a
// refused staging leaves: one record in the document file, keyed by the
// document, at its accepted commit, with the refusal's line, and nothing in
// the review source's file. The rollback says the document stays pending and
// when it is retried.
func TestDocumentStaging_RecordsTheFailureAtTheAcceptedCommit(t *testing.T) {
	s, key, _, _ := refusingDocStaging(t)
	var stderr bytes.Buffer
	s.cmd.SetErr(&stderr)

	runDocPass(t, s)
	docs, err := watch.DocumentLaunchFailures.Load(s.root)
	if err != nil {
		t.Fatal(err)
	}
	f, ok := docs[key]
	if !ok || f.Head != docTestCommit || f.Attempts != 1 || !strings.Contains(f.Error, "doesn't declare it") {
		t.Errorf("document record %+v; want one attempt at %s naming the refusal", docs, docTestCommit)
	}
	if !strings.Contains(stderr.String(), "the document stays pending and the next pass retries it") {
		t.Errorf("the rollback doesn't say the next pass retries the document\nstderr:\n%s", stderr.String())
	}
	reviews, err := watch.LoadLaunchFailures(s.root)
	if err != nil {
		t.Fatal(err)
	}
	if len(reviews) != 0 {
		t.Errorf("a document's failure landed in the review record: %+v", reviews)
	}

	// The second refusal names the backoff.
	stderr.Reset()
	runDocPass(t, s)
	if !strings.Contains(stderr.String(), "it failed 2 times at this commit, so a pass retries it after ") {
		t.Errorf("the second refusal doesn't name the backoff\nstderr:\n%s", stderr.String())
	}
}

// TestDocumentStaging_ARefusedLaunchBacksOff covers the launch itself
// refused, the last refusal after provisioning: it is recorded and backed
// off as the plugin refusal is.
func TestDocumentStaging_ARefusedLaunchBacksOff(t *testing.T) {
	root, home := setupWatchCharEnv(t)
	installWatchCharFakes(t)
	stubWatchTrust(t, home, false)
	stubKotoVersion(t, "koto 0.49.0 (b37fa68 2026-12-13T19:20:57Z)")
	setReviewCallerEnv(t)
	provisionWithDocPlugin(t)
	destroyInstanceFunc = func(string) error { return nil } // installWatchCharFakes restores the original
	launches := 0
	dispatchLaunch = func(context.Context, launchRequest) error { // installWatchCharFakes restores the original
		launches++
		return errors.New("dispatch: launching claude: exit status 1: Workspace not trusted")
	}
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	prevNow := timeNow
	timeNow = func() time.Time { return now }
	t.Cleanup(func() { timeNow = prevNow })

	s, key := newTestDocumentSource(t, root, true)
	for i := 1; i <= 2; i++ {
		runDocPass(t, s)
		now = now.Add(time.Minute)
	}
	out, dr, res := runDocPass(t, s)
	if launches != 2 || dr.failed || res.launchRetryWaiting != 1 {
		t.Fatalf("pass 3: %d launch(es), failed %v, waiting %d; want 2 launches and the document waiting\nout:\n%s", launches, dr.failed, res.launchRetryWaiting, out)
	}
	if !strings.Contains(out, "(last: launching document session: dispatch: launching claude: exit status 1: Workspace not trusted)") {
		t.Errorf("the wait line doesn't name the last refusal\nout:\n%s", out)
	}
	if e := s.state.Documents[key]; e.State != watch.DocPending {
		t.Errorf("entry state %s; want pending", e.State)
	}
}

// TestDocumentStaging_ASuccessfulStageClearsTheRecord: once what refused the
// staging is fixed and the backoff has run out, the stage launches, the
// document is staged, and its failure record is gone.
func TestDocumentStaging_ASuccessfulStageClearsTheRecord(t *testing.T) {
	s, key, _, now := refusingDocStaging(t)
	for i := 1; i <= 2; i++ {
		runDocPass(t, s)
		*now = now.Add(time.Minute)
	}

	// The workspace now declares the workflow plugin.
	prev := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, root, cwd, namePrefix, sep string, workers int) (provisionResult, error) {
		res, err := prev(ctx, root, cwd, namePrefix, sep, workers)
		if err != nil {
			return res, err
		}
		copyPath := placeManagedDocPlugin(t, res.Path, docPluginName, docPluginCommand)
		writeDocLaunchPlugins(t, res.Path, []workspace.LaunchPlugin{{Name: docPluginName, Root: copyPath}}, nil)
		return res, nil
	}
	t.Cleanup(func() { provisionInstanceFunc = prev })

	*now = now.Add(watch.LaunchRetryBase)
	out, dr, res := runDocPass(t, s)
	if dr.failed || res.staged != 1 {
		t.Fatalf("pass after the fix: failed %v, staged %d; want the document staged\nout:\n%s", dr.failed, res.staged, out)
	}
	if e := s.state.Documents[key]; e.State != watch.DocStaged {
		t.Errorf("entry state %s; want staged", e.State)
	}
	if _, err := os.Stat(filepath.Join(s.root, ".niwa", "watch-document-failures.json")); !os.IsNotExist(err) {
		t.Errorf("the failure record is still on disk after a successful stage: %v", err)
	}
}

// TestDocumentStaging_PrunesADocumentNoLongerPending: a document whose entry
// is no longer pending (here, observed) has its failure record dropped by
// the next pass's planning.
func TestDocumentStaging_PrunesADocumentNoLongerPending(t *testing.T) {
	s, key, _, _ := refusingDocStaging(t)
	runDocPass(t, s)
	if docs, _ := watch.DocumentLaunchFailures.Load(s.root); len(docs) != 1 {
		t.Fatalf("document record %+v; want the refused staging recorded", docs)
	}
	s.state.Documents[key].State = watch.DocObserved
	if _, err := s.Decide(context.Background()); err != nil {
		t.Fatal(err)
	}
	if docs, _ := watch.DocumentLaunchFailures.Load(s.root); len(docs) != 0 {
		t.Errorf("document record %+v after the document stopped being pending; want it pruned", docs)
	}
}
