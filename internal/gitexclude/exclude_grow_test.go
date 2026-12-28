package gitexclude

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/filelock"
)

// repoWithWorktree makes a repository and a linked worktree of it.
func repoWithWorktree(t *testing.T) (repo, worktree string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	root := t.TempDir()
	repo, worktree = filepath.Join(root, "repo"), filepath.Join(root, "worktree")
	runGit(t, root, "init", repo)
	runGit(t, repo, "commit", "--allow-empty", "-m", "init")
	runGit(t, repo, "worktree", "add", "-b", "side", worktree)
	return repo, worktree
}

func readExclude(t *testing.T, repo string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repo, ".git", "info", "exclude"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

// A later call that doesn't name an earlier call's patterns keeps them,
// whichever tree it is made from, and leaves the user's own lines alone.
func TestEnsureRepoExclude_KeepsEarlierPatterns(t *testing.T) {
	repo, worktree := repoWithWorktree(t)
	path := filepath.Join(repo, ".git", "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("mine\n!kept\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	for _, call := range []struct {
		tree  string
		extra []string
	}{
		{repo, []string{"app.env", ".codex/"}},
		{repo, nil},
		{worktree, []string{"other.env"}},
		{worktree, nil},
	} {
		if err := EnsureRepoExclude(t.Context(), call.tree, call.extra...); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"mine", "!kept", "", niwaExcludeBegin, "*.local*", ".niwa/", "app.env", ".codex/", "other.env", niwaExcludeEnd, ""}
	if got := strings.Split(readExclude(t, repo), "\n"); !slices.Equal(got, want) {
		t.Errorf("exclude file = %q, want %q", got, want)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o640 {
		t.Errorf("the file's mode changed: %v %v", info.Mode(), err)
	}
	for _, dir := range []string{repo, worktree} {
		if err := os.WriteFile(filepath.Join(dir, "app.env"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if out := gitStatusPorcelain(t, dir); out != "" {
			t.Errorf("git status in %s = %q, want nothing", dir, out)
		}
	}
}

// Calls made at the same time, from the repository and from its worktree, each
// keep the others' patterns, and so does a call that names none. A reader sees
// a whole block at every moment, and no pattern goes once it was there.
func TestEnsureRepoExclude_AtTheSameTime(t *testing.T) {
	repo, worktree := repoWithWorktree(t)
	if err := EnsureRepoExclude(t.Context(), repo); err != nil {
		t.Fatal(err)
	}

	const callers, rounds = 4, 8
	stop, readerDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(readerDone)
		seen := map[string]bool{}
		for {
			select {
			case <-stop:
				return
			default:
			}
			data, err := os.ReadFile(filepath.Join(repo, ".git", "info", "exclude"))
			if err != nil {
				t.Errorf("reading the exclude file: %v", err)
				return
			}
			now := blockPatterns(data)
			for p := range seen {
				if !slices.Contains(now, p) {
					t.Errorf("%q was in the block and is gone: %q", p, data)
					return
				}
			}
			for _, p := range now {
				seen[p] = true
			}
		}
	}()

	var wg sync.WaitGroup
	for c := range callers {
		wg.Go(func() {
			tree := []string{repo, worktree}[c%2]
			for r := range rounds {
				if err := EnsureRepoExclude(t.Context(), tree, fmt.Sprintf("app-%d-%d.env", c, r)); err != nil {
					t.Error(err)
				}
				if err := EnsureRepoExclude(t.Context(), tree); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	close(stop)
	<-readerDone

	got := blockPatterns([]byte(readExclude(t, repo)))
	for c := range callers {
		for r := range rounds {
			if p := fmt.Sprintf("app-%d-%d.env", c, r); !slices.Contains(got, p) {
				t.Errorf("%s isn't in the block", p)
			}
		}
	}
	left, err := filepath.Glob(filepath.Join(repo, ".git", "info", ".exclude-*"))
	if err != nil || len(left) != 0 {
		t.Errorf("temporary files left: %q %v", left, err)
	}
}

// A repository whose block has everything needs no write, so one niwa can't
// write to keeps working. A pattern it can't record is an error that names the
// file.
func TestEnsureRepoExclude_ReadOnlyRepository(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes to read-only directories")
	}
	repo, worktree := repoWithWorktree(t)
	if err := EnsureRepoExclude(t.Context(), repo, "app.env"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(repo, ".git", "info", "exclude"), 0o444); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{filepath.Join(repo, ".git", "info"), filepath.Join(repo, ".git")} {
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	}
	before := readExclude(t, repo)
	for _, tree := range []string{repo, worktree} {
		if err := EnsureRepoExclude(t.Context(), tree, "app.env"); err != nil {
			t.Errorf("nothing was missing, and still: %v", err)
		}
		err := EnsureRepoExclude(t.Context(), tree, "new.env")
		if err == nil || !strings.Contains(err.Error(), filepath.Join("info", "exclude")) {
			t.Errorf("error = %v, want one that names the exclude file", err)
		}
	}
	if after := readExclude(t, repo); after != before {
		t.Errorf("the exclude file changed from %q to %q", before, after)
	}
}

// An exclude file its owner made read-only isn't replaced.
func TestEnsureRepoExclude_ReadOnlyFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a read-only file doesn't stop root")
	}
	repo, _ := repoWithWorktree(t)
	if err := EnsureRepoExclude(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(repo, ".git", "info", "exclude"), 0o444); err != nil {
		t.Fatal(err)
	}
	before := readExclude(t, repo)
	if err := EnsureRepoExclude(t.Context(), repo, "new.env"); err == nil {
		t.Error("no error for a file niwa may not write")
	}
	if after := readExclude(t, repo); after != before {
		t.Errorf("the exclude file changed from %q to %q", before, after)
	}
}

// An exclude file that is a link stays one, and the file it leads to gets the
// block.
func TestEnsureRepoExclude_FollowsALink(t *testing.T) {
	repo, _ := repoWithWorktree(t)
	real := filepath.Join(t.TempDir(), "shared-exclude")
	if err := os.WriteFile(real, []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(repo, ".git", "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Symlink(real, path); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	if err := EnsureRepoExclude(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the exclude file is no link any more: %v %v", info, err)
	}
	data, err := os.ReadFile(real)
	if err != nil || !strings.HasPrefix(string(data), "mine\n") || !strings.Contains(string(data), "*.local*") {
		t.Errorf("the file the link leads to = %q %v", data, err)
	}
}

// So does one that leads to a file that isn't there yet, and the file is made.
func TestEnsureRepoExclude_FollowsALinkToNothing(t *testing.T) {
	repo, _ := repoWithWorktree(t)
	real := filepath.Join(t.TempDir(), "shared-exclude")
	path := filepath.Join(repo, ".git", "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Symlink(real, path); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	if err := EnsureRepoExclude(t.Context(), repo, "app.env"); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the exclude file is no link any more: %v %v", info, err)
	}
	if data, err := os.ReadFile(real); err != nil || !slices.Contains(blockPatterns(data), "app.env") {
		t.Errorf("the file the link leads to = %q %v", data, err)
	}
}

// Where no lock can be taken, the patterns are recorded without one.
func TestEnsureRepoExclude_WithoutALock(t *testing.T) {
	for name, block := range map[string]func(dir string) error{
		"a file in the way":          func(dir string) error { return os.WriteFile(dir, nil, 0o600) },
		"a folder with other rights": func(dir string) error { return errors.Join(os.Mkdir(dir, 0o755), os.Chmod(dir, 0o755)) },
	} {
		t.Run(name, func(t *testing.T) {
			repo, _ := repoWithWorktree(t)
			if err := block(filepath.Join(repo, ".git", "niwa")); err != nil {
				t.Fatal(err)
			}
			if err := EnsureRepoExclude(t.Context(), repo, "app.env"); err != nil {
				t.Fatal(err)
			}
			if got := blockPatterns([]byte(readExclude(t, repo))); !slices.Contains(got, "app.env") {
				t.Errorf("block = %q, want app.env in it", got)
			}
		})
	}
}

// Comments and names somebody put into the block stay, once each, however
// often niwa adds to it. Blank lines in it go with the first write.
func TestEnsureRepoExclude_LinesInsideTheBlock(t *testing.T) {
	repo, _ := repoWithWorktree(t)
	path := filepath.Join(repo, ".git", "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	old := strings.Join([]string{"mine", "", niwaExcludeBegin, "*.local*", "", "# why", "own.env", "", ".niwa/", niwaExcludeEnd, "", "after", ""}, "\n")
	if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		for _, extra := range []string{"app.env", "own.env"} {
			if err := EnsureRepoExclude(t.Context(), repo, extra); err != nil {
				t.Fatal(err)
			}
		}
	}
	want := []string{"mine", "", niwaExcludeBegin, "*.local*", ".niwa/", "# why", "own.env", "app.env", niwaExcludeEnd, "", "after", ""}
	if got := strings.Split(readExclude(t, repo), "\n"); !slices.Equal(got, want) {
		t.Errorf("exclude file = %q, want %q", got, want)
	}
}

// A file niwa may write to, in a folder it may not, is written in place.
func TestEnsureRepoExclude_WritableFileInAReadOnlyFolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes to read-only directories")
	}
	repo, _ := repoWithWorktree(t)
	if err := EnsureRepoExclude(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	info := filepath.Join(repo, ".git", "info")
	if err := os.Chmod(info, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(info, 0o755) })
	if err := EnsureRepoExclude(t.Context(), repo, "app.env"); err != nil {
		t.Fatal(err)
	}
	if got := blockPatterns([]byte(readExclude(t, repo))); !slices.Contains(got, "app.env") {
		t.Errorf("block = %q, want app.env in it", got)
	}
}

// A caller that gives up ends the wait for the lock, and the file stays as it
// is.
func TestEnsureRepoExclude_CallerGivesUp(t *testing.T) {
	repo, _ := repoWithWorktree(t)
	before := readExclude(t, repo)
	unlock, err := filelock.TryFileLock(filepath.Join(repo, ".git", "niwa", "exclude.lock"), "other")
	if errors.Is(err, filelock.ErrLockUnsupported) {
		t.Skip("no locks here")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := EnsureRepoExclude(ctx, repo, "app.env"); !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want the caller's own", err)
	}
	if after := readExclude(t, repo); after != before {
		t.Errorf("the exclude file changed from %q to %q", before, after)
	}
}

// A lock another run doesn't let go of ends the wait with an error, and the
// file stays as it is.
func TestEnsureRepoExclude_LockStaysHeld(t *testing.T) {
	repo, _ := repoWithWorktree(t)
	before := readExclude(t, repo)
	unlock, err := filelock.TryFileLock(filepath.Join(repo, ".git", "niwa", "exclude.lock"), "other")
	if errors.Is(err, filelock.ErrLockUnsupported) {
		t.Skip("no locks here")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	old := lockTimeout
	lockTimeout = 100 * time.Millisecond
	defer func() { lockTimeout = old }()
	if err := EnsureRepoExclude(t.Context(), repo, "app.env"); !errors.Is(err, filelock.ErrLockHeld) {
		t.Errorf("error = %v, want that the lock is held", err)
	}
	if after := readExclude(t, repo); after != before {
		t.Errorf("the exclude file changed from %q to %q", before, after)
	}
}

// Pattern gives git a pattern for the very file, however its path is written,
// and the pattern is still there after later calls.
func TestPatternMatchesTheFile(t *testing.T) {
	// The machine's own ignore rules must not hide a file here. With
	// XDG_CONFIG_HOME empty, git reads $HOME/.config/git/ignore.
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", t.TempDir())
	names := []string{
		"app.env", "./dot.env", "config//double.env", "a/../up.env", "[id].env", "star*.env", "what?.env",
		"#hash.env", "!bang.env", "trailing.env ", "trailing.tab\t", " leading.env", "back\\slash.env", "in side.env", "line\nbreak.env", "return\r",
	}
	repo, worktree := repoWithWorktree(t)
	for _, name := range names {
		if err := EnsureRepoExclude(t.Context(), repo, Pattern(name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := EnsureRepoExclude(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{repo, worktree} {
		for _, name := range names {
			path := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if out := gitStatusPorcelain(t, dir); out != "" {
			t.Errorf("git status in %s shows:\n%s", dir, out)
		}
	}
	// A name with special characters takes in no other file.
	if err := os.WriteFile(filepath.Join(repo, "i.env"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := gitStatusPorcelain(t, repo); !strings.Contains(out, "i.env") {
		t.Errorf("git status = %q, want i.env in it", out)
	}
	for _, name := range []string{"sub/app.env", "my app.env", "a*.env", "a?.env"} {
		if got := Pattern(name); got != name {
			t.Errorf("Pattern(%q) = %q, want it unchanged", name, got)
		}
	}
}

// A file written in place ends up with the new content alone, and at no moment
// does a reader find less than the part both contents share.
func TestOverwriteNeverEmptiesTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "exclude")
	short := []byte("one\ntwo\n")
	long := append(slices.Clone(short), "three\nfour\n"...)
	if err := overwrite(path, short, 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var reader sync.WaitGroup
	reader.Add(1)
	go func() {
		defer reader.Done()
		for {
			select {
			case <-done:
				return
			default:
			}
			if got, err := os.ReadFile(path); err != nil || !strings.HasPrefix(string(got), string(short)) {
				t.Errorf("a reader found %q, %v", got, err)
				return
			}
		}
	}()
	for i := range 2000 {
		want := long
		if i%2 == 1 {
			want = short
		}
		if err := overwrite(path, want, 0o644); err != nil {
			t.Error(err)
			break
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != string(want) {
			t.Errorf("content = %q, %v, want %q", got, err, want)
			break
		}
	}
	close(done)
	reader.Wait()
}
