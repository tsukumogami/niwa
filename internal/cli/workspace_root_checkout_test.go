package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestEnclosingWorkspaceRoot_CheckoutInsideInstance pins that a repository
// checkout inside an instance, whose source carries its own
// .niwa/workspace.toml, never counts as the workspace root.
func TestEnclosingWorkspaceRoot_CheckoutInsideInstance(t *testing.T) {
	root := t.TempDir()
	clone := filepath.Join(root, "alpha", "public", "dot-niwa")
	for _, f := range []string{
		filepath.Join(root, ".niwa", "workspace.toml"),
		filepath.Join(root, "alpha", ".niwa", "instance.json"),
		filepath.Join(clone, ".niwa", "workspace.toml"),
	} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{clone, filepath.Join(clone, ".niwa")} {
		got, err := enclosingWorkspaceRoot(dir)
		if err != nil || got != root {
			t.Errorf("enclosingWorkspaceRoot(%s) = %q, %v; want %q", dir, got, err, root)
		}
	}
	// Outside every instance the checkout is its own workspace root.
	lone := filepath.Join(t.TempDir(), "dot-niwa")
	if err := os.MkdirAll(filepath.Join(lone, ".niwa"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lone, ".niwa", "workspace.toml"), []byte("\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := enclosingWorkspaceRoot(lone); err != nil || got != lone {
		t.Errorf("enclosingWorkspaceRoot(%s) = %q, %v; want %q", lone, got, err, lone)
	}

	// An instance reached through a link from under another directory
	// holding .niwa/workspace.toml is refused, not given that directory.
	other := t.TempDir()
	if err := os.MkdirAll(filepath.Join(other, ".niwa"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, ".niwa", "workspace.toml"), []byte("\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "alpha"), filepath.Join(other, "alpha")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	for _, dir := range []string{filepath.Join(other, "alpha"), filepath.Join(other, "alpha", "public", "dot-niwa")} {
		if got, err := enclosingWorkspaceRoot(dir); err == nil || !strings.Contains(err.Error(), "through a link") {
			t.Errorf("enclosingWorkspaceRoot(%s) = %q, %v; want a refusal naming the link", dir, got, err)
		}
	}
}

// A refresh can put the new .niwa in place and remove .niwa.prev between the
// lookup's two looks, so neither is found. The workspace is still there: the
// answer is its root, not none and not the root of a workspace around it.
func TestEnclosingWorkspaceRoot_RefreshFinishedBetweenLooks(t *testing.T) {
	for name, outer := range map[string]bool{"no workspace around it": false, "inside another workspace": true} {
		t.Run(name, func(t *testing.T) {
			around := t.TempDir()
			if outer {
				writeTestFile(t, filepath.Join(around, ".niwa", "workspace.toml"), "\n")
			}
			root := filepath.Join(around, "inner")
			configDir := filepath.Join(root, ".niwa")
			prevDir := filepath.Join(root, ".niwa.prev")
			writeTestFile(t, filepath.Join(prevDir, "workspace.toml"), "\n")

			release := filepath.Join(t.TempDir(), "release")
			t.Setenv("NIWA_TEST_FAULT", "hold:"+release+"@"+enclosingPrevCheckMark)
			t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })
			type answer struct {
				root string
				err  error
			}
			got := make(chan answer, 1)
			go func() {
				// From the root itself, so the first look held is at the
				// directory being refreshed.
				r, err := enclosingWorkspaceRoot(root)
				got <- answer{r, err}
			}()
			// The lookup has missed .niwa and not yet looked for .niwa.prev.
			for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
				if _, err := os.Stat(release + ".held"); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the lookup never reached its second look")
				}
			}
			writeTestFile(t, filepath.Join(configDir, "workspace.toml"), "\n")
			if err := os.RemoveAll(prevDir); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(release, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			select {
			case a := <-got:
				if a.err != nil || a.root != root {
					t.Errorf("enclosingWorkspaceRoot(%s) = %q, %v; want %q", root, a.root, a.err, root)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the lookup didn't return after the release")
			}
		})
	}
}
