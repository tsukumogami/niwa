package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/github"
)

var errPassing = errors.New("fatal: the remote end hung up unexpectedly")

func putFile(t *testing.T, path string) {
	t.Helper()
	if err := writeWork(path); err != nil {
		t.Fatal(err)
	}
}

// writeWork is putFile for a clone worker's goroutine, where t.Fatal would
// leave the run waiting for the worker's result.
func writeWork(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte("work"), 0o644)
}

func requireFile(t *testing.T, path string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != "work" {
		t.Errorf("%s = %q, %v; want it left as it was", path, got, err)
	}
}

func requireOccupied(t *testing.T, err error, dir string) {
	t.Helper()
	var occupied *occupiedTargetError
	if !errors.As(err, &occupied) {
		t.Fatalf("err = %v, want an occupiedTargetError", err)
	}
	if !strings.Contains(err.Error(), dir) {
		t.Errorf("the message doesn't name %s: %v", dir, err)
	}
}

// runCloneWorker runs job through a clone worker, the way every run does.
func runCloneWorker(ctx context.Context, a *Applier, job cloneJob) cloneResult {
	jobs := make(chan cloneJob, 1)
	results := make(chan cloneResult, 1)
	jobs <- job
	close(jobs)
	a.cloneWorker(ctx, jobs, results)
	return <-results
}

func fakeCloneJob(dir string) cloneJob {
	return cloneJob{
		cr:        ClassifiedRepo{Repo: github.Repo{Name: filepath.Base(dir)}},
		cloneURL:  "https://host/o/r.git",
		targetDir: dir,
		noPull:    true,
	}
}

func TestLookAtCloneTarget(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, base, dir string)
		want  cloneTarget
		why   string // non-empty: the directory is occupied, and the message says this
	}{
		{"missing", func(*testing.T, string, string) {}, cloneTarget{fresh: true}, ""},
		{"empty", func(t *testing.T, _, dir string) { mkdir(t, dir) }, cloneTarget{fresh: true, existed: true}, ""},
		{"clone", func(t *testing.T, _, dir string) { mkdir(t, filepath.Join(dir, ".git")) }, cloneTarget{}, ""},
		{"clone whose .git is a file", func(t *testing.T, _, dir string) { putFile(t, filepath.Join(dir, ".git")) }, cloneTarget{}, ""},
		{"files and no .git", func(t *testing.T, _, dir string) { putFile(t, filepath.Join(dir, "work.txt")) }, cloneTarget{}, "has files in it but isn't a git clone"},
		{"a plain file", func(t *testing.T, _, dir string) { putFile(t, dir) }, cloneTarget{}, "isn't a folder"},
		{"unreadable", func(t *testing.T, _, dir string) {
			if os.Geteuid() == 0 {
				t.Skip("root reads every directory")
			}
			mkdir(t, dir)
			if err := os.Chmod(dir, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
		}, cloneTarget{}, "can't be read (permission denied)"},
		{"dangling symlink", func(t *testing.T, base, dir string) { symlink(t, filepath.Join(base, "gone"), dir) }, cloneTarget{}, "is a symlink with nothing"},
		{"symlink to an empty folder", func(t *testing.T, base, dir string) {
			mkdir(t, filepath.Join(base, "real"))
			symlink(t, filepath.Join(base, "real"), dir)
		}, cloneTarget{fresh: true, existed: true}, ""},
		{"symlink to a folder with files", func(t *testing.T, base, dir string) {
			putFile(t, filepath.Join(base, "real", "work.txt"))
			symlink(t, filepath.Join(base, "real"), dir)
		}, cloneTarget{}, "has files in it but isn't a git clone"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base := t.TempDir()
			dir := filepath.Join(base, "app")
			tt.setup(t, base, dir)
			got, err := lookAtCloneTarget(dir)
			if got != tt.want {
				t.Errorf("target = %+v, want %+v", got, tt.want)
			}
			if tt.why == "" {
				if err != nil {
					t.Errorf("err = %v, want none", err)
				}
				return
			}
			requireOccupied(t, err, dir)
			if !strings.Contains(err.Error(), tt.why) {
				t.Errorf("err = %v, want it to say %q", err, tt.why)
			}
		})
	}
}

// A repository that would borrow, and one cloned in full, both fail over a
// folder with files in it: once, with every file kept.
func TestCloneWorker_LeavesAnOccupiedFolderAlone(t *testing.T) {
	withFastBackoff(t)
	f := newBorrowFixture(t)
	full := f.job(borrowRepos[0], time.Second)
	full.borrow = borrowChoice{}
	for name, job := range map[string]cloneJob{"borrowed clone": f.job(borrowRepos[0], time.Second), "full clone": full} {
		t.Run(name, func(t *testing.T) {
			work := filepath.Join(job.targetDir, "sub", "work.txt")
			putFile(t, work)
			r := runCloneWorker(context.Background(), borrowApplier(), job)
			requireOccupied(t, r.err, job.targetDir)
			if r.retries != 0 {
				t.Errorf("retries = %d, want 0", r.retries)
			}
			requireFile(t, work)
			if got := dirNames(t, job.targetDir); len(got) != 1 {
				t.Errorf("the folder holds %v, want sub alone", got)
			}
		})
	}
}

// The borrow and the retry loop remove nothing from an occupied folder even
// when they are reached with one.
func TestCloneNew_RemovesNothingFromAnOccupiedFolder(t *testing.T) {
	withFastBackoff(t)
	f := newBorrowFixture(t)
	job := f.job(borrowRepos[0], time.Second)
	work := filepath.Join(job.targetDir, "work.txt")
	putFile(t, work)
	a := borrowApplier()
	if _, _, _, _, err := a.cloneNew(context.Background(), job, a.Reporter); err == nil {
		t.Error("cloned over an occupied folder")
	}
	requireFile(t, work)
}

// A clone that fails part of the way for a passing reason is cleared and
// tried again when the folder was missing or empty, also when the group
// folder it is in is a symlink.
func TestCloneWorker_ClearsAndRetriesAFreshFolder(t *testing.T) {
	withFastBackoff(t)
	for _, linkedParent := range []bool{false, true} {
		for _, existed := range []bool{false, true} {
			base := t.TempDir()
			group := filepath.Join(base, "tools")
			if linkedParent {
				mkdir(t, filepath.Join(base, "elsewhere"))
				symlink(t, filepath.Join(base, "elsewhere"), group)
			}
			dir := filepath.Join(group, "app")
			if existed {
				mkdir(t, dir)
			}
			calls := 0
			a := borrowApplier()
			a.cloneRepo = func(_ context.Context, _, dir, _ string, _ *Reporter) (bool, error) {
				if entries, _ := os.ReadDir(dir); len(entries) != 0 {
					t.Errorf("attempt %d found %v", calls, entries)
				}
				calls++
				putFile(t, filepath.Join(dir, "partial"))
				mkdir(t, filepath.Join(dir, ".git"))
				if calls == 1 {
					return false, errPassing
				}
				return true, nil
			}
			r := runCloneWorker(context.Background(), a, fakeCloneJob(dir))
			if r.err != nil || !r.cloned || r.retries != 1 {
				t.Errorf("linked parent %v, existed %v: cloned %v after %d retries, %v", linkedParent, existed, r.cloned, r.retries, r.err)
			}
		}
	}
}

// A file that appears between two attempts is kept, whether the wait runs out
// or the run is cancelled during it: the repository fails naming the folder and
// the failure before, and the run removes nothing later.
func TestCloneWorker_KeepsAFileThatAppearsBetweenAttempts(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		name := "the wait runs out"
		wait := 2 * time.Second
		if cancelled {
			name = "the run is cancelled during the wait"
			wait = time.Minute
		}
		t.Run(name, func(t *testing.T) {
			orig := cloneBackoff
			cloneBackoff = []time.Duration{wait}
			t.Cleanup(func() { cloneBackoff = orig })
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			dir := filepath.Join(t.TempDir(), "app")
			work := filepath.Join(dir, "work.txt")
			wrote := make(chan error, 1)
			a := borrowApplier()
			a.cloneRepo = func(_ context.Context, _, dir, _ string, _ *Reporter) (bool, error) {
				putFile(t, filepath.Join(dir, "partial"))
				go func() {
					for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
						if _, err := os.Lstat(dir); err != nil {
							break
						}
						if time.Now().After(deadline) {
							cancel()
							wrote <- errors.New("the failed attempt was never cleared")
							return
						}
					}
					err := os.MkdirAll(dir, 0o755)
					if err == nil {
						err = os.WriteFile(work, []byte("work"), 0o644)
					}
					if cancelled {
						cancel()
					}
					wrote <- err
				}()
				return false, errPassing
			}
			r := runCloneWorker(ctx, a, fakeCloneJob(dir))
			if err := <-wrote; err != nil {
				t.Fatal(err)
			}
			requireOccupied(t, r.err, dir)
			if !strings.Contains(r.err.Error(), errPassing.Error()) {
				t.Errorf("the message leaves out the failure before: %v", r.err)
			}
			r.target.clear(dir)
			requireFile(t, work)
		})
	}
}

// A file that turns up after niwa's last look, before git starts, makes git
// refuse the folder. It is kept, borrowing or not, and so is a clone somebody
// else made there.
func TestCloneWorker_KeepsWhatGitRefusesToCloneOver(t *testing.T) {
	withFastBackoff(t)
	t.Run("full clone", func(t *testing.T) {
		f := newBorrowFixture(t)
		job := f.job(borrowRepos[0], time.Second)
		job.borrow = borrowChoice{}
		work := filepath.Join(job.targetDir, "work.txt")
		a := borrowApplier()
		a.cloneRepo = func(ctx context.Context, url, dir, _ string, _ *Reporter) (bool, error) {
			putFile(t, work)
			cmd := exec.Command("git", "clone", url, dir)
			cmd.Env = append(os.Environ(), "LC_ALL=C")
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Error("git cloned over a file")
			}
			return false, fmt.Errorf("cloning %s: %w\n%s", url, err, out)
		}
		r := runCloneWorker(context.Background(), a, job)
		requireOccupied(t, r.err, job.targetDir)
		requireFile(t, work)
	})
	for _, rel := range []string{"work.txt", ".git/work.txt"} {
		t.Run("borrowed clone, "+rel, func(t *testing.T) {
			f := newBorrowFixture(t)
			job := f.job(borrowRepos[0], time.Second)
			work := filepath.Join(job.targetDir, rel)
			borrowStage = func(stage string) {
				if stage == borrowStageLinked {
					putFile(t, work)
				}
			}
			t.Cleanup(func() { borrowStage = nil })
			r := runCloneWorker(context.Background(), borrowApplier(), job)
			requireOccupied(t, r.err, job.targetDir)
			requireFile(t, work)
		})
	}
}

// niwa reads git's words when a clone fails, so git gets a locale that leaves
// them untranslated whatever the person's own is.
func TestCloneWith_AsksForUntranslatedMessages(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\necho \"fatal: locale $LC_ALL\" >&2\nexit 128\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("LC_ALL", "de_DE.UTF-8")
	_, err := (&Cloner{}).CloneWith(context.Background(), "https://host/o/r.git", filepath.Join(t.TempDir(), "r"), CloneOptions{}, NewReporterWithTTY(io.Discard, false))
	if err == nil || !strings.HasSuffix(err.Error(), "fatal: locale C") {
		t.Errorf("CloneWith's error = %v, want git run with LC_ALL=C", err)
	}
}

// In a plain apply an occupied folder ends the run and cancels the clones still
// going. One cut short that way is cleared, so the next apply clones it rather
// than taking what is left for a clone.
func TestApply_ClearsACloneAnotherFailureCutShort(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"alpha", "beta"}, nil)
	if _, err := h.applier.Create(context.Background(), h.cfg, h.niwaDir, h.workspaceRoot, h.instanceName); err != nil {
		t.Fatalf("Create: %v\n%s", err, h.out.String())
	}
	instanceRoot := filepath.Join(h.workspaceRoot, h.instanceName)
	alpha, beta := filepath.Join(instanceRoot, "all", "alpha"), filepath.Join(instanceRoot, "all", "beta")
	for _, dir := range []string{alpha, beta} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	work := filepath.Join(alpha, "work.txt")
	putFile(t, work)
	h.applier.cloneRepo = func(ctx context.Context, _, dir, _ string, _ *Reporter) (bool, error) {
		if err := writeWork(filepath.Join(dir, ".git", "partial")); err != nil {
			return false, err
		}
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
			t.Error("the occupied folder didn't end the run")
		}
		return false, errors.New("signal: killed")
	}
	err := h.applier.Apply(context.Background(), h.cfg, h.niwaDir, instanceRoot)
	requireOccupied(t, err, alpha)
	requireFile(t, work)
	if _, err := os.Lstat(beta); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the clone that was cut short is still there: %v", err)
	}
}

// A repository folder that is a symlink is never emptied: not after a failed
// full clone, a borrow that fails after git cloned, or a changed store.
func TestCloneWorker_NeverEmptiesASymlinkedFolder(t *testing.T) {
	withFastBackoff(t)
	f := newBorrowFixture(t)
	name := borrowRepos[0]
	stages := map[string]func(t *testing.T, a *Applier, job *cloneJob, work string){
		"full clone": func(t *testing.T, a *Applier, job *cloneJob, work string) {
			job.borrow = borrowChoice{}
			a.cloneRepo = func(context.Context, string, string, string, *Reporter) (bool, error) {
				putFile(t, work)
				return false, errPassing
			}
		},
		"failed borrow": func(t *testing.T, _ *Applier, job *cloneJob, work string) {
			borrowStage = func(stage string) {
				if stage == borrowStageCloned {
					putFile(t, work)
					_ = os.Remove(alternatesOf(job.targetDir))
				}
			}
		},
		"store changed": func(t *testing.T, _ *Applier, _ *cloneJob, work string) {
			borrowStage = func(stage string) {
				if stage == borrowStageWritten {
					putFile(t, work)
					if err := os.Remove(f.stable(name)); err != nil {
						t.Error(err)
					}
				}
			}
		},
	}
	for _, stage := range []string{"full clone", "failed borrow", "store changed"} {
		t.Run(stage, func(t *testing.T) {
			real := filepath.Join(t.TempDir(), "real")
			mkdir(t, real)
			job := f.job(name, time.Second)
			mkdir(t, filepath.Dir(job.targetDir))
			_ = os.Remove(job.targetDir)
			symlink(t, real, job.targetDir)
			a := borrowApplier()
			work := filepath.Join(real, "work.txt")
			stages[stage](t, a, &job, work)
			t.Cleanup(func() { borrowStage = nil })
			r := runCloneWorker(context.Background(), a, job)
			requireOccupied(t, r.err, job.targetDir)
			requireFile(t, work)
			if _, err := os.Readlink(job.targetDir); err != nil {
				t.Errorf("the symlink is gone: %v", err)
			}
		})
	}
}

// In a run that keeps going after a failed repository, one whose folder is
// occupied is that repository's failure, its files stay, and the others are
// still there.
func TestCreateWith_KeepGoingLeavesAnOccupiedFolderAlone(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"alpha", "beta"}, nil)
	all := filepath.Join(h.workspaceRoot, h.instanceName, "all")
	for _, name := range []string{"alpha", "beta"} {
		if err := os.RemoveAll(filepath.Join(all, name)); err != nil {
			t.Fatal(err)
		}
	}
	work := filepath.Join(all, "beta", "work.txt")
	putFile(t, work)
	var cloned []string
	cloneRetriedInto(h, &cloned)

	outcome, err := h.applier.CreateWith(context.Background(), h.cfg, h.niwaDir, h.workspaceRoot, h.instanceName, CreateOptions{KeepGoing: true})
	if err != nil {
		t.Fatalf("CreateWith: %v\n%s", err, h.out.String())
	}
	requireFile(t, work)
	if got := dirNames(t, filepath.Dir(work)); len(got) != 1 {
		t.Errorf("the folder holds %v, want work.txt alone", got)
	}
	if len(outcome.Failed) != 1 || outcome.Failed[0].Name != "beta" || outcome.Failed[0].Reason != clidoc.CloneReasonOther ||
		!strings.HasPrefix(outcome.Failed[0].Detail, filepath.Dir(work)) {
		t.Errorf("Failed = %+v, want beta alone, naming its folder", outcome.Failed)
	}
	if len(cloned) != 1 || cloned[0] != "alpha" {
		t.Errorf("cloned %v, want alpha", cloned)
	}
	// A file recorded as niwa's own is one a later removal may take.
	state, err := LoadState(filepath.Join(h.workspaceRoot, h.instanceName))
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range state.ManagedFiles {
		if mf.Path == work {
			t.Error("the kept file is recorded as niwa's own")
		}
	}
}

// Putting an instance back after a failed workspace retry removes nothing
// from a folder that wasn't missing or empty before the clone.
func TestRestoreFailedRetry_LeavesAnOccupiedFolderAlone(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "tools", "app")
	work := filepath.Join(dir, "work.txt")
	putFile(t, work)
	target, err := lookAtCloneTarget(dir)
	requireOccupied(t, err, dir)
	snap, err := takeRetrySnapshot(root, map[string]bool{dir: true})
	if err != nil {
		t.Fatal(err)
	}
	writes := &retryWrites{root: root, repoDirs: map[string]bool{dir: true}}
	if kept, err := restoreFailedRetry(snap, writes, map[string]cloneTarget{dir: target}); err != nil || len(kept) != 0 {
		t.Fatalf("restoreFailedRetry = %v, %v, want nothing named", kept, err)
	}
	requireFile(t, work)
}

// finishHookSink runs onFinish when a repository's clone is reported finished.
type finishHookSink struct {
	recordingSink
	onFinish func()
}

func (s *finishHookSink) RepoFinished(name, outcome, reason, detail string) {
	s.recordingSink.RepoFinished(name, outcome, reason, detail)
	s.onFinish()
}

// When a retry's clone fails and a later step fails the run too, the restore
// keeps a file that appeared in the folder after the failed clone was cleared,
// and still takes away leftovers that clearing couldn't remove.
func TestRetryRepo_RestoreAfterAFailedClone(t *testing.T) {
	for _, stuck := range []bool{false, true} {
		name := "the clone was cleared"
		if stuck {
			name = "a leftover couldn't be cleared"
		}
		t.Run(name, func(t *testing.T) {
			if stuck && os.Geteuid() == 0 {
				t.Skip("root removes a file from any directory")
			}
			h := newSetupVerdictHarness(t, []string{"alpha", "beta"}, nil)
			instanceRoot := keptRetryInstance(t, h, "beta")
			dir := filepath.Join(instanceRoot, "all", "beta")
			locked := filepath.Join(dir, "locked")
			h.applier.cloneRepo = func(context.Context, string, string, string, *Reporter) (bool, error) {
				if err := writeWork(filepath.Join(locked, "partial")); err != nil {
					return false, err
				}
				if stuck {
					if err := os.Chmod(locked, 0o555); err != nil {
						t.Error(err)
					}
				}
				return false, errors.New("fatal: repository not found")
			}
			work := filepath.Join(dir, "work.txt")
			sink := &finishHookSink{onFinish: func() {
				if stuck {
					if err := os.Chmod(locked, 0o755); err != nil {
						t.Errorf("the leftover was cleared: %v", err)
					}
				} else {
					putFile(t, work)
				}
				// niwa writes this file after the clones; a directory in its
				// place makes that step fail.
				blocked := filepath.Join(instanceRoot, "workspace-context.md")
				if err := os.RemoveAll(blocked); err != nil {
					t.Error(err)
				}
				putFile(t, filepath.Join(blocked, "in-the-way"))
			}}
			if _, err := h.applier.RetryRepo(context.Background(), h.cfg, h.niwaDir, instanceRoot, "beta", CreateOptions{Progress: sink}); err == nil {
				t.Fatalf("RetryRepo succeeded; the later step had to fail\n%s", h.out.String())
			}
			if !stuck {
				requireFile(t, work)
			} else if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the leftovers are still there: %v", err)
			}
		})
	}
}
