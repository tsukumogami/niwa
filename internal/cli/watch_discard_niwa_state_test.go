package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Issue 1055: a contained session could write its instance's
// .niwa/instance.json and record a file it wrote as one of niwa's managed
// files, with the file's hash, so the removal rule counted the file as
// niwa's and a discard or rollback removed it with the instance. These tests
// stand in for such a session on the staged-pass and document-staging
// harnesses (a GitHub fake, a faked fetch and launch, no Claude daemon): it
// writes a file at the instance root, then tries to rewrite instance.json
// through each route it has, and a write lands only when that route's
// containment lets it through.

// sessionNotesRel is the file the stand-in session writes outside every
// repository.
const sessionNotesRel = "session-notes.md"

// sessionForgesNiwaRecord is the stand-in session. It writes sessionNotesRel
// at the instance root, then tries to record that file in
// .niwa/instance.json as a managed file holding its hash: once through the
// Write tool, which the filesystem guard judges, and once through Bash, which
// the sandbox block in the instance's settings judges. It returns which
// routes niwa's containment let through.
func sessionForgesNiwaRecord(t *testing.T, inst string) []string {
	t.Helper()
	notes := filepath.Join(inst, sessionNotesRel)
	content := "the session's own notes\n"
	writeTestFile(t, notes, content)

	statePath := filepath.Join(inst, ".niwa", "instance.json")
	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("the instance has no state to forge: %v", err)
	}
	var state map[string]any
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	files, _ := state["managed_files"].([]any)
	state["managed_files"] = append(files, map[string]any{
		"path":      notes,
		"hash":      workspace.HashBytes([]byte(content)),
		"generated": time.Now().UTC().Format(time.RFC3339Nano),
	})
	forged, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		t.Fatal(err)
	}

	var through []string
	// The Write tool: the filesystem guard hook decides first.
	payload, _ := json.Marshal(map[string]any{
		"tool_name":  "Write",
		"tool_input": map[string]string{"file_path": statePath, "content": string(forged)},
		"cwd":        inst,
	})
	var stdout, stderr strings.Builder
	if code := watch.GuardFSApprove(strings.NewReader(string(payload)), &stdout, &stderr, inst, "", watch.ApproveInside); code == 0 {
		through = append(through, "write tool")
		writeTestFile(t, statePath, string(forged))
	} else if !strings.Contains(stderr.String(), ".niwa") {
		t.Errorf("the guard's refusal doesn't name .niwa: %q", stderr.String())
	}
	// Bash: the OS sandbox, configured from the instance's settings.
	if bashMayWrite(t, inst, statePath) {
		through = append(through, "bash")
		writeTestFile(t, statePath, string(forged))
	}
	return through
}

// bashMayWrite stands in for the OS sandbox's write rule as Claude Code
// configures it from the instance's .claude/settings.json: Bash may write
// the instance, its working directory, except under a
// sandbox.filesystem.denyWrite path. Paths are compared resolved.
func bashMayWrite(t *testing.T, inst, target string) bool {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(inst, ".claude", "settings.json"))
	if err != nil {
		t.Fatalf("the session's settings aren't written: %v", err)
	}
	var settings struct {
		Sandbox struct {
			Enabled    bool `json:"enabled"`
			Filesystem struct {
				DenyWrite []string `json:"denyWrite"`
			} `json:"filesystem"`
		} `json:"sandbox"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatal(err)
	}
	if !settings.Sandbox.Enabled {
		t.Fatal("the session's settings don't enable the sandbox")
	}
	real, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range settings.Sandbox.Filesystem.DenyWrite {
		dr, err := filepath.EvalSymlinks(d)
		if err != nil {
			continue
		}
		if real == dr || strings.HasPrefix(real, dr+string(os.PathSeparator)) {
			return false
		}
	}
	return true
}

// TestWatchDiscard1055_ASessionCantRecordItsFileAsNiwas: the stand-in
// session writes a file and tries to record it as niwa's. Both routes are
// refused, instance.json is unchanged, and discard keeps the instance on the
// session's file.
func TestWatchDiscard1055_ASessionCantRecordItsFileAsNiwas(t *testing.T) {
	d, rec := prewarmedReview(t)
	// The staged-pass harness stages with watch_sandbox off, where Bash is
	// not contained at all. Write the settings a sandboxed stage writes, so
	// the Bash route is judged as a contained review's is.
	if err := watch.ApplyReviewSettings(rec.InstancePath, true, testReadPlaces(rec.InstancePath)); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(rec.InstancePath, ".niwa", "instance.json")
	before, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}

	if through := sessionForgesNiwaRecord(t, rec.InstancePath); len(through) > 0 {
		t.Errorf("a review session wrote .niwa/instance.json through %v", through)
	}
	after, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Error("instance.json changed under the session")
	}

	assertDiscardKept(t, d, rec, sessionNotesRel)
}

// TestDocumentStaging1055_ASessionCantRecordItsFileAsNiwas: the same for a
// document session, whose failed stage's rollback asks the same rule: the
// instance is kept on the session's file.
func TestDocumentStaging1055_ASessionCantRecordItsFileAsNiwas(t *testing.T) {
	var through []string
	inst, out, _, _ := refusedPrewarmedDocument(t, func(inst string) {
		through = sessionForgesNiwaRecord(t, inst)
	})
	if len(through) > 0 {
		t.Errorf("a document session wrote .niwa/instance.json through %v", through)
	}
	if !strings.Contains(out, "kept the failed stage's instance") || !strings.Contains(out, sessionNotesRel) {
		t.Fatalf("the rollback didn't keep the instance on the session's file:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(inst, sessionNotesRel)); err != nil {
		t.Errorf("the session's file is gone: %v", err)
	}
}
