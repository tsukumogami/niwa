package watch

import (
	"regexp"
	"strings"
	"testing"
)

// mcpResourceTools are Claude Code's built-in tools that talk to MCP servers
// without an mcp__ name.
var mcpResourceTools = []string{"ListMcpResourcesTool", "ReadMcpResourceTool"}

// TestMCPResourceDenyMatcher_Form pins the matcher to the exact-list form Claude
// Code compares as a list of tool names, naming both resource tools and none of
// the tools a review relies on. It also shows why the hook is needed: the MCP
// deny's ^mcp__ doesn't match either tool.
func TestMCPResourceDenyMatcher_Form(t *testing.T) {
	if mcpResourceDenyMatcher != "ListMcpResourcesTool|ReadMcpResourceTool" {
		t.Fatalf("mcpResourceDenyMatcher = %q", mcpResourceDenyMatcher)
	}
	if !regexp.MustCompile(`^[A-Za-z|]+$`).MatchString(mcpResourceDenyMatcher) {
		t.Fatalf("matcher %q must hold only letters and |, or Claude Code reads it as a regular expression", mcpResourceDenyMatcher)
	}
	tokens := matcherTokens(mcpResourceDenyMatcher)
	for _, tool := range mcpResourceTools {
		found := false
		for _, tok := range tokens {
			if tok == tool {
				found = true
			}
		}
		if !found {
			t.Errorf("matcher must name %q", tool)
		}
		if regexp.MustCompile(mcpDenyMatcher).MatchString(tool) {
			t.Errorf("the MCP deny already matches %q; this hook would be redundant", tool)
		}
	}
	for _, tok := range tokens {
		for _, tool := range reviewToolNames {
			if tok == tool {
				t.Errorf("matcher must not name the review tool %q", tool)
			}
		}
	}
}

// TestApplyReviewSettings_MCPResourceDenyEveryMode: in every mode the applied
// settings carry the MCP resource deny exactly once and verify, settings without
// it fail verification naming it, and a settings document from before the hook
// existed gets it added on re-apply, as a continuation's re-apply does.
func TestApplyReviewSettings_MCPResourceDenyEveryMode(t *testing.T) {
	for _, mode := range reviewModes {
		t.Run(mode.name, func(t *testing.T) {
			inst := t.TempDir()
			if err := ApplyReviewSettings(inst, mode.sandbox, testReadPlaces(inst)); err != nil {
				t.Fatalf("ApplyReviewSettings: %v", err)
			}
			got := readSettings(t, inst)
			if n := countPreToolUseHook(got, mcpResourceDenyMatcher, mcpDenyCommand()); n != 1 {
				t.Errorf("MCP resource deny must be present exactly once, got %d", n)
			}
			if err := VerifyReviewSettings(got, inst, mode.sandbox, testReadPlaces(inst)); err != nil {
				t.Fatalf("applied settings must verify: %v", err)
			}
			err := VerifyReviewSettings(fullReviewDoc(t, inst, mode.sandbox, "MCP resource deny"), inst, mode.sandbox, testReadPlaces(inst))
			if want := `MCP resource deny PreToolUse hook (matcher "ListMcpResourcesTool|ReadMcpResourceTool") missing`; err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("settings without the MCP resource deny: error = %v, want one containing %q", err, want)
			}

			staged := t.TempDir()
			writeSettingsDoc(t, staged, fullReviewDoc(t, staged, mode.sandbox, "MCP resource deny"))
			if err := ApplyReviewSettings(staged, mode.sandbox, testReadPlaces(staged)); err != nil {
				t.Fatalf("re-apply on settings staged before the hook: %v", err)
			}
			if n := countPreToolUseHook(readSettings(t, staged), mcpResourceDenyMatcher, mcpDenyCommand()); n != 1 {
				t.Errorf("re-apply must add the MCP resource deny exactly once, got %d", n)
			}
		})
	}
}

// TestMCPResourceDeny_ImpostorCannotStandIn: in every mode, an entry with the
// resource tools' matcher running exit 0 fails verification, and re-applying
// keeps it and adds niwa's hook beside it, after which the settings verify.
func TestMCPResourceDeny_ImpostorCannotStandIn(t *testing.T) {
	for _, mode := range reviewModes {
		t.Run(mode.name, func(t *testing.T) {
			inst := t.TempDir()
			doc := fullReviewDoc(t, inst, mode.sandbox, "MCP resource deny", commandHook(mcpResourceDenyMatcher, "exit 0"))
			if err := VerifyReviewSettings(doc, inst, mode.sandbox, testReadPlaces(inst)); err == nil || !strings.Contains(err.Error(), "MCP resource deny") {
				t.Fatalf("an exit 0 entry on the resource matcher must fail verification naming the MCP resource deny, got %v", err)
			}
			writeSettingsDoc(t, inst, doc)
			if err := ApplyReviewSettings(inst, mode.sandbox, testReadPlaces(inst)); err != nil {
				t.Fatalf("ApplyReviewSettings with an impostor present: %v", err)
			}
			got := readSettings(t, inst)
			if !hasPreToolUseHook(got, mcpResourceDenyMatcher, "exit 0") {
				t.Error("apply must keep the impostor entry")
			}
			if n := countPreToolUseHook(got, mcpResourceDenyMatcher, mcpDenyCommand()); n != 1 {
				t.Errorf("niwa's MCP resource deny must be added once beside the impostor, got %d", n)
			}
			if err := VerifyReviewSettings(got, inst, mode.sandbox, testReadPlaces(inst)); err != nil {
				t.Errorf("settings must verify once niwa's hook is beside the impostor: %v", err)
			}
		})
	}
}

// TestMCPResourceDenyHook_CommandRefuses runs the command the applied settings
// carry under the resource tools' matcher, in every mode, against a PreToolUse
// payload for each resource tool: each exits 2 with exactly the refusal line on
// stderr and nothing on stdout.
func TestMCPResourceDenyHook_CommandRefuses(t *testing.T) {
	payloads := map[string]string{
		"ListMcpResourcesTool": `{"hook_event_name":"PreToolUse","tool_name":"ListMcpResourcesTool","tool_input":{}}`,
		"ReadMcpResourceTool":  `{"hook_event_name":"PreToolUse","tool_name":"ReadMcpResourceTool","tool_input":{"server":"github","uri":"repo://o/r"}}`,
	}
	for _, mode := range reviewModes {
		t.Run(mode.name, func(t *testing.T) {
			inst := t.TempDir()
			if err := ApplyReviewSettings(inst, mode.sandbox, testReadPlaces(inst)); err != nil {
				t.Fatalf("ApplyReviewSettings: %v", err)
			}
			cmd := preToolUseCommand(t, readSettings(t, inst), mcpResourceDenyMatcher)
			if cmd == "" {
				t.Fatal("applied settings carry no MCP resource deny command")
			}
			for _, tool := range mcpResourceTools {
				_, code, stdout, stderr := runMCPDenyCommand(t, cmd, payloads[tool])
				if code != 2 {
					t.Errorf("%s: exit code = %d, want 2", tool, code)
				}
				if stderr != mcpDenyMessage+"\n" {
					t.Errorf("%s: stderr = %q, want %q", tool, stderr, mcpDenyMessage+"\n")
				}
				if stdout != "" {
					t.Errorf("%s: stdout must be empty, got %q", tool, stdout)
				}
			}
		})
	}
}
