package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

const secretReadRule = "operation:secret-read"

// secretReadFiles writes the files a read is refused for into inst, a clone and
// a worktree of it, and returns those two.
func secretReadFiles(t *testing.T, inst string) (clone, worktree string) {
	t.Helper()
	clone = filepath.Join(inst, "repo")
	worktree = filepath.Join(inst, ".niwa", "worktrees", "repo-x")
	for _, f := range []string{
		filepath.Join(inst, ".claude", "settings.json"),
		filepath.Join(inst, ".mcp.json"),
		filepath.Join(inst, ".niwa", "launch-settings.json"),
		filepath.Join(clone, ".claude", "settings.local.json"),
		filepath.Join(clone, "settings.json"),
		filepath.Join(worktree, ".claude", "settings.local.json"),
		filepath.Join(worktree, "main.go"),
	} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return clone, worktree
}

// readDoc is the hook's document for a Read call made in dir.
func readDoc(t *testing.T, inst, session, path, dir string) gate.HookDoc {
	t.Helper()
	return hookDoc(t, inst, gatePayloadJSON(t, session, "Read", map[string]any{"file_path": path}, "bypassPermissions", dir))
}

// A command or a Read call that prints one of the files is refused in a
// dispatched session and in one no dispatch started, by the relative path from
// an instance root, a clone and a worktree, and the forms the reason names pass.
func TestGateHookSecretRead(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	clone, worktree := secretReadFiles(t, inst)
	const settingsHint, serversHint = "jq '.env | keys' <file>", "jq '.mcpServers | keys' <file>"
	for _, session := range []string{showSessionA, "00000000-0000-4000-8000-00000000dead"} {
		for _, tc := range []struct{ dir, path, hint string }{
			{inst, ".claude/settings.json", settingsHint},
			{inst, ".niwa/launch-settings.json", settingsHint},
			{inst, ".mcp.json", serversHint},
			{inst, "~/.claude/settings.json", settingsHint},
			{clone, ".claude/settings.local.json", settingsHint},
			{clone, "../.claude/settings.json", settingsHint},
			{worktree, ".claude/settings.local.json", settingsHint},
			{worktree, "../../../.mcp.json", serversHint},
			{inst, filepath.Join(clone, ".claude", "settings.local.json"), settingsHint},
			{clone, "settings.json", ""},
			{worktree, "main.go", ""},
		} {
			command := hookDoc(t, inst, gatePayloadJSON(t, session, "Bash", map[string]any{"command": "cat " + tc.path}, "bypassPermissions", tc.dir))
			for what, doc := range map[string]gate.HookDoc{"cat": command, "Read": readDoc(t, inst, session, tc.path, tc.dir)} {
				what += " " + tc.path + " in " + tc.dir
				if tc.hint == "" {
					wantVerdict(t, what, doc, gate.VerdictNone)
					continue
				}
				wantVerdict(t, what, doc, gate.VerdictDeny, "secret-read: ", tc.hint)
			}
		}
		for _, line := range []string{
			"jq keys .claude/settings.json", "jq '.env | keys' .claude/settings.json", "jq '.hooks' .claude/settings.json",
			"jq keys .mcp.json", "jq '.mcpServers | keys' .mcp.json",
		} {
			wantVerdict(t, line, bash(t, inst, session, line, "bypassPermissions"), gate.VerdictNone)
		}
	}
}

// A Read call whose path the gate can't read is refused, as an edit's is.
func TestGateHookReadToolPayload(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	doc := hookDoc(t, inst, gatePayloadJSON(t, showSessionA, "Read", map[string]any{"file_path": 7}, "bypassPermissions", inst))
	if doc.Verdict != gate.VerdictDeny || doc.Failure != gate.FailurePayload {
		t.Errorf("doc = %+v, want the payload failure", doc)
	}
}

// While the policy can't load, a read of one of the files is still refused,
// and a Read of any other file goes on.
func TestGateHookSecretReadPolicyFailure(t *testing.T) {
	inst, _ := policyFailureWorkspace(t, gateBadOperation, "")
	secretReadFiles(t, inst)
	wantVerdict(t, "Read", readDoc(t, inst, showSessionA, ".claude/settings.json", inst), gate.VerdictDeny)
	wantVerdict(t, "cat", bash(t, inst, showSessionA, "cat .claude/settings.json", "bypassPermissions"), gate.VerdictDeny)
	wantVerdict(t, "Read of another file", readDoc(t, inst, showSessionA, "repo/settings.json", inst), gate.VerdictNone)
}

// explain gives a command's and a Read call's refusal as the hook does.
func TestGateExplainSecretRead(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	secretReadFiles(t, inst)
	input, err := json.Marshal(map[string]string{"file_path": filepath.Join(inst, ".mcp.json")})
	if err != nil {
		t.Fatal(err)
	}
	r := runGate(t, "", "explain", "--json", "--session", showSessionA, "-C", inst,
		"--command", "cat .claude/settings.json", "--command", "jq keys .claude/settings.json",
		"--tool", "Read", "--input", string(input))
	var doc gate.ExplainDoc
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil || r.code != 0 || len(doc.Results) != 3 {
		t.Fatalf("exit %d: %v\n%s%s", r.code, err, r.stdout, r.stderr)
	}
	for i, want := range []struct{ rule, reason string }{
		{secretReadRule, gate.ReasonReadSettings}, {"", ""}, {secretReadRule, gate.ReasonReadServers},
	} {
		got := doc.Results[i]
		if got.Rule != want.rule {
			t.Errorf("result %d: rule %q, want %q", i, got.Rule, want.rule)
		}
		if want.rule == "" {
			continue
		}
		if len(got.Operations) != 1 || got.Operations[0].Kind != "secret-read" || got.Operations[0].Reason != want.reason {
			t.Errorf("result %d: operations %+v, want one secret-read for %s", i, got.Operations, want.reason)
		}
	}
}
