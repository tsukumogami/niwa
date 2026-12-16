package removal

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// userIgnoreFixture is a repository with two untracked files and an Env
// whose home is a fresh directory.
func userIgnoreFixture(t *testing.T) (e *Env, repo, home string) {
	t.Helper()
	root := t.TempDir()
	repo = filepath.Join(root, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "init", "-q")
	writeFile(t, filepath.Join(repo, "notes.local"), "x\n")
	writeFile(t, filepath.Join(repo, "seen.txt"), "y\n")
	home = t.TempDir()
	e = NewEnv(root, home, os.Getenv("PATH"))
	t.Cleanup(e.Close)
	return e, repo, home
}

var userIgnoreFiles = []string{"notes.local", "seen.txt"}

func TestHiddenByUserIgnore_DefaultIgnoreFile(t *testing.T) {
	e, repo, home := userIgnoreFixture(t)
	writeFile(t, filepath.Join(home, ".config", "git", "ignore"), "notes.local\n")
	got, err := e.HiddenByUserIgnore(context.Background(), repo, userIgnoreFiles, "")
	if err != nil || !reflect.DeepEqual(got, []string{"notes.local"}) {
		t.Fatalf("hidden = %q, %v; want notes.local", got, err)
	}
}

func TestHiddenByUserIgnore_XDGConfigHome(t *testing.T) {
	e, repo, home := userIgnoreFixture(t)
	writeFile(t, filepath.Join(home, ".config", "git", "ignore"), "seen.txt\n")
	xdg := t.TempDir()
	writeFile(t, filepath.Join(xdg, "git", "ignore"), "notes.local\n")
	got, err := e.HiddenByUserIgnore(context.Background(), repo, userIgnoreFiles, xdg)
	if err != nil || !reflect.DeepEqual(got, []string{"notes.local"}) {
		t.Fatalf("hidden = %q, %v; want only the XDG file's notes.local", got, err)
	}
}

func TestHiddenByUserIgnore_GitconfigNamesTheFile(t *testing.T) {
	e, repo, home := userIgnoreFixture(t)
	writeFile(t, filepath.Join(home, ".config", "git", "ignore"), "seen.txt\n")
	mine := filepath.Join(home, "my-ignores")
	writeFile(t, mine, "notes.local\n")
	writeFile(t, filepath.Join(home, ".gitconfig"), "[core]\n\texcludesFile = "+mine+"\n")
	got, err := e.HiddenByUserIgnore(context.Background(), repo, userIgnoreFiles, "")
	if err != nil || !reflect.DeepEqual(got, []string{"notes.local"}) {
		t.Fatalf("hidden = %q, %v; want notes.local from the named file", got, err)
	}
}

func TestHiddenByUserIgnore_NoIgnoreFileHidesNothing(t *testing.T) {
	e, repo, _ := userIgnoreFixture(t)
	got, err := e.HiddenByUserIgnore(context.Background(), repo, userIgnoreFiles, "")
	if err != nil || len(got) != 0 {
		t.Fatalf("hidden = %q, %v; want none", got, err)
	}
}

func TestHiddenByUserIgnore_NoneMatchedHidesNothing(t *testing.T) {
	e, repo, home := userIgnoreFixture(t)
	writeFile(t, filepath.Join(home, ".config", "git", "ignore"), "other\n")
	got, err := e.HiddenByUserIgnore(context.Background(), repo, userIgnoreFiles, "")
	if err != nil || len(got) != 0 {
		t.Fatalf("hidden = %q, %v; want none", got, err)
	}
}

// A repository that names its own excludes file has its status read with
// it, so what it counts is nothing the person's status hides.
func TestHiddenByUserIgnore_RepositoryExcludesFileAsksNothing(t *testing.T) {
	e, repo, home := userIgnoreFixture(t)
	writeFile(t, filepath.Join(home, ".config", "git", "ignore"), "notes.local\n")
	gitRun(t, repo, "config", "core.excludesFile", filepath.Join(repo, "no-such-file"))
	got, err := e.HiddenByUserIgnore(context.Background(), repo, userIgnoreFiles, "")
	if err != nil || len(got) != 0 {
		t.Fatalf("hidden = %q, %v; want none", got, err)
	}
}

func TestHiddenByUserIgnore_RelativeTreeIsRefused(t *testing.T) {
	e, _, _ := userIgnoreFixture(t)
	if _, err := e.HiddenByUserIgnore(context.Background(), "repo", userIgnoreFiles, ""); err == nil {
		t.Fatal("a relative tree was accepted")
	}
}
