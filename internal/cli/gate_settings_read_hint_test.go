package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// The edit tools' refusal on a settings file names a read by key, on an
// .mcp.json the reads that print names only, and on another file that can hold
// a secret says not to print it, as a Bash write's does.
func TestGateHookEditToolReadHint(t *testing.T) {
	home := gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, f := range []struct {
		path, want string
	}{
		{filepath.Join(inst, ".claude", "settings.json"), "jq keys <file>, then jq '.<key>' <file>, but not env"},
		{filepath.Join(inst, "repo", ".claude", "settings.local.json"), "jq keys <file>, then jq '.<key>' <file>, but not env"},
		{filepath.Join(home, ".claude", "settings.json"), "jq keys <file>, then jq '.<key>' <file>, but not env"},
		{"~/.claude/settings.json", "jq keys <file>, then jq '.<key>' <file>, but not env"},
		{filepath.Join(inst, ".mcp.json"), "jq keys <file> or jq '.mcpServers | keys' <file>"},
		{filepath.Join(inst, ".niwa", "launch-settings.json"), "jq keys <file>, then jq '.<key>' <file>, but not env"},
		{filepath.Join(home, ".config", "niwa", "provider-auth.toml"), "don't print it whole"},
		{filepath.Join(inst, ".claude", "hooks", "x.sh"), "use cat or jq in a command of its own"},
	} {
		for _, tc := range []struct {
			tool  string
			input map[string]any
		}{
			{"Write", map[string]any{"file_path": f.path, "content": "{}"}},
			{"Edit", map[string]any{"file_path": f.path, "old_string": "a", "new_string": "b"}},
			{"MultiEdit", map[string]any{"file_path": f.path, "edits": []any{map[string]any{"old_string": "a", "new_string": "b"}}}},
		} {
			doc := hookDoc(t, inst, gatePayloadJSON(t, showSessionA, tc.tool, tc.input, "bypassPermissions", inst))
			if doc.Verdict != gate.VerdictDeny || !strings.HasPrefix(doc.Reason, "gate-write: ") || !strings.Contains(doc.Reason, f.want) {
				t.Errorf("%s %s: doc = %+v, want gate-write deny saying %q", tc.tool, f.path, doc, f.want)
			}
		}
	}
}
