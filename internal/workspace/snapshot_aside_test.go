package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/source"
)

// asideWorkspace is a workspace root whose .niwa has no workspace.toml, with a
// whole configuration folder in .niwa.prev beside it.
func asideWorkspace(t *testing.T) (root, configDir string) {
	t.Helper()
	root, configDir = planSnapshotWorkspace(t)
	refreshWithManifest(t, configDir, "oid-1", map[string]string{"workspace.toml": "name = one"})
	writeLocal(t, configDir, "notes.md", "kept", 0o644)
	if err := os.Rename(configDir, configDir+config.PrevSuffix); err != nil {
		t.Fatal(err)
	}
	writeLocal(t, configDir, StateFile, "{}", 0o644)
	return root, configDir
}

// folderContents maps every path below dir to its content, directories to "/".
func folderContents(t *testing.T, dir string) map[string]string {
	t.Helper()
	got := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		if d.IsDir() {
			got[rel] = "/"
			return nil
		}
		data, err := os.ReadFile(p)
		got[rel] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func assertSameContents(t *testing.T, before, after map[string]string) {
	t.Helper()
	for p, want := range before {
		if got, ok := after[p]; !ok || got != want {
			t.Errorf("%s = %q (there: %v), want %q", p, got, ok, want)
		}
	}
	for p := range after {
		if _, ok := before[p]; !ok {
			t.Errorf("%s is new", p)
		}
	}
}

// TestRefresh_StopsWhenTheConfigIsBesideTheLiveFolder: with no workspace.toml
// in .niwa and a .niwa.prev beside it, every way into a refresh stops, changes
// neither folder, and tells the reader to compare the two.
func TestRefresh_StopsWhenTheConfigIsBesideTheLiveFolder(t *testing.T) {
	files := map[string]string{"workspace.toml": "name = two"}
	src := source.Source{Owner: "org", Repo: "repo"}
	marker := Provenance{SourceURL: "org/repo", Owner: "org", Repo: "repo", ResolvedCommit: "old-oid", FetchedAt: time.Now(), FetchMechanism: "github-tarball"}

	cases := []struct {
		name    string
		prepare func(t *testing.T, configDir string)
		refresh func(t *testing.T, configDir string) error
	}{
		{
			name: "a folder with state only",
			refresh: func(t *testing.T, configDir string) error {
				return EnsureConfigSnapshot(context.Background(), configDir, upstreamFetcher(t, "oid-2", files), nil)
			},
		},
		{
			name:    "a snapshot without workspace.toml",
			prepare: func(t *testing.T, configDir string) { mustWriteMarker(t, configDir, marker) },
			refresh: func(t *testing.T, configDir string) error {
				return EnsureConfigSnapshot(context.Background(), configDir, upstreamFetcher(t, "oid-2", files), nil)
			},
		},
		{
			name: "a working tree without workspace.toml",
			prepare: func(t *testing.T, configDir string) {
				if err := os.Mkdir(filepath.Join(configDir, ".git"), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			refresh: func(t *testing.T, configDir string) error {
				return EnsureConfigSnapshot(context.Background(), configDir, upstreamFetcher(t, "oid-2", files), nil)
			},
		},
		{
			name: "a .niwa.prev without workspace.toml either",
			prepare: func(t *testing.T, configDir string) {
				if err := os.Remove(filepath.Join(configDir+config.PrevSuffix, config.ConfigFile)); err != nil {
					t.Fatal(err)
				}
			},
			refresh: func(t *testing.T, configDir string) error {
				return EnsureConfigSnapshot(context.Background(), configDir, upstreamFetcher(t, "oid-2", files), nil)
			},
		},
		{
			name: "from a source",
			refresh: func(t *testing.T, configDir string) error {
				_, err := MaterializeFromSource(context.Background(), src, "org/repo", configDir, config.TeamConfigMarkerSet(),
					upstreamFetcher(t, "oid-2", map[string]string{".niwa/": "", ".niwa/workspace.toml": "name = two"}), nil)
				return err
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, configDir := asideWorkspace(t)
			if tc.prepare != nil {
				tc.prepare(t, configDir)
			}
			before := folderContents(t, root)

			err := tc.refresh(t, configDir)
			if !errors.Is(err, config.ErrConfigAside) {
				t.Fatalf("refresh = %v, want ErrConfigAside", err)
			}
			assertSameContents(t, before, folderContents(t, root))
			assertComparesBothFolders(t, err.Error(), configDir)
		})
	}
}

// assertComparesBothFolders checks what a person reads: both folders by path,
// the advice to compare them first, and nothing to run or remove.
func assertComparesBothFolders(t *testing.T, msg, configDir string) {
	t.Helper()
	prev := configDir + config.PrevSuffix
	if !strings.Contains(msg, prev) || !strings.Contains(strings.ReplaceAll(msg, prev, ""), configDir) {
		t.Errorf("the message should name %s and %s: %s", configDir, prev, msg)
	}
	if !strings.Contains(msg, "compare them before anything is moved") || !strings.Contains(msg, "decide which one to keep") {
		t.Errorf("the message should say to compare the folders first: %s", msg)
	}
	for _, word := range []string{"rm ", "mv ", "delete", "remove", "`"} {
		if strings.Contains(strings.ToLower(msg), word) {
			t.Errorf("the message holds %q: %s", word, msg)
		}
	}
}

// TestRefresh_ClearsALeftoverBesideAWholeConfig: a .niwa.prev beside a .niwa
// that has its workspace.toml is what a finished swap leaves, and the next
// refresh clears it as before.
func TestRefresh_ClearsALeftoverBesideAWholeConfig(t *testing.T) {
	_, configDir := planSnapshotWorkspace(t)
	refreshWithManifest(t, configDir, "oid-1", map[string]string{"workspace.toml": "name = one"})
	writeLocal(t, configDir+config.PrevSuffix, "workspace.toml", "name = zero", 0o644)

	refreshWithManifest(t, configDir, "oid-2", map[string]string{"workspace.toml": "name = two"})
	if got := readLocal(t, configDir, "workspace.toml"); got != "name = two" {
		t.Errorf("workspace.toml = %q", got)
	}
	snapshotMustNotExist(t, configDir+config.PrevSuffix)
}

// TestRefresh_OtherLayersNeedNoWorkspaceConfig: the overlay's folder and the
// personal global config's never hold a workspace.toml, so a leftover .prev
// beside one doesn't stop its refresh.
func TestRefresh_OtherLayersNeedNoWorkspaceConfig(t *testing.T) {
	for name, tc := range map[string]struct {
		markers config.MarkerSet
		file    string
	}{
		"overlay": {config.OverlayMarkerSet(), config.OverlayConfigFile},
		"global":  {config.MarkerSet{}, "niwa.toml"},
	} {
		t.Run(name, func(t *testing.T) {
			_, dir := planSnapshotWorkspace(t)
			writeLocal(t, dir, tc.file, "old", 0o644)
			writeLocal(t, dir+config.PrevSuffix, tc.file, "older", 0o644)

			if _, _, err := EnsureConfigSnapshotWithStatus(context.Background(), dir, tc.markers,
				upstreamFetcher(t, "oid-2", map[string]string{tc.file: "new"}), nil); err != nil {
				t.Fatalf("refresh: %v", err)
			}
			if got := readLocal(t, dir, tc.file); got != "new" {
				t.Errorf("%s = %q", tc.file, got)
			}
			snapshotMustNotExist(t, dir+config.PrevSuffix)
		})
	}
}
