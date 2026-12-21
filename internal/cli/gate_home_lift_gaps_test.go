package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/gate"
)

// An edit tool given GNU parallel's configuration as a path starting with ~
// isn't lifted, since the tool may take the ~ literally, but the refusal
// names the way that is: the same tool with the full path. It says so to a
// session holding the role and to one without it.
func TestGateRoleWritesHomeTildeNamesTheFullPath(t *testing.T) {
	_, inst := homeWritesEnv(t)
	for _, c := range []roleWriteCall{
		{"Write", map[string]any{"file_path": "~/.parallel/config"}},
		{"Edit", map[string]any{"file_path": "~/.parallelrc"}},
		{"MultiEdit", map[string]any{"file_path": "~/.parallel/config"}},
	} {
		for _, session := range []string{showSessionA, showSessionB} {
			got := explainTool(t, inst, session, c.tool, c.input)
			if got.Verdict != gate.VerdictDeny || got.Rule != gate.RuleGateWrite {
				t.Errorf("%s %v (%s) = %+v, want gate-write deny", c.tool, c.input, session, got)
				continue
			}
			for _, want := range []string{"GNU parallel", "a path starting with ~", "the Write or Edit tool with the full path"} {
				if !strings.Contains(got.Reason, want) {
					t.Errorf("%s %v (%s): reason %q lacks %q", c.tool, c.input, session, got.Reason, want)
				}
			}
		}
	}
}

// With neither the hook's home nor the account's home readable, an edit
// tool's write to a path named like GNU parallel's configuration is
// unresolved rather than let through: the gate can't tell it from parallel's
// own. A path named like nothing parallel reads still goes through.
func TestGateEditToolHomeUnreadParallelIsUnresolved(t *testing.T) {
	_, inst := homeWritesEnv(t)
	prev := gatePathHomes
	gatePathHomes = func() (string, string) { return "", "" }
	t.Cleanup(func() { gatePathHomes = prev })
	other := filepath.Join(t.TempDir(), "someone")
	for _, p := range []string{
		filepath.Join(other, ".parallel", "config"),
		filepath.Join(other, ".config", "parallel", "config"),
		filepath.Join(other, ".parallelrc"),
	} {
		for _, tool := range []string{"Write", "Edit"} {
			got := explainTool(t, inst, showSessionA, tool, map[string]any{"file_path": p})
			if got.Verdict != gate.VerdictDeny || got.Rule != gate.RuleUnresolved || !strings.Contains(got.Reason, "unresolved (home-unread)") {
				t.Errorf("%s %s = %+v, want an unresolved home-unread deny", tool, p, got)
			}
		}
	}
	got := explainTool(t, inst, showSessionA, "Write", map[string]any{"file_path": filepath.Join(other, "notes")})
	if got.Verdict != gate.VerdictNone {
		t.Errorf("Write to an unrelated file = %+v, want none", got)
	}
}
