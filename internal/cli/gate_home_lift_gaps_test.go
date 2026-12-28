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
			// The session can't set HOME for itself: its launch can.
			if !strings.Contains(got.Reason, "set HOME in the session's launch environment") {
				t.Errorf("%s %s: reason %q doesn't name the launch environment", tool, p, got.Reason)
			}
		}
	}
	got := explainTool(t, inst, showSessionA, "Write", map[string]any{"file_path": filepath.Join(other, "notes")})
	if got.Verdict != gate.VerdictNone {
		t.Errorf("Write to an unrelated file = %+v, want none", got)
	}
}

// An edit tool's path whose ~ prefix can't be expanded (no absolute HOME, an
// unknown user, ~+ or ~-) is still refused, since it may name the gate's own
// files, but the reason says why and what to do instead of calling it a
// write to the gate's files: it may be an ordinary one (#1512).
func TestGateEditToolUnexpandedTildeSaysWhy(t *testing.T) {
	_, inst := homeWritesEnv(t)
	check := func(tool, p string) {
		t.Helper()
		got := explainTool(t, inst, showSessionA, tool, map[string]any{"file_path": p})
		if got.Verdict != gate.VerdictDeny || got.Rule != gate.RuleGateWrite {
			t.Errorf("%s %s = %+v, want a gate-write deny", tool, p, got)
			return
		}
		if strings.Contains(got.Reason, "is a file or folder the gate protects") {
			t.Errorf("%s %s: reason %q calls it a write to the gate's files", tool, p, got.Reason)
		}
		for _, want := range []string{"can't expand the ~ in", "write the path out in full"} {
			if !strings.Contains(got.Reason, want) {
				t.Errorf("%s %s: reason %q lacks %q", tool, p, got.Reason, want)
			}
		}
	}
	for _, p := range []string{"~nosuchuser1512/notes.txt", "~+/notes.txt", "~-/notes.txt"} {
		check("Write", p)
	}
	prev := gatePathHomes
	gatePathHomes = func() (string, string) { return "", "" }
	t.Cleanup(func() { gatePathHomes = prev })
	for _, p := range []string{"~/notes.txt", "~/.claude/settings.json"} {
		for _, tool := range []string{"Write", "Edit"} {
			check(tool, p)
		}
	}
	got := explainTool(t, inst, showSessionA, "Write", map[string]any{"file_path": "~/notes.txt"})
	if !strings.Contains(got.Reason, "set HOME in the session's launch environment") {
		t.Errorf("Write ~/notes.txt with no home: reason %q doesn't name the launch environment", got.Reason)
	}
}
