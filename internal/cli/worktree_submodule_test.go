package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionhold"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// submoduleWorktree is a worktree the hook made for a subagent whose session has
// ended, in a workspace whose repository has a submodule at sub. The submodule
// isn't checked out in it, and the worktree is as the hook left it.
type submoduleWorktree struct {
	*verdictFixture
	st      worktree.SessionLifecycleState
	remotes map[string]string
}

const submoduleAgentID = "a2130"

func newSubmoduleWorktree(t *testing.T) *submoduleWorktree {
	t.Helper()
	return newSubmodulesWorktree(t, "ws", "sub")
}

// newSubmodulesWorktree is newSubmoduleWorktree with a submodule at each of names,
// in a workspace whose folder's name starts with base. A name such as sub/inner is
// a submodule of the submodule named before it.
func newSubmodulesWorktree(t *testing.T, base string, names ...string) *submoduleWorktree {
	t.Helper()
	ws, err := os.MkdirTemp("", base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(ws) })
	f := newVerdictFixtureAt(t, ws, "")
	remotes := map[string]string{}
	for _, name := range names {
		remotes[name] = submoduleRemote(t, f, filepath.Base(name))
	}
	for _, name := range names {
		outer, inner, nested := strings.Cut(name, "/")
		if !nested {
			continue
		}
		clone := filepath.Join(canonicalTempDir(t), outer)
		passGit(t, f.repoPath, "clone", "-q", "file://"+remotes[outer], clone)
		addSubmodule(t, clone, remotes[name], inner)
	}
	for _, name := range names {
		if !strings.Contains(name, "/") {
			addSubmodule(t, f.repoPath, remotes[name], name)
		}
	}
	st := createAgentWorktree(t, f.createFlowFixture, submoduleAgentID, idleTranscript(t, 48*time.Hour))
	backdate(t, f.createFlowFixture, st, 48*time.Hour)
	return &submoduleWorktree{f, f.record(t, st), remotes}
}

// addSubmodule adds the submodule at name to the clone at repo, and pushes that.
func addSubmodule(t *testing.T, repo, remote, name string) {
	t.Helper()
	passGit(t, repo, "-c", "protocol.file.allow=always", "submodule", "add", "-q", "file://"+remote, name)
	passGit(t, repo, "commit", "-q", "-m", "add "+name)
	passGit(t, repo, "push", "-q", "origin", "main")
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
	makeSessionsDir(t, defaultJobsDir())
	t.Chdir(w.ws)
	var out, errOut bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	if err := runReap(cmd, nil); err != nil {
		t.Fatalf("niwa reap: %v\n%s", err, errOut.String())
	}
	// A worktree kept because its session may be open says nothing about submodules.
	if strings.Contains(errOut.String(), sessionhold.ReasonOpenElsewhere) {
		t.Fatalf("niwa reap never judged the worktree:\n%s", errOut.String())
	}
	return errOut.String()
}

// submoduleRoutes are four of the ways an unforced removal takes one worktree.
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
	{"destroy by path", func(t *testing.T, w *submoduleWorktree) string {
		_, stderr, _ := w.destroy(t, "worktree", "--by-path", w.st.WorktreePath)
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

// A record whose status is no word niwa knows is judged as an active one is.
func TestWorktreeSubmodule_AnUnknownStatusIsJudged(t *testing.T) {
	w := newSubmoduleWorktree(t)
	w.setStatus(t, "paused")
	notes := filepath.Join(w.st.WorktreePath, "sub", "notes.txt")
	writeTestFile(t, notes, "notes\n")
	_, stderr, err := w.destroy(t, "worktree", w.st.SessionID)
	if err == nil {
		t.Error("destroy went on")
	}
	if _, serr := os.Stat(notes); serr != nil {
		t.Errorf("the file is gone: %v\n%s", serr, stderr)
	}
}

// The same for a commit on no branch. Only the removal rule notices one, and it runs
// only for a record that isn't ended or abandoned.
func TestWorktreeSubmodule_AnUnknownStatusKeepsACommitOnNoBranch(t *testing.T) {
	for name, remove := range map[string]func(t *testing.T, w *submoduleWorktree) string{
		"hook": func(t *testing.T, w *submoduleWorktree) string { return w.hookRemove(t, w.st.WorktreePath) },
		"destroy": func(t *testing.T, w *submoduleWorktree) string {
			_, stderr, _ := w.destroy(t, "worktree", w.st.SessionID)
			return stderr
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newSubmoduleWorktree(t)
			passGit(t, w.st.WorktreePath, "checkout", "-q", "--detach")
			commitWork(t, w.st.WorktreePath, "work.txt")
			w.setStatus(t, "paused")
			stderr := remove(t, w)
			if _, err := os.Stat(filepath.Join(w.st.WorktreePath, "work.txt")); err != nil {
				t.Errorf("the worktree is gone: %v\n%s", err, stderr)
			}
		})
	}
}

// The hook at a subagent's end isn't here: git's status shows the missing folder,
// and that hook keeps a worktree for anything the status shows.
func TestWorktreeSubmodule_AWorktreeWithNoSubmoduleFolderIsRemoved(t *testing.T) {
	for _, r := range submoduleRoutes {
		if r.name == "subagent stop" {
			continue
		}
		t.Run(r.name, func(t *testing.T) {
			w := newSubmoduleWorktree(t)
			if err := os.Remove(filepath.Join(w.st.WorktreePath, "sub")); err != nil {
				t.Fatal(err)
			}
			stderr := r.run(t, w)
			assertRemoved(t, w.createFlowFixture, w.st)
			if t.Failed() {
				t.Logf("stderr:\n%s", stderr)
			}
		})
	}
}

// A file beside a .git that leads to no repository keeps the worktree: the search
// for repositories judges such a folder, not the check for files.
func TestWorktreeSubmodule_AFileBesideABrokenGitEntryKeeps(t *testing.T) {
	for _, c := range []struct {
		name, why string
		lay       func(t *testing.T, git string)
	}{
		{"an empty file", "sub/.git", func(t *testing.T, git string) { writeTestFile(t, git, "") }},
		{"a file to nowhere", "/nowhere", func(t *testing.T, git string) { writeTestFile(t, git, "gitdir: ../nowhere\n") }},
		{"an empty folder", "sub/.git", func(t *testing.T, git string) {
			if err := os.Mkdir(git, 0o755); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newSubmoduleWorktree(t)
			sub := filepath.Join(w.st.WorktreePath, "sub")
			writeTestFile(t, filepath.Join(sub, "notes.txt"), "notes\n")
			c.lay(t, filepath.Join(sub, ".git"))
			stderr := w.reap(t)
			assertKept(t, w.createFlowFixture, w.st)
			if _, err := os.Stat(filepath.Join(sub, "notes.txt")); err != nil {
				t.Errorf("the file is gone: %v\n%s", err, stderr)
			}
			if !strings.Contains(stderr, c.why) {
				t.Errorf("stderr doesn't name %s:\n%s", c.why, stderr)
			}
		})
	}
}

func (w *submoduleWorktree) setStatus(t *testing.T, status string) {
	t.Helper()
	st := w.record(t, w.st)
	st.Status = status
	if err := worktree.WriteSessionLifecycleState(w.sessionsDir, st); err != nil {
		t.Fatal(err)
	}
}

// checkOut checks the submodules out in the worktree, and returns the folder of
// the one at name.
func (w *submoduleWorktree) checkOut(t *testing.T, name string) string {
	t.Helper()
	passGit(t, w.st.WorktreePath, "-c", "protocol.file.allow=always", "submodule", "update", "-q", "--init", "--recursive")
	return filepath.Join(w.st.WorktreePath, filepath.FromSlash(name))
}

// commitWork commits one file in the checkout at dir. A commit that changes
// nothing holds no work, and the rule lets it go.
func commitWork(t *testing.T, dir, name string) string {
	t.Helper()
	writeTestFile(t, filepath.Join(dir, name), name+"\n")
	passGit(t, dir, "add", name)
	passGit(t, dir, "commit", "-q", "-m", "add "+name)
	return revParse(t, dir, "HEAD")
}

func revParse(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return strings.TrimSpace(passGitOut(t, dir, append([]string{"rev-parse"}, args...)...))
}

// deleteFolder deletes the worktree's folder, as a person does by hand.
func (w *submoduleWorktree) deleteFolder(t *testing.T) {
	t.Helper()
	if err := os.RemoveAll(w.st.WorktreePath); err != nil {
		t.Fatal(err)
	}
}

// goneWithCommit checks the submodule out in the worktree, commits in it, and
// deletes the worktree's folder. It returns the submodule's repository and the
// commit.
func (w *submoduleWorktree) goneWithCommit(t *testing.T) (store, commit string) {
	t.Helper()
	sub := w.checkOut(t, "sub")
	commit = commitWork(t, sub, "work.txt")
	store = revParse(t, sub, "--absolute-git-dir")
	w.deleteFolder(t)
	return store, commit
}

// forced runs the forced destroy.
func (w *submoduleWorktree) forced(t *testing.T) (string, error) {
	t.Helper()
	_, stderr, err := w.destroy(t, "worktree", "--force", w.st.SessionID)
	return stderr, err
}

// refused runs the forced destroy, and checks that it deleted nothing and names
// each of want.
func (w *submoduleWorktree) refused(t *testing.T, want ...string) string {
	t.Helper()
	before := w.record(t, w.st)
	branches := passGitOut(t, w.repoPath, "for-each-ref", "refs/heads")
	stderr, err := w.forced(t)
	if code := goneExitCode(err); code != 1 {
		t.Errorf("destroy --force = %v, want exit 1", err)
	}
	if got := w.record(t, w.st); got.Status != before.Status {
		t.Errorf("the record went from %q to %q", before.Status, got.Status)
	}
	if got := passGitOut(t, w.repoPath, "for-each-ref", "refs/heads"); got != branches {
		t.Errorf("the branches went from\n%s to\n%s", branches, got)
	}
	admin := filepath.Join(w.repoPath, ".git", "worktrees", filepath.Base(w.st.WorktreePath))
	for _, p := range []string{"HEAD", "gitdir", "modules"} {
		if _, err := os.Lstat(filepath.Join(admin, p)); err != nil {
			t.Fatalf("an unpushed commit in a submodule can be gone, since the worktree's folder in .git isn't whole: %v\nstderr:\n%s", err, stderr)
		}
	}
	for _, s := range want {
		if !strings.Contains(stderr, s) {
			t.Errorf("stderr doesn't name %s:\n%s", s, stderr)
		}
	}
	return stderr
}

// goes runs the forced destroy, and checks that the worktree went.
func (w *submoduleWorktree) goes(t *testing.T) {
	t.Helper()
	stderr, err := w.forced(t)
	if err != nil {
		t.Fatalf("destroy --force = %v\n%s", err, stderr)
	}
	w.went(t)
}

// went checks that the worktree is gone, with its folder in .git, where the
// repositories of its submodules were.
func (w *submoduleWorktree) went(t *testing.T) {
	t.Helper()
	assertRemoved(t, w.createFlowFixture, w.st)
	if _, err := os.Lstat(filepath.Join(w.repoPath, ".git", "worktrees", filepath.Base(w.st.WorktreePath))); !os.IsNotExist(err) {
		t.Errorf("the worktree's folder in .git is still there: %v", err)
	}
}

// follow runs every command stderr prints after lead, as a person would paste it,
// and returns how many there were.
func follow(t *testing.T, stderr, lead string) int {
	t.Helper()
	return followIn(t, t.TempDir(), stderr, lead)
}

// followIn is follow with the commands run in dir.
func followIn(t *testing.T, dir, stderr, lead string) int {
	t.Helper()
	found := regexp.MustCompile(`(?m)^  `+lead+`: (.*)$`).FindAllStringSubmatch(stderr, -1)
	for _, m := range found {
		cmd := exec.Command("sh", "-c", m[1])
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", m[1], err, out)
		}
	}
	return len(found)
}

const (
	leadPush   = "to push the commits"
	leadAside  = "to put it aside"
	leadAccess = "to get access to it"
)

// holds checks that the repository at gitDir has the commit.
func holds(t *testing.T, gitDir, commit string) {
	t.Helper()
	passGit(t, t.TempDir(), "--git-dir="+gitDir, "--work-tree="+gitDir, "cat-file", "-e", commit)
}

// asides are the repositories put aside at the instance's root.
func (w *submoduleWorktree) asides(t *testing.T) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(w.root, "*.git"))
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestWorktreeSubmodule_AGoneWorktreeKeepsAnUnpushedCommit(t *testing.T) {
	w := newSubmoduleWorktree(t)
	store, commit := w.goneWithCommit(t)
	w.refused(t, store, commit)
	holds(t, store, commit)
}

// What the message says is followed to the end, by pushing and by putting aside,
// from the same work.
func TestWorktreeSubmodule_TheMessageLeadsToTheEnd(t *testing.T) {
	for _, c := range []struct {
		name  string
		base  string
		names []string
		// work makes the work, and returns by submodule the commits to find again.
		work func(t *testing.T, w *submoduleWorktree) map[string][]string
		// runs is how many times the push is followed.
		runs int
	}{
		{"a commit", "ws", []string{"sub"}, func(t *testing.T, w *submoduleWorktree) map[string][]string {
			return map[string][]string{"sub": {commitWork(t, w.checkOut(t, "sub"), "a.txt")}}
		}, 1},
		{"a path with a space", "w s", []string{"sub"}, func(t *testing.T, w *submoduleWorktree) map[string][]string {
			return map[string][]string{"sub": {commitWork(t, w.checkOut(t, "sub"), "a.txt")}}
		}, 1},
		{"two submodules", "ws", []string{"sub", "lib"}, func(t *testing.T, w *submoduleWorktree) map[string][]string {
			w.checkOut(t, "sub")
			return map[string][]string{
				"sub": {commitWork(t, filepath.Join(w.st.WorktreePath, "sub"), "a.txt")},
				"lib": {commitWork(t, filepath.Join(w.st.WorktreePath, "lib"), "b.txt")},
			}
		}, 1},
		{"a submodule in a submodule", "ws", []string{"sub", "sub/inner"}, func(t *testing.T, w *submoduleWorktree) map[string][]string {
			w.checkOut(t, "sub")
			return map[string][]string{
				"sub":       {commitWork(t, filepath.Join(w.st.WorktreePath, "sub"), "a.txt")},
				"sub/inner": {commitWork(t, filepath.Join(w.st.WorktreePath, "sub", "inner"), "b.txt")},
			}
		}, 1},
		// One command holds ten.
		{"more branches than one command holds, and a tag", "ws", []string{"sub"}, func(t *testing.T, w *submoduleWorktree) map[string][]string {
			sub := w.checkOut(t, "sub")
			var commits []string
			for i := range 11 {
				passGit(t, sub, "checkout", "-q", "-b", fmt.Sprintf("b%d", i), "origin/main")
				commits = append(commits, commitWork(t, sub, fmt.Sprintf("f%d.txt", i)))
			}
			passGit(t, sub, "checkout", "-q", "--detach", "origin/main")
			commits = append(commits, commitWork(t, sub, "tagged.txt"))
			passGit(t, sub, "tag", "-a", "-m", "v1", "v1")
			return map[string][]string{"sub": commits}
		}, 2},
		{"a commit on no branch", "ws", []string{"sub"}, func(t *testing.T, w *submoduleWorktree) map[string][]string {
			sub := w.checkOut(t, "sub")
			commit := commitWork(t, sub, "a.txt")
			passGit(t, sub, "checkout", "-q", "--detach", "origin/main")
			return map[string][]string{"sub": {commit}}
		}, 1},
		{"an amended commit", "ws", []string{"sub"}, func(t *testing.T, w *submoduleWorktree) map[string][]string {
			sub := w.checkOut(t, "sub")
			commitWork(t, sub, "a.txt")
			writeTestFile(t, filepath.Join(sub, "a.txt"), "again\n")
			passGit(t, sub, "commit", "-q", "-a", "--amend", "-m", "again")
			return map[string][]string{"sub": {revParse(t, sub, "HEAD")}}
		}, 1},
		{"a worktree of the submodule, gone too", "ws", []string{"sub"}, func(t *testing.T, w *submoduleWorktree) map[string][]string {
			other := filepath.Join(w.root, "other")
			passGit(t, w.checkOut(t, "sub"), "worktree", "add", "-q", "--detach", other)
			commit := commitWork(t, other, "a.txt")
			if err := os.RemoveAll(other); err != nil {
				t.Fatal(err)
			}
			return map[string][]string{"sub": {commit}}
		}, 1},
		{"a stash", "ws", []string{"sub"}, func(t *testing.T, w *submoduleWorktree) map[string][]string {
			sub := w.checkOut(t, "sub")
			writeTestFile(t, filepath.Join(sub, "a.txt"), "a\n")
			passGit(t, sub, "stash", "push", "-q", "-u", "-m", "work")
			return map[string][]string{"sub": {revParse(t, sub, "stash@{0}")}}
		}, 0},
	} {
		for _, way := range []string{leadPush, leadAside} {
			if way == leadPush && c.runs == 0 {
				continue
			}
			t.Run(c.name+", "+way, func(t *testing.T) {
				w := newSubmodulesWorktree(t, c.base, c.names...)
				work := c.work(t, w)
				w.deleteFolder(t)
				var stderr string
				if way == leadAside {
					stderr = w.refused(t)
					if follow(t, stderr, way) == 0 {
						t.Fatalf("no command:\n%s", stderr)
					}
				} else {
					for range c.runs {
						stderr = w.refused(t)
						if n := follow(t, stderr, way); n != len(work) {
							t.Fatalf("%d push commands for %d repositories:\n%s", n, len(work), stderr)
						}
					}
				}
				w.goes(t)
				for name, commits := range work {
					at := w.remotes[name]
					if way == leadAside {
						at = w.asides(t)[0]
						if len(c.names) > 1 {
							at = filepath.Join(w.root, filepath.Base(w.st.WorktreePath)+"-"+name+".git")
						}
						if outer, inner, nested := strings.Cut(name, "/"); nested {
							at = filepath.Join(w.root, filepath.Base(w.st.WorktreePath)+"-"+outer+".git", "modules", inner)
						}
					}
					for _, commit := range commits {
						holds(t, at, commit)
					}
				}
			})
		}
	}
}

// When something else keeps the repository beside a commit, a push isn't enough, and
// none is offered.
func TestWorktreeSubmodule_NoPushIsOfferedThatIsNotEnough(t *testing.T) {
	for _, c := range []struct {
		name string
		work func(t *testing.T, w *submoduleWorktree, sub string) string
		// also is what the message names beside the commit.
		also string
	}{
		{"a worktree of the submodule is still there", func(t *testing.T, w *submoduleWorktree, sub string) string {
			other := filepath.Join(w.root, "other")
			passGit(t, sub, "worktree", "add", "-q", "--detach", other)
			return commitWork(t, other, "a.txt")
		}, "configured work tree"},
		{"a stash", func(t *testing.T, w *submoduleWorktree, sub string) string {
			commit := commitWork(t, sub, "a.txt")
			writeTestFile(t, filepath.Join(sub, "b.txt"), "b\n")
			passGit(t, sub, "stash", "push", "-q", "-u", "-m", "work")
			return commit
		}, "stash"},
		{"a file staged in the submodule", func(t *testing.T, w *submoduleWorktree, sub string) string {
			commit := commitWork(t, sub, "a.txt")
			writeTestFile(t, filepath.Join(sub, "staged.txt"), "staged\n")
			passGit(t, sub, "add", "staged.txt")
			return commit
		}, "staged.txt"},
		{"a file staged in a worktree of the submodule, gone too", func(t *testing.T, w *submoduleWorktree, sub string) string {
			other := filepath.Join(w.root, "other")
			passGit(t, sub, "worktree", "add", "-q", "--detach", other)
			writeTestFile(t, filepath.Join(other, "staged.txt"), "staged\n")
			passGit(t, other, "add", "staged.txt")
			if err := os.RemoveAll(other); err != nil {
				t.Fatal(err)
			}
			return commitWork(t, sub, "a.txt")
		}, "staged.txt"},
		{"a link where its own submodules are held", func(t *testing.T, w *submoduleWorktree, sub string) string {
			commit := commitWork(t, sub, "a.txt")
			if err := os.Symlink(t.TempDir(), filepath.Join(revParse(t, sub, "--absolute-git-dir"), "modules")); err != nil {
				t.Fatal(err)
			}
			return commit
		}, "modules"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newSubmoduleWorktree(t)
			commit := c.work(t, w, w.checkOut(t, "sub"))
			w.deleteFolder(t)
			stderr := w.refused(t, commit, c.also)
			if n := strings.Count(stderr, "submodule repository "); n != 1 {
				t.Errorf("%d repositories named, want 1:\n%s", n, stderr)
			}
			if strings.Contains(stderr, leadPush) {
				t.Errorf("a push is offered:\n%s", stderr)
			}
			if follow(t, stderr, leadAside) != 1 {
				t.Fatalf("no command:\n%s", stderr)
			}
			w.goes(t)
			holds(t, w.asides(t)[0], commit)
		})
	}
}

// tokenLike is a name that reads as a token, which niwa never prints.
const tokenLike = "Ab1cd2ef3gh4ij5kl6mn7op8qr9st0uv1wx2"

// When the workspace's path can't be shown, the commands are given to run from the
// instance's root.
func TestWorktreeSubmodule_AWorkspaceWhosePathCannotBeShown(t *testing.T) {
	const from = ", from the instance's root folder"
	for _, way := range []string{leadPush, leadAside} {
		t.Run(way, func(t *testing.T) {
			w := newSubmodulesWorktree(t, tokenLike, "sub")
			_, commit := w.goneWithCommit(t)
			stderr := w.refused(t)
			if followIn(t, w.root, stderr, way+from) != 1 {
				t.Fatalf("no command:\n%s", stderr)
			}
			w.goes(t)
			at := w.remotes["sub"]
			if way == leadAside {
				at = w.asides(t)[0]
			}
			holds(t, at, commit)
		})
	}
}

// When the submodule's own name can't be shown, the message gives the commit and the
// folder to look in.
func TestWorktreeSubmodule_ASubmoduleWhoseNameCannotBeShown(t *testing.T) {
	w := newSubmodulesWorktree(t, "ws", tokenLike)
	sub := w.checkOut(t, tokenLike)
	commit := commitWork(t, sub, "a.txt")
	store := revParse(t, sub, "--absolute-git-dir")
	w.deleteFolder(t)
	w.refused(t, commit, "to put it aside, do it by hand: a name in its path can't be shown here; look in "+filepath.Dir(store)+"\n")
	if err := os.Rename(store, filepath.Join(w.root, "aside.git")); err != nil {
		t.Fatal(err)
	}
	w.goes(t)
}

// With no remote that can answer there is nothing to push to, and the message
// gives the commit in full and the way to put the repository aside.
func TestWorktreeSubmodule_NoRemoteCanAnswer(t *testing.T) {
	for _, c := range []struct {
		name  string
		spoil func(t *testing.T, w *submoduleWorktree, sub string)
	}{
		{"the remote is gone", func(t *testing.T, w *submoduleWorktree, sub string) {
			if err := os.RemoveAll(w.remotes["sub"]); err != nil {
				t.Fatal(err)
			}
		}},
		{"no remote", func(t *testing.T, w *submoduleWorktree, sub string) {
			passGit(t, sub, "remote", "remove", "origin")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newSubmoduleWorktree(t)
			sub := w.checkOut(t, "sub")
			commit := commitWork(t, sub, "a.txt")
			c.spoil(t, w, sub)
			w.deleteFolder(t)
			stderr := w.refused(t, commit)
			if strings.Contains(stderr, leadPush+":") {
				t.Errorf("a push is offered:\n%s", stderr)
			}
			follow(t, stderr, leadAside)
			w.goes(t)
			holds(t, w.asides(t)[0], commit)
		})
	}
}

// A repository that can't be read is kept and named, and the message leads on.
func TestWorktreeSubmodule_AnUnreadableRepositoryKeeps(t *testing.T) {
	overwrite := func(name string) func(t *testing.T, store string) {
		return func(t *testing.T, store string) { writeTestFile(t, filepath.Join(store, name), "[not git\n") }
	}
	for _, c := range []struct {
		name   string
		damage func(t *testing.T, store string)
		// after is the way on once the first command was followed, if any is left.
		way, after string
	}{
		{"HEAD", overwrite("HEAD"), leadAside, ""},
		{"config", overwrite("config"), leadAside, ""},
		{"no HEAD", func(t *testing.T, store string) {
			if err := os.Remove(filepath.Join(store, "HEAD")); err != nil {
				t.Fatal(err)
			}
		}, leadAside, ""},
		{"no permission", func(t *testing.T, store string) {
			if os.Getuid() == 0 {
				t.Skip("root reads it")
			}
			if err := os.Chmod(store, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(store, 0o700) })
		}, leadAccess, leadPush},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newSubmoduleWorktree(t)
			store, _ := w.goneWithCommit(t)
			c.damage(t, store)
			stderr := w.refused(t, store)
			if follow(t, stderr, c.way) != 1 {
				t.Fatalf("no command:\n%s", stderr)
			}
			if c.after != "" {
				if stderr = w.refused(t, store); follow(t, stderr, c.after) != 1 {
					t.Fatalf("no command:\n%s", stderr)
				}
			}
			w.goes(t)
		})
	}
}

// Every way to the forced destroy of a gone worktree judges its submodules.
func TestWorktreeSubmodule_EveryForcedRouteJudges(t *testing.T) {
	for _, c := range []struct {
		name string
		args func(w *submoduleWorktree) []string
		prep func(t *testing.T, w *submoduleWorktree)
	}{
		{"by path", func(w *submoduleWorktree) []string { return []string{"--by-path", w.st.WorktreePath} }, nil},
		{"unknown status", nil, func(t *testing.T, w *submoduleWorktree) { w.setStatus(t, "paused") }},
		{"no branch", nil, func(t *testing.T, w *submoduleWorktree) {
			passGit(t, w.repoPath, "update-ref", "-d", "refs/heads/"+w.st.BranchName)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newSubmoduleWorktree(t)
			store, commit := w.goneWithCommit(t)
			if c.prep != nil {
				c.prep(t, w)
			}
			args := []string{w.st.SessionID}
			if c.args != nil {
				args = c.args(w)
			}
			_, stderr, err := w.destroy(t, "worktree", append([]string{"--force"}, args...)...)
			if goneExitCode(err) != 1 || !strings.Contains(stderr, store) || !strings.Contains(stderr, commit) {
				t.Errorf("destroy --force = %v\n%s", err, stderr)
			}
			holds(t, store, commit)
		})
	}
}

// release lets the branch of the repository at repo go, as niwa release add does.
func (w *submoduleWorktree) release(t *testing.T, repo, branch, commit string) {
	t.Helper()
	created := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	data, err := json.Marshal(map[string]any{"instance_name": "inst", "created": created.Format(time.RFC3339)})
	if err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(w.root, ".niwa", "instance.json"), string(data))
	if err := release.Put(enginebase.HomeDir(), w.ws, filepath.Base(w.root), created, release.Release{
		Item: release.Item{Repo: repo, Kind: release.KindBranch, Name: branch}, Commit: commit,
		Proof: stubPriorProof, Checked: true,
		ReleasedBy: release.Attribution{Kind: release.AttributionPerson, Evidence: []string{}}, NiwaVersion: "dev", ReleasedAt: created,
	}); err != nil {
		t.Fatal(err)
	}
}

// removals is how many removal records there are.
func (w *submoduleWorktree) removals(t *testing.T) int {
	t.Helper()
	recs, err := release.Removals(enginebase.HomeDir(), w.ws, time.Now(), "")
	if err != nil {
		t.Fatal(err)
	}
	return len(recs)
}

// A release of a submodule's branch lets it go, as it does the clone's own.
func TestWorktreeSubmodule_AReleasedBranchGoes(t *testing.T) {
	for _, linked := range []bool{false, true} {
		t.Run(fmt.Sprintf("in a worktree of the submodule %v", linked), func(t *testing.T) {
			w := newSubmoduleWorktree(t)
			sub := w.checkOut(t, "sub")
			store := revParse(t, sub, "--absolute-git-dir")
			at := sub
			if linked {
				at = filepath.Join(w.root, "other")
				passGit(t, sub, "worktree", "add", "-q", "--detach", at)
			}
			passGit(t, at, "checkout", "-q", "-b", "work")
			commit := commitWork(t, at, "a.txt")
			if linked {
				if err := os.RemoveAll(at); err != nil {
					t.Fatal(err)
				}
			}
			w.deleteFolder(t)
			w.refused(t, commit)
			repo, err := filepath.Rel(w.root, store)
			if err != nil {
				t.Fatal(err)
			}
			w.release(t, repo, "work", commit)
			stdout, stderr, err := w.destroy(t, "worktree", "--force", "--json", w.st.SessionID)
			if err != nil {
				t.Fatalf("destroy --force = %v\n%s", err, stderr)
			}
			w.went(t)
			var doc worktreeDestroyDoc
			if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
				t.Fatalf("%v\n%s", err, stdout)
			}
			if len(doc.Released) != 1 || doc.Released[0].Name != "work" {
				t.Errorf("released = %+v, want the submodule's branch work", doc.Released)
			}
			if n := w.removals(t); n != 1 {
				t.Errorf("%d removal records, want 1", n)
			}
		})
	}
}

// A branch and a submodule that both keep are both named, the branch's reason first.
func TestWorktreeSubmodule_TheBranchAndASubmoduleAreBothNamed(t *testing.T) {
	w := newSubmoduleWorktree(t)
	commitWork(t, w.st.WorktreePath, "branch.txt")
	store, commit := w.goneWithCommit(t)
	stderr := w.refused(t, "; keeping branch ", w.st.BranchName, store, commit)
	if strings.Contains(stderr, keptReason) {
		t.Errorf("the kept line gives the submodule's reason:\n%s", stderr)
	}
}

// keptReason starts the reason on the kept line when only submodules keep.
const keptReason = "the removal would delete the repositor"

// When the walk itself holds the clone, its submodules are named beside that, and
// what is wrong with the clone's own submodule is no reason of theirs.
func TestWorktreeSubmodule_TheCloneAndASubmoduleAreBothNamed(t *testing.T) {
	w := newSubmoduleWorktree(t)
	store, commit := w.goneWithCommit(t)
	link := filepath.Join(w.repoPath, ".git", "modules", "sub", "modules")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	stderr := w.refused(t, "; keeping branch ", store, commit)
	if n := strings.Count(stderr, "submodule repository "); n != 1 || strings.Contains(stderr, keptReason) {
		t.Errorf("%d repositories named, want 1 beside the clone's reason:\n%s", n, stderr)
	}
}

// A worktree of the submodule that is still there keeps the repository for a file
// git ignores: without the repository its folder is no checkout any more.
func TestWorktreeSubmodule_AnIgnoredFileInAWorktreeOfTheSubmoduleKeeps(t *testing.T) {
	w := newSubmoduleWorktree(t)
	sub := w.checkOut(t, "sub")
	store := revParse(t, sub, "--absolute-git-dir")
	// With a configuration for each worktree the submodule's own work tree isn't
	// named for the other one, which would keep it whatever it holds.
	path := revParse(t, sub, "--show-toplevel")
	passGit(t, sub, "config", "extensions.worktreeConfig", "true")
	passGit(t, sub, "config", "--worktree", "core.worktree", path)
	passGit(t, sub, "config", "--file", filepath.Join(store, "config"), "--unset", "core.worktree")
	other := filepath.Join(w.root, "other")
	passGit(t, sub, "worktree", "add", "-q", "--detach", other)
	writeTestFile(t, filepath.Join(store, "info", "exclude"), "*.local\n")
	writeTestFile(t, filepath.Join(other, "notes.local"), "notes\n")
	w.deleteFolder(t)
	w.refused(t, "notes.local")
}

// The submodules of another worktree that is gone keep that one, not this one.
func TestWorktreeSubmodule_AnotherGoneWorktreeIsNoReason(t *testing.T) {
	w := newSubmoduleWorktree(t)
	w.deleteFolder(t)
	mine := w.st
	w.st = createAgentWorktree(t, w.createFlowFixture, "b2130", idleTranscript(t, 48*time.Hour))
	store, commit := w.goneWithCommit(t)
	w.st = mine
	w.goes(t)
	holds(t, store, commit)
}

// The push names a remote that can prove it, and only when it goes there.
func TestWorktreeSubmodule_ThePushGoesWhereItIsProved(t *testing.T) {
	fork := func(t *testing.T, sub string) string {
		bare := filepath.Join(canonicalTempDir(t), "fork.git")
		passGit(t, sub, "init", "-q", "--bare", bare)
		return "file://" + bare
	}
	t.Run("a fork is listed first", func(t *testing.T) {
		w := newSubmoduleWorktree(t)
		sub := w.checkOut(t, "sub")
		passGit(t, sub, "remote", "remove", "origin")
		passGit(t, sub, "remote", "add", "fork", fork(t, sub))
		passGit(t, sub, "remote", "add", "origin", "file://"+w.remotes["sub"])
		commit := commitWork(t, sub, "a.txt")
		w.deleteFolder(t)
		if stderr := w.refused(t); follow(t, stderr, leadPush) != 1 {
			t.Fatalf("no command:\n%s", stderr)
		}
		w.goes(t)
		holds(t, w.remotes["sub"], commit)
	})
	t.Run("it pushes elsewhere", func(t *testing.T) {
		w := newSubmoduleWorktree(t)
		sub := w.checkOut(t, "sub")
		passGit(t, sub, "remote", "set-url", "--push", "origin", fork(t, sub))
		commit := commitWork(t, sub, "a.txt")
		w.deleteFolder(t)
		stderr := w.refused(t, commit)
		if strings.Contains(stderr, leadPush) {
			t.Errorf("a push is offered:\n%s", stderr)
		}
		follow(t, stderr, leadAside)
		w.goes(t)
		holds(t, w.asides(t)[0], commit)
	})
}

// A branch a release lets go is written to the removal record before anything is
// deleted. A submodule that keeps comes before that, so no record says the branch
// went.
func TestWorktreeSubmodule_AKeepComesBeforeTheRemovalRecord(t *testing.T) {
	w := newSubmoduleWorktree(t)
	work := commitWork(t, w.st.WorktreePath, "branch.txt")
	_, commit := w.goneWithCommit(t)
	w.release(t, w.group+"/"+w.repo, w.st.BranchName, work)
	stderr := w.refused(t, commit)
	if n := w.removals(t); n != 0 {
		t.Errorf("%d removal records after a refusal", n)
	}
	follow(t, stderr, leadPush)
	w.goes(t)
	if n := w.removals(t); n != 1 {
		t.Errorf("%d removal records after the removal, want 1", n)
	}
}

// A gone worktree whose submodules hold nothing of their own goes as before.
func TestWorktreeSubmodule_AGoneWorktreeWithNothingUnpushedGoes(t *testing.T) {
	for _, c := range []struct {
		name string
		work func(t *testing.T, w *submoduleWorktree)
	}{
		{"never checked out", func(*testing.T, *submoduleWorktree) {}},
		{"no commit of its own", func(t *testing.T, w *submoduleWorktree) { w.checkOut(t, "sub") }},
		{"pushed", func(t *testing.T, w *submoduleWorktree) {
			sub := w.checkOut(t, "sub")
			commitWork(t, sub, "a.txt")
			passGit(t, sub, "push", "-q", "origin", "HEAD:refs/heads/work")
		}},
		// The branch is somebody else's: the submodule only fetched it.
		{"a fetched branch since deleted on the remote", func(t *testing.T, w *submoduleWorktree) {
			sub := w.checkOut(t, "sub")
			other := filepath.Join(canonicalTempDir(t), "other")
			passGit(t, w.repoPath, "clone", "-q", "file://"+w.remotes["sub"], other)
			commitWork(t, other, "theirs.txt")
			passGit(t, other, "push", "-q", "origin", "HEAD:refs/heads/theirs")
			passGit(t, sub, "fetch", "-q", "origin")
			passGit(t, other, "push", "-q", "origin", ":refs/heads/theirs")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newSubmoduleWorktree(t)
			c.work(t, w)
			w.deleteFolder(t)
			w.goes(t)
		})
	}
}

// A commit made here and left only as the copy git keeps of a pushed branch is this
// submodule's own, so it keeps the worktree once the remote deletes the branch.
func TestWorktreeSubmodule_AnOwnCommitWhoseRemoteBranchWasDeletedKeeps(t *testing.T) {
	w := newSubmoduleWorktree(t)
	sub := w.checkOut(t, "sub")
	start := revParse(t, sub, "HEAD")
	commit := commitWork(t, sub, "work.txt")
	passGit(t, sub, "push", "-q", "origin", "HEAD:refs/heads/work")
	passGit(t, sub, "fetch", "-q", "origin")
	passGit(t, sub, "checkout", "-q", "--detach", start)
	passGit(t, w.repoPath, "--git-dir="+w.remotes["sub"], "update-ref", "-d", "refs/heads/work")
	store := revParse(t, sub, "--absolute-git-dir")
	w.deleteFolder(t)
	stderr := w.refused(t, store, commit)
	if strings.Contains(stderr, "can't be read") {
		t.Errorf("the message says that something can't be read:\n%s", stderr)
	}
	holds(t, store, commit)
}

// A repository put aside where the message says keeps the instance when that is to
// go: its configuration names a folder that is gone, so git can't read it there.
func TestWorktreeSubmodule_ARepositoryPutAsideKeepsTheInstance(t *testing.T) {
	w := newSubmoduleWorktree(t)
	w.goneWithCommit(t)
	follow(t, w.refused(t), leadAside)
	w.goes(t)
	cfg, err := sessionlist.LoadWorkspaceConfig(w.ws)
	if err != nil {
		t.Fatal(err)
	}
	env := removalpass.NewRemovalEnv(w.ws, enginebase.HomeDir(), os.Getenv("PATH"))
	defer env.Close()
	v := removal.EvaluateHand(context.Background(), removal.Unit{InstancePath: w.root}, removalpass.RemovalPolicy(cfg, env))
	aside := filepath.Base(w.asides(t)[0])
	for _, c := range v.Checks {
		if c.Name == "repository" && slices.Contains(c.Paths, aside) {
			return
		}
	}
	t.Errorf("nothing keeps the instance for %s: %+v", aside, v.Checks)
}
