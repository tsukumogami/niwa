package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// An edit tool's write under Claude Code's session-env or sessions directory
// is denied as gate-write, as a Bash write there is, with the reason that
// names the directory rather than the gate's own files.
func TestGateHookEditToolSessionDirReason(t *testing.T) {
	home := gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	for _, tc := range []struct {
		path, want string
	}{
		{filepath.Join(home, ".claude", "session-env", "4b1c0000-1111-4111-8111-111111111111", "x.sh"), "Claude Code's session-env directory"},
		{filepath.Join(home, ".claude", "sessions", "4242.json"), "Claude Code's per-process session records"},
		{"~/.claude/sessions/4242.json", "Claude Code's per-process session records"},
	} {
		b, err := json.Marshal(map[string]any{
			"tool_name":  "Write",
			"tool_input": map[string]any{"file_path": tc.path, "content": "x"},
		})
		if err != nil {
			t.Fatal(err)
		}
		doc := hookDoc(t, inst, string(b))
		if doc.Verdict != gate.VerdictDeny || !strings.HasPrefix(doc.Reason, "gate-write: ") || !strings.Contains(doc.Reason, tc.want) {
			t.Errorf("Write %s: doc = %+v, want gate-write deny naming %q", tc.path, doc, tc.want)
		}
	}
}
