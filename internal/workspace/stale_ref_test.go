package workspace

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/mirror"
)

// staleRefFixture is a workspace whose two instances, "used" and "never",
// each have a clone of app borrowing from one host mirror. Both clones have
// refs/remotes/origin/topic, whose commit only the mirror held. The clone in
// "used" also has a local branch keep with one unpushed commit on it.
type staleRefFixture struct {
	sb          borrowSandbox
	c           borrowCreate
	never       string // the root of the second instance
	topic, own  string // topic's commit, and the unpushed commit on keep
	remote, src string // the bare remote, and a work clone that pushes to it
}

func newStaleRefFixture(t *testing.T) *staleRefFixture {
	t.Helper()
	f := &staleRefFixture{sb: newBorrowSandbox(t)}
	f.remote = f.sb.remotes["app"]
	f.c = f.sb.create(t, "")
	if f.c.err != nil {
		t.Fatalf("Create: %v", f.c.err)
	}
	never, err := f.sb.applier(f.c.home).Create(context.Background(), f.c.cfg, f.configDir(), f.c.workspaceRoot, "never")
	if err != nil {
		t.Fatalf("creating the second instance: %v", err)
	}
	f.never = never

	f.src = filepath.Join(t.TempDir(), "src")
	mirrorGit(t, filepath.Dir(f.src), "clone", "--quiet", "file://"+f.remote, f.src)
	mirrorGit(t, f.src, "checkout", "--quiet", "-b", "topic")
	f.topic = f.push(t, "topic")

	if stderr, err := f.apply(t); err != nil {
		t.Fatalf("the apply that brings topic in: %v\n%s", err, stderr)
	}
	for _, clone := range f.clones() {
		if got := gitLine(t, clone, "rev-parse", "refs/remotes/origin/topic"); got != f.topic {
			t.Fatalf("origin/topic in %s = %s, want %s", clone, got, f.topic)
		}
		mirrorGit(t, clone, "repack", "-a", "-d", "-l", "-q")
	}
	used := f.used()
	mirrorGit(t, used, "branch", "--no-track", "keep", f.topic)
	mirrorGit(t, used, "worktree", "add", "--quiet", filepath.Join(filepath.Dir(f.src), "wt"), "keep")
	mirrorGit(t, filepath.Join(filepath.Dir(f.src), "wt"), "commit", "--quiet", "--allow-empty", "-m", "unpushed")
	f.own = gitLine(t, used, "rev-parse", "refs/heads/keep")
	mirrorGit(t, used, "worktree", "remove", filepath.Join(filepath.Dir(f.src), "wt"))
	return f
}

func (f *staleRefFixture) configDir() string { return filepath.Join(f.c.workspaceRoot, ".niwa") }

func (f *staleRefFixture) used() string { return filepath.Join(f.c.instanceRoot, "tools", "app") }

func (f *staleRefFixture) clones() []string {
	return []string{f.used(), filepath.Join(f.never, "tools", "app")}
}

// push commits a file named after branch in the work clone, pushes it there
// and returns the commit.
func (f *staleRefFixture) push(t *testing.T, branch string) string {
	t.Helper()
	path := filepath.Join(f.src, branch+".txt")
	old, _ := os.ReadFile(path)
	if err := os.WriteFile(path, append(old, "more\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	mirrorGit(t, f.src, "add", ".")
	mirrorGit(t, f.src, "commit", "--quiet", "-m", "on "+branch)
	mirrorGit(t, f.src, "push", "--quiet", "origin", "HEAD:refs/heads/"+branch)
	return gitLine(t, f.src, "rev-parse", "HEAD")
}

// dropTopic deletes topic from the remote and prunes its commit.
func (f *staleRefFixture) dropTopic(t *testing.T) {
	t.Helper()
	mirrorGit(t, f.remote, "update-ref", "-d", "refs/heads/topic")
	mirrorGit(t, f.remote, "reflog", "expire", "--expire=now", "--all")
	mirrorGit(t, f.remote, "gc", "--quiet", "--prune=now")
}

// loseMirror deletes app's mirror and every store it had.
func (f *staleRefFixture) loseMirror(t *testing.T) {
	t.Helper()
	stable := mirror.StablePath(f.c.home, f.c.workspaceRoot, "app")
	stores, err := filepath.Glob(filepath.Join(filepath.Dir(stable), ".store", "app-*"))
	if err != nil || len(stores) == 0 {
		t.Fatalf("app's stores = %v (%v), want at least one", stores, err)
	}
	for _, p := range append(stores, stable) {
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
	}
}

// advanceMain pushes one commit to main and returns it.
func (f *staleRefFixture) advanceMain(t *testing.T) string {
	t.Helper()
	mirrorGit(t, f.src, "checkout", "--quiet", "main")
	return f.push(t, "main")
}

// apply applies both instances with one Applier, as niwa apply --cascade
// does, and returns what it printed.
func (f *staleRefFixture) apply(t *testing.T) (string, error) {
	t.Helper()
	var out bytes.Buffer
	a := f.sb.applier(f.c.home)
	a.Reporter = NewReporterWithTTY(&out, false)
	for _, inst := range []string{f.c.instanceRoot, f.never} {
		if err := a.Apply(context.Background(), f.c.cfg, f.configDir(), inst); err != nil {
			return out.String(), err
		}
	}
	return out.String(), nil
}

// gitLine is gitOut's output without the newline ending it.
func gitLine(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return strings.TrimSpace(gitOut(t, dir, args...))
}

// hasRef reports whether the clone has ref, readable or not.
func hasRef(clone, ref string) bool {
	cmd := exec.Command("git", "for-each-ref", "--format=%(refname)", ref)
	cmd.Dir = clone
	out, err := cmd.Output()
	return err == nil && strings.TrimSpace(string(out)) == ref
}

// A remote-tracking ref whose commit is gone from the remote and from the
// mirror doesn't stop the rest of the repo from being fetched, in the clone
// that used the branch and in the one that never did. The local branch on the
// lost commit, and the unpushed commit on it, stay as they were.
func TestApply_AStaleTrackingRefDoesNotStopTheFetch(t *testing.T) {
	f := newStaleRefFixture(t)
	f.dropTopic(t)
	f.loseMirror(t)
	main := f.advanceMain(t)

	stderr, err := f.apply(t)
	if err != nil {
		t.Fatalf("Apply: %v\n%s", err, stderr)
	}
	for _, clone := range f.clones() {
		if got := gitLine(t, clone, "rev-parse", "refs/remotes/origin/main"); got != main {
			t.Errorf("origin/main in %s = %s, want the new commit %s\n%s", clone, got, main, stderr)
		}
		if hasRef(clone, "refs/remotes/origin/topic") {
			t.Errorf("%s still has refs/remotes/origin/topic", clone)
		}
	}
	if got := gitLine(t, f.used(), "rev-parse", "refs/heads/keep"); got != f.own {
		t.Errorf("keep = %s, want it left at %s", got, f.own)
	}
	if got := gitLine(t, f.used(), "cat-file", "-t", f.own); got != "commit" {
		t.Errorf("the unpushed commit reads as %q, want a commit", got)
	}
}
