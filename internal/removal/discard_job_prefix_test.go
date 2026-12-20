package removal

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

// A discard's "job:x" names the job directory's x. A file in the instance
// whose own path reads "job:x" is another file, which nobody confirmed, so it
// stays unique and keeps the unit, wherever the instance holds it and
// whatever git says of it. Both files are present each time, so the move
// could take the job directory's one in the other's place.
func TestDiscardNeverCoversAnInstancePathNamedLikeAJobPath(t *testing.T) {
	const jobBody, instBody = "the job directory's file\n", "the instance's own file\n"
	// tracked puts a repository at dir whose committed file is at rel.
	tracked := func(t *testing.T, dir, rel string) string {
		t.Helper()
		at := filepath.Join(dir, rel)
		writeFile(t, at, "committed\n")
		gitRun(t, dir, "init", "-q")
		gitRun(t, dir, "add", rel)
		gitRun(t, dir, "commit", "-q", "-m", "a file")
		return at
	}
	for name, tc := range map[string]struct {
		// discard is the record's path, file the path both the instance and
		// the job directory hold, as the rule names it. setup puts the
		// instance's file there.
		discard, file string
		setup         func(t *testing.T, f discardFixture)
	}{
		"a loose file": {"job:x", "job:x", func(t *testing.T, f discardFixture) {
			writeFile(t, filepath.Join(f.instance, "job:x"), instBody)
		}},
		"a loose file in a discarded directory": {"job:out", "job:out/x", func(t *testing.T, f discardFixture) {
			writeFile(t, filepath.Join(f.instance, "job:out", "x"), instBody)
		}},
		"an untracked file": {"job:repo/x", "job:repo/x", func(t *testing.T, f discardFixture) {
			writeFile(t, filepath.Join(f.instance, "job:repo", "x"), instBody)
			gitRun(t, filepath.Join(f.instance, "job:repo"), "init", "-q")
		}},
		"an untracked file of a repository at the instance root": {"job:x", "job:x", func(t *testing.T, f discardFixture) {
			writeFile(t, filepath.Join(f.instance, "job:x"), instBody)
			gitRun(t, f.instance, "init", "-q")
		}},
		"a modified tracked file": {"job:repo/x", "job:repo/x", func(t *testing.T, f discardFixture) {
			writeFile(t, tracked(t, filepath.Join(f.instance, "job:repo"), "x"), instBody)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDiscardFixture(t)
			writeFile(t, filepath.Join(f.jobDir, filepath.FromSlash(tc.file[len(jobPrefix):])), jobBody)
			tc.setup(t, f)
			f.discard(t, nil, tc.discard)
			v := f.evaluate(t)
			wantKeptNaming(t, v, tc.file)
			wantClass(t, v, tc.file, ClassUnique, "")
		})
	}
}

// A tracked file deleted from an instance repository named like a job path is
// the same: the discard of the job directory's file doesn't release it.
func TestDiscardNeverCoversADeletionNamedLikeAJobPath(t *testing.T) {
	f := newDiscardFixture(t)
	repo := filepath.Join(f.instance, "job:repo")
	writeFile(t, filepath.Join(repo, "x"), "committed\n")
	gitRun(t, repo, "init", "-q")
	gitRun(t, repo, "add", "x")
	gitRun(t, repo, "commit", "-q", "-m", "a file")
	if err := os.Remove(filepath.Join(repo, "x")); err != nil {
		t.Fatal(err)
	}
	f.discard(t, nil, "job:repo/x")
	v := f.evaluate(t)
	wantKeptNaming(t, v, "job:repo/x")
	if len(v.Discard.Deleted) != 0 {
		t.Fatalf("released the deletions %q", v.Discard.Deleted)
	}
}

// A repository in the job directory is where "job:" does point, so a discard
// still covers its files, untracked, modified and whole directories.
func TestDiscardCoversARepositoryInTheJobDirectory(t *testing.T) {
	f := newDiscardFixture(t)
	repo := filepath.Join(f.jobDir, "repo")
	writeFile(t, filepath.Join(repo, "x"), "x\n")
	writeFile(t, filepath.Join(repo, "out", "y"), "y\n")
	gitRun(t, repo, "init", "-q")
	wantKeptNaming(t, f.evaluate(t), "job:repo/x")
	f.discard(t, nil, "job:repo/x", "job:repo/out")
	wantReleased(t, f.evaluate(t), "job:repo/out/y", "job:repo/x")
}

// A caller that discards files by name in the instance (Unit.Discarded)
// names them relative to it, and has no way to name one called "job:x".
func TestUnitDiscardedNeverCoversAnInstancePathNamedLikeAJobPath(t *testing.T) {
	f := newDiscardFixture(t)
	writeFile(t, filepath.Join(f.instance, "job:x"), "the instance's own file\n")
	writeFile(t, filepath.Join(f.instance, "draft.md"), "a draft\n")
	writeFile(t, filepath.Join(f.jobDir, "x"), "the job directory's file\n")
	u := f.unit()
	u.Discarded = []string{"job:x", "draft.md"}
	// Job scratch is disposable here, so only the instance's file can be the
	// one the keeps name.
	p := f.policy(t)
	p.JobScratchUnique = false
	v := Evaluate(context.Background(), u, p)
	wantKeptNaming(t, v, "job:x")
	wantClass(t, v, "draft.md", ClassDisposable, "")
	if slices.Contains(keptPaths(v), "draft.md") {
		t.Fatalf("the keeps name draft.md: %+v", v.Checks)
	}
}

// The worktree step asks only about worktrees in the instance, so one whose
// path reads like a job path is never covered by what the discard released
// in the job directory.
func TestUndiscardedNeverCoversAWorktreeNamedLikeAJobPath(t *testing.T) {
	inst := t.TempDir()
	writeFile(t, filepath.Join(inst, "job:w", "a.txt"), "a\n")
	writeFile(t, filepath.Join(inst, "job:w", "out", "x"), "x\n")
	d := DiscardRelease{Record: &DiscardRecord{}, Files: []string{"job:w/a.txt", "job:w/out/x"},
		Deleted: []string{"job:w/gone.txt"}, dirs: []string{"job:w/out"}}
	status := []string{"untracked a.txt", "untracked out/", "changed gone.txt"}
	if got := d.undiscarded(inst, "job:w", status); !reflect.DeepEqual(got, status) {
		t.Fatalf("left %q, want every entry of %q", got, status)
	}
}
