package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// confirmDestroyAt answers niwa destroy's confirmation with name, as a
// person at a terminal would.
func confirmDestroyAt(t *testing.T, name string) {
	t.Helper()
	prevTTY := IsStdinTTY
	IsStdinTTY = func() bool { return true }
	destroyCmd.SetIn(strings.NewReader(name + "\n"))
	t.Cleanup(func() {
		IsStdinTTY = prevTTY
		destroyCmd.SetIn(nil)
	})
}

// An unforced destroy at a terminal lists a worktree the walk won't remove
// (one locked, one holding a repository) with the scan's findings, and
// refuses: typing the instance name no longer lets it go to the instance
// directory. The walk is never asked to remove the worktree and nothing is
// removed. Under --force the worktree still goes with the instance directory
// (TestDestroyWorktree_ForceLeavesALockedWorktreeToTheInstanceDirectory).
func TestDestroyWorktree_ATypedInstanceNameDoesNotLetAWorktreeTheWalkWontRemoveGo(t *testing.T) {
	cases := []struct {
		name  string
		plant func(t *testing.T, clone, wt string)
		want  string
	}{
		{"locked", func(t *testing.T, clone, wt string) {
			passGit(t, clone, "worktree", "lock", wt)
		}, "wt: a worktree niwa won't remove on its own (the worktree is locked: app/.git/worktrees/wt/locked)"},
		{"holding a repository", func(t *testing.T, _, wt string) {
			passGit(t, wt, "init", "-q", filepath.Join(wt, "nested"))
		}, "wt: a worktree niwa won't remove on its own (a repository at wt/nested/.git)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root, clone, wt := destroyWorktreeInstance(t)
			c.plant(t, clone, wt)
			chdirTo(t, root)
			stderr := quietDestroyCmd()
			setDestroyFlags(t, false, false, "")
			confirmDestroyAt(t, "alpha")
			var asked []string
			prev := removalpass.WorktreeRemover
			removalpass.WorktreeRemover = recordingRemover{asked: &asked}
			t.Cleanup(func() { removalpass.WorktreeRemover = prev })
			err := runDestroy(destroyCmd, []string{"alpha"})
			if err == nil || !strings.Contains(err.Error(), "nothing was destroyed") {
				t.Fatalf("destroy after the instance name was typed = %v; want it refused\nstderr:\n%s", err, stderr.String())
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("refusal %q; want it to hold %q", err.Error(), c.want)
			}
			if !strings.Contains(err.Error(), "--force destroys the instance anyway") {
				t.Fatalf("at a terminal the refusal doesn't name the waiver: %v", err)
			}
			if len(asked) != 0 {
				t.Fatalf("the walk was asked to remove %q; want nothing removed", asked)
			}
			if _, err := os.Lstat(filepath.Join(root, "alpha", "wt")); err != nil {
				t.Fatalf("the worktree is gone: %v", err)
			}
			assertInstancesExist(t, root, "alpha")
		})
	}
}

// recordingRemover records each worktree the destroy asks the walk to
// remove, and removes nothing.
type recordingRemover struct {
	asked *[]string
}

func (r recordingRemover) RemoveWorktree(instance, workTree, adminDir string) error {
	*r.asked = append(*r.asked, workTree)
	return nil
}

// declareRepoURL adds [repos.<name>] url to the workspace configuration at
// root, so the removal rule that destroy runs next to its scan recognizes
// the clone's remote as the repository's own, as it does for a clone apply
// made.
func declareRepoURL(t *testing.T, root, name, url string) {
	t.Helper()
	path := filepath.Join(root, ".niwa", "workspace.toml")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	body = append(body, []byte("\n[repos."+name+"]\nurl = \""+url+"\"\n")...)
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
}

// fileRemoteRemovalEnv makes the removal environment destroy runs the rule's
// git calls in admit file:// remotes, as the fixtures' bare remotes are.
func fileRemoteRemovalEnv(t *testing.T) {
	t.Helper()
	prev := removalpass.NewRemovalEnv
	removalpass.NewRemovalEnv = func(r, home, pathEnv string, opts ...removal.EnvOption) *removal.Env {
		return removal.NewEnv(r, home, pathEnv, append(opts, removal.WithFileRemotes())...)
	}
	t.Cleanup(func() { removalpass.NewRemovalEnv = prev })
}
