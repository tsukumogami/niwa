package workspace

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

func TestEnsureOverlaySnapshot_FirstCloneReportsFresh(t *testing.T) {
	tmp := t.TempDir()
	remote := overlaysyncMakeBareRepo(t, filepath.Join(tmp, "remote"), "workspace-overlay.toml", `name = "demo"`)
	dir := filepath.Join(tmp, "snapshot")

	wasFresh, _, err := EnsureOverlaySnapshot(context.Background(), remote, dir, nil, nil)
	if err != nil {
		t.Fatalf("EnsureOverlaySnapshot: %v", err)
	}
	if !wasFresh {
		t.Error("expected wasFreshClone=true on initial materialization")
	}
	if !provenanceMarkerExists(dir) {
		t.Error("expected provenance marker after fresh materialization")
	}
}

func TestEnsureOverlaySnapshot_RefreshReportsNotFresh(t *testing.T) {
	tmp := t.TempDir()
	remote := overlaysyncMakeBareRepo(t, filepath.Join(tmp, "remote"), "workspace-overlay.toml", `name = "demo"`)
	dir := filepath.Join(tmp, "snapshot")

	if _, _, err := EnsureOverlaySnapshot(context.Background(), remote, dir, nil, nil); err != nil {
		t.Fatalf("seed: %v", err)
	}

	wasFresh, _, err := EnsureOverlaySnapshot(context.Background(), remote, dir, nil, nil)
	if err != nil {
		t.Fatalf("EnsureOverlaySnapshot refresh: %v", err)
	}
	if wasFresh {
		t.Error("expected wasFreshClone=false on subsequent refresh")
	}
}

func TestEnsureOverlaySnapshot_BadURLReportsFreshClone(t *testing.T) {
	tmp := t.TempDir()
	dir := filepath.Join(tmp, "snapshot")

	wasFresh, _, err := EnsureOverlaySnapshot(context.Background(), "/does/not/exist/as/a/repo", dir, nil, nil)
	if err == nil {
		t.Error("expected error for invalid URL, got nil")
	}
	if !wasFresh {
		t.Error("expected wasFreshClone=true so caller knows to silently skip")
	}
}

// overlaysyncMakeBareRepo creates a bare git repo at dir, populated
// with a single commit containing filename:content. Returns the
// file:// URL for the bare repo. Used by tests that need a real
// remote without network access.
func overlaysyncMakeBareRepo(t *testing.T, dir, filename, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		t.Fatal(err)
	}
	overlaysyncGitRun(t, "", "init", "--bare", "--initial-branch=main", dir)

	work := filepath.Join(filepath.Dir(dir), "work-"+filepath.Base(dir))
	overlaysyncGitRun(t, "", "clone", dir, work)
	if err := os.WriteFile(filepath.Join(work, filename), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	overlaysyncGitRun(t, work, "config", "user.email", "test@test.com")
	overlaysyncGitRun(t, work, "config", "user.name", "Test")
	overlaysyncGitRun(t, work, "add", filename)
	overlaysyncGitRun(t, work, "commit", "-m", "init")
	overlaysyncGitRun(t, work, "push", "origin", "main")

	return "file://" + dir
}

func overlaysyncGitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	if dir != "" {
		args = append([]string{"-C", dir}, args...)
	}
	cmd := exec.Command("git", args...)
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
}

// TestSyncOverlay checks a commit pushed to the overlay reaches its snapshot,
// that a workspace set to have no overlay fetches none, and which failures are
// reported.
func TestSyncOverlay(t *testing.T) {
	setup := func(t *testing.T) (root, remote, snapshot string) {
		t.Helper()
		tmp := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "xdg"))
		remote = overlaysyncMakeBareRepo(t, filepath.Join(tmp, "remote"), "workspace-overlay.toml", "old")
		dir, err := config.OverlayDir(remote)
		if err != nil {
			t.Fatal(err)
		}
		return filepath.Join(tmp, "root"), remote, filepath.Join(dir, "workspace-overlay.toml")
	}
	save := func(t *testing.T, root string, state *InstanceState) {
		t.Helper()
		if err := SaveState(root, state); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("a pushed commit reaches the snapshot", func(t *testing.T) {
		root, remote, snapshot := setup(t)
		save(t, root, &InstanceState{OverlayURL: remote})
		work := filepath.Join(filepath.Dir(root), "work-remote")
		for i, want := range []string{"old", "new"} {
			if i > 0 {
				if err := os.WriteFile(filepath.Join(work, "workspace-overlay.toml"), []byte(want), 0o644); err != nil {
					t.Fatal(err)
				}
				overlaysyncGitRun(t, work, "commit", "-am", "change")
				overlaysyncGitRun(t, work, "push", "origin", "main")
			}
			if err := SyncOverlay(context.Background(), root, "", nil, nil); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(snapshot)
			if err != nil || string(got) != want {
				t.Errorf("sync %d: snapshot holds %q (err %v), want %q", i, got, err, want)
			}
		}
	})

	t.Run("no overlay", func(t *testing.T) {
		root, remote, snapshot := setup(t)
		save(t, root, &InstanceState{OverlayURL: remote, NoOverlay: true})
		if err := SyncOverlay(context.Background(), root, "", nil, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(snapshot); !os.IsNotExist(err) {
			t.Errorf("the overlay was fetched (stat err %v)", err)
		}
	})

	t.Run("a recorded overlay that can't be fetched is an error", func(t *testing.T) {
		root, remote, _ := setup(t)
		save(t, root, &InstanceState{OverlayURL: remote + "-gone"})
		if err := SyncOverlay(context.Background(), root, "", nil, nil); err == nil {
			t.Error("no error")
		}
	})

	t.Run("an overlay found by convention", func(t *testing.T) {
		tmp := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "xdg"))
		root, source := filepath.Join(tmp, "root"), "file://"+filepath.Join(tmp, "ws.git")
		if err := SyncOverlay(context.Background(), root, source, nil, nil); err != nil {
			t.Errorf("with nothing at the address: %v", err)
		}
		url, ok := config.DeriveOverlayURL(source)
		if !ok {
			t.Fatalf("no convention overlay for %s", source)
		}
		remote := strings.TrimPrefix(url, "file://")
		overlaysyncMakeBareRepo(t, remote, "workspace-overlay.toml", "old")
		dir, err := config.OverlayDir(url)
		if err != nil {
			t.Fatal(err)
		}
		work := filepath.Join(tmp, "work-"+filepath.Base(remote))
		for i, want := range []string{"old", "new"} {
			if i > 0 {
				if err := os.WriteFile(filepath.Join(work, "workspace-overlay.toml"), []byte(want), 0o644); err != nil {
					t.Fatal(err)
				}
				overlaysyncGitRun(t, work, "commit", "-am", "change")
				overlaysyncGitRun(t, work, "push", "origin", "main")
			}
			if err := SyncOverlay(context.Background(), root, source, nil, nil); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(dir, "workspace-overlay.toml"))
			if err != nil || string(got) != want {
				t.Errorf("sync %d: snapshot holds %q (err %v), want %q", i, got, err, want)
			}
		}
		if err := os.Rename(remote, remote+"-gone"); err != nil {
			t.Fatal(err)
		}
		if err := SyncOverlay(context.Background(), root, source, nil, nil); err == nil {
			t.Error("no error for an overlay that was cloned before and is gone now")
		}
	})

	t.Run("a root with no state and no source has none", func(t *testing.T) {
		root, _, _ := setup(t)
		if err := SyncOverlay(context.Background(), root, "", nil, nil); err != nil {
			t.Error(err)
		}
	})
}
