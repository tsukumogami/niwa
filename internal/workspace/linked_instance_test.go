package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

// linkedInstanceFixture is a real workspace with instance alpha (holding
// public/dot-niwa), and a second directory holding its own
// .niwa/workspace.toml whose alpha is a symlink to the real instance. It
// returns the real root and the other directory.
func linkedInstanceFixture(t *testing.T) (root, other string) {
	t.Helper()
	root = setupWorkspace(t, []string{"alpha"})
	if err := os.MkdirAll(filepath.Join(root, "alpha", "public", "dot-niwa"), 0o755); err != nil {
		t.Fatal(err)
	}
	other = t.TempDir()
	if err := os.MkdirAll(filepath.Join(other, config.ConfigDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, config.ConfigDir, config.ConfigFile), []byte("[workspace]\nname = \"other\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	symlink(t, filepath.Join(root, "alpha"), filepath.Join(other, "alpha"))
	return root, other
}

// TestInstanceReachedThroughALinkRefuses pins that a directory whose path
// reaches an instance only through a symlink, under a directory that isn't
// that instance's workspace root, binds neither workspace: every discovery
// entry point refuses, naming the instance and its real path.
func TestInstanceReachedThroughALinkRefuses(t *testing.T) {
	root, other := linkedInstanceFixture(t)
	for _, cwd := range []string{
		filepath.Join(other, "alpha"),
		filepath.Join(other, "alpha", "public"),
		filepath.Join(other, "alpha", "public", "dot-niwa"),
	} {
		wantLink := func(what string, err error) {
			t.Helper()
			if err == nil {
				t.Errorf("%s from %s: no error, want a refusal", what, cwd)
				return
			}
			if !strings.Contains(err.Error(), "through a link") || !strings.Contains(err.Error(), "alpha") {
				t.Errorf("%s from %s: error %q, want one naming the instance reached through a link", what, cwd, err)
			}
		}
		scope, err := ResolveApplyScope(cwd, "")
		if err == nil {
			t.Errorf("ResolveApplyScope from %s: mode=%d instances=%v config=%s, want a refusal", cwd, scope.Mode, scope.Instances, scope.Config)
		} else {
			wantLink("ResolveApplyScope", err)
		}
		_, _, err = config.Discover(cwd)
		wantLink("config.Discover", err)
		_, err = DiscoverInstance(cwd)
		wantLink("DiscoverInstance", err)
		_, err = ClassifyCwd(cwd)
		wantLink("ClassifyCwd", err)
	}

	// The same instance from its real path still binds as before.
	scope, err := ResolveApplyScope(filepath.Join(root, "alpha", "public", "dot-niwa"), "")
	if err != nil {
		t.Fatal(err)
	}
	if scope.Mode != ApplySingle || len(scope.Instances) != 1 || scope.Instances[0] != filepath.Join(root, "alpha") ||
		scope.Config != filepath.Join(root, config.ConfigDir, config.ConfigFile) {
		t.Errorf("from the real path: mode=%d instances=%v config=%s, want ApplySingle on alpha with the root's config", scope.Mode, scope.Instances, scope.Config)
	}
}

// TestMissingPathThroughALinkRefuses pins that a path symlinks can't resolve
// all the way, because its tail doesn't exist yet or runs through a dangling
// link, is judged from its deepest part that resolves: one reaching an
// instance through a link is refused, and one under the real instance, or
// outside every instance, passes.
func TestMissingPathThroughALinkRefuses(t *testing.T) {
	root, other := linkedInstanceFixture(t)
	symlink(t, filepath.Join(t.TempDir(), "gone"), filepath.Join(root, "alpha", "public", "dangling"))
	for _, dir := range []string{
		filepath.Join(other, "alpha", "missing"),
		filepath.Join(other, "alpha", "public", "missing", "deeper"),
		filepath.Join(other, "alpha", "public", "dangling", "x"),
	} {
		err := config.LinkedInstanceError(dir)
		if err == nil || !strings.Contains(err.Error(), "through a link") || !strings.Contains(err.Error(), "alpha") {
			t.Errorf("LinkedInstanceError(%s) = %v, want a refusal naming the instance reached through a link", dir, err)
		}
	}
	for _, dir := range []string{
		filepath.Join(root, "alpha", "missing"),
		filepath.Join(root, "alpha", "public", "dangling", "x"),
		filepath.Join(t.TempDir(), "missing", "deeper"),
	} {
		if err := config.LinkedInstanceError(dir); err != nil {
			t.Errorf("LinkedInstanceError(%s) = %v, want nil", dir, err)
		}
	}
}

// TestLinkInsideInstanceToOutsideKeepsTheInstance pins that a symlink inside
// an instance pointing out of every instance leaves the instance's binding
// as it was.
func TestLinkInsideInstanceToOutsideKeepsTheInstance(t *testing.T) {
	root := setupWorkspace(t, []string{"alpha"})
	outside := t.TempDir()
	cwd := symlink(t, outside, filepath.Join(root, "alpha", "out"))
	scope, err := ResolveApplyScope(cwd, "")
	if err != nil {
		t.Fatal(err)
	}
	if scope.Mode != ApplySingle || len(scope.Instances) != 1 || scope.Instances[0] != filepath.Join(root, "alpha") ||
		scope.Config != filepath.Join(root, config.ConfigDir, config.ConfigFile) {
		t.Errorf("mode=%d instances=%v config=%s, want ApplySingle on alpha with the root's config", scope.Mode, scope.Instances, scope.Config)
	}
	if _, _, err := config.Discover(cwd); err != nil {
		t.Errorf("config.Discover: %v", err)
	}
	if inst, err := DiscoverInstance(cwd); err != nil || inst != filepath.Join(root, "alpha") {
		t.Errorf("DiscoverInstance = %q, %v, want alpha", inst, err)
	}
}
