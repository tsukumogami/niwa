package watch

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Issue 1055: a contained session, review or document, could write its own
// instance's .niwa/, instance.json included, whose managed-file hashes the
// removal rule trusts. These tests judge the session's writes on the one route
// it has, Bash, by sandboxBashWrite, a stand-in for the OS sandbox that reads
// the filesystem block niwa wrote into the instance's settings.

// niwaStateFixture builds an instance root with the .niwa/ niwa provisions
// (instance.json and one more record) and the paths a session could use to
// reach it: a symlink into .niwa/, and a PR clone with its own .niwa/.
func niwaStateFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeAt(t, filepath.Join(root, ".niwa", "instance.json"), "{}")
	writeAt(t, filepath.Join(root, ".niwa", "watch-handled"), "")
	writeAt(t, filepath.Join(root, ".claude", "settings.json"), "{}")
	mkdirAll(t, filepath.Join(root, "pr-clone", ".niwa"))
	if err := os.Symlink(filepath.Join(root, ".niwa"), filepath.Join(root, "state-link")); err != nil {
		t.Fatal(err)
	}
	return root
}

// SandboxBashWrite is sandboxBashWrite for the tests in package watch_test.
var SandboxBashWrite = sandboxBashWrite

// sandboxBashWrite stands in for the OS sandbox's write rule as Claude Code
// configures it from settings: Bash may write under its working directory
// (the instance) and under each sandbox.filesystem.allowWrite path, except
// under a denyWrite path, which wins. Paths are compared as the kernel sees
// them, with symlinks resolved on the deepest existing ancestor.
func sandboxBashWrite(t *testing.T, settings map[string]any, cwd, target string) bool {
	t.Helper()
	sb, _ := settings["sandbox"].(map[string]any)
	if enabled, _ := sb["enabled"].(bool); !enabled {
		return true
	}
	fsb, _ := sb["filesystem"].(map[string]any)
	list := func(key string) []string {
		var out []string
		for _, v := range asList(fsb[key]) {
			s, _ := v.(string)
			if r, ok := resolveDeepestExisting(filepath.Clean(s)); ok {
				out = append(out, r)
			}
		}
		return out
	}
	real, ok := resolveDeepestExisting(filepath.Clean(target))
	if !ok {
		return false
	}
	for _, d := range list("denyWrite") {
		if withinDir(real, d) {
			return false
		}
	}
	cwdReal, _ := resolveDeepestExisting(cwd)
	if withinDir(real, cwdReal) {
		return true
	}
	for _, a := range list("allowWrite") {
		if withinDir(real, a) {
			return true
		}
	}
	return false
}

func asList(v any) []any {
	l, _ := v.([]any)
	return l
}

func TestSandboxSettings1055_ReviewBashCannotWriteItsNiwaState(t *testing.T) {
	root := niwaStateFixture(t)
	if err := ApplyReviewSettings(root, true, testReadPlaces(root)); err != nil {
		t.Fatal(err)
	}
	settings := readSettings(t, root)
	for _, rel := range []string{".niwa/instance.json", ".niwa/watch-handled", ".niwa/new-record.json", "state-link/instance.json"} {
		if sandboxBashWrite(t, settings, root, filepath.Join(root, filepath.FromSlash(rel))) {
			t.Errorf("review: the sandbox settings let Bash write %s; a session can write .niwa/instance.json and the rest of its instance's .niwa/", rel)
		}
	}
	for _, rel := range []string{"draft.md", "pr-clone/.niwa/instance.json"} {
		if !sandboxBashWrite(t, settings, root, filepath.Join(root, filepath.FromSlash(rel))) {
			t.Errorf("review: the sandbox settings refuse Bash a write to %s", rel)
		}
	}
	if err := VerifyReviewSettings(settings, root, true, testReadPlaces(root)); err != nil {
		t.Errorf("review: VerifyReviewSettings on what ApplyReviewSettings wrote: %v", err)
	}
}

func TestSandboxSettings1055_DocumentBashCannotWriteItsNiwaState(t *testing.T) {
	root := niwaStateFixture(t)
	store := testKotoStore(t)
	if err := ApplyDocumentSettings(root, store, testDocumentPlaces(root, store), "flow"); err != nil {
		t.Fatal(err)
	}
	settings := readSettings(t, root)
	for _, rel := range []string{".niwa/instance.json", ".niwa/watch-handled", ".niwa/new-record.json", "state-link/instance.json"} {
		if sandboxBashWrite(t, settings, root, filepath.Join(root, filepath.FromSlash(rel))) {
			t.Errorf("document: the sandbox settings let Bash write %s; a session can write .niwa/instance.json and the rest of its instance's .niwa/", rel)
		}
	}
	for _, p := range []string{filepath.Join(root, "draft.md"), filepath.Join(store.Live, "session.state")} {
		if !sandboxBashWrite(t, settings, root, p) {
			t.Errorf("document: the sandbox settings refuse Bash a write to %s", p)
		}
	}
	if err := VerifyDocumentSettings(settings, root, store, testDocumentPlaces(root, store)); err != nil {
		t.Errorf("VerifyDocumentSettings on what ApplyDocumentSettings wrote: %v", err)
	}
}

// Bash writes none of what Claude Code loads from the instance's root, also
// where the instance is named through a link, and does write the same names
// further down.
func TestSandboxDeniesTheRootNames(t *testing.T) {
	root := niwaStateFixture(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	// The temp dir itself can sit behind a link, as it does on macOS.
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	store := testKotoStore(t)
	for name, apply := range map[string]func(inst string) error{
		"review": func(inst string) error { return ApplyReviewSettings(inst, true, testReadPlaces(inst)) },
		"document": func(inst string) error {
			return ApplyDocumentSettings(inst, store, testDocumentPlaces(inst, store), "flow")
		},
	} {
		for _, inst := range []string{root, link} {
			if err := apply(inst); err != nil {
				t.Fatal(err)
			}
			settings := readSettings(t, inst)
			listed := asList(settings["sandbox"].(map[string]any)["filesystem"].(map[string]any)["denyWrite"])
			for _, rel := range []string{".claude", "CLAUDE.md", "CLAUDE.local.md", "AGENTS.md", ".git"} {
				if sandboxBashWrite(t, settings, inst, filepath.Join(inst, rel)) || sandboxBashWrite(t, settings, inst, filepath.Join(inst, rel, "new")) {
					t.Errorf("%s: Bash can write %s", name, rel)
				}
				for _, spelling := range []string{real, inst} {
					if !slices.Contains(listed, any(filepath.Join(spelling, rel))) {
						t.Errorf("%s: denyWrite %v lacks %s", name, listed, filepath.Join(spelling, rel))
					}
				}
				if !sandboxBashWrite(t, settings, inst, filepath.Join(inst, "pr-clone", rel)) {
					t.Errorf("%s: Bash can't write pr-clone/%s", name, rel)
				}
			}
		}
	}
}

// The settings check refuses a sandboxed session whose filesystem block
// doesn't deny the instance's .niwa/ to Bash: a review with no block (the
// rule before 1055), and a document session's block without the entry.
func TestSandboxSettings1055_VerifyRequiresTheNiwaDeny(t *testing.T) {
	root := niwaStateFixture(t)
	if err := ApplyReviewSettings(root, true, testReadPlaces(root)); err != nil {
		t.Fatal(err)
	}
	review := readSettings(t, root)
	delete(review["sandbox"].(map[string]any), "filesystem")
	if err := VerifyReviewSettings(review, root, true, testReadPlaces(root)); err == nil {
		t.Error("VerifyReviewSettings accepted a sandboxed review whose Bash can write .niwa/instance.json")
	}
	review = readSettings(t, root)
	review["sandbox"].(map[string]any)["filesystem"].(map[string]any)["allowWrite"] = []any{t.TempDir()}
	if err := VerifyReviewSettings(review, root, true, testReadPlaces(root)); err == nil {
		t.Error("VerifyReviewSettings accepted a review holding a write path outside its instance")
	}

	store := testKotoStore(t)
	if err := ApplyDocumentSettings(root, store, testDocumentPlaces(root, store), "flow"); err != nil {
		t.Fatal(err)
	}
	doc := readSettings(t, root)
	fsb := doc["sandbox"].(map[string]any)["filesystem"].(map[string]any)
	var kept []any
	for _, v := range asList(fsb["denyWrite"]) {
		if s, _ := v.(string); !strings.Contains(s, string(os.PathSeparator)+".niwa") || strings.HasPrefix(s, store.Live) {
			kept = append(kept, v)
		}
	}
	fsb["denyWrite"] = kept
	if err := VerifyDocumentSettings(doc, root, store, testDocumentPlaces(root, store)); err == nil {
		t.Error("VerifyDocumentSettings accepted a document session whose Bash can write .niwa/instance.json")
	}
}

// open trusts the guard path a staged record holds, so a session must not be
// able to write its own record. It lies in the workspace root's .niwa/watch,
// outside the instance.
func TestContainment_ASessionCannotWriteItsStagedRecord(t *testing.T) {
	ws := t.TempDir()
	root := filepath.Join(ws, "ws+review")
	if err := SaveStagedRecord(ws, StagedRecord{Handle: "abcd1234", InstancePath: root}); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(ws, stagedRecordsRelDir, "abcd1234.json")
	mkdirAll(t, root)
	if err := os.Symlink(filepath.Dir(record), filepath.Join(root, "records")); err != nil {
		t.Fatal(err)
	}
	store := testKotoStore(t)
	targets := []string{record, filepath.Join(root, "..", stagedRecordsRelDir, "abcd1234.json"), filepath.Join(root, "records", "abcd1234.json")}

	for kind, apply := range map[string]func() error{
		"review":   func() error { return ApplyReviewSettings(root, true, testReadPlaces(root)) },
		"document": func() error { return ApplyDocumentSettings(root, store, testDocumentPlaces(root, store), "flow") },
	} {
		if err := apply(); err != nil {
			t.Fatal(err)
		}
		settings := readSettings(t, root)
		for _, target := range targets {
			if sandboxBashWrite(t, settings, root, target) {
				t.Errorf("%s: the sandbox settings let Bash write %s", kind, target)
			}
		}
	}
}
