package cli

import (
	"context"
	"fmt"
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
	if !strings.Contains(text, "a user name alone in an https:// address counts too") {
		t.Errorf("%s: the refusal doesn't say that a user name alone counts: %s", name, text)
	}
	if strings.Contains(text, madeUpStoredLogin) {
		t.Errorf("%s: the refusal holds the login: %s", name, text)
	}
}

// A document session isn't started beside a clone that stores a login. Its
// instance holds no pull request's clone, so a folder named like one is judged
// in full.
func TestStageDocument_RefusesAStoredLogin(t *testing.T) {
	t.Run("a repository", func(t *testing.T) {
		stageDocumentBesideLogin(t, "public/lib", func(inst string) { storeLogin(t, filepath.Join(inst, "public", "lib")) })
	})
	t.Run("a folder named like a pull request's clone", func(t *testing.T) {
		bare := watch.DefaultCloneRelDir + "/testdata/bare"
		stageDocumentBesideLogin(t, bare, func(inst string) {
			dir := filepath.Join(inst, filepath.FromSlash(bare))
			passGit(t, inst, "init", "-q", "--bare", dir)
			passGit(t, dir, "config", "remote.origin.url", "https://user:"+madeUpStoredLogin+"@host.example/")
		})
	})
}

// stageDocumentBesideLogin stages a document in an instance store has added a
// login to, and checks that the stage is refused naming repo.
func stageDocumentBesideLogin(t *testing.T, repo string, store func(inst string)) {
	t.Helper()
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
			store(res.Path)
		}
		return res, err
	}
	s, _ := newTestDocumentSource(t, root, true)
	_, err := stageOneDocument(t, s)
	if err == nil || len(fakes.launches) != 0 {
		t.Fatalf("err = %v with %d launches, want a refusal and none", err, len(fakes.launches))
	}
	refusedForLogin(t, "the stage", err.Error(), repo)
}

// A pass stops at the first review whose clone stores a login: the next one
// isn't fetched.
func TestRunWatchOnce_StopsAtAStoredLogin(t *testing.T) {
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
	if got := e.stagedNumbers(t); fetches != 1 || e.launches != 0 || len(got) != 0 {
		t.Errorf("%d fetches, %d launches, staged %v, want 1 and nothing started", fetches, e.launches, got)
	}
}

// Among a pull request's files, a folder that only looks like a git directory
// is left out of the check, so its reviews are staged as usual.
func TestRunWatchOnce_StagesAReviewWithABareFixture(t *testing.T) {
	for name, config := range map[string]string{
		"a login":    "[remote \"origin\"]\n\turl = https://user:" + madeUpStoredLogin + "@host.example/\n",
		"unreadable": "[remote\n",
	} {
		t.Run(name, func(t *testing.T) {
			e := newCapPassEnv(t, 2, "")
			fetchPRHeadFunc = func(_ context.Context, _, _, checkoutDir, _ string) error { // installWatchCharFakes restores the original
				fakePRClone(t, checkoutDir)
				bare := filepath.Join(checkoutDir, "testdata", "bare")
				for file, text := range map[string]string{"HEAD": "ref: refs/heads/main\n", "config": config, "objects/.gitkeep": "", "refs/.gitkeep": ""} {
					writeTestFile(t, filepath.Join(bare, file), text)
				}
				return nil
			}
			e.pass(t)
			if got := e.stagedNumbers(t); !slices.Equal(got, []int{1, 2}) {
				t.Errorf("staged %v, want both reviews", got)
			}
		})
	}
}

// A review refused over a configuration git can't read leaves its instance and
// its head recorded, so the refusal says that this head won't be reviewed. The
// next pass goes on to the next review.
func TestRunWatchOnce_SaysAKeptHeadWontBeReviewed(t *testing.T) {
	e := newCapPassEnv(t, 2, "")
	prev := provisionInstanceFunc // newCapPassEnv restores the original
	provisionInstanceFunc = func(ctx context.Context, root, cwd, namePrefix, sep string, workers int) (provisionResult, error) {
		res, err := prev(ctx, root, cwd, namePrefix, sep, workers)
		if err == nil {
			lib := filepath.Join(res.Path, "public", "lib")
			passGit(t, t.TempDir(), "init", "-q", lib)
			writeTestFile(t, filepath.Join(lib, ".git", "config"), "[remote\n")
		}
		return res, err
	}
	for num := 1; num <= 2; num++ {
		cmd, _, _ := newWatchCharCmd()
		err := runWatchOnce(cmd, nil)
		if err == nil {
			t.Fatalf("pass %d doesn't say that a review was refused", num)
		}
		for _, want := range []string{
			fmt.Sprintf("staging acme/widget#%d: ", num),
			"the git configuration of public/lib can't be read",
			"this pull request's head " + capPassHead(num) + " won't be reviewed",
		} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("pass %d doesn't say %q: %v", num, want, err)
			}
		}
	}
	if e.launches != 0 {
		t.Errorf("%d launches, want none", e.launches)
	}
}

// Staged documents still get their turn after a review is refused for a stored
// login.
func TestDocumentPass_StoredLoginLeavesDocuments(t *testing.T) {
	e := newDocPassEnv(t, 5, "alpha", "beta")
	e.mustRun(t)
	e.gh.setPRs(2)
	e.accept("alpha", "beta")
	fetches := 0
	fetchPRHeadFunc = func(_ context.Context, _, _, checkoutDir, _ string) error { // installWatchCharFakes restores the original
		fetches++
		fakePRClone(t, checkoutDir)
		storeLogin(t, checkoutDir)
		return nil
	}
	out, _, err := e.run(t)
	if err == nil {
		t.Fatalf("the pass doesn't say that a review was refused:\n%s", out)
	}
	refusedForLogin(t, "the pass", err.Error(), watch.DefaultCloneRelDir)
	if got := stagedInPass(out); fetches != 1 || len(got) != 0 {
		t.Errorf("%d fetches, reviews staged %v, want 1 and none", fetches, got)
	}
	if staged, deferred := docTopicsIn(out); !slices.Equal(staged, []string{"alpha", "beta"}) || len(deferred) != 0 {
		t.Errorf("documents staged %v, deferred %v, want both staged\n%s", staged, deferred, out)
	}
}

// A wake refused for a stored login is held, and status says where the cause is
// printed: the hold keeps only a reason word.
func TestWakePass_HoldsAStoredLogin(t *testing.T) {
	f := newReviewWakeFixture(t, true, nil)
	f.turnOn(t)
	storeLogin(t, filepath.Join(f.inst, watch.DefaultCloneRelDir))
	if out := f.pass(t); strings.Contains(out, madeUpStoredLogin) {
		t.Errorf("the pass printed the login:\n%s", out)
	}
	f.assertHeld(t, retaskSettingsDrift)
	f.assertNothingSent(t)
	got := wakeReleaseText(f.root, watchCharSessionID, retaskSettingsDrift)
	for _, want := range []string{"one of niwa's checks refused", "niwa retask prints the cause"} {
		if !strings.Contains(got, want) {
			t.Errorf("status doesn't say %q: %s", want, got)
		}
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
