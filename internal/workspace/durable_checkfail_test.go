package workspace

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A branch the scan couldn't place because a check couldn't run says what
// couldn't be checked, counts no commits and says nothing of unpushed work.
func requireNoCount(t *testing.T, l Loss) {
	t.Helper()
	for _, bad := range []string{"commit", "unpushed", "not on any"} {
		if strings.Contains(l.Detail, bad) {
			t.Errorf("detail %q has %q, but a check that couldn't run counts nothing", l.Detail, bad)
		}
	}
}

// A clean clone of its default branch whose remote is gone: the tip is in the
// remote-tracking ref, so all that's missing is a current look.
func TestDurable_CleanCloneUnreachableRemoteIsUnverifiedWithNoCount(t *testing.T) {
	f := newDurableFixture(t)
	gitRun(t, f.repo, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone.git"))

	l := requireBranchLoss(t, f.scan(WithForge(&fakeForge{})), "main", LossUnverified, "couldn't reach origin")
	requireNoCount(t, l)
	if !l.Kind.CouldNotCheck() {
		t.Errorf("kind %q isn't a check that couldn't run", l.Kind)
	}
}

// A commit no remote-tracking ref holds is held even when the remote can't be
// reached, and the finding names the commit.
func TestDurable_LocalCommitWithUnreachableRemoteIsHeldAndNamed(t *testing.T) {
	f := newDurableFixture(t)
	f.commit(f.repo, "local.txt", "mine\n", "local work")
	tip := strings.TrimSpace(gitOut(t, f.repo, "rev-parse", "--short=7", "HEAD"))
	gitRun(t, f.repo, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone.git"))

	l := requireBranchLoss(t, f.scan(WithForge(&fakeForge{})), "main", LossLocalOnlyBranch, "1 commit not known to be on origin", tip, "couldn't reach origin")
	if l.Kind.CouldNotCheck() {
		t.Errorf("kind %q reads as a check that couldn't run", l.Kind)
	}
}

// The default branch's commit has to be fetched to compare, and the fetch
// fails: the branch is unverified naming the fetch's reason, with no count.
// A fetch the scan's own bound killed says "timed out after", not "signal:
// killed".
func TestDurable_FailedFetchOfDefaultBranchIsUnverifiedWithNoCount(t *testing.T) {
	f := newDurableFixture(t)
	f.pushToMainFromOther("new.txt", "theirs\n", "advance main")

	t.Run("fetch error", func(t *testing.T) {
		fetch := func(context.Context, string, string, []string) (string, error) {
			return "", errors.New("fetching from origin: fatal: unable to access")
		}
		s := f.scan(WithGitCommand(plainGitCommand), WithRemoteFetch(fetch), WithForge(&fakeForge{}))
		l := requireBranchLoss(t, s, "main", LossUnverified, "couldn't compare with origin/main", "unable to access")
		requireNoCount(t, l)
	})

	t.Run("fetch killed by the bound", func(t *testing.T) {
		fetch := func(ctx context.Context, _, _ string, _ []string) (string, error) {
			<-ctx.Done()
			return "", errors.New("signal: killed")
		}
		s := f.scan(WithGitCommand(plainGitCommand), WithRemoteFetch(fetch), WithForge(&fakeForge{}), WithNetworkTimeout(100*time.Millisecond))
		l := requireBranchLoss(t, s, "main", LossUnverified, "timed out after 100ms")
		if strings.Contains(l.Detail, "signal: killed") {
			t.Errorf("detail %q names the signal, not the bound", l.Detail)
		}
		requireNoCount(t, l)
	})
}
