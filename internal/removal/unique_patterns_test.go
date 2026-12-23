package removal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ignoreInClone adds a pattern to the clone's local exclude file so a path is
// git-ignored without touching a tracked file.
func ignoreInClone(t *testing.T, f fixture, pattern string) {
	t.Helper()
	exclude := filepath.Join(f.clone, ".git", "info", "exclude")
	prev, _ := os.ReadFile(exclude)
	writeFile(t, exclude, string(prev)+pattern+"\n")
}

func TestUniquePatternHoldsAGitIgnoredFileTheDefaultWouldRemove(t *testing.T) {
	f := checkedOut(t)
	ignoreInClone(t, f, "notes/")
	writeFile(t, filepath.Join(f.clone, "notes", "plan.md"), "plan\n")

	p := f.policy(t)
	if v := Evaluate(context.Background(), f.unit(), p); v.Kind != Reap {
		t.Fatalf("default verdict %s %+v; want reap", v.Kind, v.Checks)
	}

	p.Unique = []string{"notes/**"}
	v := Evaluate(context.Background(), f.unit(), p)
	first, _ := v.First()
	if v.Kind != Keep || first.Name != CheckRepository || !strings.Contains(first.Evidence, "notes/") {
		t.Fatalf("verdict %s %+v; want the repository check naming notes/", v.Kind, v.Checks)
	}
	wantClass(t, v, "tools/app/notes/", ClassUnique, "")
}

func TestUniquePatternBeatsEveryDisposableReading(t *testing.T) {
	f := classFixture(t)
	p := classPolicy(t, f)
	p.Disposable = []string{"*.env"}
	p.Unique = []string{".env", "pkg/__pycache__/", "target/", "dist/", ".DS_Store"}
	v := Evaluate(context.Background(), f.unit(), p)
	if v.Kind != Keep {
		t.Fatalf("verdict %s %+v; want keep", v.Kind, v.Checks)
	}
	// Git-ignored default and a workspace disposable pattern.
	wantClass(t, v, "tools/app/.env", ClassUnique, "")
	// A shipped pattern, a cache-tagged build tree, a declared build tree.
	wantClass(t, v, "tools/app/pkg/__pycache__/m.pyc", ClassUnique, "")
	wantClass(t, v, "tools/app/target/", ClassUnique, "")
	wantClass(t, v, "tools/app/dist/bundle.js", ClassUnique, "")
	// Outside the repositories, a shipped pattern.
	wantClass(t, v, ".DS_Store", ClassUnique, "")
}

func TestUniquePatternBeatsAMatchingDisposablePattern(t *testing.T) {
	f := checkedOut(t)
	writeFile(t, filepath.Join(f.clone, "scratch", "a.tmp"), "x\n")
	writeFile(t, filepath.Join(f.instance, "out", "b.log"), "x\n")
	p := f.policy(t)
	p.Disposable = []string{"*.tmp", "*.log"}
	if v := Evaluate(context.Background(), f.unit(), p); v.Kind != Reap {
		t.Fatalf("disposable only: %s %+v; want reap", v.Kind, v.Checks)
	}
	p.Unique = []string{"scratch/a.tmp", "out/*.log"}
	v := Evaluate(context.Background(), f.unit(), p)
	if v.Kind != Keep {
		t.Fatalf("with unique: %s %+v; want keep", v.Kind, v.Checks)
	}
	wantClass(t, v, "tools/app/scratch/a.tmp", ClassUnique, "")
	wantClass(t, v, "out/b.log", ClassUnique, "")
}

func TestUniquePatternKeepsALooseFileOutsideTheRepositories(t *testing.T) {
	f := checkedOut(t)
	writeFile(t, filepath.Join(f.instance, "docs", "plan.md"), "plan\n")
	p := f.policy(t)
	p.Unique = []string{"docs/**"}
	v := Evaluate(context.Background(), f.unit(), p)
	first, _ := v.First()
	if v.Kind != Keep || first.Name != CheckOutside || len(first.Paths) == 0 || !strings.HasPrefix(first.Paths[0], "docs") {
		t.Fatalf("verdict %s %+v; want the outside check naming docs", v.Kind, v.Checks)
	}
}

func TestUniquePatternStillAppliesWithTheConfigurationUnreadable(t *testing.T) {
	f := checkedOut(t)
	ignoreInClone(t, f, "notes/")
	writeFile(t, filepath.Join(f.clone, "notes", "plan.md"), "plan\n")
	p := f.policy(t)
	p.Unique = []string{"notes/**"}
	p.ConfigError = os.ErrInvalid
	v := Evaluate(context.Background(), f.unit(), p)
	if v.Kind != Keep {
		t.Fatalf("verdict %s; want keep", v.Kind)
	}
}

func TestUniquePatternKeepsAJobDirectoryFile(t *testing.T) {
	f := checkedOut(t)
	job := filepath.Join(t.TempDir(), "job")
	writeFile(t, filepath.Join(job, "keep", "a.txt"), "x")
	u := f.unit()
	u.JobDir = job
	p := f.policy(t)
	p.Unique = []string{"keep/"}
	v := Evaluate(context.Background(), u, p)
	if v.Kind != Keep {
		t.Fatalf("verdict %s %+v; want keep", v.Kind, v.Checks)
	}
	wantClass(t, v, "job:keep/", ClassUnique, "")
}
