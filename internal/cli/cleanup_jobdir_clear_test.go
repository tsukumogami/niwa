package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removalpass"
)

// What cleanup does with the pipes, sockets and symbolic links a finished
// worker leaves in its job directory.

// clearFixture is a cleanup fixture whose job-directory vet is the real one,
// with a claude rm that vets again as the real one does and then deletes the
// job directory. keep makes that claude rm keep the entry and delete nothing;
// atRm runs right before it deletes.
type clearFixture struct {
	*cleanupFixture
	jobDir string
	tmp    string
	keep   bool
	atRm   func()
}

func newClearFixture(t *testing.T) *clearFixture {
	t.Helper()
	f := &clearFixture{cleanupFixture: newCleanupFixture(t)}
	f.seed(t, tgtAlpha)
	f.jobDir = filepath.Join(f.jobs, tgtAlpha.sessionID[:8])
	f.tmp = filepath.Join(f.jobDir, "tmp")
	mkdirAll(t, f.tmp)
	cleanupVetFunc = removalpass.VetBeforeRemoval
	removalpass.RemoveClaudeSessionFunc = func(ctx context.Context, id string) (string, error) {
		if err := removalpass.ClaudeCallsFrom(ctx).Vet(ctx, tgtAlpha.sessionID, id); err != nil {
			return "", err
		}
		f.rms = append(f.rms, id)
		if f.keep {
			return "", errors.New("the entry was kept")
		}
		if f.atRm != nil {
			f.atRm()
		}
		return "", os.RemoveAll(filepath.Join(f.jobs, id))
	}
	return f
}

func mkdirAll(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func mkfifo(t *testing.T, p string) {
	t.Helper()
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		t.Fatal(err)
	}
}

// mksocket leaves a socket no one listens on in dir. It binds by a relative
// name, since a socket's full path has a short limit.
func mksocket(t *testing.T, dir, name string) {
	t.Helper()
	t.Chdir(dir)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: name, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	l.SetUnlinkOnClose(false)
	l.Close()
}

// markedDir makes dir holding a marker file.
func markedDir(t *testing.T, dir string) string {
	t.Helper()
	mkdirAll(t, dir)
	writeTestFile(t, filepath.Join(dir, "marker"), "keep")
	return dir
}

// assertMarked fails unless dir's marker is as markedDir left it.
func assertMarked(t *testing.T, dir string) {
	t.Helper()
	if b, err := os.ReadFile(filepath.Join(dir, "marker")); err != nil || string(b) != "keep" {
		t.Errorf("what the link points to was touched: %q, %v", b, err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Errorf("what the link points to was changed: %v, %v", entries, err)
	}
}

func assertGone(t *testing.T, p string) {
	t.Helper()
	if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s is still there: %v", p, err)
	}
}

func assertLink(t *testing.T, p, target string) {
	t.Helper()
	if got, err := os.Readlink(p); err != nil || got != target {
		t.Errorf("the link %s reads %q, %v; want %q", p, got, err, target)
	}
}

// cleaned fails the test unless cleanup removed all three records.
func cleaned(t *testing.T, out string, err error) {
	t.Helper()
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
}

// Pipes, sockets and refused links under tmp/ don't stop cleanup: it unlinks
// them itself, with no flag, and claude rm then finds none. What a link
// points to is as it was when claude rm runs, and after.
func TestCleanupClearsPipesSocketsAndLinksUnderTmp(t *testing.T) {
	rows := []struct {
		name string
		// place makes the entries and returns their paths, with the
		// directory a link points to, if one does.
		place func(t *testing.T, f *clearFixture) (entries []string, target string)
	}{
		{"a link to a directory outside the instance", func(t *testing.T, f *clearFixture) ([]string, string) {
			target := markedDir(t, filepath.Join(canonicalTempDir(t), "elsewhere"))
			dir := filepath.Join(f.tmp, "nofix", ".codex", "skills")
			mkdirAll(t, dir)
			link := filepath.Join(dir, "koto-skills")
			symlink(t, target, link)
			return []string{link}, target
		}},
		{"a dangling link", func(t *testing.T, f *clearFixture) ([]string, string) {
			link := filepath.Join(f.tmp, "gone")
			symlink(t, "nothing-here", link)
			return []string{link}, ""
		}},
		{"a pipe", func(t *testing.T, f *clearFixture) ([]string, string) {
			p := filepath.Join(f.tmp, "pipe")
			mkfifo(t, p)
			return []string{p}, ""
		}},
		{"a socket", func(t *testing.T, f *clearFixture) ([]string, string) {
			mksocket(t, f.tmp, "s.sock")
			return []string{filepath.Join(f.tmp, "s.sock")}, ""
		}},
		{"a pipe in a read-only directory", func(t *testing.T, f *clearFixture) ([]string, string) {
			dir := filepath.Join(f.tmp, "ro")
			mkdirAll(t, dir)
			p := filepath.Join(dir, "pipe")
			mkfifo(t, p)
			if err := os.Chmod(dir, 0o500); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
			return []string{p}, ""
		}},
		// c passes the vet while b is there, since it ends at a file
		// inside. With b gone it dangles.
		{"a link that dangles once another is cleared", func(t *testing.T, f *clearFixture) ([]string, string) {
			real := markedDir(t, filepath.Join(f.tmp, "real"))
			b, c := filepath.Join(f.tmp, "b"), filepath.Join(f.tmp, "c")
			symlink(t, "real", b)
			symlink(t, "b/marker", c)
			return []string{b, c}, real
		}},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			f := newClearFixture(t)
			entries, target := r.place(t, f)
			f.atRm = func() {
				for _, p := range entries {
					assertGone(t, p)
				}
				if target != "" {
					assertMarked(t, target)
				}
			}
			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			cleaned(t, out, err)
			assertGone(t, f.jobDir)
			if target != "" && !strings.HasPrefix(target, f.jobDir) {
				assertMarked(t, target)
			}
		})
	}
}

// A link to a worktree in the instance. Cleanup moves that worktree aside for
// claude rm and removes it afterwards itself, so what it holds is read while
// claude rm runs, and again after a claude rm that kept the entry.
func TestCleanupClearsALinkToAWorktreeInTheInstance(t *testing.T) {
	f := newClearFixture(t)
	wt := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
	link := filepath.Join(f.tmp, "wt")
	symlink(t, wt, link)
	assertKept := func(dir string) {
		t.Helper()
		if b, err := os.ReadFile(filepath.Join(dir, "README")); err != nil || string(b) != "hi\n" {
			t.Errorf("the worktree the link points to was touched: %q, %v", b, err)
		}
	}

	f.keep = true
	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupIncomplete)
	assertLink(t, link, wt)
	assertKept(wt)

	f.keep = false
	f.atRm = func() {
		assertGone(t, link)
		assertKept(wt + ".cleanup-aside")
	}
	out, _, err = f.run(t, "--json", tgtAlpha.sessionID)
	cleaned(t, out, err)
	if len(f.rms) != 2 {
		t.Errorf("claude rm ran %d times, want 2", len(f.rms))
	}
}

// A link in a scratch clone: one the clone tracks, unchanged and pushed, is no
// work, so cleanup clears it with no flag. An untracked one is work, so
// cleanup refuses with the link still there, and --discard-unpushed lets it
// go. Neither touches what the link points to.
func TestCleanupClearsALinkInAScratchClone(t *testing.T) {
	for _, tracked := range []bool{true, false} {
		t.Run(fmt.Sprintf("tracked=%t", tracked), func(t *testing.T) {
			f := newClearFixture(t)
			clone := jobDirRepo(t, f.root, f.jobDir)
			target := markedDir(t, filepath.Join(canonicalTempDir(t), "elsewhere"))
			link := filepath.Join(clone, "skills")
			symlink(t, target, link)
			if tracked {
				passGit(t, clone, "add", "skills")
				passGit(t, clone, "commit", "-q", "-m", "link")
				passGit(t, clone, "push", "-q", "origin", "HEAD")
			}

			args := []string{"--json", tgtAlpha.sessionID}
			if !tracked {
				out, _, err := f.run(t, args...)
				assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupUnpushedWork)
				assertCleanupKeptAll(t, f.cleanupFixture, tgtAlpha)
				assertLink(t, link, target)
				args = append([]string{"--" + cleanupDiscardUnpushedFlag}, args...)
			}
			out, _, err := f.run(t, args...)
			cleaned(t, out, err)
			assertGone(t, f.jobDir)
			assertMarked(t, target)
		})
	}
}

// When claude rm keeps the entry, the links go back as they were, so a link a
// scratch clone tracks doesn't read as a deletion next time. A cleared pipe
// doesn't come back. Running cleanup again then finishes it.
func TestCleanupPutsLinksBackWhenTheEntryIsKept(t *testing.T) {
	f := newClearFixture(t)
	clone := jobDirRepo(t, f.root, f.jobDir)
	target := markedDir(t, filepath.Join(canonicalTempDir(t), "elsewhere"))
	link := filepath.Join(clone, "skills")
	symlink(t, target, link)
	passGit(t, clone, "add", "skills")
	passGit(t, clone, "commit", "-q", "-m", "link")
	passGit(t, clone, "push", "-q", "origin", "HEAD")
	pipe := filepath.Join(f.tmp, "pipe")
	mkfifo(t, pipe)

	f.keep = true
	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupIncomplete)
	assertLink(t, link, target)
	assertGone(t, pipe)
	assertMarked(t, target)
	if want := "put back a symbolic link " + link; !strings.Contains(doc.Detail, want) {
		t.Errorf("the refusal %q doesn't say %q", doc.Detail, want)
	}

	f.keep = false
	out, _, err = f.run(t, "--json", tgtAlpha.sessionID)
	cleaned(t, out, err)
	assertMarked(t, target)
}

// A clear that can't finish leaves the links as they were, and the refusal
// says what was cleared and what blocks. Here clearing tmp/b makes c, a link
// outside tmp that went through it, dangle, and cleanup doesn't remove that
// one. claude rm never runs.
func TestCleanupPutsLinksBackWhenTheClearStops(t *testing.T) {
	f := newClearFixture(t)
	real := markedDir(t, filepath.Join(f.tmp, "real"))
	b, c, pipe := filepath.Join(f.tmp, "b"), filepath.Join(f.jobDir, "c"), filepath.Join(f.tmp, "pipe")
	symlink(t, "real", b)
	symlink(t, "tmp/b/marker", c)
	mkfifo(t, pipe)

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupIncomplete)
	assertCleanupKeptAll(t, f.cleanupFixture, tgtAlpha)
	assertLink(t, b, "real")
	assertLink(t, c, "tmp/b/marker")
	assertGone(t, pipe)
	assertMarked(t, real)
	for _, want := range []string{
		"so it didn't run",
		"Run `rm " + c + "`, which removes only the link",
		"put back a symbolic link " + b,
		"niwa cleared a named pipe " + pipe + ", which it doesn't put back",
		"Nothing else was removed",
	} {
		if !strings.Contains(doc.Detail, want) {
			t.Errorf("the refusal doesn't say %q:\n%s", want, doc.Detail)
		}
	}
}

// tmp itself a link isn't the worker's scratch directory but whatever it
// points at: cleanup refuses, clears nothing on either side of it, and names
// an rm with no trailing slash, which removes only the link.
func TestCleanupRefusesATmpThatIsALink(t *testing.T) {
	f := newClearFixture(t)
	target := filepath.Join(canonicalTempDir(t), "elsewhere")
	mkdirAll(t, target)
	mkfifo(t, filepath.Join(target, "marker"))
	if err := os.Remove(f.tmp); err != nil {
		t.Fatal(err)
	}
	symlink(t, target, f.tmp)

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, retaskStateUnknown)
	assertCleanupKeptAll(t, f.cleanupFixture, tgtAlpha)
	assertLink(t, f.tmp, target)
	if _, err := os.Lstat(filepath.Join(target, "marker")); err != nil {
		t.Errorf("what the link points to was touched: %v", err)
	}
	if want := "`rm " + f.tmp + "`"; !strings.Contains(doc.Detail, want) {
		t.Errorf("the refusal %q doesn't name %q", doc.Detail, want)
	}
}

// One refusal lists every blocking entry, each with what clears it, and
// removes none of them, the ones cleanup could clear included.
func TestCleanupListsEveryJobDirectoryBlocker(t *testing.T) {
	f := newClearFixture(t)
	target := markedDir(t, filepath.Join(canonicalTempDir(t), "elsewhere"))
	outPipe := filepath.Join(f.jobDir, "a pipe")
	mkfifo(t, outPipe)
	outLink := filepath.Join(f.jobDir, "link")
	symlink(t, target, outLink)
	inPipe, inLink := filepath.Join(f.tmp, "pipe"), filepath.Join(f.tmp, "wt")
	mkfifo(t, inPipe)
	symlink(t, target, inLink)

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, retaskStateUnknown)
	assertCleanupKeptAll(t, f.cleanupFixture, tgtAlpha)
	for _, want := range []string{
		"4 entries block it",
		"a named pipe at " + outPipe + ": run `rm '" + outPipe + "'`",
		"a symbolic link at " + outLink,
		"run `rm " + outLink + "`",
		"a named pipe at " + inPipe,
		"a symbolic link at " + inLink,
		"leave it to `niwa cleanup " + tgtAlpha.sessionID[:8] + "`, which removes it itself",
	} {
		if !strings.Contains(doc.Detail, want) {
			t.Errorf("the refusal doesn't say %q:\n%s", want, doc.Detail)
		}
	}
	for _, p := range []string{outPipe, outLink, inPipe, inLink} {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("a refused cleanup removed %s: %v", p, err)
		}
	}
	assertMarked(t, target)
}

// A path that doesn't show as it is gets no command, and is shown by code
// point.
func TestCleanupPrintsNoCommandForAPathThatDoesntShow(t *testing.T) {
	f := newClearFixture(t)
	p := filepath.Join(f.jobDir, "pi\u200dpe")
	mkfifo(t, p)

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, retaskStateUnknown)
	if !strings.Contains(doc.Detail, filepath.Join(f.jobDir, "pi<U+200D>pe")) || strings.Contains(doc.Detail, "\u200d") {
		t.Errorf("the refusal doesn't show the path by code point: %q", doc.Detail)
	}
	if strings.Contains(doc.Detail, "`rm ") || !strings.Contains(doc.Detail, "no command is printed") {
		t.Errorf("the refusal names a command for a path that doesn't show: %q", doc.Detail)
	}
}

// Unpushed work beside a clearable entry still refuses, with the entry left
// where it is.
func TestCleanupClearsNothingWhenWorkBlocks(t *testing.T) {
	f := newClearFixture(t)
	clone := jobDirUnpushed(t, f.root, f.jobDir)
	pipe := filepath.Join(f.tmp, "pipe")
	mkfifo(t, pipe)

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupUnpushedWork)
	assertJobDirWorkKept(t, clone, err)
	if _, err := os.Lstat(pipe); err != nil {
		t.Errorf("a refused cleanup removed the pipe: %v", err)
	}
}

// The pipe is never opened: a reader waiting on it would be woken by an open
// for writing, and an open for reading would block cleanup.
func TestCleanupNeverOpensAPipe(t *testing.T) {
	f := newClearFixture(t)
	mkfifo(t, filepath.Join(f.tmp, "pipe"))
	done := make(chan error, 1)
	go func() {
		_, _, err := f.run(t, "--json", tgtAlpha.sessionID)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("cleanup is stuck, as an open of the pipe would leave it")
	}
}
