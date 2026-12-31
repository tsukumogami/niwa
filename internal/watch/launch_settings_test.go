package watch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/protect"
)

// The settings file is the user's alone, in directories that are too, and its
// hash is the one a check holds it to.
func TestWriteLaunchSettings(t *testing.T) {
	inst := t.TempDir()
	p := testReadPlaces(inst)
	if err := p.CheckLaunchFile(); err == nil {
		t.Error("a file that was never written passed")
	}
	if err := p.WriteLaunchSettings(map[string]any{"env": map[string]any{"K": "made-up"}}); err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(p.Settings, inst+string(filepath.Separator)) {
		t.Errorf("the file %s is inside the instance", p.Settings)
	}
	dir := filepath.Dir(p.Settings)
	for path, want := range map[string]os.FileMode{p.Settings: 0o600, dir: 0o700, filepath.Dir(dir): 0o700} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: mode %v (err %v), want %v", path, info.Mode(), err, want)
		}
	}
	if err := p.CheckLaunchFile(); err != nil {
		t.Errorf("the file as it was written: %v", err)
	}
	if got := fileText(t, p.Settings); got != `{"env":{"K":"made-up"}}` {
		t.Errorf("the file holds %s", got)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Errorf("the directory holds %v (err %v), want the one file", entries, err)
	}
}

// A file that is gone, changed, a link, a folder or open to others refuses the
// launch and the wake alike. The refusal names the path and gives no value.
func TestLaunchFileRefusals(t *testing.T) {
	const secret = "s3cr3t-marker"
	for name, change := range map[string]func(t *testing.T, path string){
		"gone":    func(t *testing.T, path string) { mustRemove(t, path) },
		"changed": func(t *testing.T, path string) { putAt(t, path, fileText(t, path)+"\n") },
		"emptied": func(t *testing.T, path string) { putAt(t, path, "") },
		"too big": func(t *testing.T, path string) { putAt(t, path, strings.Repeat(" ", maxLaunchSettings+1)) },
		"a link to the same bytes": func(t *testing.T, path string) {
			other := path + ".moved"
			if err := os.Rename(path, other); err != nil {
				t.Fatal(err)
			}
			linkAt(t, other, path)
		},
		"a folder": func(t *testing.T, path string) { mustRemove(t, path); mkdirs(t, path) },
		"readable by others": func(t *testing.T, path string) {
			if err := os.Chmod(path, 0o644); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			inst := t.TempDir()
			p := testReadPlaces(inst)
			doc := testLaunchText(inst, `{"K":"`+secret+`"}`, nil, p)
			opts := putLaunchOption(t, p, []string{"--permission-mode", ReviewPermissionMode, "--strict-mcp-config", SettingSourcesFlag, SettingSources, "--settings", doc})
			if err := CheckReviewSavedOptions(opts, inst, true, p); err != nil {
				t.Fatalf("the file as niwa wrote it: %v", err)
			}
			change(t, p.Settings)
			for what, err := range map[string]error{
				"the launch": p.CheckLaunchFile(),
				"the wake":   CheckReviewSavedOptions(opts, inst, true, p),
			} {
				if err == nil || !strings.Contains(err.Error(), p.Settings) || strings.Contains(err.Error(), secret) {
					t.Errorf("%s: err = %v, want a refusal naming the file and no value", what, err)
				}
			}
		})
	}
}

// Another instance's settings file isn't the session's, whatever it holds.
func TestSettingsOptionNamesTheSessionsFile(t *testing.T) {
	inst := t.TempDir()
	p := testReadPlaces(inst)
	opts := putLaunchOption(t, p, []string{"--permission-mode", ReviewPermissionMode, "--strict-mcp-config", SettingSourcesFlag, SettingSources, "--settings", testLaunchText(inst, `{}`, nil, p)})
	if err := CheckReviewSavedOptions(opts, inst, true, p); err != nil {
		t.Fatalf("the session's own file: %v", err)
	}
	other := p.Settings + ".other"
	putAt(t, other, fileText(t, p.Settings))
	opts[len(opts)-1] = other
	if err := CheckReviewSavedOptions(opts, inst, true, p); err == nil {
		t.Error("a --settings that names another file passed")
	}
}

// The settings a session is launched with keep Claude Code to CLAUDE.md files,
// with the sandbox and without, and carry the sandbox block only with it.
func TestReviewLaunchSettings(t *testing.T) {
	inst := t.TempDir()
	for name, tc := range map[string]struct {
		places  *ReadPlaces
		sandbox bool
	}{"sandbox": {testReadPlaces(inst), true}, "no sandbox": {testPlainPlaces(inst), false}} {
		doc := copyJSON(t, ReviewLaunchSettings(inst, nil, tc.places))
		want := map[string]any{"agents-md@builtin": map[string]any{"options": map[string]any{"instructionFiles": "claude-md"}}}
		if !sameJSON(doc["pluginConfigs"], want) {
			t.Errorf("%s: pluginConfigs = %v", name, doc["pluginConfigs"])
		}
		if _, ok := doc["sandbox"]; ok != tc.sandbox {
			t.Errorf("%s: a sandbox block there is %v", name, ok)
		}
	}
}

func mustRemove(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

// The sweep removes the file of an instance that is gone and an old temporary
// file. It keeps the file of an instance that is there, as a stage running now
// has, a fresh temporary file, and what isn't niwa's.
func TestSweepLaunchSettings(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	now := time.Now()
	if err := SweepLaunchSettings(home, root, now); err != nil {
		t.Fatalf("with no directory: %v", err)
	}
	mkdirs(t, filepath.Join(root, "ws+staging"))
	dir := hostdir.WatchSettingsDir(home, root)
	for _, name := range []string{"ws+staging.json", "ws+gone.json", ".ws+old-1", ".ws+new-2", "notes.txt"} {
		putAt(t, filepath.Join(dir, name), "{}")
	}
	old := now.Add(-2 * launchTempAge)
	if err := os.Chtimes(filepath.Join(dir, ".ws+old-1"), old, old); err != nil {
		t.Fatal(err)
	}
	if err := SweepLaunchSettings(home, root, now); err != nil {
		t.Fatal(err)
	}
	var left []string
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		left = append(left, e.Name())
	}
	sameSet(t, "left", left, []string{"ws+staging.json", ".ws+new-2", "notes.txt"})
}

// One file the sweep can't remove is named, and the others still go.
func TestSweepLaunchSettingsGoesOn(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	stuck := hostdir.WatchSettingsPath(home, root, "ws+a")
	putAt(t, filepath.Join(stuck, "in the way"), "")
	gone := hostdir.WatchSettingsPath(home, root, "ws+b")
	putAt(t, gone, "{}")
	err := SweepLaunchSettings(home, root, time.Now())
	if err == nil || !strings.Contains(err.Error(), stuck) || !strings.Contains(err.Error(), "by hand") {
		t.Errorf("err = %v, want the file that stays named", err)
	}
	if _, err := os.Stat(gone); err == nil {
		t.Error("the sweep stopped at the first file it couldn't remove")
	}
}

// The file of a protected instance stays, though the instance is missing.
func TestSweepLaunchSettingsKeepsAProtectedInstances(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	kept, gone := hostdir.WatchSettingsPath(home, root, "ws+kept"), hostdir.WatchSettingsPath(home, root, "ws+gone")
	putAt(t, kept, "{}")
	putAt(t, gone, "{}")
	if _, err := protect.Add(home, root, protect.Facts{Folder: "ws+kept"}, protect.Entry{
		Instance: "ws+kept", At: time.Now(), Reason: "only copy",
		By: attribution.Attribution{Kind: attribution.Person, Evidence: "a terminal"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := SweepLaunchSettings(home, root, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Errorf("the protected instance's file: %v", err)
	}
	if _, err := os.Stat(gone); err == nil {
		t.Error("the other file stayed")
	}
}
