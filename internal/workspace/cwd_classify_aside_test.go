package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

// TestClassifyCwd_RootWithItsConfigInPrev: a root whose .niwa has no
// workspace.toml while .niwa.prev does is neither an instance nor outside a
// workspace, whether or not its .niwa holds a state file. An instance under it
// and a worktree in that instance classify as they always did.
func TestClassifyCwd_RootWithItsConfigInPrev(t *testing.T) {
	for _, withState := range []bool{true, false} {
		name := "without a state file"
		if withState {
			name = "with a state file"
		}
		t.Run(name, func(t *testing.T) {
			root, configDir := asideWorkspace(t)
			if !withState {
				if err := os.Remove(filepath.Join(configDir, StateFile)); err != nil {
					t.Fatal(err)
				}
			}
			instance := filepath.Join(root, "ws-1")
			writeLocal(t, filepath.Join(instance, StateDir), StateFile, "{}", 0o644)
			worktree := filepath.Join(instance, StateDir, "worktrees", "app-1234")
			notes := filepath.Join(root, "notes")
			for _, dir := range []string{worktree, notes} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}

			for _, dir := range []string{root, configDir, notes} {
				got, err := ClassifyCwd(dir)
				if !errors.Is(err, config.ErrConfigAside) {
					t.Errorf("ClassifyCwd(%s) = %+v, %v, want ErrConfigAside", dir, got, err)
				}
			}
			for dir, want := range map[string]CwdClass{instance: CwdInsideInstance, worktree: CwdInsideWorktree} {
				got, err := ClassifyCwd(dir)
				if err != nil || got.Class != want || got.InstanceDir != instance || got.WorkspaceRoot != "" {
					t.Errorf("ClassifyCwd(%s) = %+v, %v, want %s in %s", dir, got, err, want, instance)
				}
			}
		})
	}
}

// TestNiwaDirectorySuggestion: init's advice about a .niwa without a
// workspace.toml names it and the .niwa.prev beside it, and asks for a look
// first.
func TestNiwaDirectorySuggestion(t *testing.T) {
	dir := filepath.Join(t.TempDir(), StateDir)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var conflict *InitConflictError
	if err := CheckInitConflicts(filepath.Dir(dir)); !errors.As(err, &conflict) {
		t.Fatalf("CheckInitConflicts = %v", err)
	}
	got := conflict.Suggestion
	if !strings.Contains(got, dir+" holds") || !strings.Contains(got, dir+config.PrevSuffix) || !strings.Contains(got, "before anything is moved") {
		t.Errorf("suggestion = %q", got)
	}
	if strings.Contains(strings.ToLower(got), "remove") || strings.Contains(strings.ToLower(got), "delete") {
		t.Errorf("suggestion advises removing something: %q", got)
	}
}
