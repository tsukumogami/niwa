package cli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// retask removes a copy its wake started, and resume withdraws a job it
// can't finish re-keying. claude rm deletes that session's job directory, so
// work that exists only there has to keep the session.

// copyWork is what a test puts in the extra session's job directory: a clone
// of a repository the workspace declares, built before the command runs and
// moved into place as the session stops.
type copyWork struct {
	name string
	// change makes the work in the clone, nil for a clone with nothing of
	// its own.
	change func(t *testing.T, clone string)
	// kept is the path in the clone that has to survive.
	kept string
}

func unsavedCopyWork() []copyWork {
	return []copyWork{
		{
			name:   "an untracked file",
			change: func(t *testing.T, clone string) { writeTestFile(t, filepath.Join(clone, "notes.txt"), "only here\n") },
			kept:   "notes.txt",
		},
		{
			name: "an unpushed commit",
			change: func(t *testing.T, clone string) {
				passGit(t, clone, "checkout", "-q", "-b", "never-pushed")
				writeTestFile(t, filepath.Join(clone, "work.txt"), "work\n")
				passGit(t, clone, "add", "work.txt")
				passGit(t, clone, "commit", "-q", "-m", "work")
			},
			kept: ".git/refs/heads/never-pushed",
		},
	}
}

// prepare builds the clone and returns the function that moves it into
// jobDir/tmp/copywork.
func (w copyWork) prepare(t *testing.T, root, jobDir string) (place func(), clone string) {
	t.Helper()
	fileRemoteRemovalEnv(t)
	base := canonicalTempDir(t)
	remote := filepath.Join(base, "copywork.git")
	seed := filepath.Join(base, "seed")
	built := filepath.Join(base, "clone")
	passGit(t, base, "init", "-q", "--bare", "-b", "main", remote)
	passGit(t, base, "init", "-q", "-b", "main", seed)
	writeTestFile(t, filepath.Join(seed, "README"), "hi\n")
	passGit(t, seed, "add", "README")
	passGit(t, seed, "commit", "-q", "-m", "init")
	passGit(t, seed, "push", "-q", remote, "main")
	passGit(t, base, "clone", "-q", "file://"+remote, built)
	declareRepoURL(t, root, "copywork", "file://"+remote)
	if w.change != nil {
		w.change(t, built)
	}
	clone = filepath.Join(jobDir, "tmp", "copywork")
	return func() {
		if err := os.MkdirAll(filepath.Dir(clone), 0o700); err != nil {
			t.Errorf("making the job directory: %v", err)
			return
		}
		if err := os.Rename(built, clone); err != nil {
			t.Errorf("placing the clone: %v", err)
		}
	}, clone
}

// beforeStopOf runs place right before the session listed under short is
// stopped, so the work is there by the time anything can judge it.
func beforeStopOf(t *testing.T, short string, place func()) {
	t.Helper()
	prev := stopSessionFunc
	stopSessionFunc = func(ctx context.Context, id string) error {
		if id == short {
			place()
		}
		return prev(ctx, id)
	}
	t.Cleanup(func() { stopSessionFunc = prev })
}

// The stub's first minted copy.
const stubCopyShort = "c0de0001"

func testJobsRoot() string { return filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "jobs") }

func copyingRetask(t *testing.T) *retaskFixture {
	t.Helper()
	rf := newRetaskFixture(t, nil)
	setKnob(t, rf, "ALWAYS_COPY", "1")
	return rf
}

func TestRetaskKeepsACopyWhoseJobDirectoryHoldsUnsavedWork(t *testing.T) {
	for _, w := range unsavedCopyWork() {
		t.Run(w.name, func(t *testing.T) {
			rf := copyingRetask(t)
			place, clone := w.prepare(t, rf.root, filepath.Join(testJobsRoot(), stubCopyShort))
			beforeStopOf(t, stubCopyShort, place)

			_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
			if err == nil {
				t.Fatal("retask reported a wake that started a copy as delivered")
			}
			if _, serr := os.Lstat(filepath.Join(clone, w.kept)); serr != nil {
				t.Errorf("that work goes with the directory: retask removed the copy and lost %s: %v\nit said: %v", w.kept, serr, err)
			}
			if _, rms, _ := actionCount(rf.stubCalls(t)); rms != 0 {
				t.Errorf("%d claude rm calls, want none", rms)
			}
		})
	}
}

func TestRetaskRemovesACopyThatHoldsNothing(t *testing.T) {
	for _, w := range []*copyWork{nil, {name: "a clone with nothing of its own"}} {
		name := "no work at all"
		if w != nil {
			name = w.name
		}
		t.Run(name, func(t *testing.T) {
			rf := copyingRetask(t)
			jobDir := filepath.Join(testJobsRoot(), stubCopyShort)
			if w != nil {
				place, _ := w.prepare(t, rf.root, jobDir)
				beforeStopOf(t, stubCopyShort, place)
			}
			_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
			assertRefusal(t, err, resumeTestInstance, retaskCopyStarted)
			if _, serr := os.Lstat(jobDir); !os.IsNotExist(serr) {
				t.Errorf("the copy's job directory is still there: %v", serr)
			}
		})
	}
}

// unfinishableResume is a fresh resume fixture made unfinishable, with its job
// directory.
func unfinishableResume(t *testing.T) (*resumeFixture, *fakeResumedJobs, string) {
	t.Helper()
	f := newLifecycleResumeFixture(t)
	jobs, jobDir := makeUnfinishable(t, f)
	return f, jobs, jobDir
}

// makeUnfinishable makes f's resume run its job under lifecycleNewID, where
// the state can't move, so resume withdraws the job. The stand-in claude rm
// deletes the job directory, as Claude Code's does.
func makeUnfinishable(t *testing.T, f *resumeFixture) (*fakeResumedJobs, string) {
	t.Helper()
	seedSessionState(t, f.root, resumeTestSessionID)
	if _, err := workspace.UpdateSessionState(context.Background(), f.root, lifecycleNewID, "test", func(*workspace.SessionState) error { return nil }); err != nil {
		t.Fatal(err)
	}
	f.writeTranscript(t, lifecycleNewID)
	captureAs(t, lifecycleNewID)
	jobs := installFakeResumedJobs(t, f, lifecycleNewID)
	jobDir := sessionJobDir(t, lifecycleNewID[:8])
	deletingClaudeRm(t, filepath.Dir(jobDir))
	return jobs, jobDir
}

func TestResumeKeepsAJobWhoseDirectoryHoldsUnsavedWork(t *testing.T) {
	for _, w := range unsavedCopyWork() {
		t.Run(w.name, func(t *testing.T) {
			f, jobs, jobDir := unfinishableResume(t)
			place, clone := w.prepare(t, f.root, jobDir)
			beforeStopOf(t, lifecycleNewID[:8], place)

			_, _, err := runResumeJSON(t, resumeTestInstance, retaskTestPrompt)
			if err == nil {
				t.Fatal("a resume whose state move failed succeeded")
			}
			if _, serr := os.Lstat(filepath.Join(clone, w.kept)); serr != nil {
				t.Errorf("that work goes with the directory: resume removed the job and lost %s: %v\nit said: %v", w.kept, serr, err)
			}
			if len(jobs.removed) != 0 {
				t.Errorf("claude rm ran for %q, want no call", jobs.removed)
			}
		})
	}
}

func TestResumeRemovesAJobThatHoldsNothing(t *testing.T) {
	_, jobs, jobDir := unfinishableResume(t)
	if _, _, err := runResumeJSON(t, resumeTestInstance, retaskTestPrompt); err == nil {
		t.Fatal("a resume whose state move failed succeeded")
	}
	if !slices.Equal(jobs.removed, []string{lifecycleNewID[:8]}) {
		t.Errorf("claude rm ran for %q, want the resumed job once", jobs.removed)
	}
	if _, err := os.Lstat(jobDir); !os.IsNotExist(err) {
		t.Errorf("the job directory is still there: %v", err)
	}
}

// lockedDir makes a directory niwa can't read in jobDir, so what it holds
// can't be told.
func lockedDir(t *testing.T, jobDir string) func() {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("root reads any directory")
	}
	dir := filepath.Join(jobDir, "tmp", "locked")
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	return func() {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Errorf("making the directory: %v", err)
			return
		}
		if err := os.Chmod(dir, 0); err != nil {
			t.Errorf("closing the directory: %v", err)
		}
	}
}

// assertUnsavedWorkNamed fails when a refusal over a directory niwa couldn't
// read doesn't say that work may be there. The removal's own check already
// refuses such a directory, so the work would be lost by the person who then
// removes the session by hand, as the refusal tells them to.
func assertUnsavedWorkNamed(t *testing.T, err error) {
	t.Helper()
	if !strings.Contains(err.Error(), "unsaved work") {
		t.Errorf("the refusal doesn't say unsaved work may be there: %v", err)
	}
}

func TestRetaskKeepsACopyWhoseJobDirectoryCantBeRead(t *testing.T) {
	rf := copyingRetask(t)
	beforeStopOf(t, stubCopyShort, lockedDir(t, filepath.Join(testJobsRoot(), stubCopyShort)))
	_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
	if err == nil {
		t.Fatal("retask reported a wake that started a copy as delivered")
	}
	assertUnsavedWorkNamed(t, err)
	if _, rms, _ := actionCount(rf.stubCalls(t)); rms != 0 {
		t.Errorf("%d claude rm calls over a directory niwa can't read, want none", rms)
	}
}

func TestResumeKeepsAJobWhoseDirectoryCantBeRead(t *testing.T) {
	_, jobs, jobDir := unfinishableResume(t)
	short := lifecycleNewID[:8]
	beforeStopOf(t, short, lockedDir(t, jobDir))
	// The stand-in claude rm runs behind the removal's own check, as the
	// real one does.
	prev := removalpass.RemoveClaudeSessionFunc
	removalpass.RemoveClaudeSessionFunc = func(ctx context.Context, id string) (string, error) {
		if err := removalpass.ClaudeCallsFrom(ctx).Vet(ctx, removalpass.RemovalSessionFrom(ctx), id); err != nil {
			return "", err
		}
		return prev(ctx, id)
	}
	t.Cleanup(func() { removalpass.RemoveClaudeSessionFunc = prev })
	_, _, err := runResumeJSON(t, resumeTestInstance, retaskTestPrompt)
	if err == nil {
		t.Fatal("a resume whose state move failed succeeded")
	}
	assertUnsavedWorkNamed(t, err)
	if len(jobs.removed) != 0 {
		t.Errorf("claude rm ran for %q over a directory niwa can't read, want no call", jobs.removed)
	}
}
