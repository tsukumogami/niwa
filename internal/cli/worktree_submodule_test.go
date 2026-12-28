package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// submoduleWorktree is a worktree the hook made for a subagent whose session has
// ended, in a workspace whose repository has a submodule at sub. The submodule
// isn't checked out in it, and the worktree is as the hook left it.
type submoduleWorktree struct {
	*verdictFixture
	st worktree.SessionLifecycleState
}

const submoduleAgentID = "a2130"

func newSubmoduleWorktree(t *testing.T) *submoduleWorktree {
	t.Helper()
	f := newVerdictFixture(t, "")
	remote := submoduleRemote(t, f, "sub")
	passGit(t, f.repoPath, "-c", "protocol.file.allow=always", "submodule", "add", "-q", "file://"+remote, "sub")
	passGit(t, f.repoPath, "commit", "-q", "-m", "add sub")
	passGit(t, f.repoPath, "push", "-q", "origin", "main")
	st := createAgentWorktree(t, f.createFlowFixture, submoduleAgentID, idleTranscript(t, 48*time.Hour))
	backdate(t, f.createFlowFixture, st, 48*time.Hour)
	return &submoduleWorktree{f, f.record(t, st)}
}

// submoduleRemote makes a bare repository that holds one commit, and names it in
// the workspace's configuration, so that it can show what is pushed.
func submoduleRemote(t *testing.T, f *verdictFixture, name string) string {
	t.Helper()
	remote := filepath.Join(canonicalTempDir(t), name+".git")
	passGit(t, f.repoPath, "init", "-q", "--bare", "-b", "main", remote)
	src := filepath.Join(canonicalTempDir(t), name)
	passGit(t, f.repoPath, "init", "-q", "-b", "main", src)
	passGit(t, src, "commit", "-q", "--allow-empty", "-m", "init "+name)
	passGit(t, src, "push", "-q", "file://"+remote, "main")
	declareRepoURL(t, f.ws, name, "file://"+remote)
	return remote
}

// reap runs niwa reap at the workspace root. The instance isn't a session's, so
// only the pass over its worktrees has something to judge.
func (w *submoduleWorktree) reap(t *testing.T) string {
	t.Helper()
	mapping := filepath.Join(workspace.SessionsDir(w.ws), verdictMappingID+".json")
	if err := os.Remove(mapping); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	installListingFake(t, &listingFake{})
	t.Chdir(w.ws)
	var out, errOut bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	if err := runReap(cmd, nil); err != nil {
		t.Fatalf("niwa reap: %v\n%s", err, errOut.String())
	}
	return errOut.String()
}

// submoduleRoutes are the ways an unforced removal takes one worktree.
var submoduleRoutes = []struct {
	name string
	run  func(t *testing.T, w *submoduleWorktree) string
}{
	{"reap", func(t *testing.T, w *submoduleWorktree) string { return w.reap(t) }},
	{"subagent stop", func(t *testing.T, w *submoduleWorktree) string {
		return subagentStop(t, w.createFlowFixture, submoduleAgentID, w.st.WorktreePath)
	}},
	{"destroy", func(t *testing.T, w *submoduleWorktree) string {
		_, stderr, _ := w.destroy(t, "worktree", w.st.SessionID)
		return stderr
	}},
}

func TestWorktreeSubmodule_AFileWhereItHasNoRepositoryKeeps(t *testing.T) {
	for _, r := range submoduleRoutes {
		t.Run(r.name, func(t *testing.T) {
			w := newSubmoduleWorktree(t)
			notes := filepath.Join(w.st.WorktreePath, "sub", "notes.txt")
			writeTestFile(t, notes, "notes\n")
			stderr := r.run(t, w)
			assertKept(t, w.createFlowFixture, w.st)
			if _, err := os.Stat(notes); err != nil {
				t.Errorf("the file is gone: %v", err)
			}
			if !strings.Contains(stderr, "where a submodule has no repository: sub/") {
				t.Errorf("stderr doesn't name the folder:\n%s", stderr)
			}
			if err := os.Remove(notes); err != nil {
				t.Fatal(err)
			}
			stderr = r.run(t, w)
			assertRemoved(t, w.createFlowFixture, w.st)
			if t.Failed() {
				t.Logf("stderr of the last run:\n%s", stderr)
			}
		})
	}
}

// goneWithCommit checks the submodule out in the worktree, commits in it, and
// deletes the worktree's folder. It returns the submodule's repository and the
// commit.
func (w *submoduleWorktree) goneWithCommit(t *testing.T) (store, commit string) {
	t.Helper()
	tree := w.st.WorktreePath
	passGit(t, tree, "-c", "protocol.file.allow=always", "submodule", "update", "-q", "--init")
	sub := filepath.Join(tree, "sub")
	passGit(t, sub, "commit", "-q", "--allow-empty", "-m", "unpushed")
	commit = strings.TrimSpace(passGitOut(t, sub, "rev-parse", "HEAD"))
	store = strings.TrimSpace(passGitOut(t, sub, "rev-parse", "--absolute-git-dir"))
	if err := os.RemoveAll(tree); err != nil {
		t.Fatal(err)
	}
	return store, commit
}

func TestWorktreeSubmodule_AGoneWorktreeKeepsAnUnpushedCommit(t *testing.T) {
	w := newSubmoduleWorktree(t)
	store, commit := w.goneWithCommit(t)
	_, stderr, err := w.destroy(t, "worktree", "--force", w.st.SessionID)
	if code := goneExitCode(err); code != 1 {
		t.Errorf("destroy --force = %v, want exit 1", err)
	}
	if got := w.record(t, w.st).Status; got != worktree.SessionStatusActive {
		t.Errorf("the record is %q, want active", got)
	}
	if _, err := os.Stat(store); err != nil {
		t.Fatalf("the submodule's repository and its unpushed commit are gone: %v\nstderr:\n%s", err, stderr)
	}
	for _, want := range []string{store, commit} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr doesn't name %s:\n%s", want, stderr)
		}
	}
}
