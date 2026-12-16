package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// These tests drive destroyedRegistryEntries directly, removing the root by
// hand, to cover the root spellings a destroy must recognise and the destroy
// that keeps its root. HOME and XDG_CONFIG_HOME point at temp directories.

func seedRegistry(t *testing.T, entries map[string]string) string {
	t.Helper()
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("HOME", t.TempDir())
	var b strings.Builder
	b.WriteString("[registry]\n")
	for _, name := range []string{"direct", "leaflink", "parentlink", "other"} {
		root, ok := entries[name]
		if !ok {
			continue
		}
		fmt.Fprintf(&b, "  [registry.%s]\n    source = %q\n    root = %q\n",
			name, filepath.Join(root, ".niwa", "workspace.toml"), root)
	}
	path := filepath.Join(cfgHome, "niwa", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// symlinkedRoots makes a workspace root and two other spellings of it: a
// symlink to the root itself, and the root reached through a symlinked parent.
func symlinkedRoots(t *testing.T) (root, leafLink, parentLink, other string) {
	t.Helper()
	base := canonicalTempDir(t)
	realDir := filepath.Join(base, "real")
	root = filepath.Join(realDir, "ws")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	leafLink = filepath.Join(base, "ws-link")
	if err := os.Symlink(root, leafLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDir, filepath.Join(base, "via")); err != nil {
		t.Fatal(err)
	}
	parentLink = filepath.Join(base, "via", "ws")
	other = filepath.Join(base, "other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	return root, leafLink, parentLink, other
}

func TestDestroyedRegistryEntriesMatchEverySpellingOfTheRoot(t *testing.T) {
	root, leafLink, parentLink, other := symlinkedRoots(t)
	path := seedRegistry(t, map[string]string{
		"direct": root, "leaflink": leafLink, "parentlink": parentLink, "other": other,
	})

	entries := registryEntriesFor(root)
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	var errOut bytes.Buffer
	entries.remove(&errOut)

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"direct", "leaflink", "parentlink"} {
		if strings.Contains(string(got), "[registry."+name+"]") {
			t.Errorf("entry %s survived:\n%s\nstderr:\n%s", name, got, errOut.String())
		}
	}
	if !strings.Contains(string(got), "[registry.other]") {
		t.Errorf("the other workspace's entry went:\n%s", got)
	}
}

func TestDestroyedRegistryEntriesKeptWhileTheRootRemains(t *testing.T) {
	root, _, _, _ := symlinkedRoots(t)
	path := seedRegistry(t, map[string]string{"direct": root})
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	var errOut bytes.Buffer
	registryEntriesFor(root).remove(&errOut)

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("a destroy that kept its root changed the config:\n%s", after)
	}
	if errOut.Len() != 0 {
		t.Errorf("unexpected output: %q", errOut.String())
	}
}

// A destroyed workspace whose entry is an inline table under [registry] keeps
// it: the config is left byte for byte and destroy warns with the refusal.
func TestDestroyedRegistryEntriesInlineEntryWarns(t *testing.T) {
	root, _, _, _ := symlinkedRoots(t)
	path := seedRegistry(t, nil)
	content := fmt.Sprintf("# kept by hand\n[registry]\n  inline = { source = %q, root = %q }\n",
		filepath.Join(root, ".niwa", "workspace.toml"), root)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	entries := registryEntriesFor(root)
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}

	var errOut bytes.Buffer
	entries.remove(&errOut)

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != content {
		t.Errorf("the config changed:\n%s", got)
	}
	if !strings.Contains(errOut.String(), "warning:") || !strings.Contains(errOut.String(), "couldn't be edited safely") {
		t.Errorf("stderr = %q; want the refusal as a warning", errOut.String())
	}
}
