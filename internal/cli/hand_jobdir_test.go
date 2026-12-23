package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// The job directory of a session that cleanup or destroy passes to claude rm
// goes with the session, so the work in it is judged with the instance's.

// jobDirRepo clones a fresh repository, pushed to a local remote the
// workspace at root declares, into jobDir/tmp/app and returns the clone.
// Local-path remotes are admitted on the rule's git calls.
func jobDirRepo(t *testing.T, root, jobDir string) string {
	t.Helper()
	fileRemoteRemovalEnv(t)
	base := canonicalTempDir(t)
	remote := filepath.Join(base, "app.git")
	passGit(t, base, "init", "-q", "--bare", "-b", "main", remote)
	seed := filepath.Join(base, "seed")
	passGit(t, base, "init", "-q", "-b", "main", seed)
	writeTestFile(t, filepath.Join(seed, "README"), "hi\n")
	passGit(t, seed, "add", "README")
	passGit(t, seed, "commit", "-q", "-m", "init")
	passGit(t, seed, "push", "-q", remote, "main")
	tmp := filepath.Join(jobDir, "tmp")
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	clone := filepath.Join(tmp, "app")
	passGit(t, base, "clone", "-q", "file://"+remote, clone)
	declareRepoURL(t, root, "app", "file://"+remote)
	return clone
}

// jobDirUnpushed is jobDirRepo with a commit on the branch never-pushed that
// no remote holds.
func jobDirUnpushed(t *testing.T, root, jobDir string) string {
	t.Helper()
	clone := jobDirRepo(t, root, jobDir)
	passGit(t, clone, "checkout", "-q", "-b", "never-pushed")
	writeTestFile(t, filepath.Join(clone, "work.txt"), "work\n")
	passGit(t, clone, "add", "work.txt")
	passGit(t, clone, "commit", "-q", "-m", "work")
	return clone
}

// deletingClaudeRm wraps the test's claude rm so that it deletes the job
// directory named by the short id under jobs, as Claude Code's does.
func deletingClaudeRm(t *testing.T, jobs string) {
	t.Helper()
	prev := removalpass.RemoveClaudeSessionFunc
	removalpass.RemoveClaudeSessionFunc = func(ctx context.Context, id string) (string, error) {
		out, err := prev(ctx, id)
		if err != nil {
			return out, err
		}
		return out, os.RemoveAll(filepath.Join(jobs, id))
	}
	t.Cleanup(func() { removalpass.RemoveClaudeSessionFunc = prev })
}

// assertJobDirWorkKept fails when the repository at clone is gone.
func assertJobDirWorkKept(t *testing.T, clone string, err error) {
	t.Helper()
	if _, serr := os.Stat(filepath.Join(clone, ".git")); serr != nil {
		t.Fatalf("an unpushed commit in a repository there is deleted without being reported: %v (the command returned %v)", serr, err)
	}
	passGit(t, clone, "rev-parse", "--verify", "-q", "never-pushed")
}

func TestCleanupKeepsUnpushedWorkInTheJobDirectory(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	clone := jobDirUnpushed(t, f.root, filepath.Join(f.jobs, tgtAlpha.sessionID[:8]))
	deletingClaudeRm(t, f.jobs)

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	assertJobDirWorkKept(t, clone, err)
	assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupUnpushedWork)
	assertCleanupKeptAll(t, f, tgtAlpha)
}

// discardJobPath writes a discard record of p for the cleanup fixture's
// instance, as niwa discard would have for its session.
func discardJobPath(t *testing.T, f *cleanupFixture, p string) {
	t.Helper()
	now := time.Now()
	err := removal.WriteDiscard(removal.NewLedgerStore(enginebase.HomeDir(), f.root), f.inst, removal.DiscardRecord{
		Paths: []removal.DiscardPath{{Path: p, Owner: "dana", WrittenAt: now.UTC(), SessionID: tgtAlpha.sessionID}},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
}

// cleanup never acts on a discard, so one naming a file in a job directory
// that is gone doesn't stop it.
func TestCleanupGoesAheadWithADiscardInAJobDirectoryThatIsGone(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	discardJobPath(t, f, "job:notes.md")
	if err := os.RemoveAll(filepath.Join(f.jobs, tgtAlpha.sessionID[:8])); err != nil {
		t.Fatal(err)
	}

	if out, _, err := f.run(t, tgtAlpha.sessionID); err != nil {
		t.Fatalf("cleanup: %v\n%s", err, out)
	}
	if _, err := os.Lstat(f.inst); !os.IsNotExist(err) {
		t.Errorf("the instance is still there: %v", err)
	}
}

// With the job directory there, the discard releases nothing for cleanup: an
// untracked file it names still refuses the command, for the file itself.
func TestCleanupReleasesNothingForADiscardInTheJobDirectory(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	clone := jobDirRepo(t, f.root, filepath.Join(f.jobs, tgtAlpha.sessionID[:8]))
	work := filepath.Join(clone, "work.txt")
	writeTestFile(t, work, "work\n")
	discardJobPath(t, f, "job:tmp/app/work.txt")
	deletingClaudeRm(t, f.jobs)

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	if _, serr := os.Stat(work); serr != nil {
		t.Fatalf("the file is gone: %v (cleanup returned %v)", serr, err)
	}
	wr, _ := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupUnpushedWork)
	if !strings.Contains(wr.Detail, "work.txt") || strings.Contains(wr.Detail, "discard record") {
		t.Errorf("the refusal should name work.txt and not the discard record:\n%s", wr.Detail)
	}
	assertCleanupKeptAll(t, f, tgtAlpha)
}

func TestDestroyKeepsUnpushedWorkInTheJobDirectory(t *testing.T) {
	root, jobDir, fake := destroyVetSetup(t, false, false, "")
	clone := jobDirUnpushed(t, root, jobDir)
	deletingClaudeRm(t, filepath.Dir(jobDir))

	err := runDestroy(destroyCmd, []string{"alpha"})
	assertJobDirWorkKept(t, clone, err)
	if err == nil {
		t.Fatal("destroy succeeded; want it refused for the work in the job directory")
	}
	if len(fake.removed) != 0 {
		t.Fatalf("claude rm ran: %q", fake.removed)
	}
	assertInstancesExist(t, root, "alpha", "beta")
	if !mappingExists(t, root, ownerSID) {
		t.Fatal("the session's mapping is gone")
	}
}
