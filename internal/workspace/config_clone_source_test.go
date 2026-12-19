package workspace

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

// configRepoCheckouts lays out an instance holding two checkouts of the
// workspace's config repository, each carrying the repository's own
// .niwa/workspace.toml as source: a group clone and a niwa worktree. It
// returns the workspace root, the instance and the two checkouts.
func configRepoCheckouts(t *testing.T) (root, inst, clone, wt string) {
	t.Helper()
	root = destroySetupWorkspace(t)
	inst = destroySetupInstance(t, root, "alpha")
	clone = filepath.Join(inst, "public", "dot-niwa")
	wt = filepath.Join(inst, ".niwa", "worktrees", "dot-niwa-0123abcd")
	for _, c := range []string{clone, wt} {
		for _, d := range []string{".git", filepath.Join(".niwa", "hooks", "pre_tool_use")} {
			if err := os.MkdirAll(filepath.Join(c, d), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(c, ".niwa", "workspace.toml"), []byte("[workspace]\nname = \"source\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root, inst, clone, wt
}

// TestConfigRepoCheckoutNeverTheWorkspace pins that a command run from
// inside a checkout of the config repository binds the workspace root's
// config, never the checkout's source: apply (ResolveApplyScope), create
// with no name (config.Discover) and dispatch (ClassifyCwd) all resolve the
// workspace from the working directory.
func TestConfigRepoCheckoutNeverTheWorkspace(t *testing.T) {
	root, inst, clone, wt := configRepoCheckouts(t)
	want := filepath.Join(root, ".niwa", "workspace.toml")
	for name, dir := range map[string]string{
		"group clone":             clone,
		"group clone hooks":       filepath.Join(clone, ".niwa", "hooks"),
		"worktree checkout":       wt,
		"worktree checkout hooks": filepath.Join(wt, ".niwa", "hooks"),
	} {
		if got, _, err := config.Discover(dir); err != nil || got != want {
			t.Errorf("%s: config.Discover = %q, %v; want %q (create with no name reads it)", name, got, err, want)
		}
		if c, err := ClassifyCwd(dir); err != nil || c.WorkspaceRoot != root || c.InstanceDir != inst {
			t.Errorf("%s: ClassifyCwd = %+v, %v; want workspace root %q, instance %q (dispatch reads it)", name, c, err, root, inst)
		}
		if s, err := ResolveApplyScope(dir, ""); err != nil || s.Config != want {
			var cfg string
			if s != nil {
				cfg = s.Config
			}
			t.Errorf("%s: ResolveApplyScope config = %q, %v; want %q (apply reads it)", name, cfg, err, want)
		}
	}
}
