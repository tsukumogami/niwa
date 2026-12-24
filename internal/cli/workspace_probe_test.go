package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/sessionlist"
)

// probeWriteFile writes body at path, making its parent directories.
func probeWriteFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// probeWorkspace makes a folder holding a workspace config and returns it.
func probeWorkspace(t *testing.T) string {
	t.Helper()
	root := canonicalTempDir(t)
	probeWriteFile(t, filepath.Join(root, config.ConfigDir, config.ConfigFile), "[workspace]\nname = \"ws\"\n")
	return root
}

// probeMidRefresh makes a folder a config refresh left between its two
// renames: no .niwa/workspace.toml, .niwa.prev/workspace.toml present.
func probeMidRefresh(t *testing.T) string {
	t.Helper()
	root := canonicalTempDir(t)
	probeWriteFile(t, filepath.Join(root, config.ConfigDir+config.PrevSuffix, config.ConfigFile), "[workspace]\nname = \"ws\"\n")
	return root
}

// probeUnreadable makes a folder the current user can't list, skipping the
// test when permissions don't hold (running as root).
func probeUnreadable(t *testing.T) string {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("permission bits don't bind root")
	}
	root := probeWorkspace(t)
	if err := os.Chmod(root, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o755) })
	return root
}

// probeTree records every path under root with its mode, size and
// modification time, so a test can tell the tree didn't change.
func probeTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out[p] = fmt.Sprintf("%v %d %d", info.Mode(), info.Size(), info.ModTime().UnixNano())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestProbeWorkspaceRoot(t *testing.T) {
	for _, tc := range []struct {
		name string
		root func(t *testing.T) string
		want string
	}{
		{"ok", probeWorkspace, clidoc.RowOK},
		{"root missing", func(t *testing.T) string { return filepath.Join(canonicalTempDir(t), "gone") }, clidoc.RowRootMissing},
		{"root unreadable", probeUnreadable, clidoc.RowRootUnreadable},
		{"mid refresh", probeMidRefresh, clidoc.RowMidRefresh},
		{"empty folder", func(t *testing.T) string { return canonicalTempDir(t) }, clidoc.RowNotAWorkspace},
		{"config dir without a config", func(t *testing.T) string {
			root := canonicalTempDir(t)
			probeWriteFile(t, filepath.Join(root, config.ConfigDir, "other.toml"), "x")
			return root
		}, clidoc.RowNotAWorkspace},
		{"a file, not a folder", func(t *testing.T) string {
			p := filepath.Join(canonicalTempDir(t), "file")
			probeWriteFile(t, p, "x")
			return p
		}, clidoc.RowNotAWorkspace},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := sessionlist.ProbeWorkspaceRoot(tc.root(t)); got != tc.want {
				t.Errorf("ProbeWorkspaceRoot = %q, want %q", got, tc.want)
			}
		})
	}
}

// probeRegistry points niwa's global config at a fresh file holding body.
func probeRegistry(t *testing.T, body string) {
	t.Helper()
	xdg := canonicalTempDir(t)
	t.Setenv("XDG_CONFIG_HOME", xdg)
	if body != "" {
		probeWriteFile(t, filepath.Join(xdg, "niwa", "config.toml"), body)
	}
}

// probeEntry is a registry entry for root under name.
func probeEntry(name, root string) string {
	return fmt.Sprintf("[registry.%s]\nsource = \"%s/.niwa/workspace.toml\"\nroot = %q\n\n", name, root, root)
}

// probeWorkspaceUnknown fails the test unless err is a workspace-unknown
// refusal whose detail holds every one of words.
func probeWorkspaceUnknown(t *testing.T, err error, words ...string) {
	t.Helper()
	var wu *workspaceUnknownError
	if !errors.As(err, &wu) {
		t.Fatalf("error = %v (%T), want workspace-unknown", err, err)
	}
	if wu.RefusalReason() != clidoc.ReasonWorkspaceUnknown {
		t.Errorf("reason = %q, want %q", wu.RefusalReason(), clidoc.ReasonWorkspaceUnknown)
	}
	for _, w := range words {
		if !strings.Contains(wu.Detail, w) {
			t.Errorf("detail %q doesn't name %q", wu.Detail, w)
		}
	}
}

func TestResolveWorkspaceFlagFindsARegisteredRoot(t *testing.T) {
	root := probeWorkspace(t)
	probeRegistry(t, probeEntry("alpha", root))

	link := filepath.Join(canonicalTempDir(t), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{root, "alpha", link, root + "/"} {
		got, err := resolveWorkspaceFlag(value)
		if err != nil {
			t.Errorf("resolveWorkspaceFlag(%q): %v", value, err)
			continue
		}
		if got != root {
			t.Errorf("resolveWorkspaceFlag(%q) = %q, want %q", value, got, root)
		}
	}
}

// A root registered through a symlink is the same root as its target.
func TestResolveWorkspaceFlagCanonicalisesTheRegisteredRoot(t *testing.T) {
	root := probeWorkspace(t)
	link := filepath.Join(canonicalTempDir(t), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	probeRegistry(t, probeEntry("linked", link))

	for _, value := range []string{root, link, "linked"} {
		got, err := resolveWorkspaceFlag(value)
		if err != nil {
			t.Errorf("resolveWorkspaceFlag(%q): %v", value, err)
			continue
		}
		if got != root {
			t.Errorf("resolveWorkspaceFlag(%q) = %q, want %q", value, got, root)
		}
	}
}

func TestResolveWorkspaceFlagRefusesWhatTheRegistryDoesntHold(t *testing.T) {
	root := probeWorkspace(t)
	probeRegistry(t, probeEntry("alpha", root))

	// A folder holding a valid workspace config that isn't registered.
	unregistered := probeWorkspace(t)
	_, err := resolveWorkspaceFlag(unregistered)
	probeWorkspaceUnknown(t, err)

	// A path inside a registered root isn't the root.
	_, err = resolveWorkspaceFlag(filepath.Join(root, config.ConfigDir))
	probeWorkspaceUnknown(t, err)

	_, err = resolveWorkspaceFlag("no-such-name")
	probeWorkspaceUnknown(t, err)

	var out bytes.Buffer
	got := emitRefusalIfJSON(true, &out, "stop", map[string]string{"workspace": "no-such-name"}, err)
	if got != err {
		t.Errorf("emitRefusalIfJSON returned %v, want the same error value", got)
	}
	if doc := decodeRefusal(t, out.Bytes()); doc.Reason != clidoc.ReasonWorkspaceUnknown {
		t.Errorf("reason = %q, want %q", doc.Reason, clidoc.ReasonWorkspaceUnknown)
	}
}

func TestResolveWorkspaceFlagRefusesARootThatIsntOK(t *testing.T) {
	for _, tc := range []struct {
		name string
		root func(t *testing.T) string
		want string
	}{
		{"root missing", func(t *testing.T) string { return filepath.Join(canonicalTempDir(t), "gone") }, clidoc.RowRootMissing},
		{"root unreadable", probeUnreadable, clidoc.RowRootUnreadable},
		{"mid refresh", probeMidRefresh, clidoc.RowMidRefresh},
		{"not a workspace", func(t *testing.T) string { return canonicalTempDir(t) }, clidoc.RowNotAWorkspace},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := tc.root(t)
			probeRegistry(t, probeEntry("alpha", root))
			for _, value := range []string{root, "alpha"} {
				_, err := resolveWorkspaceFlag(value)
				probeWorkspaceUnknown(t, err, tc.want)
			}
		})
	}
}

func TestResolveWorkspaceFlagRefusesAnUnusableGlobalConfig(t *testing.T) {
	root := probeWorkspace(t)

	t.Run("invalid", func(t *testing.T) {
		probeRegistry(t, "this is [not toml\n")
		for _, value := range []string{root, "alpha"} {
			_, err := resolveWorkspaceFlag(value)
			probeWorkspaceUnknown(t, err)
		}
	})
	t.Run("unreadable", func(t *testing.T) {
		probeRegistry(t, "")
		// The config file's path is a directory, so reading it fails.
		if err := os.MkdirAll(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "niwa", "config.toml"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, value := range []string{root, "alpha"} {
			_, err := resolveWorkspaceFlag(value)
			probeWorkspaceUnknown(t, err)
		}
	})
	t.Run("missing", func(t *testing.T) {
		probeRegistry(t, "")
		_, err := resolveWorkspaceFlag(root)
		probeWorkspaceUnknown(t, err)
	})
}

// A registered root left mid-refresh is refused and left exactly as it was:
// .niwa.prev stays, no file is created and no lock file appears.
func TestResolveWorkspaceFlagLeavesAMidRefreshRootAlone(t *testing.T) {
	root := probeMidRefresh(t)
	probeRegistry(t, probeEntry("alpha", root))
	before := probeTree(t, root)

	for _, value := range []string{root, "alpha"} {
		_, err := resolveWorkspaceFlag(value)
		probeWorkspaceUnknown(t, err, clidoc.RowMidRefresh)
	}

	after := probeTree(t, root)
	if !maps.Equal(before, after) {
		t.Errorf("the tree changed:\nbefore %v\nafter  %v", before, after)
	}
	if _, err := os.Stat(filepath.Join(root, config.ConfigDir+config.PrevSuffix, config.ConfigFile)); err != nil {
		t.Errorf(".niwa.prev is gone: %v", err)
	}
	for _, p := range []string{
		filepath.Join(root, config.ConfigDir),
		filepath.Join(root, config.ConfigDir+".lock"),
	} {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s exists after the probe (%v)", p, err)
		}
	}
}
