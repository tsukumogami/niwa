package workspace

import (
	"context"
	"reflect"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

// createWithheld runs CreateWith with WithholdTrust for the fixture's default
// instance and fails on an error.
func (f *trustFixture) createWithheld(t *testing.T, cfg *config.WorkspaceConfig) {
	t.Helper()
	f.instance(t, cfg.Workspace.Name)
	f.freshOutput()
	if _, err := f.applier.CreateWith(context.Background(), cfg, f.niwaDir, f.workspaceRoot, cfg.Workspace.Name, CreateOptions{WithholdTrust: true}); err != nil {
		t.Fatalf("CreateWith: %v\n%s", err, f.out.String())
	}
}

// assertNoTrustGranted fails if the instance or its repository is trusted in
// the developer's Claude config, recorded as trusted, or approves a server.
func (f *trustFixture) assertNoTrustGranted(t *testing.T) {
	t.Helper()
	assertNoFile(t, f.claudeJSON)
	if g := grantOf(t, f.instanceRoot); g != nil {
		t.Errorf("instance grant recorded: %+v", g)
	}
	if gs := repoGrantsOf(t, f.instanceRoot); len(gs) != 0 {
		t.Errorf("repository grants recorded: %+v", gs)
	}
	if names, ok := repoApprovals(t, f.repoDir()); ok {
		t.Errorf("repository approves servers %v", names)
	}
}

// A create that withholds trust leaves the developer's Claude config alone,
// records no grant and approves no server, whether the workspace config or
// its overlay turned trust_instances on; the same config through plain
// Create grants all three.
func TestClaudeTrust_WithheldCreateGrantsNothing(t *testing.T) {
	t.Run("base config", func(t *testing.T) {
		f := newTrustFixture(t)
		f.createWithheld(t, f.writeConfig(t, trustOn+docsServerTOML))
		f.assertNoTrustGranted(t)
	})

	t.Run("overlay", func(t *testing.T) {
		f := newTrustFixture(t)
		f.withOverlay(t, trustOn)
		f.createWithheld(t, f.writeConfig(t, docsServerTOML))
		f.assertNoTrustGranted(t)
	})

	t.Run("plain create still grants", func(t *testing.T) {
		f := newTrustFixture(t)
		f.mustCreate(t, f.writeConfig(t, trustOn+docsServerTOML))
		if _, ok := entryAt(t, f.claudeJSON, trustKey(t, f.instanceRoot)); !ok {
			t.Error("plain create wrote no entry for the instance")
		}
		if grantOf(t, f.instanceRoot) == nil {
			t.Error("plain create recorded no instance grant")
		}
		if names, ok := repoApprovals(t, f.repoDir()); !ok || !reflect.DeepEqual(names, []string{"docs"}) {
			t.Errorf("plain create approvals = %v (present %v), want [docs]", names, ok)
		}
	})
}
