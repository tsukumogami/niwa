package workspace

import (
	"context"
	"errors"
	"os"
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
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("work"), 0o644); err != nil {
		t.Fatal(err)
	}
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
func runCloneWorker(a *Applier, job cloneJob) cloneResult {
	jobs := make(chan cloneJob, 1)
	results := make(chan cloneResult, 1)
	jobs <- job
	close(jobs)
	a.cloneWorker(context.Background(), jobs, results)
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
			r := runCloneWorker(borrowApplier(), job)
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
			r := runCloneWorker(a, fakeCloneJob(dir))
			if r.err != nil || !r.cloned || r.retries != 1 {
				t.Errorf("linked parent %v, existed %v: cloned %v after %d retries, %v", linkedParent, existed, r.cloned, r.retries, r.err)
			}
		}
	}
}

// A file that appears between two attempts is kept, the repository fails
// naming the folder and the failure before, and the run removes nothing later.
func TestCloneWorker_KeepsAFileThatAppearsBetweenAttempts(t *testing.T) {
	orig := cloneBackoff
	cloneBackoff = []time.Duration{2 * time.Second}
	t.Cleanup(func() { cloneBackoff = orig })
	dir := filepath.Join(t.TempDir(), "app")
	work := filepath.Join(dir, "work.txt")
	wrote := make(chan error, 1)
	a := borrowApplier()
	a.cloneRepo = func(_ context.Context, _, dir, _ string, _ *Reporter) (bool, error) {
		putFile(t, filepath.Join(dir, "partial"))
		go func() {
			for {
				if _, err := os.Lstat(dir); err != nil {
					break
				}
				time.Sleep(time.Millisecond)
			}
			if err := os.MkdirAll(dir, 0o755); err != nil {
				wrote <- err
				return
			}
			wrote <- os.WriteFile(work, []byte("work"), 0o644)
		}()
		return false, errPassing
	}
	r := runCloneWorker(a, fakeCloneJob(dir))
	if err := <-wrote; err != nil {
		t.Fatal(err)
	}
	requireOccupied(t, r.err, dir)
	if !strings.Contains(r.err.Error(), errPassing.Error()) {
		t.Errorf("the message leaves out the failure before: %v", r.err)
	}
	r.target.clear(dir)
	requireFile(t, work)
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
			r := runCloneWorker(a, job)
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
	if err := restoreFailedRetry(snap, map[string]cloneTarget{dir: target}); err != nil {
		t.Fatal(err)
	}
	requireFile(t, work)
}
