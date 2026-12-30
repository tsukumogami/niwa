package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removal/removaltest"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A session's removal isn't over while its job directory is still on disk:
// neither when Claude Code's removal says it worked, nor when the agent's
// entry was gone before the removal started.

// leftJobDir takes the agent's entry of the seeded session away and leaves
// its job directory with a file in it, as a removal that broke off does. It
// returns the directory.
func leftJobDir(t *testing.T, f *cleanupFixture, sessionID string) string {
	t.Helper()
	f.rows = nil
	dir := filepath.Join(f.jobs, sessionID[:8])
	if err := os.Remove(filepath.Join(dir, "state.json")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "tmp", "scratch", "out.log"), "output\n")
	return dir
}

// assertNothingAt fails when anything is still at path.
func assertNothingAt(t *testing.T, path, what string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s: %s is still there (%v)", what, path, err)
	}
}

func TestCleanupRemovesTheJobDirectoryOfAnEntryThatIsGone(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	dir := leftJobDir(t, f, tgtAlpha.sessionID)

	if _, _, err := f.run(t, "--json", tgtAlpha.sessionID); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	assertNothingAt(t, dir, "cleanup reports success, but leaves the session's job directory on disk")
}

func TestRealRemoveClaudeSessionLooksForTheJobDirectoryAfterwards(t *testing.T) {
	_, _, jobDir := vetHome(t, "abcdef12")
	listedForRemoval(t, nil, removalpass.ClaudeSessionRow{ID: "abcdef12", SessionID: abcdefSID})
	loggingClaude(t, "removed", 0)
	cc := newClaudeCalls(canonicalTempDir(t))
	defer cc.Close()

	out, err := removalpass.RealRemoveClaudeSession(removalpass.WithRemovalSession(removalpass.WithClaudeCalls(context.Background(), cc), abcdefSID), "abcdef12")
	if err == nil || !strings.Contains(err.Error(), jobDir) {
		t.Fatalf("claude rm said removed, but leaves the session's job directory on disk: %v; want an error naming %s", err, jobDir)
	}
	// What the callers that don't finish the directory print.
	if line := removalpass.FirstLine(out, err); !strings.Contains(line, jobDir) {
		t.Errorf("a caller prints %q, which doesn't name %s", line, jobDir)
	}
}

// leavingClaudeRm makes the fixture's claude rm behave as Claude Code's does
// when it drops the entry and leaves the job directory: it takes the row and
// state.json away, runs hook, and RealRemoveClaudeSession's look afterwards
// finds the directory.
func leavingClaudeRm(f *cleanupFixture, sessionID string, hook func(dir string)) {
	removalpass.RemoveClaudeSessionFunc = func(_ context.Context, id string) (string, error) {
		f.rms = append(f.rms, id)
		f.rows = nil
		dir := filepath.Join(f.jobs, id)
		_ = os.Remove(filepath.Join(dir, "state.json"))
		if hook != nil {
			hook(dir)
		}
		return "removed", &removalpass.JobDirLeftError{ID: id, SessionID: sessionID, Dir: dir, Root: f.jobs}
	}
}

// assertUnitKept fails unless the instance and the session record, which lead
// to the job directory, are still there.
func assertUnitKept(t *testing.T, f *cleanupFixture, s tgtSession) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(f.root, s.instanceName, ".niwa", "instance.json")); err != nil {
		t.Errorf("the instance is gone, and it leads to the job directory: %v", err)
	}
	if _, err := workspace.ReadSessionMapping(f.root, s.sessionID); err != nil {
		t.Errorf("the session record is gone, and it leads to the job directory: %v", err)
	}
}

func TestRealRemoveClaudeSessionWaitsForALateDeletion(t *testing.T) {
	_, _, jobDir := vetHome(t, "abcdef12")
	listedForRemoval(t, nil, removalpass.ClaudeSessionRow{ID: "abcdef12", SessionID: abcdefSID})
	loggingClaude(t, "removed", 0)
	saved := removalpass.JobDirLeftWait
	t.Cleanup(func() { removalpass.JobDirLeftWait = saved })
	removalpass.JobDirLeftWait = 10 * time.Second
	cc := newClaudeCalls(canonicalTempDir(t))
	defer cc.Close()

	time.AfterFunc(300*time.Millisecond, func() { _ = os.RemoveAll(jobDir) })
	if _, err := removalpass.RealRemoveClaudeSession(removalpass.WithRemovalSession(removalpass.WithClaudeCalls(context.Background(), cc), abcdefSID), "abcdef12"); err != nil {
		t.Fatalf("a job directory that goes a moment later is reported left: %v", err)
	}
}

// Claude Code says removed, the directory is still there with read-only
// folders in it: the same run removes it, without asking Claude Code again.
func TestCleanupFinishesWhatClaudeCodeLeft(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	readOnlyJobScratch(t, f, tgtAlpha.sessionID)
	leavingClaudeRm(f, tgtAlpha.sessionID, nil)

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	assertNothingAt(t, filepath.Join(f.jobs, tgtAlpha.sessionID[:8]), "cleanup succeeded")
	assertNothingAt(t, f.inst, "cleanup succeeded")
	got := cleanupOutcomes(decodeCleanupDoc(t, out).Records)
	for _, name := range []string{cleanupRecordAgentEntry, cleanupRecordInstance, cleanupRecordSession, cleanupRecordJobDir} {
		if got[name] != cleanupRemoved {
			t.Errorf("record %s = %q, want removed", name, got[name])
		}
	}
	if len(f.rms) != 1 {
		t.Errorf("Claude Code's removal ran %d times, want once", len(f.rms))
	}
}

// Work that appeared while Claude Code removed the entry keeps the directory:
// it is judged again, and named, and the instance and the record that lead to
// it stay. Once the work is saved the next cleanup finishes.
func TestCleanupKeepsAndNamesWhatItMayNotFinish(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	dir := filepath.Join(f.jobs, tgtAlpha.sessionID[:8])
	clone := jobDirRepo(t, f.root, dir)
	leavingClaudeRm(f, tgtAlpha.sessionID, func(string) {
		passGit(t, clone, "checkout", "-q", "-b", "never-pushed")
		writeTestFile(t, filepath.Join(clone, "work.txt"), "work\n")
		passGit(t, clone, "add", "work.txt")
		passGit(t, clone, "commit", "-q", "-m", "late")
	})

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupIncomplete)
	if !names(doc.Detail, dir) || !strings.Contains(doc.Detail, "never-pushed") {
		t.Errorf("the refusal doesn't name the directory and the branch: %s", doc.Detail)
	}
	got := cleanupOutcomes(doc.Records)
	if got[cleanupRecordAgentEntry] != cleanupRemoved || got[cleanupRecordJobDir] != cleanupFailed || got[cleanupRecordInstance] != cleanupNotAttempted {
		t.Errorf("records %v", got)
	}
	assertJobDirWorkKept(t, clone, err)
	assertUnitKept(t, f, tgtAlpha)

	passGit(t, clone, "push", "-q", "origin", "never-pushed")
	if _, _, err := f.run(t, tgtAlpha.sessionID); err != nil {
		t.Fatalf("the cleanup after the push: %v", err)
	}
	assertNothingAt(t, dir, "the second cleanup succeeded")
	assertNothingAt(t, f.inst, "the second cleanup succeeded")
}

// A state.json that is still in the directory and names the session is no
// reason to stop there: the listing says whether the session still exists, and
// it is asked again right before anything is removed.
func TestCleanupOfAnUnlistedSessionWhoseJobRecordIsStillThere(t *testing.T) {
	t.Run("from the start", func(t *testing.T) {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		dir := leftJobDir(t, f, tgtAlpha.sessionID)
		f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobStopped))

		out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}
		assertNothingAt(t, dir, "cleanup succeeded")
		assertNothingAt(t, f.inst, "cleanup succeeded")
		if len(f.rms) != 0 {
			t.Errorf("claude rm ran for %v, which Claude Code doesn't list", f.rms)
		}
		got := cleanupOutcomes(decodeCleanupDoc(t, out).Records)
		if got[cleanupRecordAgentEntry] != cleanupAlreadyGone || got[cleanupRecordJobDir] != cleanupRemoved {
			t.Errorf("records %v", got)
		}
	})

	// Claude Code's removal drops the entry and leaves the directory whole,
	// and a process keeps niwa from finishing it. The refusal says another
	// cleanup looks again, so once the process is gone that one finishes.
	t.Run("after a run that kept it", func(t *testing.T) {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		dir := filepath.Join(f.jobs, tgtAlpha.sessionID[:8])
		procs := f.procs
		leavingClaudeRm(f, tgtAlpha.sessionID, func(string) {
			f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobStopped))
			f.procs = procsIn(dir, 4242)
		})

		out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
		_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupIncomplete)
		if !names(doc.Detail, dir) || !strings.Contains(doc.Detail, "process 4242") {
			t.Errorf("the refusal doesn't name the directory and the process: %s", doc.Detail)
		}
		assertUnitKept(t, f, tgtAlpha)

		f.procs = procs
		if _, _, err := f.run(t, tgtAlpha.sessionID); err != nil {
			t.Fatalf("the cleanup after the process ended: %v", err)
		}
		assertNothingAt(t, dir, "the second cleanup succeeded")
		assertNothingAt(t, f.inst, "the second cleanup succeeded")
	})
}

// Work let go in a job directory that Claude Code left and niwa may not
// remove is still there: the refusal's text says it may have been discarded,
// not that it was, and its document lists the work next to the record that
// says the directory is still there. Once the directory is gone, the cleanup
// says discarded.
func TestCleanupDoesntCallWorkInALeftJobDirectoryDiscarded(t *testing.T) {
	setup := func(t *testing.T) (f *cleanupFixture, dir string, free func()) {
		f = newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		dir = filepath.Join(f.jobs, tgtAlpha.sessionID[:8])
		clone := jobDirUnpushed(t, f.root, dir)
		procs := f.procs
		leavingClaudeRm(f, tgtAlpha.sessionID, func(string) {
			f.procs = procsIn(dir, 4242)
		})
		return f, dir, func() {
			t.Helper()
			if _, err := os.Stat(filepath.Join(clone, "work.txt")); err != nil {
				t.Errorf("the refused cleanup removed the work: %v", err)
			}
			f.procs = procs
		}
	}

	t.Run("text", func(t *testing.T) {
		f, dir, free := setup(t)
		_, _, err := f.run(t, "--discard-unpushed", tgtAlpha.sessionID)
		if wr := tgtRefusal(t, err); wr.State != cleanupIncomplete {
			t.Fatalf("refusal %q, want %s", wr.State, cleanupIncomplete)
		}
		losses := cleanupRefusalLosses(t, err)
		if len(losses) != 1 || !names(losses[0].Evidence, dir) {
			t.Fatalf("losses = %+v, want the work in %s", losses, dir)
		}
		assertHumanTextListsLosses(t, err, cleanupVerbMaybeGone, losses)

		free()
		out, _, err := f.run(t, "--discard-unpushed", tgtAlpha.sessionID)
		if err != nil {
			t.Fatalf("the cleanup after the process ended: %v", err)
		}
		assertNothingAt(t, dir, "the second cleanup succeeded")
		if !strings.Contains(out, cleanupLossLine(losses[0])) {
			t.Errorf("the second cleanup doesn't say the work was discarded: %q", out)
		}
	})

	t.Run("json", func(t *testing.T) {
		f, dir, free := setup(t)
		out, _, err := f.run(t, "--json", "--discard-unpushed", tgtAlpha.sessionID)
		_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupIncomplete)
		if len(doc.Losses) != 1 || !names(doc.Losses[0].Evidence, dir) {
			t.Errorf("losses = %+v, want the work in %s", doc.Losses, dir)
		}
		if got := cleanupOutcomes(doc.Records); got[cleanupRecordJobDir] != cleanupFailed {
			t.Errorf("records %v don't say the job directory is still there", got)
		}

		free()
		out, _, err = f.run(t, "--json", "--discard-unpushed", tgtAlpha.sessionID)
		if err != nil {
			t.Fatalf("the cleanup after the process ended: %v", err)
		}
		assertNothingAt(t, dir, "the second cleanup succeeded")
		ok := decodeCleanupDoc(t, out)
		if len(ok.Losses) != 1 || cleanupOutcomes(ok.Records)[cleanupRecordJobDir] != cleanupRemoved {
			t.Errorf("losses %+v, records %+v, want the work listed and the directory removed", ok.Losses, ok.Records)
		}
	})
}

// With the entry already gone the directory is judged by the same rule.
func TestCleanupKeepsAnUnpushedCommitOfAnEntryThatIsGone(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	dir := leftJobDir(t, f, tgtAlpha.sessionID)
	clone := jobDirUnpushed(t, f.root, dir)

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupUnpushedWork)
	assertJobDirWorkKept(t, clone, err)
	assertCleanupKeptAll(t, f, tgtAlpha)
	if len(doc.Losses) != 1 || !names(doc.Losses[0].Evidence, dir) || !names(err.Error(), dir) {
		t.Errorf("the refusal doesn't name %s: %v\n%+v", dir, err, doc.Losses)
	}

	if _, _, err := f.run(t, "--discard-unpushed", tgtAlpha.sessionID); err != nil {
		t.Fatalf("cleanup --discard-unpushed: %v", err)
	}
	assertNothingAt(t, dir, "the work was let go")
}

// A repository without a remote has its commits nowhere else.
func TestCleanupKeepsARepositoryWithoutARemoteOfAnEntryThatIsGone(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	dir := leftJobDir(t, f, tgtAlpha.sessionID)
	clone := jobDirRepo(t, f.root, dir)
	passGit(t, clone, "remote", "remove", "origin")

	_, _, err := f.run(t, tgtAlpha.sessionID)
	if err == nil || !names(err.Error(), dir) {
		t.Errorf("err = %v; want a refusal that names %s", err, dir)
	}
	passGit(t, clone, "rev-parse", "--verify", "-q", "HEAD")
	assertCleanupKeptAll(t, f, tgtAlpha)
}

// With the instance gone too, a directory the pass keeps for a leftover commit
// goes with cleanup, whose removal record lists the commit.
func TestCleanupRecordsALeftoverCommitWhenTheInstanceIsGone(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	dir := leftJobDir(t, f, tgtAlpha.sessionID)
	old := pushedAmendLeftover(t, cloneAt(t, f.root, dir, "tmp"))
	if err := os.RemoveAll(f.inst); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.run(t, tgtAlpha.sessionID); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	assertNothingAt(t, dir, "cleanup succeeded")
	assertRecorded(t, f.root, tgtAlpha.instanceName, "job:tmp/app", old)
}

// A link that leaves the directory refuses, and what it points to is never
// touched. One under tmp/ is unlinked, as before Claude Code's own removal.
func TestCleanupOfAnEntryThatIsGoneNeverFollowsALink(t *testing.T) {
	for _, under := range []string{"scratch", "tmp"} {
		t.Run(under, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			dir := leftJobDir(t, f, tgtAlpha.sessionID)
			outside := removaltest.NewOutside(t)
			link := filepath.Join(dir, under, "elsewhere")
			if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside.Dir, link); err != nil {
				t.Fatal(err)
			}

			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			outside.AssertUnchanged(t)
			if under == "tmp" {
				if err != nil {
					t.Fatalf("cleanup: %v", err)
				}
				assertNothingAt(t, dir, "cleanup succeeded")
				return
			}
			assertCleanupRefused(t, out, err, tgtAlpha.sessionID, retaskStateUnknown)
			assertCleanupKeptAll(t, f, tgtAlpha)
			if _, err := os.Lstat(link); err != nil {
				t.Errorf("the refused link is gone: %v", err)
			}
		})
	}
}

// A removal that breaks off half-way because something new turned up keeps the
// instance and the record. So does the next one, which finds the new file in a
// clone that is already taken apart, until a person lets the file go.
func TestCleanupThatMeetsSomethingNewKeepsItUntilLetGo(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	dir := leftJobDir(t, f, tgtAlpha.sessionID)
	jobDirRepo(t, f.root, dir)

	unmarked, planted := false, false
	restore := removal.SetBeforeOpenHook(func(p string) {
		if _, err := os.Lstat(filepath.Join(dir, "tmp", "app", ".git")); err != nil {
			unmarked = true
		}
		if unmarked && !planted && p == filepath.Join(dir, "tmp", "app") {
			planted = true
			writeTestFile(t, filepath.Join(p, "zz-late"), "late\n")
		}
	})
	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	restore()
	if !planted {
		t.Fatal("the removal never reached the clone")
	}
	_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupIncomplete)
	if !names(doc.Detail, dir) || cleanupOutcomes(doc.Records)[cleanupRecordJobDir] != cleanupFailed {
		t.Errorf("the refusal doesn't name %s as failed: %s %v", dir, doc.Detail, doc.Records)
	}
	if _, err := os.Lstat(dir); err != nil {
		t.Errorf("the rest is gone without a word: %v", err)
	}
	assertUnitKept(t, f, tgtAlpha)

	late := filepath.Join(dir, "tmp", "app", "zz-late")
	const note = "niwa-removal-stopped"
	if text, err := os.ReadFile(filepath.Join(dir, note)); err != nil || !strings.Contains(string(text), "tmp/app/zz-late") {
		t.Errorf("the note doesn't say where the removal stopped: %q, %v", text, err)
	}
	_, _, err = f.run(t, tgtAlpha.sessionID)
	if err == nil || !strings.Contains(err.Error(), "an earlier removal stopped") || !strings.Contains(err.Error(), note) || !strings.Contains(err.Error(), "job:tmp/app/") {
		t.Fatalf("the second cleanup: %v; want a refusal that names what is left and the note", err)
	}
	if text, err := os.ReadFile(late); err != nil || string(text) != "late\n" {
		t.Fatalf("the new file didn't outlive the second cleanup: %q, %v", text, err)
	}
	assertUnitKept(t, f, tgtAlpha)

	if _, _, err := f.run(t, "--discard-unpushed", tgtAlpha.sessionID); err != nil {
		t.Fatalf("the cleanup that lets it go: %v", err)
	}
	assertNothingAt(t, dir, "cleanup --discard-unpushed succeeded")
	assertNothingAt(t, f.inst, "cleanup --discard-unpushed succeeded")
}

// With the entry gone only the short id leads to the directory. Anything that
// says it may be another session's, or in use, or that can't be read, keeps it.
func TestCleanupKeepsAJobDirectoryItCantShowIsTheSessions(t *testing.T) {
	other := tgtAlpha.sessionID[:8] + "-1111-4111-8111-111111111111"
	for name, tc := range map[string]struct {
		plant func(t *testing.T, f *cleanupFixture, dir string)
		want  string
	}{
		"another listed session with its short id": {func(_ *testing.T, f *cleanupFixture, _ string) {
			f.rows = []removalpass.ClaudeSessionRow{{ID: other[:8], SessionID: other}}
		}, "another session"},
		"another session's record": {func(t *testing.T, f *cleanupFixture, _ string) {
			if err := workspace.WriteSessionMapping(f.root, workspace.SessionMapping{SessionID: other, InstanceName: "elsewhere", InstancePath: filepath.Join(f.root, "elsewhere"), Agent: "claude"}); err != nil {
				t.Fatal(err)
			}
		}, "record of another session"},
		"a state.json that names another session": {func(t *testing.T, f *cleanupFixture, _ string) {
			f.job(t, tgtAlpha.sessionID, stopJob(other, stopJobStopped))
		}, "job record"},
		"a process that works in it": {func(_ *testing.T, f *cleanupFixture, dir string) {
			f.procs = func(int) *removal.Listing {
				return &removal.Listing{Procs: []removal.Process{{PID: 4242, Cwd: filepath.Join(dir, "tmp")}}}
			}
		}, "process 4242"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			dir := leftJobDir(t, f, tgtAlpha.sessionID)
			tc.plant(t, f, dir)

			_, _, err := f.run(t, tgtAlpha.sessionID)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("cleanup: %v; want a refusal with %q", err, tc.want)
			}
			if _, err := os.Stat(filepath.Join(dir, "tmp", "scratch", "out.log")); err != nil {
				t.Errorf("the directory was touched: %v", err)
			}
			assertCleanupKeptAll(t, f, tgtAlpha)
		})
	}
}

// A worktree in the job directory whose repository is a clone in the instance
// keeps both, whether or not it holds unpushed work: the rule doesn't read a
// worktree outside the instance, and the directory being left behind doesn't
// change that.
func TestCleanupOfALeftWorktreeOfTheInstancesClone(t *testing.T) {
	for _, unpushed := range []bool{false, true} {
		t.Run(fmt.Sprintf("unpushed %v", unpushed), func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			dir := leftJobDir(t, f, tgtAlpha.sessionID)
			clone := jobDirRepo(t, f.root, filepath.Join(f.inst, "public"))
			wt := filepath.Join(dir, "tmp", "side")
			passGit(t, clone, "worktree", "add", "-q", "-b", "side", wt)
			if unpushed {
				writeTestFile(t, filepath.Join(wt, "work.txt"), "work\n")
				passGit(t, wt, "add", "work.txt")
				passGit(t, wt, "commit", "-q", "-m", "work")
			}

			if _, _, err := f.run(t, tgtAlpha.sessionID); err == nil {
				t.Fatal("cleanup removed a worktree of the instance's clone; want it kept")
			}
			assertUnitKept(t, f, tgtAlpha)
			passGit(t, wt, "rev-parse", "--verify", "-q", "side")
		})
	}
}

// leftDestroySetup is destroyVetSetup with ownerSID's agent entry gone, or
// going without its job directory when destroy runs claude rm (listed). It
// returns the root and the job directory.
func leftDestroySetup(t *testing.T, force, wholeWorkspace bool, listed bool) (root, jobDir string) {
	t.Helper()
	confirm := ""
	if wholeWorkspace {
		confirm = "testws"
	}
	root, jobDir, fake := destroyVetSetup(t, force, wholeWorkspace, confirm)
	if err := os.Remove(filepath.Join(jobDir, "state.json")); err != nil {
		t.Fatal(err)
	}
	if !listed {
		fake.rows = nil
		return root, jobDir
	}
	prev := removalpass.RemoveClaudeSessionFunc
	removalpass.RemoveClaudeSessionFunc = func(ctx context.Context, id string) (string, error) {
		if out, err := prev(ctx, id); err != nil {
			return out, err
		}
		fake.rows = nil
		return "removed", &removalpass.JobDirLeftError{ID: id, SessionID: ownerSID, Dir: jobDir, Root: filepath.Dir(jobDir)}
	}
	return root, jobDir
}

// destroy, of one instance and of the workspace, takes a job directory Claude
// Code left along, whether the agent's entry went before or in the same run.
func TestDestroyRemovesALeftJobDirectory(t *testing.T) {
	for _, workspaceToo := range []bool{false, true} {
		for _, listed := range []bool{false, true} {
			t.Run(fmt.Sprintf("workspace %v listed %v", workspaceToo, listed), func(t *testing.T) {
				root, jobDir := leftDestroySetup(t, false, workspaceToo, listed)
				args := []string{"alpha"}
				if workspaceToo {
					args = nil
				}
				if err := runDestroy(destroyCmd, args); err != nil {
					t.Fatalf("destroy: %v", err)
				}
				assertNothingAt(t, jobDir, "destroy succeeded")
				assertNothingAt(t, filepath.Join(root, "alpha"), "destroy succeeded")
			})
		}
	}
}

// With Claude Code's sessions unlisted, destroy and destroy --workspace remove
// nothing. destroy --force takes the instance, names the job directory it leaves
// and keeps the session's record, which leads the next reap to it.
func TestDestroyWhenSessionsCantBeListedKeepsWhatLeadsToTheJobDirectory(t *testing.T) {
	for _, tc := range []struct {
		name             string
		force, workspace bool
	}{{"destroy", false, false}, {"force", true, false}, {"workspace", false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			confirm, args := "", []string{"alpha"}
			if tc.workspace {
				confirm, args = "testws", nil
			}
			root, jobDir, fake := destroyVetSetup(t, tc.force, tc.workspace, confirm)
			stderr := quietDestroyCmd()
			fake.listErr = errors.New("no answer")
			err := runDestroy(destroyCmd, args)
			if tc.force {
				if err != nil {
					t.Fatalf("destroy --force: %v", err)
				}
				assertNothingAt(t, filepath.Join(root, "alpha"), "destroy --force succeeded")
				if !strings.Contains(stderr.String(), "is still at "+jobDir) {
					t.Errorf("stderr doesn't name %s:\n%s", jobDir, stderr)
				}
			} else {
				if err == nil || !strings.Contains(err.Error(), "nothing was destroyed") {
					t.Fatalf("err = %v; want nothing destroyed", err)
				}
				assertInstancesExist(t, root, "alpha", "beta")
			}
			if _, err := os.Stat(jobDir); err != nil {
				t.Errorf("the job directory went, though nothing showed whose it is: %v", err)
			}
			if !mappingExists(t, root, ownerSID) {
				t.Error("the session's record is gone")
			}
		})
	}
}

// The session records go with the workspace root. One whose instance is gone,
// as a reap keeps it for a directory it couldn't remove, stops both ways of
// destroying a workspace: with an instance left in it and with none. Nothing
// is removed, and the command the refusal names clears the way.
func TestDestroyWorkspaceKeepsARecordThatLeadsToAJobDirectory(t *testing.T) {
	for _, empty := range []bool{false, true} {
		t.Run(fmt.Sprintf("empty %v", empty), func(t *testing.T) {
			root, jobDir := leftDestroySetup(t, false, !empty, false)
			gone := []string{"alpha"}
			if empty {
				gone = append(gone, "beta")
			}
			for _, name := range gone {
				if err := os.RemoveAll(filepath.Join(root, name)); err != nil {
					t.Fatal(err)
				}
			}

			err := runDestroy(destroyCmd, nil)
			if err == nil || !names(err.Error(), jobDir) || !strings.Contains(err.Error(), "niwa cleanup "+ownerSID) {
				t.Errorf("err = %v; want a refusal that names %s and the cleanup", err, jobDir)
			}
			if _, err := os.Stat(jobDir); err != nil {
				t.Errorf("the job directory went: %v", err)
			}
			if !mappingExists(t, root, ownerSID) {
				t.Error("the record that leads to the directory is gone")
			}
			if !empty {
				assertInstancesExist(t, root, "beta")
			}

			if err := os.RemoveAll(jobDir); err != nil {
				t.Fatal(err)
			}
			if err := runDestroy(destroyCmd, nil); err != nil {
				t.Fatalf("destroy with the directory gone: %v", err)
			}
			assertNothingAt(t, root, "destroy succeeded")
		})
	}
}

// When the cleanup the refusal names keeps the directory too, the refusal has
// named the other way on: --keep-session, which leaves the directory.
func TestDestroyWorkspaceNamesAWayOnWhenTheCleanupKeepsTheDirectoryToo(t *testing.T) {
	root, jobDir := leftDestroySetup(t, false, true, false)
	if err := os.RemoveAll(filepath.Join(root, "alpha")); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(jobDir, "link")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}

	savedPlace := cleanupPlace
	cleanupPlace = func(string) attribution.Attribution { return testPerson }
	t.Cleanup(func() { cleanupPlace = savedPlace })

	refusal := runDestroy(destroyCmd, nil)
	if _, _, err := runCleanupCommand(t, ownerSID); err == nil || !names(err.Error(), jobDir) {
		t.Fatalf("cleanup err = %v; want one that keeps %s", err, jobDir)
	}
	if refusal == nil || !strings.Contains(refusal.Error(), "niwa destroy --workspace --keep-session") {
		t.Errorf("err = %v; want a refusal that names --keep-session", refusal)
	}

	setKeepSession(t, true)
	if err := runDestroy(destroyCmd, nil); err != nil {
		t.Fatalf("destroy --keep-session: %v", err)
	}
	assertNothingAt(t, root, "destroy --keep-session succeeded")
	if _, err := os.Lstat(link); err != nil {
		t.Errorf("the directory --keep-session leaves is gone: %v", err)
	}
}

// Only a session Claude Code no longer lists needs its record: a listed one's
// directory is still led to. A listing that can't be read keeps the
// workspace.
func TestDestroyWorkspaceAsksWhetherTheRecordIsStillNeeded(t *testing.T) {
	for _, tc := range []string{"listed", "no listing"} {
		t.Run(tc, func(t *testing.T) {
			root, jobDir, fake := destroyVetSetup(t, false, false, "")
			for _, name := range []string{"alpha", "beta"} {
				if err := os.RemoveAll(filepath.Join(root, name)); err != nil {
					t.Fatal(err)
				}
			}
			if tc == "no listing" {
				fake.listErr = errors.New("no answer")
			}
			err := runDestroy(destroyCmd, nil)
			if tc == "listed" {
				if err != nil {
					t.Fatalf("destroy: %v", err)
				}
				assertNothingAt(t, root, "destroy succeeded")
				return
			}
			if err == nil || !strings.Contains(err.Error(), "the workspace was kept") {
				t.Errorf("err = %v; want the workspace kept", err)
			}
			for _, path := range []string{root, jobDir} {
				if _, err := os.Stat(path); err != nil {
					t.Errorf("%s went: %v", path, err)
				}
			}
		})
	}
}

// damageLate has the record of session id gone, and back as a damaged one once
// destroy --workspace has asked what keeps the workspace: before that, a damaged
// one that may name an instance in it refuses the destroy.
func damageLate(t *testing.T, root, id string) {
	t.Helper()
	if err := os.Remove(filepath.Join(workspace.SessionsDir(root), id+".json")); err != nil {
		t.Fatal(err)
	}
	prev := destroyRemoveSchedule
	destroyRemoveSchedule = func(context.Context, io.Writer, io.Writer, string) error {
		writeTestFile(t, filepath.Join(workspace.SessionsDir(root), id+".json"), "{")
		return nil
	}
	t.Cleanup(func() { destroyRemoveSchedule = prev })
}

// A damaged record doesn't keep a workspace with no instance in it, nor one it is
// damaged in after the checks. niwa leaves the job directory of the session the
// record's file is named by, and the last thing it prints says where that
// directory is, or that it can't tell.
func TestDestroyWorkspaceNamesTheJobDirectoryOfADamagedRecord(t *testing.T) {
	const left = "left session " + ownerSID + "'s job directory "
	for _, tc := range []struct {
		name string
		// arrange changes the workspace at root and the jobs root.
		arrange func(t *testing.T, root, jobDir string)
		// want is in the last line; empty means no line names the record.
		want string
	}{
		{"the directory is there", func(*testing.T, string, string) {}, left},
		{"no directory", func(t *testing.T, _, jobDir string) {
			if err := os.RemoveAll(jobDir); err != nil {
				t.Fatal(err)
			}
		}, ""},
		{"the jobs root can't be read", func(t *testing.T, _, jobDir string) {
			jobs := filepath.Dir(jobDir)
			if err := os.Chmod(jobs, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(jobs, 0o700) })
			if _, err := os.ReadDir(jobs); err == nil {
				t.Skip("NOT RUN: this user lists a directory of mode 000 (root does)")
			}
		}, "whether session " + ownerSID + " left a job directory is unknown"},
		{"the file name is no session id", func(t *testing.T, root, _ string) {
			sessions := workspace.SessionsDir(root)
			if err := os.Rename(filepath.Join(sessions, ownerSID+".json"), filepath.Join(sessions, "notes.json")); err != nil {
				t.Fatal(err)
			}
		}, "session record notes.json"},
	} {
		for _, instances := range []bool{true, false} {
			if instances && (strings.Contains(tc.want, "is unknown") || strings.Contains(tc.want, "notes.json")) {
				// The readable records' directories can't be looked for either,
				// which stops the destroy before the damaged record matters. And a
				// record is damaged late under the name it has.
				continue
			}
			t.Run(fmt.Sprintf("%s, instances %v", tc.name, instances), func(t *testing.T) {
				root, jobDir, fake := destroyVetSetup(t, false, instances, "")
				fake.rows = nil
				if instances {
					setDestroyFlags(t, false, true, "testws")
				} else {
					for _, name := range []string{"alpha", "beta"} {
						if err := os.RemoveAll(filepath.Join(root, name)); err != nil {
							t.Fatal(err)
						}
					}
				}
				if instances {
					damageLate(t, root, ownerSID)
				} else {
					writeTestFile(t, filepath.Join(workspace.SessionsDir(root), ownerSID+".json"), "{")
				}
				tc.arrange(t, root, jobDir)
				stderr := quietDestroyCmd()

				if err := runDestroy(destroyCmd, nil); err != nil {
					t.Fatalf("destroy: %v\n%s", err, stderr)
				}
				assertNothingAt(t, root, "destroy succeeded")
				lines := strings.Split(strings.TrimSpace(stderr.String()), "\n")
				last := lines[len(lines)-1]
				if tc.want == "" {
					if strings.Contains(stderr.String(), ownerSID) {
						t.Errorf("a line names a session that left nothing:\n%s", stderr)
					}
					return
				}
				if !strings.Contains(last, tc.want) || (tc.want == left && !names(last, jobDir)) {
					t.Errorf("last line %q; want %q", last, tc.want)
				}
				if tc.want == left {
					if _, err := os.Stat(filepath.Join(jobDir, "scratch", "out")); err != nil {
						t.Errorf("the job directory was touched: %v", err)
					}
				}
			})
		}
	}
}

// After the destroy nothing leads to such a directory, so a reading that names
// no record, a session store that can't be listed among them, gets a line too.
func TestDamagedRecordsWithoutAFileNameGetALine(t *testing.T) {
	vetHome(t, ownerSID[:8])
	root := t.TempDir()
	// A file in the store's place can't be listed.
	writeTestFile(t, workspace.SessionsDir(root), "")
	for name, d := range map[string]damagedRecords{
		"a store that can't be listed": readDamagedRecords(root),
		"an error without a file":      {errors.New("no file in this one")},
	} {
		var out bytes.Buffer
		d.report(&out, newClaudeCalls(root))
		if len(d) != 1 || !strings.Contains(out.String(), "whether a session left a job directory is unknown: "+removal.ScrubEvidence(d[0].Error(), 400)) {
			t.Errorf("%s: printed %q for %v", name, out.String(), d)
		}
	}
}

// The line comes when the removal stops part way too.
func TestDestroyWorkspaceNamesADamagedRecordsDirectoryWhenItStopsPartWay(t *testing.T) {
	root, jobDir, fake := destroyVetSetup(t, false, true, "testws")
	fake.rows = nil
	damageLate(t, root, ownerSID)
	mapNamedSession(t, root, resumedRunID, filepath.Join(root, "alpha"), "again")
	mapNamedSession(t, root, otherMappedID, filepath.Join(root, "beta"), "two")
	fake.rows = []removalpass.ClaudeSessionRow{{ID: resumedRunID[:8], SessionID: resumedRunID}}
	sessionJobDir(t, resumedRunID[:8])
	prev := removalpass.RemoveClaudeSessionFunc
	removalpass.RemoveClaudeSessionFunc = func(context.Context, string) (string, error) {
		fake.rows = nil
		return "", errors.New("exit status 1")
	}
	t.Cleanup(func() { removalpass.RemoveClaudeSessionFunc = prev })
	stderr := quietDestroyCmd()

	if err := runDestroy(destroyCmd, nil); err == nil {
		t.Error("destroy succeeded with a session it couldn't remove")
	}
	lines := strings.Split(strings.TrimSpace(stderr.String()), "\n")
	if last := lines[len(lines)-1]; !names(last, jobDir) {
		t.Errorf("last line %q; want %s named", last, jobDir)
	}
	if _, err := os.Stat(jobDir); err != nil {
		t.Errorf("the job directory went: %v", err)
	}
}

// A claude rm that fails after it dropped the entry leaves the directory with
// nothing but the record leading to it, so the root and the record stay.
func TestDestroyWorkspaceKeepsTheRecordWhenClaudeRmFailsHalfway(t *testing.T) {
	root, jobDir, fake := destroyVetSetup(t, false, true, "testws")
	prev := removalpass.RemoveClaudeSessionFunc
	removalpass.RemoveClaudeSessionFunc = func(context.Context, string) (string, error) {
		fake.rows = nil
		return "", errors.New("exit status 1")
	}
	t.Cleanup(func() { removalpass.RemoveClaudeSessionFunc = prev })

	err := runDestroy(destroyCmd, nil)
	if err == nil || !names(err.Error(), jobDir) {
		t.Errorf("err = %v; want %s named", err, jobDir)
	}
	if _, err := os.Stat(jobDir); err != nil {
		t.Errorf("the job directory went: %v", err)
	}
	if !mappingExists(t, root, ownerSID) {
		t.Error("the record that leads to the directory is gone")
	}
}

// Work in a left job directory keeps the instance and the session's record,
// which lead to it, and destroy names it. --force lets the work go.
func TestDestroyKeepsWorkInALeftJobDirectory(t *testing.T) {
	for _, workspaceToo := range []bool{false, true} {
		t.Run(fmt.Sprintf("workspace %v", workspaceToo), func(t *testing.T) {
			root, jobDir := leftDestroySetup(t, false, workspaceToo, false)
			clone := jobDirUnpushed(t, root, jobDir)
			args := []string{"alpha"}
			if workspaceToo {
				args = nil
			}
			err := runDestroy(destroyCmd, args)
			if err == nil || !names(err.Error(), jobDir) {
				t.Errorf("err = %v; want a refusal that names %s", err, jobDir)
			}
			assertJobDirWorkKept(t, clone, err)
			assertInstancesExist(t, root, "alpha", "beta")
			if !mappingExists(t, root, ownerSID) {
				t.Error("the session's mapping is gone")
			}
		})
	}
	t.Run("force", func(t *testing.T) {
		root, jobDir := leftDestroySetup(t, true, false, false)
		jobDirUnpushed(t, root, jobDir)
		if err := runDestroy(destroyCmd, []string{"alpha"}); err != nil {
			t.Fatalf("destroy --force: %v", err)
		}
		assertNothingAt(t, jobDir, "destroy --force succeeded")
		if len(waivedRecords(t, root)) == 0 {
			t.Error("no removal record of what --force let go")
		}
	})
}

// --force doesn't reach whose directory it is, or a link that leaves it.
func TestDestroyForceKeepsALeftJobDirectoryItMayNotTouch(t *testing.T) {
	for _, tc := range []string{"a link outside", "another session"} {
		t.Run(tc, func(t *testing.T) {
			root, jobDir := leftDestroySetup(t, true, false, false)
			if tc == "a link outside" {
				_, marker := innerLink(t, jobDir)
				defer func() {
					if _, err := os.Stat(marker); err != nil {
						t.Errorf("what the link points to changed: %v", err)
					}
				}()
			} else {
				writeTestMapping(t, root, ownerSID[:8]+"-9999-4999-8999-999999999999", filepath.Join(root, "beta"), "")
			}
			err := runDestroy(destroyCmd, []string{"alpha"})
			if err == nil || !strings.Contains(err.Error(), "nothing was destroyed") || !names(err.Error(), jobDir) {
				t.Errorf("err = %v; want nothing destroyed and %s named", err, jobDir)
			}
			if _, err := os.Lstat(filepath.Join(jobDir, "scratch", "out")); err != nil {
				t.Errorf("the job directory was touched: %v", err)
			}
			assertInstancesExist(t, root, "alpha")
		})
	}
}

// What appears while Claude Code removes the entry stops destroy with the
// instance and the record kept, and the next destroy finishes.
func TestDestroyStoppedAtALeftJobDirectoryIsFinishedByTheNext(t *testing.T) {
	root, jobDir := leftDestroySetup(t, false, false, true)
	var link string
	prev := removalpass.RemoveClaudeSessionFunc
	removalpass.RemoveClaudeSessionFunc = func(ctx context.Context, id string) (string, error) {
		link, _ = innerLink(t, jobDir)
		return prev(ctx, id)
	}
	err := runDestroy(destroyCmd, []string{"alpha"})
	if err == nil || !names(err.Error(), jobDir) || !strings.Contains(err.Error(), "instance alpha was kept") {
		t.Fatalf("err = %v; want the instance kept and %s named", err, jobDir)
	}
	assertInstancesExist(t, root, "alpha")
	if !mappingExists(t, root, ownerSID) {
		t.Fatal("the session's mapping is gone")
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := runDestroy(destroyCmd, []string{"alpha"}); err != nil {
		t.Fatalf("the second destroy: %v", err)
	}
	assertNothingAt(t, jobDir, "the second destroy succeeded")
	assertNothingAt(t, filepath.Join(root, "alpha"), "the second destroy succeeded")
}
