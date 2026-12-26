package cli

import (
	"context"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
)

// madeUpStoredLogin stands in every login these tests store. No output may
// hold it.
const madeUpStoredLogin = "made-up-login"

// storeLogin gives the repository at dir, made if it isn't there, an address
// with a login.
func storeLogin(t *testing.T, dir string) {
	t.Helper()
	passGit(t, t.TempDir(), "init", "-q", dir)
	passGit(t, dir, "config", "remote.origin.url", "https://user:"+madeUpStoredLogin+"@host.example/")
}

// refusedForLogin checks that text names the repository and the key, and holds
// no login.
func refusedForLogin(t *testing.T, name, text, repo string) {
	t.Helper()
	if !strings.Contains(text, repo+` holds a login under "remote.origin.url"`) {
		t.Errorf("%s: want a refusal naming %s and the key, got: %s", name, repo, text)
	}
	if strings.Contains(text, madeUpStoredLogin) {
		t.Errorf("%s: the refusal holds the login: %s", name, text)
	}
}

// A document session isn't started beside a clone that stores a login.
func TestStageDocument_RefusesAStoredLogin(t *testing.T) {
	root, home := setupWatchCharEnv(t)
	fakes := installWatchCharFakes(t)
	stubWatchTrust(t, home, false)
	stubKotoVersion(t, "koto 0.49.0 (b37fa68 2026-12-13T19:20:57Z)")
	setReviewCallerEnv(t)
	provisionWithDocPlugin(t)
	prev := provisionInstanceFunc
	t.Cleanup(func() { provisionInstanceFunc = prev })
	provisionInstanceFunc = func(ctx context.Context, root, cwd, namePrefix, sep string, workers int) (provisionResult, error) {
		res, err := prev(ctx, root, cwd, namePrefix, sep, workers)
		if err == nil {
			storeLogin(t, filepath.Join(res.Path, "public", "lib"))
		}
		return res, err
	}
	s, _ := newTestDocumentSource(t, root, true)
	_, err := stageOneDocument(t, s)
	if err == nil || len(fakes.launches) != 0 {
		t.Fatalf("err = %v with %d launches, want a refusal and none", err, len(fakes.launches))
	}
	refusedForLogin(t, "the stage", err.Error(), "public/lib")
}

// A pass skips the review whose clone stores a login and stages the next one.
func TestRunWatchOnce_AStoredLoginStopsOnlyItsReview(t *testing.T) {
	e := newCapPassEnv(t, 2, "")
	fetches := 0
	fetchPRHeadFunc = func(_ context.Context, _, _, checkoutDir, _ string) error { // installWatchCharFakes restores the original
		fakePRClone(t, checkoutDir)
		if fetches++; fetches == 1 {
			storeLogin(t, checkoutDir)
		}
		return nil
	}
	cmd, out, errOut := newWatchCharCmd()
	err := runWatchOnce(cmd, nil)
	if err == nil {
		t.Fatal("the pass doesn't say that a review was refused")
	}
	refusedForLogin(t, "the pass", err.Error(), watch.DefaultCloneRelDir)
	if strings.Contains(out.String()+errOut.String(), madeUpStoredLogin) {
		t.Errorf("the pass printed the login:\n%s\n%s", out, errOut)
	}
	if got := e.stagedNumbers(t); fetches != 2 || e.launches != 1 || !slices.Equal(got, []int{2}) {
		t.Errorf("%d fetches, %d launches, staged %v, want 2, 1 and the second review", fetches, e.launches, got)
	}
}

// A login stored since the stage refuses the wake, before the session is
// stopped and in the gate after it, and an open. With the login gone, open
// goes on.
func TestWakeAndOpen_RefuseAStoredLogin(t *testing.T) {
	f := newFollowupFixture(t, true, nil)
	rec := f.loadRecord(t)
	opts, err := readSavedOptionsFunc(defaultJobsDir(), watchCharSessionID)
	if err != nil {
		t.Fatal(err)
	}
	clone := filepath.Join(f.inst, watch.DefaultCloneRelDir)
	storeLogin(t, clone)
	_, gate := runReviewWakeGate(io.Discard, f.inst, rec, true, opts, snapshotReviewSettings(f.inst))
	attached, open := openReviewForReal(t, f)
	for name, err := range map[string]error{"precheck": reviewWakePrecheck(f.inst, rec), "gate": gate, "open": open} {
		if err == nil {
			t.Errorf("%s: goes on, want a refusal", name)
			continue
		}
		refusedForLogin(t, name, err.Error(), watch.DefaultCloneRelDir)
	}
	if len(attached) != 0 {
		t.Errorf("open attached %v", attached)
	}
	if open != nil {
		assertInOrder(t, open, "holds a login", "then run niwa watch open "+rec.Handle+" again", "If that doesn't help")
	}
	passGit(t, clone, "config", "--unset", "remote.origin.url")
	if attached, err := openReviewForReal(t, f); err != nil || len(attached) != 1 {
		t.Errorf("open with the login gone: attached %v, err %v", attached, err)
	}
}
