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
		"group clone niwa dir":    filepath.Join(clone, ".niwa"),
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

// TestCheckoutInstanceMarkersNeverTheInstance pins that a checkout whose
// source also carries an instance marker (.niwa/instance.json) and a
// .niwa/worktrees directory is still read as part of the enclosing instance:
// the instance and its worktrees are the instance's own, never the
// checkout's.
func TestCheckoutInstanceMarkersNeverTheInstance(t *testing.T) {
	root, inst, clone, _ := configRepoCheckouts(t)
	if err := os.WriteFile(filepath.Join(clone, ".niwa", "instance.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	planted := filepath.Join(clone, ".niwa", "worktrees", "x-0123abcd")
	if err := os.MkdirAll(planted, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(clone, ".niwa", "workspace.toml")); err != nil {
		t.Fatal(err)
	}
	for name, dir := range map[string]string{"clone": clone, "planted worktree": planted} {
		if got, err := DiscoverInstance(dir); err != nil || got != inst {
			t.Errorf("%s: DiscoverInstance = %q, %v; want %q", name, got, err, inst)
		}
		c, err := ClassifyCwd(dir)
		if err != nil || c.Class != CwdInsideInstance || c.InstanceDir != inst || c.WorkspaceRoot != root {
			t.Errorf("%s: ClassifyCwd = %+v, %v; want inside-instance %q under %q", name, c, err, inst, root)
		}
		s, err := ResolveApplyScope(dir, "")
		if err != nil || s.Mode != ApplySingle || len(s.Instances) != 1 || s.Instances[0] != inst {
			t.Errorf("%s: ResolveApplyScope = %+v, %v; want single instance %q", name, s, err, inst)
		}
	}
}

// TestInstanceLessConfigCloneKeepsItsOwnConfig pins the unchanged case: a
// checkout of the config repository outside every instance still discovers
// its own .niwa/workspace.toml.
func TestInstanceLessConfigCloneKeepsItsOwnConfig(t *testing.T) {
	clone := filepath.Join(t.TempDir(), "dot-niwa")
	for _, d := range []string{".git", filepath.Join(".niwa", "hooks")} {
		if err := os.MkdirAll(filepath.Join(clone, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	want := filepath.Join(clone, ".niwa", "workspace.toml")
	if err := os.WriteFile(want, []byte("[workspace]\nname = \"source\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{clone, filepath.Join(clone, ".niwa", "hooks")} {
		if got, _, err := config.Discover(dir); err != nil || got != want {
			t.Errorf("config.Discover(%s) = %q, %v; want %q", dir, got, err, want)
		}
		if c, err := ClassifyCwd(dir); err != nil || c.WorkspaceRoot != clone {
			t.Errorf("ClassifyCwd(%s) = %+v, %v; want workspace root %q", dir, c, err, clone)
		}
	}
}
