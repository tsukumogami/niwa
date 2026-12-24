package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// claudeCommandWords matches a Claude Code command a message could send a
// reader to run.
var claudeCommandWords = regexp.MustCompile(`claude (rm|stop|attach|logs|agents|--resume)\b`)

// readOnlyJobScratch puts a read-only directory holding a file under the
// session's job directory, as a Go module cache a worker filled in its tmp
// directory leaves it, and returns the directory. The test's own cleanup
// makes it writable again so the temporary directory can go.
func readOnlyJobScratch(t *testing.T, f *cleanupFixture, sessionID string) string {
	t.Helper()
	dir := filepath.Join(f.jobs, sessionID[:8], "tmp", "gomod", "example.com", "m@v1.0.0")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "go.mod"), "module example.com/m\n")
	if err := os.Chmod(filepath.Join(dir, "go.mod"), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	return dir
}

// writableClaudeRm makes the fixture's claude rm behave as Claude Code's does
// on a job directory holding a read-only directory: it fails, naming the
// path, while dir isn't writable by its owner, and succeeds once it is.
func writableClaudeRm(f *cleanupFixture, dir string) {
	removalpass.RemoveClaudeSessionFunc = func(_ context.Context, id string) (string, error) {
		f.rms = append(f.rms, id)
		info, err := os.Lstat(dir)
		if err != nil {
			return "", nil
		}
		if info.Mode().Perm()&0o200 == 0 {
			return "Error: EACCES: permission denied, unlink '" + dir + "/go.mod'", fmt.Errorf("claude rm %s: EACCES: permission denied", id)
		}
		return "", nil
	}
}

// A finished worker whose job directory holds read-only files is cleaned up
// in one run: Claude Code's removal fails on them, cleanup makes the job
// directory's contents writable by their owner, and the one retry removes
// the entry.
func TestCleanupRemovesAWorkerWhoseJobDirectoryHoldsReadOnlyFiles(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	dir := readOnlyJobScratch(t, f, tgtAlpha.sessionID)
	writableClaudeRm(f, dir)

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	if err != nil {
		var wr *workerRefusal
		if errors.As(err, &wr) {
			t.Fatalf("cleanup refused %s: %s", wr.State, wr.Detail)
		}
		t.Fatalf("cleanup: %v", err)
	}
	got := cleanupOutcomes(decodeCleanupDoc(t, out).Records)
	for _, name := range []string{cleanupRecordAgentEntry, cleanupRecordInstance, cleanupRecordSession} {
		if got[name] != cleanupRemoved {
			t.Errorf("record %s = %q, want removed", name, got[name])
		}
	}
	if len(f.rms) != 2 {
		t.Errorf("Claude Code's removal ran %d times (%v), want once and one retry", len(f.rms), f.rms)
	}
	if _, err := os.Lstat(f.inst); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the instance directory is still there: %v", err)
	}
}

// When the removal still fails with the job directory writable, cleanup
// retries no more than once and the refusal says what it did, without
// quoting Claude Code (its message can carry what the session held), and
// names niwa commands as the way on, never a claude one.
func TestCleanupFailedRemovalNamesTheCauseAndNiwaCommands(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	readOnlyJobScratch(t, f, tgtAlpha.sessionID)
	removalpass.RemoveClaudeSessionFunc = func(_ context.Context, id string) (string, error) {
		f.rms = append(f.rms, id)
		return "Error: something else keeps it", fmt.Errorf("claude rm %s: something else keeps it", id)
	}

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupIncomplete)
	if len(f.rms) != 2 {
		t.Errorf("Claude Code's removal ran %d times, want once and one retry after the job directory was made writable", len(f.rms))
	}
	if strings.Contains(doc.Detail, "something else keeps it") || !strings.Contains(doc.Detail, "after a retry") {
		t.Errorf("refusal %q quotes Claude Code or doesn't say it was retried", doc.Detail)
	}
	if !strings.Contains(doc.Detail, "niwa cleanup "+tgtAlpha.handle) {
		t.Errorf("refusal %q doesn't name niwa cleanup for %s", doc.Detail, tgtAlpha.handle)
	}
	if m := claudeCommandWords.FindString(doc.Detail); m != "" {
		t.Errorf("refusal %q names %q", doc.Detail, m)
	}
}

// cleanupNestedClaudeWorktree adds, inside the niwa worktree wt, the linked
// worktree Claude Code makes for a session at .claude/worktrees/<name>, on a
// branch of the clone's, pushed with its upstream set when pushed is true.
// It returns the nested worktree's path.
func cleanupNestedClaudeWorktree(t *testing.T, inst, wt, name string, pushed bool) string {
	t.Helper()
	clone := filepath.Join(inst, "app")
	parent := filepath.Join(wt, ".claude", "worktrees")
	if err := os.MkdirAll(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(parent, name)
	passGit(t, clone, "worktree", "add", "-q", nested, "-b", name+"-branch", "main")
	if pushed {
		passGit(t, clone, "push", "-q", "-u", "origin", name+"-branch")
	}
	return nested
}

// A finished worker whose recorded niwa worktree still exists and holds the
// nested worktree Claude Code made for the session, with nothing unpushed, is
// cleaned up in one run: the worktrees are moved aside for Claude Code's
// removal, which keeps the entry while the nested path exists, and the
// instance goes.
func TestCleanupRemovesAWorkerWhoseNiwaWorktreeHoldsANestedWorktree(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	wt := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
	nested := cleanupNestedClaudeWorktree(t, f.inst, wt, "issue-5", true)
	measuredClaudeRm(f, nested)

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	if err != nil {
		var wr *workerRefusal
		if errors.As(err, &wr) {
			t.Fatalf("cleanup refused %s: %s", wr.State, wr.Detail)
		}
		t.Fatalf("cleanup: %v", err)
	}
	got := cleanupOutcomes(decodeCleanupDoc(t, out).Records)
	for _, name := range []string{cleanupRecordAgentEntry, cleanupRecordInstance, cleanupRecordSession} {
		if got[name] != cleanupRemoved {
			t.Errorf("record %s = %q, want removed", name, got[name])
		}
	}
	if _, err := os.Lstat(f.inst); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the instance directory is still there: %v", err)
	}
	if _, err := workspace.ReadSessionMapping(f.root, tgtAlpha.sessionID); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the session record is still there: %v", err)
	}
}

// With a commit in the nested worktree that no remote holds, cleanup refuses
// before removing anything, naming that work; --discard-unpushed removes the
// worker anyway.
func TestCleanupNestedWorktreeWithUnpushedWorkIsRefusedUnlessDiscarded(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	wt := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
	nested := cleanupNestedClaudeWorktree(t, f.inst, wt, "issue-5", false)
	writeTestFile(t, filepath.Join(nested, "fix.txt"), "fix\n")
	passGit(t, nested, "add", "fix.txt")
	passGit(t, nested, "commit", "-q", "-m", "fix")
	measuredClaudeRm(f, nested)

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupUnpushedWork)
	if len(doc.Losses) == 0 || !strings.Contains(fmt.Sprint(doc.Losses), "issue-5-branch") {
		t.Errorf("refusal losses = %+v, want the unpushed branch issue-5-branch named", doc.Losses)
	}
	if len(f.rms) != 0 {
		t.Errorf("Claude Code's removal ran for %v before the refusal", f.rms)
	}
	assertCleanupPath(t, nested, true)
	assertCleanupPath(t, wt, true)
	assertCleanupPath(t, asideJournalPath(f.inst), false)

	if _, _, err := f.run(t, "--json", "--discard-unpushed", tgtAlpha.sessionID); err != nil {
		var wr *workerRefusal
		if errors.As(err, &wr) {
			t.Fatalf("cleanup --discard-unpushed refused %s: %s", wr.State, wr.Detail)
		}
		t.Fatalf("cleanup --discard-unpushed: %v", err)
	}
	if _, err := os.Lstat(f.inst); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the instance directory is still there: %v", err)
	}
}

// Cleanup's unpushed check counts every kind of work a person would lose, not
// only commits ahead of a remote: an uncommitted change, a stash entry, an
// untracked file and a branch with no upstream holding a commit no remote has
// each refuse it, here in the nested worktree Claude Code made for the
// session, with the work named and nothing removed. A branch with no upstream
// whose commits are all on the default branch holds nothing to lose and isn't
// counted. Each refusal held before this table was added; it keeps them so.
func TestCleanupStrictUnpushedCheckRefusesEachKindOfWork(t *testing.T) {
	cases := []struct {
		name   string
		pushed bool
		make   func(t *testing.T, nested string)
		names  string
	}{
		{"uncommitted change", true, func(t *testing.T, nested string) {
			writeTestFile(t, filepath.Join(nested, "README"), "edited\n")
		}, "README"},
		{"stash", true, func(t *testing.T, nested string) {
			writeTestFile(t, filepath.Join(nested, "README"), "stashed\n")
			passGit(t, nested, "stash", "push", "-q", "-m", "kept")
		}, "stash"},
		{"untracked file", true, func(t *testing.T, nested string) {
			writeTestFile(t, filepath.Join(nested, "scratch.txt"), "mine\n")
		}, "scratch.txt"},
		{"branch with no upstream", false, func(t *testing.T, nested string) {
			writeTestFile(t, filepath.Join(nested, "fix.txt"), "fix\n")
			passGit(t, nested, "add", "fix.txt")
			passGit(t, nested, "commit", "-q", "-m", "fix")
		}, "issue-5-branch"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			wt := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
			nested := cleanupNestedClaudeWorktree(t, f.inst, wt, "issue-5", tc.pushed)
			tc.make(t, nested)
			measuredClaudeRm(f, nested)

			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupUnpushedWork)
			if !strings.Contains(fmt.Sprintf("%+v", doc.Losses), tc.names) {
				t.Errorf("refusal losses = %+v, want the %s named by %q", doc.Losses, tc.name, tc.names)
			}
			if len(f.rms) != 0 {
				t.Errorf("Claude Code's removal ran for %v before the refusal", f.rms)
			}
			assertCleanupPath(t, nested, true)
		})
	}
}

// When the job directory fails the vet the owner-writable pass runs first
// (here a link to a read-only directory outside it), cleanup changes nothing,
// inside the job directory or through the link, runs Claude Code's removal
// only once, and the refusal says why the directory wasn't made writable.
func TestCleanupDoesNotRetryWhenTheJobDirectoryFailsItsVet(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	ro := readOnlyJobScratch(t, f, tgtAlpha.sessionID)
	out := filepath.Join(canonicalTempDir(t), "elsewhere")
	if err := os.Mkdir(out, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(out, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(out, 0o700) })
	if err := os.Symlink(out, filepath.Join(f.jobs, tgtAlpha.sessionID[:8], "tmp", "link")); err != nil {
		t.Fatal(err)
	}
	writableClaudeRm(f, ro)

	o, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	_, doc := assertCleanupRefused(t, o, err, tgtAlpha.sessionID, cleanupIncomplete)
	if len(f.rms) != 1 {
		t.Errorf("Claude Code's removal ran %d times, want once: no retry without a vetted job directory", len(f.rms))
	}
	for p, want := range map[string]os.FileMode{ro: 0o555, out: 0o500} {
		info, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s mode %o, want %o kept", p, got, want)
		}
	}
	if !strings.Contains(doc.Detail, "couldn't be made writable") {
		t.Errorf("refusal %q doesn't say the job directory couldn't be made writable", doc.Detail)
	}
}

// A removal that fails with nothing in the job directory to make writable is
// not retried.
func TestCleanupDoesNotRetryWhenNothingWasMadeWritable(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	removalpass.RemoveClaudeSessionFunc = func(_ context.Context, id string) (string, error) {
		f.rms = append(f.rms, id)
		return "Error: something else keeps it", fmt.Errorf("claude rm %s: something else keeps it", id)
	}

	o, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	_, doc := assertCleanupRefused(t, o, err, tgtAlpha.sessionID, cleanupIncomplete)
	if len(f.rms) != 1 {
		t.Errorf("Claude Code's removal ran %d times, want once", len(f.rms))
	}
	if strings.Contains(doc.Detail, "after a retry") || !strings.Contains(doc.Detail, "wasn't retried") {
		t.Errorf("refusal %q doesn't say the removal wasn't retried", doc.Detail)
	}
}

// A branch with no upstream whose commits are all on the default branch
// holds nothing a person would lose, so the nested worktree on it doesn't
// stop cleanup.
func TestCleanupRemovesANestedWorktreeOnABranchWithNoUpstreamAlreadyOnMain(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	wt := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
	nested := cleanupNestedClaudeWorktree(t, f.inst, wt, "issue-5", false)
	measuredClaudeRm(f, nested)

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	if err != nil {
		var wr *workerRefusal
		if errors.As(err, &wr) {
			t.Fatalf("cleanup refused %s: %s", wr.State, wr.Detail)
		}
		t.Fatalf("cleanup: %v", err)
	}
	got := cleanupOutcomes(decodeCleanupDoc(t, out).Records)
	if got[cleanupRecordInstance] != cleanupRemoved {
		t.Errorf("record %s = %q, want removed", cleanupRecordInstance, got[cleanupRecordInstance])
	}
	if _, err := os.Lstat(f.inst); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the instance directory is still there: %v", err)
	}
}

// When Claude Code's removal keeps a session's entry for a reason the
// owner-writable retry doesn't cover, the refusal names the cause in niwa's
// own words: what niwa's own checks refused, or what niwa finds on disk
// after the removal ran. Claude Code's output is never quoted.
func TestCleanupRmCauseNamesTheCauseInNiwasWords(t *testing.T) {
	quoted := "Error: something Claude Code printed"
	cases := []struct {
		name    string
		rmErr   error
		jobDir  bool
		want    []string
		notWant []string
	}{
		{
			name:   "the vet refused the job directory",
			rmErr:  &removal.VetError{Path: "/j/abcdef12", Reason: "another filesystem at /j/abcdef12"},
			jobDir: true,
			want:   []string{"niwa's check of its job directory refused it", "another filesystem at /j/abcdef12", "so the removal didn't run"},
		},
		{
			name:   "the session was running again",
			rmErr:  claudeRemovalRefused("abcdef12", "running"),
			jobDir: true,
			want:   []string{"running", "so niwa didn't run the removal", "niwa stop abcdef12"},
		},
		{
			name:   "Claude Code no longer lists the session",
			rmErr:  claudeRemovalRefused("abcdef12", "unlisted"),
			jobDir: false,
			want:   []string{"no longer listed the session", "so niwa didn't run the removal"},
		},
		{
			name:    "the removal ran and the job directory is still there",
			rmErr:   fmt.Errorf("Claude Code's removal of session abcdef12: %s", quoted),
			jobDir:  true,
			want:    []string{"ran and kept the session's entry", "its job directory is still there"},
			notWant: []string{quoted},
		},
		{
			name:    "the removal ran and the job directory is gone",
			rmErr:   fmt.Errorf("Claude Code's removal of session abcdef12: %s", quoted),
			jobDir:  false,
			want:    []string{"ran and kept the session's entry", "its job directory is gone"},
			notWant: []string{quoted},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := cleanupRmCause(c.rmErr, 0, nil, c.jobDir)
			for _, w := range c.want {
				if !strings.Contains(got, w) {
					t.Errorf("cause %q doesn't say %q", got, w)
				}
			}
			for _, w := range c.notWant {
				if strings.Contains(got, w) {
					t.Errorf("cause %q quotes %q", got, w)
				}
			}
			if m := claudeCommandWords.FindString(got); m != "" {
				t.Errorf("cause %q names %q", got, m)
			}
		})
	}
}

// claudeRemovalRefused is the refusal removalpass.StoppedSessionRow gives for kind, with
// the cause as its message too.
func claudeRemovalRefused(id, kind string) error {
	cause := removalpass.ClaudeRemovalCause(id, kind)
	return &removalpass.ClaudeRemovalRefusal{Msg: cause, Cause: cause}
}
