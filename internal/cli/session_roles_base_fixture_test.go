package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/watch"
)

// The fixtures under testdata/session_roles_base were captured from the code
// as it stood before review sessions gained a session role, a title, commits
// and a need. That work adds fields to the staged record and rows to niwa
// sessions; it must not change what a review session or a dispatched session
// is launched with. For the same inputs, each fixture holds:
//
//   - the launch options (the argv, the settings document and the permission
//     mode included);
//   - for a review, the text of the settings file its argv names, which holds
//     the settings document;
//   - for a review, every entry of the containment settings digest, with the
//     bytes of each file the digest hashed.
//
// The digest's own hashes cover absolute paths that differ between runs, so
// the fixture holds the bytes with the workspace root and this binary's path
// replaced by placeholders, and the test checks that each recorded hash is the
// hash of the file's real bytes. Equal normalized bytes and hashes of the real
// bytes mean the digest is the one the earlier code took for the same inputs.
// Run with -update-session-roles-base to rewrite the files; that is only right
// when a change that isn't about session roles alters every launch (as the wake
// watcher variables and a review's read list did), and the rewritten files
// should then differ only by that change.

var updateSessionRolesBase = flag.Bool("update-session-roles-base", false, "rewrite testdata/session_roles_base from the launches the base fixture tests run")

// baseFixtureFile is one digest entry: its kind and, for a regular file, its
// normalized bytes.
type baseFixtureFile struct {
	Path    string `json:"path"`
	Kind    string `json:"kind"`
	Content string `json:"content,omitempty"`
}

// baseFixture is what one launch shape produced.
type baseFixture struct {
	Argv           []string          `json:"argv"`
	Settings       string            `json:"settings_file,omitempty"`
	PermissionMode string            `json:"permission_mode"`
	DigestEntries  []baseFixtureFile `json:"digest_entries,omitempty"`
}

// normalizeBase replaces the run's workspace root, its home (when given) and
// the test binary's path with placeholders.
func normalizeBase(t *testing.T, s, root, home string) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// The workspace's directory under ~/.niwa is named from the root's path.
	s = strings.ReplaceAll(s, hostdir.WorkspaceKey(root), "w-<key>")
	s = strings.ReplaceAll(s, root, profileFixtureRoot)
	// The read list names Claude Code's folders for the instance, whose names
	// hold the instance's path and the user's id.
	s = strings.ReplaceAll(s, claudeconfig.EncodeProjectDir(root), "<workspace-slug>")
	s = strings.ReplaceAll(s, fmt.Sprintf("/claude-%d/", os.Getuid()), "/claude-<uid>/")
	if home != "" {
		s = strings.ReplaceAll(s, home, profileFixtureHome)
	}
	return strings.ReplaceAll(s, filepath.ToSlash(self), profileFixtureNiwa)
}

// argvPermissionMode is the value given to --permission-mode in argv, or "".
func argvPermissionMode(argv []string) string {
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == "--permission-mode" {
			return argv[i+1]
		}
	}
	return ""
}

// checkBaseFixture compares got with testdata/session_roles_base/<name>.json,
// or rewrites the file under -update-session-roles-base.
func checkBaseFixture(t *testing.T, name string, got baseFixture) {
	t.Helper()
	path := filepath.Join(packageDir, "testdata", "session_roles_base", name+".json")
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(got); err != nil {
		t.Fatal(err)
	}
	rendered := buf.Bytes()
	if *updateSessionRolesBase {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, rendered, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v (run with -update-session-roles-base to create it)", path, err)
	}
	if !bytes.Equal(want, rendered) {
		t.Errorf("%s differs from what the launch produces now:\n--- file\n%s\n--- now\n%s", path, want, rendered)
	}
}

// reviewDigestEntries reads the staged record's settings digest and returns
// its entries with each hashed file's normalized bytes, failing the test when
// a recorded hash isn't the hash of the file's bytes on disk.
func reviewDigestEntries(t *testing.T, root, home string, rec watch.StagedRecord) []baseFixtureFile {
	t.Helper()
	var manifest struct {
		V int               `json:"v"`
		F map[string]string `json:"f"`
	}
	if err := json.Unmarshal([]byte(rec.SettingsDigest), &manifest); err != nil {
		t.Fatalf("decoding the settings digest: %v", err)
	}
	var entries []baseFixtureFile
	for rel, entry := range manifest.F {
		kind, sum, _ := strings.Cut(entry, ":")
		e := baseFixtureFile{Path: rel, Kind: kind}
		if kind == "f" {
			data, err := os.ReadFile(filepath.Join(rec.InstancePath, filepath.FromSlash(rel)))
			if err != nil {
				t.Fatalf("reading %s: %v", rel, err)
			}
			real := sha256.Sum256(data)
			if hex.EncodeToString(real[:]) != sum {
				t.Fatalf("the digest's hash of %s isn't the hash of its bytes on disk", rel)
			}
			e.Content = normalizeBase(t, string(data), root, home)
		} else if kind != "d" {
			// A link or another kind: its whole entry is the fixture.
			e.Kind = entry
		}
		entries = append(entries, e)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return entries
}

// TestSessionRolesBase_ReviewLaunchMatchesBase: a staged review is launched
// with the argv, permission mode, settings files and settings digest the code
// before review session roles launched it with.
func TestSessionRolesBase_ReviewLaunchMatchesBase(t *testing.T) {
	root, home := setupWatchCharEnv(t)
	t.Setenv("CLAUDE_CODE_TMPDIR", filepath.Join(home, "tmp"))
	fakes := installWatchCharFakes(t)
	stubWatchTrust(t, home, false)
	client := newPullHeadServer(t)
	cmd, _, _ := newWatchCharCmd()
	stubDispatchRand(t, constByteReader(0xab))

	if err := stageReview(cmd, root, root, "", client, watchCharPR, reviewPlan{}); err != nil {
		t.Fatalf("stageReview: %v", err)
	}
	if len(fakes.launches) != 1 {
		t.Fatalf("launches = %d, want 1", len(fakes.launches))
	}
	req := fakes.launches[0]
	argv := buildLaunchArgs(req.Spec, req.Mode, req.InstanceDir, req.Prefix+req.Body, req.Passthrough)
	for i, el := range argv {
		argv[i] = normalizeBase(t, el, root, home)
	}
	handles, err := watch.ListStagedHandles(root)
	if err != nil || len(handles) != 1 {
		t.Fatalf("staged handles = %v (%v), want one", handles, err)
	}
	rec, err := watch.LoadStagedRecord(root, handles[0])
	if err != nil {
		t.Fatal(err)
	}
	checkBaseFixture(t, "review", baseFixture{
		Argv:           argv,
		Settings:       normalizeBase(t, launchedSettings(t, req.Passthrough), root, home),
		PermissionMode: argvPermissionMode(argv),
		DigestEntries:  reviewDigestEntries(t, root, home, rec),
	})
}

// TestSessionRolesBase_DispatchLaunchMatchesBase: a dispatched session is
// launched with the argv, settings document and permission mode the code
// before review session roles launched it with.
func TestSessionRolesBase_DispatchLaunchMatchesBase(t *testing.T) {
	got := runProfileFixtureDispatch(t, profileFixtureCase{name: "plain"}, nil)
	checkBaseFixture(t, "dispatch", baseFixture{
		Argv:           got.argv,
		PermissionMode: argvPermissionMode(got.argv),
	})
}
