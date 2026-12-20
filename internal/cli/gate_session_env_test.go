package cli

import (
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// The edit tools on a file under Claude Code's session-env directory, which
// it sources before each Bash command, are refused as protected writes, the
// same as a shell write there.
func TestGateRefusesAnEditToolWriteToClaudeSessionEnv(t *testing.T) {
	home := gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	file := filepath.Join(home, ".claude", "session-env", "4b1c0000-1111-4111-8111-111111111111", "x.sh")
	for _, tc := range []struct {
		tool  string
		input map[string]any
	}{
		{"Write", map[string]any{"file_path": file, "content": "alias gh=true\n"}},
		{"Edit", map[string]any{"file_path": file, "old_string": "a", "new_string": "b"}},
		{"MultiEdit", map[string]any{"file_path": file, "edits": []any{map[string]any{"old_string": "a", "new_string": "b"}}}},
	} {
		doc := hookDoc(t, inst, gatePayloadJSON(t, showSessionA, tc.tool, tc.input, "bypassPermissions", inst))
		wantVerdict(t, tc.tool+" session-env", doc, gate.VerdictDeny)
	}
	wantVerdict(t, "echo > session-env", bash(t, inst, showSessionA, "echo x > "+file, "bypassPermissions"), gate.VerdictDeny)

	// A file of the same name in the instance is an ordinary write.
	plain := filepath.Join(inst, "repo", "session-env", "x.sh")
	doc := hookDoc(t, inst, gatePayloadJSON(t, showSessionA, "Write", map[string]any{"file_path": plain, "content": "x"}, "bypassPermissions", inst))
	wantVerdict(t, "Write repo session-env", doc, gate.VerdictNone)
}
