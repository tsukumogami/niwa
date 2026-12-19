package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// niwa watch discard asks the removal rule before it stops or removes the
// review's session (issue 1335): claude rm deletes the session's job
// directory, which the rule judges with the instance.

// judgeFirstReview stages one review whose running session has its job
// directory laid out as Claude Code writes it, named by the first eight
// characters of the session id, and whose session mapping is recorded. It
// returns the harness, the record and the job directory.
func judgeFirstReview(t *testing.T) (*discardEnv, watch.StagedRecord, string) {
	t.Helper()
	d := newDiscardEnv(t, []stagedPassPR{{number: 1, createdAt: passT0}})
	rec := d.recordFor(t, 1)
	if err := os.RemoveAll(filepath.Join(d.jobsDir, rec.ShortID)); err != nil {
		t.Fatal(err)
	}
	rec.SessionID, rec.ShortID = "abcd1234-0000-4000-8000-000000000001", "abcd1234"
	writeJobStateFile(t, d.jobsDir, rec.ShortID, rec.SessionID, rec.InstancePath, map[string]any{"state": "running"})
	if err := watch.SaveStagedRecord(d.root, rec); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteSessionMapping(d.root, workspace.SessionMapping{
		SessionID: rec.SessionID, InstanceName: filepath.Base(rec.InstancePath), InstancePath: rec.InstancePath,
		Ephemeral: true, Origin: workspace.MappingOriginWatch,
	}); err != nil {
		t.Fatal(err)
	}
	return d, rec, filepath.Join(d.jobsDir, rec.ShortID)
}

// unpushedRepo makes a repository in dir holding one commit no remote holds,
// and returns the commit.
func unpushedRepo(t *testing.T, dir string) string {
	t.Helper()
	passGit(t, filepath.Dir(dir), "init", "-q", "-b", "main", dir)
	writeTestFile(t, filepath.Join(dir, "work.go"), "package work\n")
	passGit(t, dir, "add", "work.go")
	passGit(t, dir, "commit", "-q", "-m", "work nobody pushed")
	return strings.TrimSpace(passGitOut(t, dir, "rev-parse", "HEAD"))
}

// assertReviewWhole checks that discard left the review's job directory,
// instance, session mapping and staged record in place, and never ran
// claude rm.
func assertReviewWhole(t *testing.T, d *discardEnv, rec watch.StagedRecord, jobDir, out string) {
	t.Helper()
	if len(d.claude.rms) != 0 {
		t.Errorf("claude rm ran for %v:\n%s", d.claude.rms, out)
	}
	if _, err := os.Stat(filepath.Join(jobDir, "state.json")); err != nil {
		t.Errorf("the session's job entry is gone: %v", err)
	}
	if slices.Contains(*d.destroyed, rec.InstancePath) {
		t.Errorf("the instance was destroyed:\n%s", out)
	}
	assertRecordAndMapping(t, d, rec)
}

// assertRecordAndMapping checks that the staged record and the session
// mapping are still there.
func assertRecordAndMapping(t *testing.T, d *discardEnv, rec watch.StagedRecord) {
	t.Helper()
	if got := d.stagedNumbers(t); !slices.Equal(got, []int{rec.Number}) {
		t.Errorf("staged records %v, want [%d]", got, rec.Number)
	}
	mappings, err := workspace.ListSessionMappings(d.root)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(mappings, func(m workspace.SessionMapping) bool { return m.SessionID == rec.SessionID }) {
		t.Errorf("the session mapping is gone")
	}
}

// TestWatchDiscard_UnpushedWorkInTheJobDirectoryKeepsTheWholeReview: a
// repository in the session's job directory holds a commit no remote has.
// The rule keeps the review for it, so discard refuses before it stops the
// session, and the commit is still there.
func TestWatchDiscard_UnpushedWorkInTheJobDirectoryKeepsTheWholeReview(t *testing.T) {
	d, rec, jobDir := judgeFirstReview(t)
	repo := filepath.Join(jobDir, "scratch")
	head := unpushedRepo(t, repo)

	out, err := runDiscard(t, "github", true, "")
	if _, statErr := os.Stat(filepath.Join(repo, ".git")); statErr != nil {
		t.Fatalf("Work in the session's job directory can be lost that way: discard deleted the unpushed commit %s (%v)\n%s", head, statErr, out)
	}
	if got := strings.TrimSpace(passGitOut(t, repo, "rev-parse", "HEAD")); got != head {
		t.Errorf("the repository's head is %s, want %s", got, head)
	}
	if err == nil {
		t.Errorf("discard exited 0 with a kept review:\n%s", out)
	}
	if len(d.claude.stops) != 0 {
		t.Errorf("claude stop ran for %v", d.claude.stops)
	}
	for _, want := range []string{"held: repository check: ", "scratch", "discarded 0 of 1 staged reviews from github"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	assertReviewWhole(t, d, rec, jobDir, out)
}
