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

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/watch"
)

// Every removal records the leftover commits it lets go before it deletes
// anything, and keeps everything when it can't. Here are the routes other than
// reap, retire and a listed instance's destroy: an unlisted directory, a
// session whose instance is gone, and the ones that ask keptByRule or discard
// a review. Each leftover is a commit an amend replaced, which the rule lets
// go although the amend may have dropped something.

// amendLeftover amends the clone's newest commit and returns the id the amend
// replaced, which only the clone's logs then hold.
func amendLeftover(t *testing.T, clone string) string {
	t.Helper()
	old := strings.TrimSpace(passGitOut(t, clone, "rev-parse", "HEAD"))
	passGit(t, clone, "commit", "-q", "--amend", "-m", "amended")
	return old
}

// pushedAmendLeftover commits in the clone, amends that and pushes the result.
func pushedAmendLeftover(t *testing.T, clone string) string {
	t.Helper()
	commitUnpushed(t, clone)
	old := amendLeftover(t, clone)
	passGit(t, clone, "push", "-q", "origin", "HEAD:main")
	return old
}

// assertRecorded fails unless the workspace has one removal record, for the
// instance named, that lists commit in repo and nothing else.
func assertRecorded(t *testing.T, root, instance, repo, commit string) {
	t.Helper()
	recs := leftoverRecords(t, root)
	if len(recs) != 1 || recs[0].Instance != instance || len(recs[0].LetGo) != 1 ||
		recs[0].LetGo[0].Repo != repo || recs[0].LetGo[0].Commit != commit {
		t.Errorf("removal records %+v; want one for %s with %s in %s", recs, instance, commit, repo)
	}
}

func leftoverRecords(t *testing.T, root string) []release.Removal {
	t.Helper()
	recs, err := release.Removals(enginebase.HomeDir(), root, time.Now(), "")
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

// commitsOf is every leftover commit recs list, sorted.
func commitsOf(recs []release.Removal) []string {
	var out []string
	for _, r := range recs {
		for _, c := range r.LetGo {
			out = append(out, c.Commit)
		}
	}
	return sorted(out...)
}

func sorted(s ...string) []string {
	slices.Sort(s)
	return s
}

// failRecordWrites makes every removal record's write fail.
func failRecordWrites(t *testing.T) {
	t.Helper()
	prev := removalpass.WriteRemovalRecordFunc
	removalpass.WriteRemovalRecordFunc = func(string, release.Removal) (string, error) { return "", os.ErrPermission }
	t.Cleanup(func() { removalpass.WriteRemovalRecordFunc = prev })
}

func TestDestroyRoot_AnUnlistedDirectorysLeftoverIsRecorded(t *testing.T) {
	setup := func(t *testing.T) (root, old string) {
		lockTestHome(t)
		root = destroyTestSetup(t, []string{"alpha"})
		return root, pushedAmendLeftover(t, unlistedClone(t, root, "loose"))
	}
	t.Run("recorded", func(t *testing.T) {
		root, old := setup(t)
		if err, stderr := runWorkspaceDestroy(t, root); err != nil {
			t.Fatalf("destroy --workspace: %v\n%s", err, stderr)
		}
		assertRecorded(t, root, "loose", "app", old)
	})
	t.Run("a record that can't be written keeps the workspace", func(t *testing.T) {
		root, _ := setup(t)
		failRecordWrites(t)
		err, _ := runWorkspaceDestroy(t, root)
		var rr refusalReasoner
		if !errors.As(err, &rr) || rr.RefusalReason() != removalpass.RemovalRecordUnwritten {
			t.Fatalf("destroy --workspace = %v; want %s", err, removalpass.RemovalRecordUnwritten)
		}
		assertRefusedIntact(t, root, "loose", "alpha")
	})
}

func TestCleanupRecordsAJobDirectorysLeftoverWhenTheInstanceIsGone(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	jobDir := filepath.Join(f.jobs, tgtAlpha.sessionID[:8])
	old := pushedAmendLeftover(t, cloneAt(t, f.root, jobDir, "tmp"))
	deletingClaudeRm(t, f.jobs)
	if err := os.RemoveAll(filepath.Join(f.root, tgtAlpha.instanceName)); err != nil {
		t.Fatal(err)
	}
	if out, _, err := f.run(t, tgtAlpha.sessionID); err != nil {
		t.Fatalf("cleanup: %v\n%s", err, out)
	}
	assertRecorded(t, f.root, tgtAlpha.instanceName, "job:tmp/app", old)
}

// amendedPRClone gives the review instance at inst a pull request clone whose
// head an amend made, recorded as the pull request's head.
func amendedPRClone(t *testing.T, root, inst string) (old string) {
	t.Helper()
	writePRClone(t, inst)
	old = amendLeftover(t, filepath.Join(inst, watch.DefaultCloneRelDir))
	recordPRCloneHead(t, root, inst)
	return old
}

func TestKeptByRule_RecordsTheLeftoversItLetsGo(t *testing.T) {
	setup := func(t *testing.T) (root, old string, u rollbackUnit) {
		root, _ = setupWatchCharEnv(t)
		installWatchCharFakes(t)
		claudeListingOnPath(t)
		inst := makeReapInstance(t, root, "test-ws+watch-acme-widget-7-0a1b2c3d")
		if err := markReviewInstance(io.Discard, inst); err != nil {
			t.Fatal(err)
		}
		return root, amendedPRClone(t, root, inst), rollbackUnit{InstancePath: inst, Liveness: removal.LivenessGone}
	}
	t.Run("recorded", func(t *testing.T) {
		root, old, u := setup(t)
		var out bytes.Buffer
		if keptByRule(&out, root, u) {
			t.Fatalf("kept:\n%s", out.String())
		}
		assertRecorded(t, root, u.Label(), watch.DefaultCloneRelDir, old)
	})
	t.Run("a record that can't be written keeps the instance", func(t *testing.T) {
		root, _, u := setup(t)
		failRecordWrites(t)
		var out bytes.Buffer
		if !keptByRule(&out, root, u) || !strings.Contains(out.String(), removalpass.RemovalRecordUnwritten) {
			t.Errorf("want it kept with %s:\n%s", removalpass.RemovalRecordUnwritten, out.String())
		}
	})
}

func TestWatchDiscard_RecordsTheLeftoversOfTheReviewAndItsJobDirectory(t *testing.T) {
	// setup stages one review whose clone holds an amended commit, and with
	// inJob a clone in the session's job directory that holds another. The
	// review's session is known by its full id, as the check of its job
	// directory finds it.
	setup := func(t *testing.T, inJob bool) (d *discardEnv, rec watch.StagedRecord, inst, job string) {
		d = newDiscardEnv(t, []stagedPassPR{{number: 1, createdAt: passT0}})
		rec = d.recordFor(t, 1)
		if err := os.RemoveAll(filepath.Join(rec.InstancePath, watch.DefaultCloneRelDir)); err != nil {
			t.Fatal(err)
		}
		inst = amendedPRClone(t, d.root, rec.InstancePath)
		if !inJob {
			return d, rec, inst, ""
		}
		jobDir := filepath.Join(d.claude.jobsDir, rec.SessionID)
		if err := os.Rename(filepath.Join(d.claude.jobsDir, rec.ShortID), jobDir); err != nil {
			t.Fatal(err)
		}
		rec.ShortID = rec.SessionID
		if err := watch.SaveStagedRecord(d.root, rec); err != nil {
			t.Fatal(err)
		}
		return d, rec, inst, pushedAmendLeftover(t, cloneAt(t, d.root, jobDir, "tmp"))
	}

	t.Run("the instance's", func(t *testing.T) {
		d, rec, old, _ := setup(t, false)
		if out, err := runDiscard(t, "github", true, ""); err != nil {
			t.Fatalf("discard: %v\n%s", err, out)
		}
		assertRecorded(t, d.root, filepath.Base(rec.InstancePath), watch.DefaultCloneRelDir, old)
	})
	t.Run("all of it before claude rm runs, and nothing twice", func(t *testing.T) {
		d, _, inst, job := setup(t, true)
		fakeRm := removalpass.RemoveClaudeSessionFunc
		removalpass.RemoveClaudeSessionFunc = func(ctx context.Context, short string) (string, error) {
			if got, want := commitsOf(leftoverRecords(t, d.root)), sorted(inst, job); !slices.Equal(got, want) {
				t.Errorf("recorded before claude rm %v, want %v", got, want)
			}
			return fakeRm(ctx, short)
		}
		if out, err := runDiscard(t, "github", true, ""); err != nil {
			t.Fatalf("discard: %v\n%s", err, out)
		}
		if got, want := commitsOf(leftoverRecords(t, d.root)), sorted(inst, job); !slices.Equal(got, want) {
			t.Errorf("recorded %v, want %v", got, want)
		}
	})
	t.Run("a commit left behind while claude rm ran is recorded too", func(t *testing.T) {
		d, rec, inst, _ := setup(t, false)
		fakeRm := removalpass.RemoveClaudeSessionFunc
		var late string
		removalpass.RemoveClaudeSessionFunc = func(ctx context.Context, short string) (string, error) {
			clone := filepath.Join(rec.InstancePath, watch.DefaultCloneRelDir)
			late = strings.TrimSpace(passGitOut(t, clone, "rev-parse", "HEAD"))
			// Not amendLeftover: the same message in the same second makes the
			// same commit again.
			passGit(t, clone, "commit", "-q", "--amend", "-m", "amended late")
			recordPRCloneHead(t, d.root, rec.InstancePath)
			return fakeRm(ctx, short)
		}
		if out, err := runDiscard(t, "github", true, ""); err != nil {
			t.Fatalf("discard: %v\n%s", err, out)
		}
		if got, want := commitsOf(leftoverRecords(t, d.root)), sorted(inst, late); !slices.Equal(got, want) {
			t.Errorf("recorded %v, want %v", got, want)
		}
	})
	// claude rm that never started leaves everything there, so the record goes.
	// One that started may have deleted some of it, however it ended.
	for _, tc := range []struct {
		name  string
		err   error
		says  string
		stays bool
	}{
		{"never started, the job directory refused", &removal.VetError{}, "niwa's check before Claude Code's removal refused it: ", false},
		{"never started, the session running again", &removalpass.ClaudeRemovalRefusal{Msg: "running again"}, "niwa didn't start Claude Code's removal: ", false},
		{"started and failed", errors.New("exit status 1"), "Claude Code's removal refused it: ", true},
		{"killed halfway", errors.New("signal: killed"), "Claude Code's removal refused it: ", true},
		{"cut off by its deadline", context.DeadlineExceeded, "Claude Code's removal refused it: ", true},
	} {
		t.Run("claude rm "+tc.name, func(t *testing.T) {
			d, rec, inst, job := setup(t, true)
			removalpass.RemoveClaudeSessionFunc = func(context.Context, string) (string, error) { return "", tc.err }
			out, err := runDiscard(t, "github", true, "")
			if err == nil || !strings.Contains(out, tc.says) {
				t.Fatalf("discard = %v, want it to say %q\n%s", err, tc.says, out)
			}
			var want []string
			if tc.stays {
				want = sorted(inst, job)
			}
			if got := commitsOf(leftoverRecords(t, d.root)); !slices.Equal(got, want) {
				t.Errorf("recorded %v, want %v", got, want)
			}
			if slices.Contains(*d.destroyed, rec.InstancePath) {
				t.Error("the instance was destroyed")
			}
		})
	}
	t.Run("a record that can't be written keeps the instance", func(t *testing.T) {
		d, rec, _, _ := setup(t, false)
		failRecordWrites(t)
		out, err := runDiscard(t, "github", true, "")
		if err == nil || !strings.Contains(out, removalpass.RemovalRecordUnwritten) {
			t.Errorf("discard = %v; want %s\n%s", err, removalpass.RemovalRecordUnwritten, out)
		}
		if slices.Contains(*d.destroyed, rec.InstancePath) {
			t.Error("the instance was destroyed")
		}
	})
}
