package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal/removaltest"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// An unforced niwa reset runs the check an unforced niwa destroy runs. Every
// test here resets two instances of one workspace with the same command: held,
// which something needs, and free, its twin with nothing holding it. A refusal
// of held counts only because free, in the same run, is reset.
//
// A reset that goes ahead stops at the seam between its destroy and its
// create, with the instance's directory gone, so nothing is ever created.

// errResetSeam is what the seam between reset's destroy and create returns.
var errResetSeam = errors.New("stopped between the destroy and the create")

// resetPair is a workspace with two instances, held and free, each a clean
// clone of the same remote with nothing in it that isn't pushed. It returns
// the root. The home directory and the lock files are the test's own.
func resetPair(t *testing.T) string {
	t.Helper()
	root := destroyTestSetup(t, []string{"held", "free"})
	if err := os.MkdirAll(filepath.Join(root, ".niwa", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	remote := filepath.Join(canonicalTempDir(t), "app.git")
	passGit(t, root, "init", "-q", "--bare", "-b", "main", remote)
	src := filepath.Join(canonicalTempDir(t), "seed")
	resetCheckRepo(t, src)
	passGit(t, src, "push", "-q", remote, "main")
	for _, name := range []string{"held", "free"} {
		inst := filepath.Join(root, name)
		passGit(t, root, "clone", "-q", "file://"+remote, filepath.Join(inst, "app"))
		setResetRepos(t, inst, map[string]bool{"app": true})
	}
	declareRepoURL(t, root, "app", "file://"+remote)
	fileRemoteRemovalEnv(t)
	chdirTo(t, root)
	shortLockWait(t, 100*time.Millisecond)

	prevForce, prevSeam := resetForce, resetBetweenDestroyAndCreate
	t.Cleanup(func() { resetForce, resetBetweenDestroyAndCreate = prevForce, prevSeam })
	resetForce = false
	resetBetweenDestroyAndCreate = func(string) error { return errResetSeam }
	return root
}

// assertResetDeletes runs niwa reset of the named instance and checks that it
// went ahead: the seam was reached and the directory is gone.
func assertResetDeletes(t *testing.T, root, name string) string {
	t.Helper()
	err, stderr := runResetCheckNamed(t, name)
	if !errors.Is(err, errResetSeam) {
		t.Fatalf("reset of %s: %v, want it to go ahead\nstderr:\n%s", name, err, stderr)
	}
	if _, err := os.Lstat(filepath.Join(root, name)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("instance %s is still there after its reset deleted it: %v", name, err)
	}
	return stderr
}

func TestReset_WithoutForceRefusesWhatDestroyRefuses(t *testing.T) {
	for _, tc := range []struct {
		name string
		// hold makes something need the instance held.
		hold func(t *testing.T, root string)
		// passed is what a reset that goes ahead anyway shows.
		passed string
		want   []string
	}{
		{
			name:   "an unpushed commit",
			hold:   func(t *testing.T, root string) { commitUnpushed(t, filepath.Join(root, "held", "app")) },
			passed: "a clean work tree with unpushed commits passes",
			want:   []string{"app", "unpushed"},
		},
		{
			name: "a running session",
			hold: func(t *testing.T, root string) {
				mapNamedSession(t, root, ownerSID, filepath.Join(root, "held"), "fix-thing")
				installFakeClaudeSessions(t, &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{runningRow(ownerSID)}})
			},
			passed: "a running session in the instance",
			want:   []string{"Claude session 11111111 (fix-thing) is still running"},
		},
		{
			name: "a clone whose .git is stored as .GIT",
			hold: func(t *testing.T, root string) {
				removaltest.RespellGit(t, filepath.Join(root, "held", "app"))
			},
			passed: "a clone niwa can't read as a repository",
			want:   []string{"git entry not spelled .git: app/.GIT"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := resetPair(t)
			tc.hold(t, root)

			err, stderr := runResetCheckNamed(t, "held")
			if errors.Is(err, errResetSeam) {
				t.Fatalf("%s: niwa reset without --force deleted the instance\nstderr:\n%s", tc.passed, stderr)
			}
			if err == nil {
				t.Fatal("reset of held succeeded")
			}
			out := err.Error() + "\n" + stderr
			for _, want := range append(tc.want, "nothing was reset", "niwa reset --force held") {
				if !strings.Contains(out, want) {
					t.Errorf("the refusal doesn't say %q:\n%s", want, out)
				}
			}
			assertInstancesExist(t, root, "held")
			if _, err := os.Stat(filepath.Join(root, "held", "app", "README")); err != nil {
				t.Errorf("the refused reset removed part of the instance: %v", err)
			}

			assertResetDeletes(t, root, "free")
		})
	}
}
