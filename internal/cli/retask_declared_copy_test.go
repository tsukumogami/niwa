package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/pluginstore"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// These tests cover resume and retask checking a declared plugin's copy
// again: the record keeps the path apply listed, and each wake resolves it as
// it stands then and runs dispatch's check on what it resolves to.

// managedDemoCopy points the workspace root's managed copy of the repo "app"
// at a checkout id holding a "demo" plugin, creating the checkout, the way
// apply moves the current link on an update. It returns the path apply lists,
// through the current link.
func managedDemoCopy(t *testing.T, root, id string) string {
	t.Helper()
	market := filepath.Join(root, workspace.StateDir, "marketplaces", "app")
	envTestPluginDir(t, market, filepath.Join("checkouts", id, "plugins", "demo"), "demo")
	current := filepath.Join(market, workspace.ManagedMarketplaceCurrentLink)
	if err := os.Remove(current); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(market, workspace.ManagedMarketplaceCheckoutsDir, id), current); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(current, "plugins", "demo")
}

// giveInstanceRepo records the repo "app" in the instance's state, as create
// does for an instance that cloned it.
func giveInstanceRepo(t *testing.T, inst string) {
	t.Helper()
	st, err := workspace.LoadState(inst)
	if err != nil {
		t.Fatal(err)
	}
	st.Repos = map[string]workspace.RepoState{"app": {}}
	if err := workspace.SaveState(inst, st); err != nil {
		t.Fatal(err)
	}
}

// relink points the link at path to target.
func relink(t *testing.T, path, target string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

// TestRetaskDeclaredCopyAfterApplyReplacedTheCheckout: a worker dispatched
// with the managed copy of a repo: marketplace is retasked after apply has
// moved the current link to a new checkout and removed the old one. The
// record names the current link, so the retask follows it to the new copy,
// which passes the check, and wakes the worker with the bare wake.
func TestRetaskDeclaredCopyAfterApplyReplacedTheCheckout(t *testing.T) {
	bin, _, _ := envResumeDirs(t)
	var listed string
	rf := newRetaskFixture(t, func(rf *retaskFixture, s *retaskSetup) {
		listed = managedDemoCopy(t, rf.root, "aaa")
		envRetaskSetup(t, bin, listed)(rf, s)
	})
	giveInstanceRepo(t, rf.instancePath())

	if got := managedDemoCopy(t, rf.root, "bbb"); got != listed {
		t.Fatalf("the listed path moved: %q, want %q", got, listed)
	}
	if err := os.RemoveAll(filepath.Join(rf.root, workspace.StateDir, "marketplaces", "app", workspace.ManagedMarketplaceCheckoutsDir, "aaa")); err != nil {
		t.Fatal(err)
	}

	if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
		t.Fatalf("retask after apply replaced the checkout: %v\nstderr:\n%s", err, stderr)
	}
	wakes := wakeCalls(rf.stubCalls(t))
	want := []string{"--bg", "--resume", resumeTestSessionID, "--", retaskTestPrompt}
	if len(wakes) != 1 || !slices.Equal(wakes[0], want) {
		t.Errorf("wakes %q, want one %q", wakes, want)
	}
}

// TestRetaskDeclaredCopyNowWritable: the same retask is refused, before any
// stop or wake, once the recorded path resolves somewhere the worker can
// write: the managed copy's current link moved into the instance, or an
// in-instance link into the host plugin store swapped for one to elsewhere
// in the instance.
func TestRetaskDeclaredCopyNowWritable(t *testing.T) {
	t.Run("managed copy now leads into the instance", func(t *testing.T) {
		bin, _, _ := envResumeDirs(t)
		var listed string
		rf := newRetaskFixture(t, func(rf *retaskFixture, s *retaskSetup) {
			listed = managedDemoCopy(t, rf.root, "aaa")
			envRetaskSetup(t, bin, listed)(rf, s)
		})
		giveInstanceRepo(t, rf.instancePath())
		inside := filepath.Join(rf.instancePath(), "planted")
		envTestPluginDir(t, inside, filepath.Join("plugins", "demo"), "demo")
		relink(t, filepath.Join(rf.root, workspace.StateDir, "marketplaces", "app", workspace.ManagedMarketplaceCurrentLink), inside)

		_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
		msg := assertRefusal(t, err, resumeTestInstance, clidoc.ReasonEnvironmentUnusable)
		if want := `plugin "demo": its copy`; !strings.Contains(msg, want) {
			t.Errorf("refusal doesn't name the plugin's copy (%q): %s", want, msg)
		}
		rf.assertNoAction(t)
		rf.assertStoresUnchanged(t)
	})

	t.Run("in-instance link now leads elsewhere in the instance", func(t *testing.T) {
		bin, _, _ := envResumeDirs(t)
		var listed, link string
		rf := newRetaskFixture(t, func(rf *retaskFixture, s *retaskSetup) {
			link = filepath.Join(rf.instancePath(), ".niwa", "marketplaces", "demo-market")
			listed = filepath.Join(link, "plugins", "demo")
			envRetaskSetup(t, bin, listed)(rf, s)
		})
		release := filepath.Join(pluginstore.Dir(rf.home, rf.root), "demo-release")
		envTestPluginDir(t, release, filepath.Join("plugins", "demo"), "demo")
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(release, link); err != nil {
			t.Fatal(err)
		}

		// As apply left it, the retask passes the check.
		if err := checkRecordedEnvironmentDirs(verbRetask, resumeTestInstance, rf.instancePath(), rf.rec); err != nil {
			t.Fatalf("the link into the host plugin store was refused: %v", err)
		}

		inside := filepath.Join(rf.instancePath(), "planted")
		envTestPluginDir(t, inside, filepath.Join("plugins", "demo"), "demo")
		relink(t, link, inside)

		_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
		msg := assertRefusal(t, err, resumeTestInstance, clidoc.ReasonEnvironmentUnusable)
		if want := "inside the instance, where the worker can write it"; !strings.Contains(msg, want) {
			t.Errorf("refusal doesn't say the worker can write the copy (%q): %s", want, msg)
		}
		rf.assertNoAction(t)
		rf.assertStoresUnchanged(t)
	})
}
