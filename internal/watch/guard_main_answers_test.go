package watch

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The write guard's answers without --approve, spelled out here, are the ones
// it gave before --approve existed. With --approve it refuses every write
// refused there, and approves no other.
func TestGuardFSApprove_ApprovesNothingRefusedWithoutIt(t *testing.T) {
	inst := t.TempDir()
	outside := t.TempDir()
	store := testKotoStore(t)
	for _, dir := range []string{
		filepath.Join(inst, ".claude"), filepath.Join(inst, ".niwa"), filepath.Join(inst, "repo", ".claude"),
		store.Live, store.Decided(), filepath.Join(store.StoresRoot, "other", "live"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(inst, "link")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path    string
		without int // the exit code without --approve
		draft   int // the exit code with --approve draft
	}{
		{filepath.Join(inst, DefaultDraftRelPath), 0, 0},
		{DefaultDraftRelPath, 0, 0},
		{filepath.Join(inst, "notes.md"), 0, 2},
		{filepath.Join(inst, "repo", ".claude", "x"), 0, 2},
		{filepath.Join(inst, ".claude", "settings.json"), 2, 2},
		{filepath.Join(inst, ".mcp.json"), 2, 2},
		{filepath.Join(inst, ".niwa", "instance.json"), 2, 2},
		{filepath.Join(inst, "link", "x"), 2, 2},
		{filepath.Join(outside, "x"), 2, 2},
		{inst + "/../x", 2, 2},
		{"", 2, 2},
		{filepath.Join(store.Live, "ok"), 0, 2},
		{filepath.Join(store.Live, "trust.toml"), 2, 2},
		{filepath.Join(store.Live, "config.toml"), 2, 2},
		{store.Live + "/../decided/x", 2, 2},
		{filepath.Join(store.Decided(), "x"), 2, 2},
		{filepath.Join(store.StoresRoot, "other", "live", "x"), 2, 2},
	} {
		in, err := json.Marshal(map[string]any{"tool_name": "Write", "cwd": inst, "tool_input": map[string]any{"file_path": tc.path}})
		if err != nil {
			t.Fatal(err)
		}
		var out, errOut bytes.Buffer
		if got := GuardFSDecisionStore(bytes.NewReader(in), &out, &errOut, inst, store.Live, false); got != tc.without || out.Len() != 0 {
			t.Errorf("%q without --approve: exit %d, printed %q, want exit %d and nothing printed", tc.path, got, out.String(), tc.without)
		}
		for approve, want := range map[string]int{ApproveInside: tc.without, ApproveDraft: tc.draft, "": 2, "all": 2} {
			out.Reset()
			got := GuardFSApprove(bytes.NewReader(in), &out, &errOut, inst, store.Live, approve)
			if allowed := strings.Contains(out.String(), `"permissionDecision":"allow"`); got != want || allowed != (want == 0) {
				t.Errorf("%q with --approve %q: exit %d, printed %q, want exit %d", tc.path, approve, got, out.String(), want)
			}
		}
	}
}
