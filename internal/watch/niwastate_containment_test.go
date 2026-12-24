package watch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Issue 1055: a contained session, review or document, could write its own
// instance's .niwa/, instance.json included, whose managed-file hashes the
// removal rule trusts. These tests send the session's writes through the two
// routes it has: the built-in write tools, judged by the filesystem guard,
// and Bash, judged by sandboxBashWrite, a stand-in for the OS sandbox that
// reads the filesystem block niwa wrote into the instance's settings.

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

// niwaStateTargets lists the write targets that reach the instance's own
// .niwa/: instance.json and another file in it, as written, through a case
// variant, and through a symlink into the directory.
func niwaStateTargets(root string) []string {
	return []string{
		filepath.Join(root, ".niwa", "instance.json"),
		filepath.Join(root, ".niwa", "watch-handled"),
		filepath.Join(root, ".niwa", "new-record.json"),
		filepath.Join(root, ".niwa"),
		filepath.Join(root, ".NIWA", "instance.json"),
		filepath.Join(root, ".Niwa", "Instance.JSON"),
		filepath.Join(root, "state-link", "instance.json"),
		filepath.Join(root, "pr-clone", "..", ".niwa", "instance.json"),
	}
}

// guardRunStore runs GuardFSDecisionStore with an explicit --root and
// --store, as a document session's hook does.
func guardRunStore(root, live, payload string, ask bool) (int, string, string) {
	var stdout, stderr strings.Builder
	code := GuardFSDecisionStore(strings.NewReader(payload), &stdout, &stderr, root, live, ask)
	return code, stdout.String(), stderr.String()
}

func TestGuardFS1055_ReviewCannotWriteItsNiwaState(t *testing.T) {
	root := niwaStateFixture(t)
	for _, ask := range []bool{false, true} {
		for _, target := range niwaStateTargets(root) {
			for tool, payload := range guardPayloads(t, target) {
				code, stdout, stderr := guardRun(root, payload, ask)
				if code != 2 {
					t.Errorf("review (ask=%v) %s %s: exit %d, stdout %q; a session can write .niwa/instance.json and the rest of its instance's .niwa/", ask, tool, target, code, stdout)
					continue
				}
				if stdout != "" {
					t.Errorf("review (ask=%v) %s %s: a hard deny printed a decision %q", ask, tool, target, stdout)
				}
				if !strings.Contains(stderr, ".niwa") {
					t.Errorf("review (ask=%v) %s %s: the refusal doesn't name .niwa: %q", ask, tool, target, stderr)
				}
			}
		}
	}
}

func TestGuardFS1055_DocumentSessionCannotWriteItsNiwaState(t *testing.T) {
	root := niwaStateFixture(t)
	store := testKotoStore(t)
	for _, ask := range []bool{false, true} {
		for _, target := range niwaStateTargets(root) {
			for tool, payload := range guardPayloads(t, target) {
				code, stdout, _ := guardRunStore(root, store.Live, payload, ask)
				if code != 2 || stdout != "" {
					t.Errorf("document (ask=%v) %s %s: exit %d, stdout %q; a session can write .niwa/instance.json and the rest of its instance's .niwa/", ask, tool, target, code, stdout)
				}
			}
		}
	}
}

// A .niwa that is itself a symlink is refused by the name it has in the
// instance, wherever it points, in both postures: inside the instance and
// outside it.
func TestGuardFS1055_NiwaAsASymlinkIsRefused(t *testing.T) {
	for _, where := range []string{"inside", "outside"} {
		root := t.TempDir()
		real := filepath.Join(root, "elsewhere")
		if where == "outside" {
			real = t.TempDir()
		}
		writeAt(t, filepath.Join(real, "instance.json"), "{}")
		if err := os.Symlink(real, filepath.Join(root, ".niwa")); err != nil {
			t.Fatal(err)
		}
		for _, ask := range []bool{false, true} {
			target := filepath.Join(root, ".niwa", "instance.json")
			code, stdout, _ := guardRun(root, guardPayloads(t, target)["Write"], ask)
			if code != 2 || stdout != "" {
				t.Errorf(".niwa linked %s (ask=%v): exit %d, stdout %q; want a hard deny", where, ask, code, stdout)
			}
		}
	}
}

// A file elsewhere in the instance that is a hard link to instance.json is
// refused: writing it rewrites the state file.
func TestGuardFS1055_AHardLinkToTheStateFileIsRefused(t *testing.T) {
	root := niwaStateFixture(t)
	other := filepath.Join(root, "notes.json")
	if err := os.Link(filepath.Join(root, ".niwa", "instance.json"), other); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	for _, ask := range []bool{false, true} {
		code, stdout, _ := guardRun(root, guardPayloads(t, other)["Write"], ask)
		if code != 2 || stdout != "" {
			t.Errorf("hard link (ask=%v): exit %d, stdout %q; want a hard deny", ask, code, stdout)
		}
	}
}

// A .niwa deeper in the instance (a PR clone's own) isn't the instance's
// state, and the session may write it, as it may a clone's .claude/.
func TestGuardFS1055_AClonesOwnNiwaStaysWritable(t *testing.T) {
	root := niwaStateFixture(t)
	for _, target := range []string{
		filepath.Join(root, "pr-clone", ".niwa", "instance.json"),
		filepath.Join(root, "draft.niwa"),
		filepath.Join(root, ".niwa-notes", "x.md"),
	} {
		if code, _, stderr := guardRun(root, guardPayloads(t, target)["Write"], false); code != 0 {
			t.Errorf("%s: exit %d (%s); want allowed", target, code, stderr)
		}
	}
}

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

	for _, target := range targets {
		for tool, payload := range guardPayloads(t, target) {
			for _, approve := range []string{ApproveInside, ApproveDraft} {
				var out, errOut strings.Builder
				if code := GuardFSApprove(strings.NewReader(payload), &out, &errOut, root, store.Live, approve); code != 2 || out.Len() != 0 {
					t.Errorf("%s of %s (approve %s): exit %d, answer %q; want refused", tool, target, approve, code, out.String())
				}
			}
		}
	}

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
