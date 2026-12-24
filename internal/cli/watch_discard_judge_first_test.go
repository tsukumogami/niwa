package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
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
	for _, want := range []string{"repository check: job:scratch: ", "discarded 0 of 1 staged reviews from github"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	assertReviewWhole(t, d, rec, jobDir, out)
}

// TestWatchDiscard_WorkWrittenBeforeTheStopKeepsTheSession: the rule passes
// the review, and the session commits work in its job directory before it
// stops. The rule is asked again before claude rm, so the work stays.
func TestWatchDiscard_WorkWrittenBeforeTheStopKeepsTheSession(t *testing.T) {
	d, rec, jobDir := judgeFirstReview(t)
	repo := filepath.Join(jobDir, "scratch")
	stop := stopSessionFunc
	stopSessionFunc = func(ctx context.Context, short string) error {
		unpushedRepo(t, repo)
		return stop(ctx, short)
	}

	out, err := runDiscard(t, "github", true, "")
	if err == nil {
		t.Errorf("discard exited 0 with a kept review:\n%s", out)
	}
	if !slices.Equal(d.claude.stops, []string{rec.ShortID}) {
		t.Errorf("claude stop ran for %v, want [%s]", d.claude.stops, rec.ShortID)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git")); err != nil {
		t.Errorf("the work is gone: %v", err)
	}
	for _, want := range []string{"repository check: job:scratch: ", "left stopped, still listed in Claude Code's agent view: " + rec.ShortID} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	assertReviewWhole(t, d, rec, jobDir, out)
}

// TestWatchDiscard_ARuleThatCantBeAskedKeepsTheWholeReview: a removal rule
// niwa can't ask keeps the review as could-not-check, before anything is
// stopped or deleted.
func TestWatchDiscard_ARuleThatCantBeAskedKeepsTheWholeReview(t *testing.T) {
	cases := map[string]struct {
		arrange func(t *testing.T, d *discardEnv)
		want    string
	}{
		"jobs root": {
			arrange: func(t *testing.T, _ *discardEnv) {
				prev := passHomeDir
				passHomeDir = func() (string, error) { return "", errors.New("no home") }
				t.Cleanup(func() { passHomeDir = prev })
			},
			want: "the removal rule couldn't be asked: the jobs root can't be resolved",
		},
		// A jobs root the rule can't list reads to it as a session with no
		// job directory.
		"jobs root listing": {
			arrange: func(t *testing.T, _ *discardEnv) {
				home := t.TempDir()
				writeTestFile(t, filepath.Join(home, ".claude", "jobs"), "not a directory\n")
				prev := passHomeDir
				passHomeDir = func() (string, error) { return home, nil }
				t.Cleanup(func() { passHomeDir = prev })
			},
			want: "the removal rule couldn't be asked: the jobs root can't be listed",
		},
		"session facts": {
			arrange: func(t *testing.T, _ *discardEnv) {
				prev := removalpass.UnitSessionFactsFunc
				removalpass.UnitSessionFactsFunc = func(context.Context, string, string, string, time.Time, io.Writer) ([]removal.SessionFacts, bool) {
					return nil, false
				}
				t.Cleanup(func() { removalpass.UnitSessionFactsFunc = prev })
			},
			want: "the removal rule couldn't be asked: its sessions' facts could not be read",
		},
		"removal settings": {
			arrange: func(t *testing.T, d *discardEnv) {
				path := filepath.Join(d.root, ".niwa", "workspace.toml")
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				writeTestFile(t, path, string(data)+"\n[session.removal]\nkept_set_max_gib = -1\n")
			},
			// The pre-removal check reads the same file first and refuses it.
			want: "session.removal.kept_set_max_gib: -1 is negative",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			d, rec, jobDir := judgeFirstReview(t)
			c.arrange(t, d)

			out, err := runDiscard(t, "github", true, "")
			if err == nil {
				t.Errorf("discard exited 0 with a kept review:\n%s", out)
			}
			for _, want := range []string{"could not check: ", c.want} {
				if !strings.Contains(out, want) {
					t.Errorf("output lacks %q:\n%s", want, out)
				}
			}
			if len(d.claude.stops) != 0 {
				t.Errorf("claude stop ran for %v", d.claude.stops)
			}
			assertReviewWhole(t, d, rec, jobDir, out)
		})
	}
}

// TestWatchDiscard_AnInstanceRemovedMeanwhileKeepsTheJobDirectory: another
// command removes the instance after discard listed the review. The rule then
// has no instance to judge, and the job directory stays.
func TestWatchDiscard_AnInstanceRemovedMeanwhileKeepsTheJobDirectory(t *testing.T) {
	d, rec, jobDir := judgeFirstReview(t)
	repo := filepath.Join(jobDir, "scratch")
	unpushedRepo(t, repo)
	if err := os.RemoveAll(rec.InstancePath); err != nil {
		t.Fatal(err)
	}
	src, ok := watch.LookupSource("github")
	if !ok {
		t.Fatal("the github source isn't registered")
	}
	var out bytes.Buffer
	disc := &discarder{
		ctx: context.Background(), out: &out, root: d.root, src: src,
		gate:   removalpass.NewRemovalGate(d.root, removeStepWatchDiscard, &out),
		onReap: removalpass.NewOnReapStep(d.root, &out),
	}

	why := disc.discardWhy(discardRow{handle: rec.Handle, rec: rec})
	if !strings.Contains(why.Reason, "its instance is gone") {
		t.Errorf("reason = %q, want the missing instance\n%s", why.Reason, out.String())
	}
	if _, err := os.Stat(filepath.Join(repo, ".git")); err != nil {
		t.Errorf("the work is gone: %v", err)
	}
	if len(d.claude.stops) != 0 {
		t.Errorf("claude stop ran for %v", d.claude.stops)
	}
	assertReviewWhole(t, d, rec, jobDir, out.String())
}

// TestWatchDiscard_AFailedDestroyKeepsTheRecord: a destroy that fails is
// reported, discard exits 1, and the mapping and the record stay.
func TestWatchDiscard_AFailedDestroyKeepsTheRecord(t *testing.T) {
	d, rec, _ := judgeFirstReview(t)
	writeTestFile(t, filepath.Join(rec.InstancePath, watch.DefaultDraftRelPath), keptRestageDraft)
	destroyInstanceFunc = func(string) error { return errors.New("directory not empty") } // newDiscardEnv restores the original

	out, err := runDiscard(t, "github", true, "")
	if err == nil {
		t.Errorf("discard exited 0 after a failed destroy:\n%s", out)
	}
	for _, want := range []string{
		"could not check: its session is gone, but its instance couldn't be destroyed, so its record stays: directory not empty",
		"discarded 0 of 1 staged reviews from github",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "removed review draft") {
		t.Errorf("a draft still in the instance was reported removed:\n%s", out)
	}
	assertRecordAndMapping(t, d, rec)
}

// TestWatchDiscard_ADestroyErrorOnAnInstanceThatIsGoneStillDiscards: the
// destroy complains, but the instance is gone, so nothing is left to keep.
func TestWatchDiscard_ADestroyErrorOnAnInstanceThatIsGoneStillDiscards(t *testing.T) {
	d, _, _ := judgeFirstReview(t)
	destroyInstanceFunc = func(path string) error { // newDiscardEnv restores the original
		if err := os.RemoveAll(path); err != nil {
			return err
		}
		return errors.New("a late complaint")
	}

	out, err := runDiscard(t, "github", true, "")
	if err != nil {
		t.Fatalf("discard: %v\n%s", err, out)
	}
	if got := d.stagedNumbers(t); len(got) != 0 {
		t.Errorf("staged records %v, want none", got)
	}
}
