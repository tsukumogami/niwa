package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// TestGateHookSessionScratch runs a removal in a session's scratch folder
// through the hook: the id in the input decides whose folder counts, for an
// agent inside the session too, and the home is the account's.
func TestGateHookSessionScratch(t *testing.T) {
	home := gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	account := filepath.Join(home, "account")
	prev := gatePathHomes
	gatePathHomes = func() (string, string) { return home, account }
	t.Cleanup(func() { gatePathHomes = prev })
	const other = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	trial := func(home, session string) string {
		dir := filepath.Join(home, ".claude", "jobs", session[:8], "tmp", "trial")
		if err := os.MkdirAll(filepath.Join(dir, "clone", ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	own, others, byHome := trial(account, showSessionA), trial(account, other), trial(home, showSessionA)
	for _, tc := range []struct {
		what, session, agent, dir, want string
	}{
		{"its own", showSessionA, "", own, gate.VerdictNone},
		{"its own, from an agent in it", showSessionA, "a1", own, gate.VerdictNone},
		{"another session's", showSessionA, "", others, gate.VerdictDeny},
		{"an agent with another id", other, "a1", own, gate.VerdictDeny},
		{"no id", "", "", own, gate.VerdictDeny},
		{"an id of another shape", showSessionA[:8], "", own, gate.VerdictDeny},
		{"where HOME leads", showSessionA, "", byHome, gate.VerdictDeny},
	} {
		in := map[string]any{
			"session_id": tc.session, "tool_name": "Bash", "tool_input": map[string]any{"command": "rm -rf " + tc.dir},
			"permission_mode": "default", "cwd": inst, "hook_event_name": "PreToolUse",
		}
		if tc.agent != "" {
			in["agent_id"] = tc.agent
		}
		b, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		wantVerdict(t, tc.what, hookDoc(t, inst, string(b)), tc.want)
	}
}
