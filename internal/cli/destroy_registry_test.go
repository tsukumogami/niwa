package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// A whole-workspace destroy takes the workspace's registry entries with it:
// every name whose root is the destroyed root, and nothing else in the
// developer's config. These tests point HOME and XDG_CONFIG_HOME at temp
// directories; the real config is never read or written.

// registryFixture is a machine config holding two names for the destroyed
// root, an entry for another workspace, a comment and a [global] key this
// build has no field for. keep is the file as it must read after the destroy.
type registryFixture struct {
	path string
	keep string
}

func seedDestroyRegistry(t *testing.T, root string) registryFixture {
	t.Helper()
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("HOME", t.TempDir())
	other := canonicalTempDir(t)

	head := "# machine config, edited by hand\n" +
		"[global]\n" +
		"  clone_protocol = \"https\"\n" +
		"  # a key a newer niwa wrote\n" +
		"  some_future_key = true\n" +
		"\n" +
		"[registry]\n"
	testws := fmt.Sprintf("  [registry.testws]\n    source = %q\n    root = %q\n",
		filepath.Join(root, ".niwa", "workspace.toml"), root)
	otherws := fmt.Sprintf("  [registry.otherws]\n    source = %q\n    root = %q\n",
		filepath.Join(other, ".niwa", "workspace.toml"), other)
	alias := fmt.Sprintf("  [registry.alias]\n    source = %q\n    root = %q\n",
		filepath.Join(root, ".niwa", "workspace.toml"), root+"/")

	path := filepath.Join(cfgHome, "niwa", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(head+alias+testws+otherws), 0o600); err != nil {
		t.Fatal(err)
	}
	return registryFixture{path: path, keep: head + otherws}
}

func (f registryFixture) assertDestroyRemovedEntries(t *testing.T, stderr string) {
	t.Helper()
	got, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatalf("reading the config after destroy: %v", err)
	}
	if string(got) != f.keep {
		t.Errorf("destroy leaves its entry in the user's niwa config, or changed something else in it.\ngot:\n%s\nwant:\n%s\nstderr:\n%s", got, f.keep, stderr)
	}
}

func stubNoSchedule(t *testing.T) {
	t.Helper()
	prev := destroyRemoveSchedule
	destroyRemoveSchedule = func(context.Context, io.Writer, io.Writer, string) error { return nil }
	t.Cleanup(func() { destroyRemoveSchedule = prev })
}

func TestDestroyWorkspaceRemovesItsRegistryEntries(t *testing.T) {
	root := destroyTestSetup(t, []string{"alpha"})
	fixture := seedDestroyRegistry(t, root)
	stubNoSchedule(t)
	installFakeClaudeSessions(t, &fakeClaudeSessions{})
	chdirTo(t, root)
	stderr := quietDestroyCmd()
	setDestroyFlags(t, false, true, "testws")

	if err := runDestroy(destroyCmd, nil); err != nil {
		t.Fatalf("destroy --workspace: %v\n%s", err, stderr.String())
	}
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		t.Fatalf("the workspace root survived: %v", err)
	}
	fixture.assertDestroyRemovedEntries(t, stderr.String())
}

func TestDestroyEmptyWorkspaceRemovesItsRegistryEntries(t *testing.T) {
	root := destroyTestSetup(t, nil)
	fixture := seedDestroyRegistry(t, root)
	stubNoSchedule(t)
	installFakeClaudeSessions(t, &fakeClaudeSessions{})
	chdirTo(t, root)
	stderr := quietDestroyCmd()
	setDestroyFlags(t, false, false, "")

	if err := runDestroy(destroyCmd, nil); err != nil {
		t.Fatalf("destroy of an empty workspace: %v\n%s", err, stderr.String())
	}
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		t.Fatalf("the workspace root survived: %v", err)
	}
	fixture.assertDestroyRemovedEntries(t, stderr.String())
}
