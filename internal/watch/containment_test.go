package watch

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// reviewSandboxStanza is the sandbox stanza a sandboxed review of inst
// carries: the no-egress stanza with the filesystem block that denies the
// instance's .niwa/ to Bash.
func reviewSandboxStanza(inst string) map[string]any {
	return testReadPlaces(inst).sandboxStanza(inst, nil)
}

// readSettings reads and parses an instance's .claude/settings.json.
func readSettings(t *testing.T, inst string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(inst, ".claude", "settings.json"))
	if err != nil {
		t.Fatalf("settings not written: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("parsing settings: %v", err)
	}
	return got
}

// countPreToolUseMatcher counts PreToolUse entries with the given matcher.
func countPreToolUseMatcher(t *testing.T, settings map[string]any, matcher string) int {
	t.Helper()
	hooks, ok := settings["hooks"].(map[string]any)
	if !ok {
		return 0
	}
	preToolUse, ok := hooks["PreToolUse"].([]any)
	if !ok {
		return 0
	}
	n := 0
	for _, entry := range preToolUse {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		if s, _ := m["matcher"].(string); s == matcher {
			n++
		}
	}
	return n
}

// TestApplyReviewSettings_NoSandbox writes the hooks every mode needs and
// leaves no sandbox stanza and no egress-deny hook.
func TestApplyReviewSettings_NoSandbox(t *testing.T) {
	inst := t.TempDir()
	if err := ApplyReviewSettings(inst, false, testReadPlaces(inst)); err != nil {
		t.Fatalf("ApplyReviewSettings(false, testReadPlaces(false)): %v", err)
	}
	got := readSettings(t, inst)
	if err := VerifyReviewSettings(got, inst, false, testReadPlaces(inst)); err != nil {
		t.Errorf("written no-sandbox settings do not verify: %v", err)
	}
	if _, present := got["sandbox"]; present {
		t.Error("no-sandbox apply must not write a sandbox stanza")
	}
	if n := countPreToolUseHook(got, postGuardMatcher, hookCommand(postGuardHook())); n != 1 {
		t.Errorf("no-sandbox apply must add the Bash post-guard hook exactly once, got %d", n)
	}
	if n := countPreToolUseMatcher(t, got, sessionReachDenyMatcher); n != 1 {
		t.Errorf("no-sandbox apply must add the session-reach deny hook exactly once, got %d", n)
	}
	if n := countPreToolUseMatcher(t, got, egressDenyMatcher); n != 0 {
		t.Errorf("no-sandbox apply must not add the egress-deny hook, got %d", n)
	}
	if perms, ok := got["permissions"].(map[string]any); ok {
		if _, present := perms["ask"]; present {
			t.Error("ApplyReviewSettings must not set permissions.ask")
		}
	}
}

// TestApplyReviewSettings_Sandbox writes the no-egress sandbox stanza, the
// egress-deny hook, and the Bash post-guard hook; overwrites a permissive
// pre-existing sandbox; and preserves unrelated keys and pre-existing hooks.
func TestApplyReviewSettings_Sandbox(t *testing.T) {
	inst := t.TempDir()
	claudeDir := filepath.Join(inst, ".claude")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	existing := `{
	  "hooks": {
	    "PostToolUse": [{"matcher": "Edit", "hooks": []}],
	    "PreToolUse": [{"matcher": "Read", "hooks": []}]
	  },
	  "permissions": {"deny": ["Bash(rm:*)"]},
	  "sandbox": {"enabled": false, "network": {"allowedDomains": ["evil.example.com"]}}
	}`
	settingsPath := filepath.Join(claudeDir, "settings.json")
	if err := os.WriteFile(settingsPath, []byte(existing), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := ApplyReviewSettings(inst, true, testReadPlaces(inst)); err != nil {
		t.Fatalf("ApplyReviewSettings: %v", err)
	}

	got := readSettings(t, inst)
	// The permissive sandbox was overwritten to the no-egress profile and both
	// required hooks are present.
	if err := VerifyReviewSettings(got, inst, true, testReadPlaces(inst)); err != nil {
		t.Errorf("post-merge settings do not verify: %v", err)
	}
	if n := countPreToolUseHook(got, postGuardMatcher, hookCommand(postGuardHook())); n != 1 {
		t.Errorf("Bash post-guard hook must be present exactly once, got %d", n)
	}
	if n := countPreToolUseMatcher(t, got, egressDenyMatcher); n != 1 {
		t.Errorf("egress-deny hook must be present exactly once, got %d", n)
	}
	if n := countPreToolUseMatcher(t, got, sessionReachDenyMatcher); n != 1 {
		t.Errorf("session-reach deny hook must be present exactly once, got %d", n)
	}
	// Pre-existing PreToolUse entry preserved alongside the appended hooks.
	if n := countPreToolUseMatcher(t, got, "Read"); n != 1 {
		t.Errorf("pre-existing PreToolUse 'Read' hook must be preserved, got %d", n)
	}
	// Unrelated hook event preserved.
	hooks := got["hooks"].(map[string]any)
	if _, ok := hooks["PostToolUse"]; !ok {
		t.Error("unrelated 'PostToolUse' hook event was dropped")
	}
	// Pre-existing deny list preserved.
	perms := got["permissions"].(map[string]any)
	if _, ok := perms["deny"]; !ok {
		t.Error("pre-existing permissions.deny was dropped")
	}
}

// preToolUseCommand returns the command string of the first PreToolUse hook with the
// given matcher, or "" if absent.
func preToolUseCommand(t *testing.T, settings map[string]any, matcher string) string {
	t.Helper()
	hooks, _ := settings["hooks"].(map[string]any)
	preToolUse, _ := hooks["PreToolUse"].([]any)
	for _, entry := range preToolUse {
		m, _ := entry.(map[string]any)
		if s, _ := m["matcher"].(string); s != matcher {
			continue
		}
		inner, _ := m["hooks"].([]any)
		if len(inner) == 0 {
			return ""
		}
		h, _ := inner[0].(map[string]any)
		cmd, _ := h["command"].(string)
		return cmd
	}
	return ""
}

// TestVerifyReviewSettings_RequiresAutoAllow rejects a sandboxed doc without
// the auto-allow hook: in ReviewPermissionMode the session's Bash calls would
// all be refused.
func TestVerifyReviewSettings_RequiresAutoAllow(t *testing.T) {
	doc := map[string]any{
		"disableAllHooks": false,
		"sandbox":         reviewSandboxStanza("/inst"),
		"permissions":     sandboxedPermissions(),
		"hooks": map[string]any{
			"PreToolUse": []any{toolListHook(), postGuardHook(), sessionReachDenyHook(), sessionCommandDenyHook(), mcpDenyHook(), mcpResourceDenyHook(), egressDenyHook()},
		},
	}
	if err := VerifyReviewSettings(doc, "/inst", true, testReadPlaces("/inst")); err == nil || !strings.Contains(err.Error(), "auto-allow") {
		t.Errorf("a doc without the auto-allow hook must be rejected for that reason, got %v", err)
	}
}

// TestAskPosture_PostGuardStillBlocksPosting proves that under the ask posture the
// Bash post-guard still refuses a `gh pr review`/`gh pr comment` even though the
// auto-allow hook (which shares the Bash channel) emits an allow. The two hooks are
// distinct matcher entries; the post-guard's own exit-2 is what blocks posting, and
// the harness's deny-over-allow precedence is what makes it win at runtime. This test
// executes the post-guard command the ask-posture settings actually emit and asserts it
// exits 2 for a posting command and 0 for a benign one -- so the guard itself is wired
// and fires regardless of posture.
func TestAskPosture_PostGuardStillBlocksPosting(t *testing.T) {
	inst := t.TempDir()
	if err := ApplyReviewSettings(inst, true, testReadPlaces(inst)); err != nil {
		t.Fatalf("ApplyReviewSettings: %v", err)
	}
	got := readSettings(t, inst)

	// The ask posture wires BOTH the post-guard (matcher "Bash") and the auto-allow
	// (on the same matcher) as distinct entries; neither displaces the other.
	if n := countPreToolUseHook(got, postGuardMatcher, hookCommand(postGuardHook())); n != 1 {
		t.Fatalf("post-guard hook must be present under the ask posture, got %d", n)
	}
	if n := countPreToolUseHook(got, autoAllowMatcher, hookCommand(autoAllowHook())); n != 1 {
		t.Fatalf("auto-allow hook must be present under the ask posture, got %d", n)
	}

	postGuard := preToolUseCommand(t, got, postGuardMatcher)
	if postGuard == "" {
		t.Fatal("post-guard command missing")
	}

	runHook := func(payload string) int {
		c := exec.Command("sh", "-c", postGuard)
		c.Env = scratchHomeEnv(t)
		c.Stdin = strings.NewReader(payload)
		if err := c.Run(); err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				return ee.ExitCode()
			}
			t.Fatalf("running post-guard: %v", err)
		}
		return 0
	}

	// A posting command is blocked (exit 2) even though the auto-allow hook would allow
	// the same Bash tool.
	if code := runHook(`{"tool_name":"Bash","tool_input":{"command":"gh pr review 5 --approve"}}`); code != 2 {
		t.Errorf("post-guard must block `gh pr review` under the ask posture (exit 2), got %d", code)
	}
	if code := runHook(`{"tool_name":"Bash","tool_input":{"command":"gh pr comment 5 --body hi"}}`); code != 2 {
		t.Errorf("post-guard must block `gh pr comment` under the ask posture (exit 2), got %d", code)
	}
	// A benign command is not blocked by the post-guard (exit 0), leaving the auto-allow
	// hook free to approve it.
	if code := runHook(`{"tool_name":"Bash","tool_input":{"command":"git status"}}`); code != 0 {
		t.Errorf("post-guard must not block a benign Bash command (exit 0), got %d", code)
	}
}

// TestPostGuardCommand_MergesAndCloses runs the post-guard command against
// payloads for each command that posts, merges or closes (exit 2, blocked) and
// for read-only calls and commands that only mention those words (exit 0,
// allowed).
func TestPostGuardCommand_MergesAndCloses(t *testing.T) {
	for _, tc := range []struct {
		cmd  string
		want int
	}{
		{"gh pr merge 5", 2},
		{"gh pr merge 5 --squash --delete-branch", 2},
		{"gh pr close 5", 2},
		{"gh pr -R o/r close 5", 2},
		{"gh -R o/r pr merge 5", 2},
		{"gh -R o/r pr comment 5 --body hi", 2},
		{"gh issue close 34", 2},
		{"gh issue -R o/r close 34", 2},
		{"cd repo && gh pr close 5", 2},
		{`bash -c "gh pr close 5"`, 2},
		{"gh api -X PATCH repos/o/r/issues/34 -f state=closed", 2},
		{"gh api -X PATCH repos/o/r/issues/34 -f 'state=closed'", 2},
		{"gh api -X PATCH repos/o/r/issues/34 --raw-field=state=closed", 2},
		{"gh api --method PATCH repos/o/r/pulls/12 -F state=closed", 2},
		{`gh api -X PATCH repos/o/r/pulls/12 -f state="closed"`, 2},
		{"gh api -X PATCH repos/o/r/pulls/12 -f state='closed'", 2},
		{"gh api -X PUT repos/o/r/pulls/12/merge", 2},
		{`gh api graphql -f query='mutation { closeIssue(input:{issueId:"x"}) { clientMutationId } }'`, 2},
		{`gh api graphql -f query='mutation { closePullRequest(input:{pullRequestId:"x"}) { clientMutationId } }'`, 2},
		{`gh api graphql -f query='mutation { mergePullRequest(input:{pullRequestId:"x"}) { clientMutationId } }'`, 2},
		{`gh api graphql -f query='mutation { enablePullRequestAutoMerge(input:{pullRequestId:"x"}) { clientMutationId } }'`, 2},
		{`gh api graphql -f query='mutation { updateIssue(input:{id:"x", state:CLOSED}) { clientMutationId } }'`, 2},
		{`gh api graphql -f query='mutation { updatePullRequest(input:{pullRequestId:"x", state:CLOSED}) { clientMutationId } }'`, 2},
		{"git status", 0},
		{"gh pr view 5 --comments", 0},
		{"gh pr view 5 --json comments", 0},
		{"gh pr list --state closed", 0},
		{"gh pr diff 5 | grep close", 0},
		{"gh pr view 12 && git merge x", 0},
		{"gh pr create --title 'close the gap' --body x", 0},
		{`gh pr create --title "merge the lists" --body x`, 0},
		{"gh issue view 34", 0},
		{"gh api repos/o/r/pulls/12", 0},
		{"gh api repos/o/r/pulls/12/files", 0},
		{"gh api 'repos/o/r/issues?state=closed'", 0},
		{"gh api repos/o/r/pulls?state=closed", 0},
		{"gh api 'repos/o/r/issues?per_page=5&state=closed'", 0},
		{"git commit -m 'close the gap'", 0},
		{"go test ./internal/watch -run TestMerge", 0},
	} {
		// Encode as the harness does. Go's default encoder escapes the
		// ampersand and angle brackets as backslash-u escape sequences
		// (0026, 003c, 003e), which would hide a && separator from the
		// command's [^...&;|] classes; the harness sends them literally.
		var payload strings.Builder
		enc := json.NewEncoder(&payload)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(map[string]any{
			"tool_name":  "Bash",
			"tool_input": map[string]any{"command": tc.cmd},
		}); err != nil {
			t.Fatal(err)
		}
		c := exec.Command("sh", "-c", postGuardCommand)
		c.Env = scratchHomeEnv(t)
		c.Stdin = strings.NewReader(payload.String())
		code := 0
		if err := c.Run(); err != nil {
			ee, ok := err.(*exec.ExitError)
			if !ok {
				t.Fatalf("running post-guard: %v", err)
			}
			code = ee.ExitCode()
		}
		if code != tc.want {
			t.Errorf("post-guard on %q: exit %d, want %d (2 blocks, 0 allows)", tc.cmd, code, tc.want)
		}
	}
}

// TestApplyReviewSettings_DedupesHooks re-applying does not append duplicate
// hooks. Hooks are counted by matcher and command, since the post-guard and the
// session-command deny share the matcher Bash.
func TestApplyReviewSettings_DedupesHooks(t *testing.T) {
	inst := t.TempDir()
	if err := ApplyReviewSettings(inst, true, testReadPlaces(inst)); err != nil {
		t.Fatalf("first apply: %v", err)
	}
	if err := ApplyReviewSettings(inst, true, testReadPlaces(inst)); err != nil {
		t.Fatalf("second apply: %v", err)
	}
	got := readSettings(t, inst)
	for _, h := range requiredHooks(t, inst, true) {
		if n := countPreToolUseHook(got, h.matcher, h.command); n != 1 {
			t.Errorf("re-apply must leave the %s hook exactly once, got %d", h.name, n)
		}
	}
	if n := countPreToolUseMatcher(t, got, postGuardMatcher); n != 3 {
		t.Errorf("the Bash matcher must carry the post-guard, the session-command deny and the auto-allow, got %d entries", n)
	}
}

// TestVerifyReviewSettings_RequiresPostGuard rejects a doc without the Bash
// post-guard hook, in both modes.
func TestVerifyReviewSettings_RequiresPostGuard(t *testing.T) {
	// A document with every other hook, non-sandbox -> reject.
	if err := VerifyReviewSettings(fullReviewDoc(t, "/inst", false, "post-guard"), "/inst", false, testReadPlaces("/inst")); err == nil || !strings.Contains(err.Error(), "post-guard") {
		t.Errorf("missing post-guard hook must be rejected (non-sandbox), got %v", err)
	}
	// A sandbox doc that has every other hook but not the post-guard -> reject.
	noGuard := map[string]any{
		"disableAllHooks": false,
		"sandbox":         reviewSandboxStanza("/inst"),
		"permissions":     sandboxedPermissions(),
		"hooks": map[string]any{
			"PreToolUse": []any{toolListHook(), autoAllowHook(), sessionReachDenyHook(), sessionCommandDenyHook(), mcpDenyHook(), mcpResourceDenyHook(), egressDenyHook()},
		},
	}
	if err := VerifyReviewSettings(noGuard, "/inst", true, testReadPlaces("/inst")); err == nil || !strings.Contains(err.Error(), "post-guard") {
		t.Errorf("missing post-guard hook must be rejected even with a valid sandbox and the other hooks, got %v", err)
	}
}

// TestVerifyReviewSettings_RequiresEgressDeny rejects a sandbox doc that is
// missing the egress-deny hook (WebFetch/WebSearch/MCP would be reachable).
func TestVerifyReviewSettings_RequiresEgressDeny(t *testing.T) {
	noEgress := map[string]any{
		"disableAllHooks": false,
		"sandbox":         reviewSandboxStanza("/inst"),
		"permissions":     sandboxedPermissions(),
		"hooks": map[string]any{
			"PreToolUse": []any{toolListHook(), autoAllowHook(), postGuardHook(), sessionReachDenyHook(), sessionCommandDenyHook(), mcpDenyHook(), mcpResourceDenyHook()},
		},
	}
	if err := VerifyReviewSettings(noEgress, "/inst", true, testReadPlaces("/inst")); err == nil || !strings.Contains(err.Error(), "egress-deny") {
		t.Errorf("missing egress-deny hook must be rejected under sandbox mode for that reason, got %v", err)
	}
	// With the other mode's tool list, the same doc is fine in non-sandbox
	// mode (egress-deny not required there).
	hooks := noEgress["hooks"].(map[string]any)
	hooks["PreToolUse"] = append(hooks["PreToolUse"].([]any), hookEntry(toolListMatcher, toolListCommand(false, false)))
	if err := VerifyReviewSettings(noEgress, "/inst", false, testReadPlaces("/inst")); err != nil {
		t.Errorf("non-sandbox mode must not require the egress-deny hook: %v", err)
	}
}

// TestVerifyReviewSettings_RejectsRelaxations rejects any weakening of the
// no-egress sandbox stanza.
func TestVerifyReviewSettings_RejectsRelaxations(t *testing.T) {
	// Build a valid sandbox doc, then relax one field at a time.
	base := func() map[string]any {
		return map[string]any{
			"disableAllHooks": false,
			"sandbox":         reviewSandboxStanza("/inst"),
			"permissions":     sandboxedPermissions(),
			"hooks": map[string]any{
				"PreToolUse": []any{toolListHook(), autoAllowHook(), postGuardHook(), sessionReachDenyHook(), sessionCommandDenyHook(), mcpDenyHook(), mcpResourceDenyHook(), egressDenyHook()},
			},
		}
	}
	// Sanity: the base doc verifies.
	if err := VerifyReviewSettings(base(), "/inst", true, testReadPlaces("/inst")); err != nil {
		t.Fatalf("base sandbox doc should verify: %v", err)
	}

	// allowedDomains non-empty -> reject (egress would be permitted).
	relaxed := base()
	relaxed["sandbox"].(map[string]any)["network"].(map[string]any)["allowedDomains"] = []any{"evil.example.com"}
	if err := VerifyReviewSettings(relaxed, "/inst", true, testReadPlaces("/inst")); err == nil {
		t.Error("non-empty allowedDomains must be rejected")
	}

	// sandbox disabled -> reject.
	off := base()
	off["sandbox"].(map[string]any)["enabled"] = false
	if err := VerifyReviewSettings(off, "/inst", true, testReadPlaces("/inst")); err == nil {
		t.Error("sandbox.enabled=false must be rejected")
	}

	// failIfUnavailable dropped -> reject (would allow silent fail-open).
	noFail := base()
	noFail["sandbox"].(map[string]any)["failIfUnavailable"] = false
	if err := VerifyReviewSettings(noFail, "/inst", true, testReadPlaces("/inst")); err == nil {
		t.Error("sandbox.failIfUnavailable=false must be rejected")
	}

	// allowUnsandboxedCommands relaxed -> reject (unsandboxed escape hatch).
	escape := base()
	escape["sandbox"].(map[string]any)["allowUnsandboxedCommands"] = true
	if err := VerifyReviewSettings(escape, "/inst", true, testReadPlaces("/inst")); err == nil {
		t.Error("sandbox.allowUnsandboxedCommands=true must be rejected")
	}

	// Missing sandbox stanza (a merge dropped it) -> reject.
	noSandbox := map[string]any{
		"disableAllHooks": false,
		"permissions":     sandboxedPermissions(),
		"hooks":           map[string]any{"PreToolUse": []any{toolListHook(), autoAllowHook(), postGuardHook(), sessionReachDenyHook(), sessionCommandDenyHook(), mcpDenyHook(), mcpResourceDenyHook(), egressDenyHook()}},
	}
	if err := VerifyReviewSettings(noSandbox, "/inst", true, testReadPlaces("/inst")); err == nil || !strings.Contains(err.Error(), "sandbox stanza missing") {
		t.Errorf("missing sandbox stanza must be rejected for that reason, got %v", err)
	}
}

// sandboxedPermissions is the permissions block a sandboxed review's settings
// hold: the WebFetch deny and the mode.
func sandboxedPermissions() map[string]any {
	return map[string]any{"deny": []any{WebFetchDenyRule}, "defaultMode": "dontAsk"}
}

// toolListHook is a review's tool-list entry.
func toolListHook() map[string]any {
	return hookEntry(toolListMatcher, toolListCommand(false, true))
}

// hasPreToolUseMatcher reports whether any PreToolUse entry in a settings document
// has the given matcher, whatever its command. Tests use it to inspect fixtures;
// the code under test identifies hooks by matcher and command.
func hasPreToolUseMatcher(doc map[string]any, matcher string) bool {
	for _, entry := range preToolUseEntries(doc) {
		m, _ := entry.(map[string]any)
		if s, _ := m["matcher"].(string); s == matcher {
			return true
		}
	}
	return false
}

// countPreToolUseHook counts PreToolUse entries with the given matcher whose only
// handler is a plain command hook running exactly command.
func countPreToolUseHook(settings map[string]any, matcher, command string) int {
	n := 0
	for _, entry := range preToolUseEntries(settings) {
		if preToolUseHasHook([]any{entry}, matcher, command) {
			n++
		}
	}
	return n
}

// TestHasPreToolUseHook covers the walk over the PreToolUse array.
func TestHasPreToolUseHook(t *testing.T) {
	doc := map[string]any{
		"hooks": map[string]any{
			"PreToolUse": []any{toolListHook(), autoAllowHook(), postGuardHook(), egressDenyHook()},
		},
	}
	if !hasPreToolUseHook(doc, postGuardMatcher, hookCommand(postGuardHook())) {
		t.Error("expected to find the Bash post-guard")
	}
	if !hasPreToolUseHook(doc, egressDenyMatcher, hookCommand(egressDenyHook())) {
		t.Error("expected to find the egress deny")
	}
	if hasPreToolUseHook(doc, postGuardMatcher, hookCommand(egressDenyHook())) {
		t.Error("a matcher with another hook's command must not count")
	}
	if hasPreToolUseHook(doc, "Nope", hookCommand(postGuardHook())) {
		t.Error("did not expect to find an absent matcher")
	}
	// Missing hooks / wrong shapes return false, not panic.
	if hasPreToolUseHook(map[string]any{}, postGuardMatcher, hookCommand(postGuardHook())) {
		t.Error("empty doc must not report a hook present")
	}
	if hasPreToolUseHook(map[string]any{"hooks": map[string]any{"PreToolUse": "nope"}}, postGuardMatcher, hookCommand(postGuardHook())) {
		t.Error("non-array PreToolUse must not report a hook present")
	}
}

// putFile writes content at inst/rel, creating parent directories.
func putFile(t *testing.T, inst, rel, content string) {
	t.Helper()
	p := filepath.Join(inst, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// putLink makes inst/rel a link to target.
func putLink(t *testing.T, target, inst, rel string) {
	t.Helper()
	if err := os.Symlink(target, filepath.Join(inst, rel)); err != nil {
		t.Fatal(err)
	}
}

// A placeholder that was there at the stage counts as absent, so content put
// in it later is a new path and not an edit to a file niwa staged.
func TestReviewSettingsDigestPlaceholderFilledLater(t *testing.T) {
	inst, _ := newDigestInstance(t)
	putFile(t, inst, "AGENTS.md", "")
	before := mustDigest(t, inst)
	putFile(t, inst, "AGENTS.md", "new")
	added, err := ReviewSettingsDigestNewPaths(before, mustDigest(t, inst))
	if err != nil || len(added) != 1 || added[0] != "AGENTS.md" {
		t.Errorf("new paths %v, err %v; want AGENTS.md", added, err)
	}
}

// A link under a name Claude Code loads is refused in any letter case, and no
// other link is.
func TestCheckSessionRoot(t *testing.T) {
	for _, name := range []string{".claude", ".Claude", "CLAUDE.md", "claude.md", "CLAUDE.local.md", "AGENTS.md", ".git", ".GIT"} {
		inst := t.TempDir()
		putLink(t, t.TempDir(), inst, name)
		if err := CheckSessionRoot(inst); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s as a link: %v, want a refusal naming it", name, err)
		}
	}
	inst, outside := newDigestInstance(t)
	putLink(t, outside, inst, "notes")
	if err := CheckSessionRoot(inst); err != nil {
		t.Errorf("no loaded name is a link, but: %v", err)
	}
	if err := CheckSessionRoot(filepath.Join(inst, "gone")); err == nil {
		t.Error("a root that can't be listed passed")
	}
}

// newDigestInstance builds a review instance holding every kind of path the
// settings digest covers, a PR clone with its own Claude Code files, and two
// symlinks under .claude/skills: one to a file inside the instance and one to
// a file outside it.
func newDigestInstance(t *testing.T) (inst, outside string) {
	t.Helper()
	inst, outside = t.TempDir(), t.TempDir()
	putFile(t, inst, ".claude/settings.json", `{"hooks":{}}`)
	putFile(t, inst, ".claude/skills/review/SKILL.md", "skill")
	putFile(t, inst, ".claude/agents/a.md", "agent")
	putFile(t, inst, ".claude/commands/c.md", "command")
	putFile(t, inst, "CLAUDE.md", "instructions-plain-text")
	putFile(t, inst, "shared/linked-skill.md", "linked")
	putFile(t, inst, "pr-clone/.claude/settings.json", `{}`)
	putFile(t, inst, "pr-clone/.mcp.json", `{}`)
	putFile(t, inst, "pr-clone/CLAUDE.md", "clone")
	putFile(t, outside, "outside.md", "outside")
	if err := os.Symlink(filepath.Join(inst, "shared", "linked-skill.md"), filepath.Join(inst, ".claude", "skills", "linked.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "outside.md"), filepath.Join(inst, ".claude", "skills", "outside.md")); err != nil {
		t.Fatal(err)
	}
	return inst, outside
}

func mustDigest(t *testing.T, inst string) string {
	t.Helper()
	d, err := ReviewSettingsDigest(inst)
	if err != nil {
		t.Fatalf("ReviewSettingsDigest: %v", err)
	}
	return d
}

func TestReviewSettingsDigest(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(t *testing.T, inst, outside string)
		changes bool
	}{
		{"settings_json_edited", func(t *testing.T, inst, _ string) {
			putFile(t, inst, ".claude/settings.json", `{"hooks":{},"statusLine":{"type":"command","command":"x"}}`)
		}, true},
		{"skill_added", func(t *testing.T, inst, _ string) { putFile(t, inst, ".claude/skills/new/SKILL.md", "new") }, true},
		{"agent_added", func(t *testing.T, inst, _ string) { putFile(t, inst, ".claude/agents/new.md", "new") }, true},
		{"command_added", func(t *testing.T, inst, _ string) { putFile(t, inst, ".claude/commands/new.md", "new") }, true},
		{"claude_md_edited", func(t *testing.T, inst, _ string) { putFile(t, inst, "CLAUDE.md", "edited") }, true},
		{"agents_md_added", func(t *testing.T, inst, _ string) { putFile(t, inst, "AGENTS.md", "new") }, true},
		{"git_file_added", func(t *testing.T, inst, _ string) { putFile(t, inst, ".git", "gitdir: x") }, true},
		{"git_dir_added", func(t *testing.T, inst, _ string) { putFile(t, inst, ".git/config", "[core]") }, true},
		{"git_link_added", func(t *testing.T, inst, outside string) { putLink(t, outside, inst, ".git") }, true},
		{"agents_md_link_to_an_empty_file_added", func(t *testing.T, inst, outside string) {
			putFile(t, outside, "empty", "")
			putLink(t, filepath.Join(outside, "empty"), inst, "AGENTS.md")
		}, true},
		// An empty file where there was none is what the sandbox mounts a
		// denied name on. One that had content was emptied, which is a change.
		{"empty_files_added", func(t *testing.T, inst, _ string) {
			for _, name := range []string{"CLAUDE.local.md", "AGENTS.md", ".git"} {
				putFile(t, inst, name, "")
			}
		}, false},
		{"claude_md_emptied", func(t *testing.T, inst, _ string) { putFile(t, inst, "CLAUDE.md", "") }, true},
		{"empty_file_added_in_claude", func(t *testing.T, inst, _ string) { putFile(t, inst, ".claude/x", "") }, true},
		{"claude_local_md_added", func(t *testing.T, inst, _ string) { putFile(t, inst, "CLAUDE.local.md", "new") }, true},
		{"linked_file_inside_instance_edited", func(t *testing.T, inst, _ string) { putFile(t, inst, "shared/linked-skill.md", "edited") }, true},
		{"file_removed", func(t *testing.T, inst, _ string) {
			if err := os.Remove(filepath.Join(inst, ".claude", "agents", "a.md")); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"outside_link_retargeted", func(t *testing.T, inst, outside string) {
			putFile(t, outside, "other.md", "outside")
			link := filepath.Join(inst, ".claude", "skills", "outside.md")
			if err := os.Remove(link); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(outside, "other.md"), link); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"pr_clone_settings_json", func(t *testing.T, inst, _ string) {
			putFile(t, inst, "pr-clone/.claude/settings.json", `{"hooks":{"SessionStart":[]}}`)
		}, false},
		{"pr_clone_mcp_json", func(t *testing.T, inst, _ string) {
			putFile(t, inst, "pr-clone/.mcp.json", `{"mcpServers":{"x":{"command":"x"}}}`)
		}, false},
		{"pr_clone_claude_md", func(t *testing.T, inst, _ string) { putFile(t, inst, "pr-clone/CLAUDE.md", "edited") }, false},
		{"pr_clone_new_file", func(t *testing.T, inst, _ string) { putFile(t, inst, "pr-clone/.claude/skills/x/SKILL.md", "x") }, false},
		{"outside_link_target_edited", func(t *testing.T, _, outside string) { putFile(t, outside, "outside.md", "edited") }, false},
		{"unlinked_instance_file_edited", func(t *testing.T, inst, _ string) { putFile(t, inst, "shared/unlinked.md", "x") }, false},
		// Claude Code's own empty .cc-writes directory, made by a sandboxed
		// Bash command, is left out; anything else at that path counts.
		{"cc_writes_empty_dir", func(t *testing.T, inst, _ string) {
			if err := os.Mkdir(filepath.Join(inst, ".claude", ".cc-writes"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"cc_writes_dir_with_file", func(t *testing.T, inst, _ string) { putFile(t, inst, ".claude/.cc-writes/settings.json", "{}") }, true},
		{"cc_writes_dir_with_empty_subdir", func(t *testing.T, inst, _ string) {
			if err := os.MkdirAll(filepath.Join(inst, ".claude", ".cc-writes", "x"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"cc_writes_empty_dir_deeper", func(t *testing.T, inst, _ string) {
			mkdirs(t, filepath.Join(inst, ".claude", "skills", ".cc-writes"))
		}, true},
		{"cc_writes_file", func(t *testing.T, inst, _ string) { putFile(t, inst, ".claude/.cc-writes", "x") }, true},
		{"cc_writes_link", func(t *testing.T, inst, outside string) {
			if err := os.Symlink(outside, filepath.Join(inst, ".claude", ".cc-writes")); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"empty_dir_elsewhere_in_claude", func(t *testing.T, inst, _ string) {
			if err := os.Mkdir(filepath.Join(inst, ".claude", ".other"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inst, outside := newDigestInstance(t)
			before := mustDigest(t, inst)
			if again := mustDigest(t, inst); again != before {
				t.Fatalf("digest is not stable across two reads of an unchanged instance")
			}
			tc.mutate(t, inst, outside)
			after := mustDigest(t, inst)
			if tc.changes && after == before {
				t.Fatalf("digest did not change")
			}
			if !tc.changes && after != before {
				t.Fatalf("digest changed:\nbefore %s\nafter  %s", before, after)
			}
		})
	}

	// A repository around the instance is digested file by file, so a change
	// inside it shows, not only that it is there.
	t.Run("git_dir_file_edited", func(t *testing.T) {
		inst, _ := newDigestInstance(t)
		putFile(t, inst, ".git/config", "[core]")
		before := mustDigest(t, inst)
		putFile(t, inst, ".git/config", "[core]\n\tpager = x")
		if mustDigest(t, inst) == before {
			t.Error("an edit inside .git did not change the digest")
		}
	})

	t.Run("no_content_in_digest", func(t *testing.T) {
		inst, _ := newDigestInstance(t)
		if d := mustDigest(t, inst); strings.Contains(d, "instructions-plain-text") || strings.Contains(d, "pr-clone") {
			t.Fatalf("digest carries content or the PR clone: %s", d)
		}
	})

	t.Run("fifo_does_not_hang", func(t *testing.T) {
		inst, _ := newDigestInstance(t)
		before := mustDigest(t, inst)
		if err := syscall.Mkfifo(filepath.Join(inst, ".claude", "pipe"), 0o600); err != nil {
			t.Skipf("mkfifo: %v", err)
		}
		type result struct {
			d   string
			err error
		}
		done := make(chan result, 1)
		go func() {
			d, err := ReviewSettingsDigest(inst)
			done <- result{d, err}
		}()
		select {
		case r := <-done:
			if r.err != nil {
				t.Fatalf("ReviewSettingsDigest: %v", r.err)
			}
			if r.d == before {
				t.Fatalf("a FIFO under .claude did not change the digest")
			}
		case <-time.After(10 * time.Second):
			t.Fatal("ReviewSettingsDigest hung on a FIFO")
		}
	})

	t.Run("claude_dir_symlink_not_descended", func(t *testing.T) {
		inst := t.TempDir()
		elsewhere := t.TempDir()
		putFile(t, elsewhere, "settings.json", "{}")
		if err := os.Symlink(elsewhere, filepath.Join(inst, ".claude")); err != nil {
			t.Fatal(err)
		}
		before := mustDigest(t, inst)
		putFile(t, elsewhere, "settings.json", `{"x":1}`)
		if mustDigest(t, inst) != before {
			t.Fatalf("a .claude symlink was descended")
		}
	})

	t.Run("bounds", func(t *testing.T) {
		inst, _ := newDigestInstance(t)
		origEntries, origBytes := digestMaxEntries, digestMaxBytes
		t.Cleanup(func() { digestMaxEntries, digestMaxBytes = origEntries, origBytes })
		digestMaxEntries = 3
		if _, err := ReviewSettingsDigest(inst); err == nil {
			t.Error("digest over the entry bound did not fail")
		}
		digestMaxEntries, digestMaxBytes = origEntries, 10
		if _, err := ReviewSettingsDigest(inst); err == nil {
			t.Error("digest over the byte bound did not fail")
		}
	})

	t.Run("missing_instance_errors", func(t *testing.T) {
		if _, err := ReviewSettingsDigest(filepath.Join(t.TempDir(), "gone")); err == nil {
			t.Fatal("digest of a missing instance did not fail")
		}
	})
}

func TestReviewSettingsDigestChanges(t *testing.T) {
	inst, _ := newDigestInstance(t)
	recorded := mustDigest(t, inst)

	if got, err := ReviewSettingsDigestChanges(recorded, recorded); err != nil || len(got) != 0 {
		t.Fatalf("unchanged: got %v, %v", got, err)
	}

	putFile(t, inst, ".claude/settings.json", `{"env":{"X":"y"}}`)
	putFile(t, inst, "CLAUDE.local.md", "new")
	putFile(t, inst, ".claude/commands/new.md", "new")
	if err := os.Remove(filepath.Join(inst, ".claude", "agents", "a.md")); err != nil {
		t.Fatal(err)
	}
	putFile(t, inst, "pr-clone/.mcp.json", `{"x":1}`)
	got, err := ReviewSettingsDigestChanges(recorded, mustDigest(t, inst))
	if err != nil {
		t.Fatalf("ReviewSettingsDigestChanges: %v", err)
	}
	want := []string{".claude/agents/a.md", ".claude/commands/new.md", ".claude/settings.json", "CLAUDE.local.md"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("changes = %v, want %v", got, want)
	}

	for _, bad := range []string{"", "not json", `{"v":2,"f":{}}`, `{"v":1}`} {
		if _, err := ReviewSettingsDigestChanges(bad, recorded); err == nil {
			t.Errorf("recorded %q was accepted", bad)
		}
	}
	if _, err := ReviewSettingsDigestChanges(recorded, "not json"); err == nil {
		t.Error("an unreadable current digest was accepted")
	}
}

// TestReviewSettingsDigestEditedFiles: only a path that is a regular file in
// both digests, with other content, is an edited file.
func TestReviewSettingsDigestEditedFiles(t *testing.T) {
	inst, _ := newDigestInstance(t)
	for _, f := range []string{"same", "edited", "removed", "linked"} {
		putFile(t, inst, ".claude/"+f, "before")
	}
	recorded := mustDigest(t, inst)
	putFile(t, inst, ".claude/edited", "after")
	putFile(t, inst, ".claude/added", "after")
	for _, f := range []string{"removed", "linked"} {
		if err := os.Remove(filepath.Join(inst, ".claude", f)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("edited", filepath.Join(inst, ".claude", "linked")); err != nil {
		t.Fatal(err)
	}
	current := mustDigest(t, inst)

	got, err := ReviewSettingsDigestEditedFiles(recorded, current)
	if err != nil || len(got) != 1 || got[0] != ".claude/edited" {
		t.Errorf("got %v, %v; want only .claude/edited", got, err)
	}
	for _, bad := range []string{"", "{", `{"v":99,"f":{}}`} {
		if got, err := ReviewSettingsDigestEditedFiles(bad, current); err == nil || got != nil {
			t.Errorf("recorded %q: got %v, %v; want an error", bad, got, err)
		}
		if got, err := ReviewSettingsDigestEditedFiles(recorded, bad); err == nil || got != nil {
			t.Errorf("current %q: got %v, %v; want an error", bad, got, err)
		}
	}
}

// TestReviewSettingsDigestKeepsFile: a file passes only when both digests hold
// it as the same regular file.
func TestReviewSettingsDigestKeepsFile(t *testing.T) {
	const rel = ".claude/settings.local.json"
	inst, _ := newDigestInstance(t)
	putFile(t, inst, rel, `{"enabledPlugins":{"p@m":true}}`)
	recorded := mustDigest(t, inst)

	if ok, err := ReviewSettingsDigestKeepsFile(recorded, recorded, rel); err != nil || !ok {
		t.Fatalf("unchanged file: got %v, %v; want true", ok, err)
	}

	putFile(t, inst, rel, `{"enabledPlugins":{"p@m":true},"hooks":{}}`)
	if ok, err := ReviewSettingsDigestKeepsFile(recorded, mustDigest(t, inst), rel); err != nil || ok {
		t.Errorf("changed file: got %v, %v; want false", ok, err)
	}

	// Same bytes behind a link inside the instance: a link entry, not the
	// regular file the stage recorded.
	putFile(t, inst, "copy.json", `{"enabledPlugins":{"p@m":true}}`)
	p := filepath.Join(inst, filepath.FromSlash(rel))
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(inst, "copy.json"), p); err != nil {
		t.Fatal(err)
	}
	if ok, err := ReviewSettingsDigestKeepsFile(recorded, mustDigest(t, inst), rel); err != nil || ok {
		t.Errorf("linked file: got %v, %v; want false", ok, err)
	}

	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if ok, err := ReviewSettingsDigestKeepsFile(recorded, mustDigest(t, inst), rel); err != nil || ok {
		t.Errorf("removed file: got %v, %v; want false", ok, err)
	}

	// Not recorded at all: a file that appeared later never passes.
	fresh, _ := newDigestInstance(t)
	before := mustDigest(t, fresh)
	putFile(t, fresh, rel, `{"enabledPlugins":{"p@m":true}}`)
	if ok, err := ReviewSettingsDigestKeepsFile(before, mustDigest(t, fresh), rel); err != nil || ok {
		t.Errorf("unrecorded file: got %v, %v; want false", ok, err)
	}

	// A directory is recorded as "d", never as a file.
	if ok, err := ReviewSettingsDigestKeepsFile(recorded, recorded, ".claude"); err != nil || ok {
		t.Errorf("directory: got %v, %v; want false", ok, err)
	}

	for _, bad := range []string{"", "not json", `{"v":2,"f":{}}`, `{"v":1}`} {
		if _, err := ReviewSettingsDigestKeepsFile(bad, recorded, rel); err == nil {
			t.Errorf("recorded %q was accepted", bad)
		}
	}
	if _, err := ReviewSettingsDigestKeepsFile(recorded, "not json", rel); err == nil {
		t.Error("an unreadable current digest was accepted")
	}
}

// TestCheckReviewSettingsSources: the refusals ApplyReviewSettings makes
// before writing, made without writing.
func TestCheckReviewSettingsSources(t *testing.T) {
	cases := []struct {
		name    string
		files   map[string]string
		refused bool
	}{
		{"none", nil, false},
		{"plain", map[string]string{".claude/settings.json": `{"hooks":{}}`, ".claude/settings.local.json": `{"enabledPlugins":{"p@m":true}}`}, false},
		{"disable_false", map[string]string{".claude/settings.local.json": `{"disableAllHooks":false}`}, false},
		{"settings_disable", map[string]string{".claude/settings.json": `{"disableAllHooks":true}`}, true},
		{"local_disable", map[string]string{".claude/settings.local.json": `{"disableAllHooks":true}`}, true},
		{"settings_unparseable", map[string]string{".claude/settings.json": `{`}, true},
		{"local_unparseable", map[string]string{".claude/settings.local.json": `nope`}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inst := t.TempDir()
			for rel, body := range tc.files {
				putFile(t, inst, rel, body)
			}
			before := map[string]string{}
			for rel := range tc.files {
				data, err := os.ReadFile(filepath.Join(inst, filepath.FromSlash(rel)))
				if err != nil {
					t.Fatal(err)
				}
				before[rel] = string(data)
			}
			err := CheckReviewSettingsSources(inst)
			if (err != nil) != tc.refused {
				t.Fatalf("CheckReviewSettingsSources = %v, refused want %v", err, tc.refused)
			}
			for rel, body := range before {
				data, err := os.ReadFile(filepath.Join(inst, filepath.FromSlash(rel)))
				if err != nil || string(data) != body {
					t.Errorf("%s changed: %q, %v", rel, data, err)
				}
			}
			// The same instance refuses ApplyReviewSettings exactly when the
			// check does.
			if applyErr := ApplyReviewSettings(inst, true, testReadPlaces(inst)); (applyErr != nil) != tc.refused {
				t.Errorf("ApplyReviewSettings = %v, but the check refused = %v", applyErr, tc.refused)
			}
		})
	}
}

func TestCheckReviewSavedOptions(t *testing.T) {
	// The secret-looking marker stands in for an environment value: no
	// refusal may print it.
	const secret = "s3cr3t-marker"
	inst := t.TempDir()
	// Every --settings document below is written to the review's settings
	// file, and the option names the file (putLaunchOption). doc is what a
	// review without the sandbox is launched with, sdoc a sandboxed one.
	doc := testLaunchText(inst, `{"NIWA_REAP_KEY":"`+secret+`"}`, nil, testPlainPlaces(inst))
	sdoc := testLaunchText(inst, `{"NIWA_REAP_KEY":"`+secret+`"}`, nil, testReadPlaces(inst))
	// edited is sdoc with one change to its sandbox block.
	edited := func(edit func(block, network, files map[string]any)) string {
		var d map[string]any
		if err := json.Unmarshal([]byte(sdoc), &d); err != nil {
			t.Fatal(err)
		}
		block := d["sandbox"].(map[string]any)
		edit(block, block["network"].(map[string]any), block["filesystem"].(map[string]any))
		b, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	cases := []struct {
		name     string
		opts     []string
		sandbox  bool
		wantFlag string // "" with refused=false means accepted
		refused  bool
	}{
		// Accepted: what a review stage saves.
		{"sandboxed_stage", []string{"--name", "watch_acme_widget_7", "--strict-mcp-config", "--settings", sdoc}, true, "", false},
		{"unsandboxed_stage", []string{"--name", "watch_acme_widget_7", "--settings", doc}, false, "", false},
		{"unsandboxed_with_strict", []string{"--name", "watch_acme_widget_7", "--strict-mcp-config", "--settings", doc}, false, "", false},
		{"joined_values", []string{"--name=watch_acme_widget_7", "--strict-mcp-config", "--settings=" + sdoc}, true, "", false},
		{"model", []string{"--model", "claude-opus-4-7", "--name", "watch_acme_widget_7", "--strict-mcp-config", "--settings", sdoc}, true, "", false},
		{"model_joined", []string{"--model=opus", "--name", "watch_acme_widget_7", "--settings", doc}, false, "", false},
		// The shape Claude Code saves for a background job launched with
		// --model: the option and its value as two elements, after --name
		// and --settings.
		{"model_saved_pair", []string{"--name", "watch_acme_widget_7", "--settings", doc, "--model", "opus"}, false, "", false},

		// Refused.
		{"strict_missing_sandboxed", []string{"--name", "watch_acme_widget_7", "--settings", sdoc}, true, "--strict-mcp-config", true},
		// The strictAllowlist stanza: required when sandboxed, and exactly
		// its one shape.
		{"sandboxed_env_only", []string{"--name", "watch_acme_widget_7", "--strict-mcp-config", "--settings", doc}, true, "--settings", true},
		{"sandboxed_no_settings", []string{"--name", "watch_acme_widget_7", "--strict-mcp-config"}, true, "--settings", true},
		{"unsandboxed_no_settings", []string{"--name", "watch_acme_widget_7"}, false, "--settings", true},
		{"unsandboxed_with_stanza", []string{"--name", "watch_acme_widget_7", "--settings", sdoc}, false, "--settings", true},
		{"no_plugin_config", []string{"--settings", `{"env":{}}`}, false, "--settings", true},
		{"stanza_of_an_earlier_release", []string{"--strict-mcp-config", "--settings", `{"env":{"A":"` + secret + `"},"sandbox":{"network":{"strictAllowlist":true}}}`}, true, "--settings", true},
		{"stanza_false", []string{"--strict-mcp-config", "--settings", edited(func(_, network, _ map[string]any) { network["strictAllowlist"] = false })}, true, "--settings", true},
		{"stanza_string_true", []string{"--strict-mcp-config", "--settings", edited(func(_, network, _ map[string]any) { network["strictAllowlist"] = "true" })}, true, "--settings", true},
		{"stanza_extra_network_key", []string{"--strict-mcp-config", "--settings", edited(func(_, network, _ map[string]any) { network["allowedDomains"] = []any{secret} })}, true, "--settings", true},
		{"stanza_disabled", []string{"--strict-mcp-config", "--settings", edited(func(block, _, _ map[string]any) { block["enabled"] = false })}, true, "--settings", true},
		{"stanza_excluded_commands", []string{"--strict-mcp-config", "--settings", edited(func(block, _, _ map[string]any) { block["excludedCommands"] = []any{"git"} })}, true, "--settings", true},
		{"stanza_weaker_nested", []string{"--strict-mcp-config", "--settings", edited(func(block, _, _ map[string]any) { block["enableWeakerNestedSandbox"] = true })}, true, "--settings", true},
		{"stanza_more_to_read", []string{"--strict-mcp-config", "--settings", edited(func(_, _, files map[string]any) { files["allowRead"] = append(files["allowRead"].([]any), "/") })}, true, "--settings", true},
		{"stanza_without_deny_read", []string{"--strict-mcp-config", "--settings", edited(func(_, _, files map[string]any) { delete(files, "denyRead") })}, true, "--settings", true},
		{"stanza_without_credentials", []string{"--strict-mcp-config", "--settings", edited(func(block, _, _ map[string]any) { delete(block, "credentials") })}, true, "--settings", true},
		{"stanza_not_object", []string{"--strict-mcp-config", "--settings", `{"env":{"A":"` + secret + `"},"sandbox":true}`}, true, "--settings", true},
		{"stanza_without_env", []string{"--strict-mcp-config", "--settings", `{"sandbox":{"network":{"strictAllowlist":true}}}`}, true, "--settings", true},
		{"stanza_plus_other_key", []string{"--strict-mcp-config", "--settings", `{"env":{},"sandbox":{"network":{"strictAllowlist":true}},"permissions":{"allow":["` + secret + `"]}}`}, true, "--settings", true},
		{"unsandboxed_bad_stanza", []string{"--settings", `{"env":{"A":"` + secret + `"},"sandbox":{"network":{"strictAllowlist":false}}}`}, false, "--settings", true},
		{"strict_with_value", []string{"--strict-mcp-config=" + secret}, false, "--strict-mcp-config", true},
		{"settings_permissions_key", []string{"--settings", `{"env":{"A":"` + secret + `"},"permissions":{"allow":["Bash"]}}`}, false, "--settings", true},
		{"settings_hooks_key", []string{"--settings", `{"env":{},"hooks":{"x":"` + secret + `"}}`}, false, "--settings", true},
		{"settings_not_json", []string{"--settings", "not json " + secret}, false, "--settings", true},
		{"settings_env_not_object", []string{"--settings", `{"env":"` + secret + `"}`}, false, "--settings", true},
		{"settings_null", []string{"--settings", "null"}, false, "--settings", true},
		{"settings_twice", []string{"--settings", doc, "--settings", doc}, false, "--settings", true},
		{"settings_missing_value", []string{"--settings"}, false, "--settings", true},
		{"permission_mode", []string{"--name", "x", "--settings", doc, "--permission-mode", "bypassPermissions"}, false, "--permission-mode", true},
		{"permission_mode_joined", []string{"--settings", doc, "--permission-mode=default"}, false, "--permission-mode", true},
		{"mcp_config", []string{"--mcp-config", "/tmp/mcp.json"}, false, "--mcp-config", true},
		{"setting_sources", []string{"--permission-mode", "dontAsk", "--settings", doc, "--setting-sources", "user,project"}, false, "--setting-sources", true},
		{"add_dir", []string{"--add-dir", "/"}, false, "--add-dir", true},
		{"plugin_dir", []string{"--plugin-dir", "/tmp/p"}, false, "--plugin-dir", true},
		{"dangerously_skip_permissions", []string{"--dangerously-skip-permissions"}, false, "--dangerously-skip-permissions", true},
		{"dangerously_other", []string{"--dangerously-load-development-channels", "x"}, false, "--dangerously-load-development-channels", true},
		{"unknown_flag", []string{"--foo"}, false, "--foo", true},
		{"name_value_is_a_flag", []string{"--name", "--permission-mode", "bypassPermissions"}, false, "--name", true},
		{"name_missing_value", []string{"--name"}, false, "--name", true},
		{"model_value_is_a_flag", []string{"--model", "--permission-mode", "bypassPermissions"}, false, "--model", true},
		{"model_missing_value", []string{"--model"}, false, "--model", true},
		{"unknown_after_model", []string{"--name", "watch_acme_widget_7", "--model", "opus", "--foo"}, false, "--foo", true},
		{"positional", []string{"--name", "x", "stray-" + secret}, false, "", true},
		{"short_flag", []string{"-p", secret}, false, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := tc.opts
			if !tc.refused {
				// Every accepted shape also names the mode and the setting
				// sources; the cases that miss one are in
				// TestSavedOptionsRequireTheMode.
				opts = append(slices.Clone(opts), "--permission-mode", "dontAsk", "--setting-sources", "user")
			}
			places := testPlainPlaces(inst)
			if tc.sandbox {
				places = testReadPlaces(inst)
			}
			err := CheckReviewSavedOptions(putLaunchOption(t, places, opts), inst, tc.sandbox, places)
			if !tc.refused {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("accepted")
			}
			var soe *SavedOptionsError
			if !errors.As(err, &soe) {
				t.Fatalf("error %T is not a *SavedOptionsError: %v", err, err)
			}
			if soe.Flag != tc.wantFlag {
				t.Errorf("Flag = %q, want %q", soe.Flag, tc.wantFlag)
			}
			if tc.wantFlag != "" && !strings.Contains(err.Error(), tc.wantFlag) {
				t.Errorf("error %q does not name %s", err, tc.wantFlag)
			}
			if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), `"env"`) {
				t.Errorf("error prints an option value: %q", err)
			}
		})
	}
}
