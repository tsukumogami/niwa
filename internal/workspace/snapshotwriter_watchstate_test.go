package workspace

import (
	"context"
	"testing"
)

// TestEnsureConfigSnapshot_WatchStateWinsOverSourceSuppliedNames: once a
// snapshot has a manifest, a local path the source starts supplying is a
// conflict, and the refresh refuses. watch-handled and watch/ are niwa watch's
// own state, not a user's stray files, so a config repo that grows a watch/
// directory or a watch-handled file must not stop every refresh until someone
// moves the handled set away. Local state wins, as it does for sessions/.
func TestEnsureConfigSnapshot_WatchStateWinsOverSourceSuppliedNames(t *testing.T) {
	_, configDir := planSnapshotWorkspace(t)
	refreshWithManifest(t, configDir, "oid-1", map[string]string{"workspace.toml": "name = one"})

	const handled = "# niwa-watch-state v2 semantics=level\nacme/widgets#42@0123456789abcdef0123456789abcdef01234567\n"
	const record = `{"handle": "acme-widgets-42"}`
	writeLocal(t, configDir, "watch-handled", handled, 0o644)
	writeLocal(t, configDir, "watch/acme-widgets-42.json", record, 0o644)

	if err := EnsureConfigSnapshot(context.Background(), configDir,
		upstreamFetcher(t, "oid-2", map[string]string{
			"workspace.toml":             "name = two",
			"watch-handled":              "from the source",
			"watch/acme-widgets-42.json": "from the source",
		}), nil); err != nil {
		t.Fatalf("refresh refused over niwa watch's own state: %v", err)
	}
	if got := readLocal(t, configDir, "workspace.toml"); got != "name = two" {
		t.Fatalf("refresh did not swap in the new snapshot: %q", got)
	}
	if got := readLocal(t, configDir, "watch-handled"); got != handled {
		t.Errorf("watch-handled = %q, want the local handled set", got)
	}
	if got := readLocal(t, configDir, "watch/acme-widgets-42.json"); got != record {
		t.Errorf("staged record = %q, want the local record", got)
	}
}
