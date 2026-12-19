package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"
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
	prev := removeClaudeSessionFunc
	removeClaudeSessionFunc = func(ctx context.Context, id string) (string, error) {
		out, err := prev(ctx, id)
		if err != nil {
			return out, err
		}
		return out, os.RemoveAll(filepath.Join(jobs, id))
	}
	t.Cleanup(func() { removeClaudeSessionFunc = prev })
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
