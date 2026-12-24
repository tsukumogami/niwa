package watch

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// requiredHookNames is, for each review mode, the names of the PreToolUse hooks
// that mode must carry, written out as literals. The tests in this file build their
// cases from it rather than from reviewHooks(), so a hook dropped from
// reviewHooks() fails a test instead of dropping out of every test with it.
var requiredHookNames = map[string][]string{
	"no-sandbox": {
		"tool-list", "post-guard", "session-reach deny", "session-command deny", "MCP deny", "MCP resource deny",
		"filesystem-guard",
	},
	"sandbox-hard-deny": {
		"tool-list", "post-guard", "session-reach deny", "session-command deny", "MCP deny", "MCP resource deny",
		"egress-deny", "auto-allow", "filesystem-guard",
	},
	"sandbox-ask": {
		"tool-list", "post-guard", "session-reach deny", "session-command deny", "MCP deny", "MCP resource deny",
		"egress-deny", "auto-allow", "filesystem-guard",
	},
}

// requiredHookIdentity binds each hook name to its matcher, written out as a
// literal, and its command, taken from the hook's own builder (never from
// reviewHooks()). The filesystem guard's command names the instance and what it
// approves, which the sandbox decides.
var requiredHookIdentity = map[string]struct {
	matcher string
	command func(inst string, sandbox bool) string
}{
	"post-guard":           {"Bash", func(string, bool) string { return hookCommand(postGuardHook()) }},
	"session-reach deny":   {"SendMessage|SendFile|RemoteTrigger|ListAgents", func(string, bool) string { return sessionReachDenyCommand() }},
	"session-command deny": {"Bash", func(string, bool) string { return sessionCommandDenyCommand() }},
	"MCP deny":             {"^mcp__", func(string, bool) string { return mcpDenyCommand() }},
	"MCP resource deny":    {"ListMcpResourcesTool|ReadMcpResourceTool", func(string, bool) string { return mcpDenyCommand() }},
	"egress-deny":          {"WebFetch|WebSearch", func(string, bool) string { return hookCommand(egressDenyHook()) }},
	"auto-allow":           {"Bash|Read|Glob|Grep", func(string, bool) string { return hookCommand(autoAllowHook()) }},
	"filesystem-guard":     {"Write|Edit|MultiEdit|NotebookEdit", func(inst string, sandbox bool) string { return fsGuardCommand(inst, sandbox, "") }},
	"tool-list":            {"*", func(string, bool) string { return toolListCommand(false) }},
}

// requiredHook is one hook a mode must carry, as the fixed lists above give it.
type requiredHook struct {
	name, matcher, command string
}

// requiredHooks returns the hooks the fixed lists say a review of inst in the given
// mode must carry. It fails the test for a mode or a name the lists don't know.
func requiredHooks(t *testing.T, inst string, sandbox, ask bool) []requiredHook {
	t.Helper()
	mode := ""
	for _, m := range reviewModes {
		if m.sandbox == sandbox && m.ask == ask {
			mode = m.name
		}
	}
	names, ok := requiredHookNames[mode]
	if !ok {
		t.Fatalf("no fixed hook list for sandbox=%v ask=%v", sandbox, ask)
	}
	var hooks []requiredHook
	for _, name := range names {
		id, ok := requiredHookIdentity[name]
		if !ok {
			t.Fatalf("no fixed identity for hook %q", name)
		}
		hooks = append(hooks, requiredHook{name, id.matcher, id.command(inst, sandbox)})
	}
	return hooks
}

// fullReviewDoc builds a settings document holding everything a review of the
// instance inst needs in the given mode, by the fixed lists, minus the hook named
// skip (if any), plus any extra PreToolUse entries.
func fullReviewDoc(t *testing.T, inst string, sandbox, ask bool, skip string, extra ...any) map[string]any {
	t.Helper()
	perms := map[string]any{"defaultMode": "dontAsk"}
	doc := map[string]any{"permissions": perms, "disableAllHooks": false}
	if sandbox {
		doc["sandbox"] = reviewSandboxStanza(inst)
		perms["deny"] = []any{WebFetchDenyRule}
	}
	var pre []any
	for _, h := range requiredHooks(t, inst, sandbox, ask) {
		if h.name != skip {
			pre = append(pre, commandHook(h.matcher, h.command))
		}
	}
	pre = append(pre, extra...)
	doc["hooks"] = map[string]any{"PreToolUse": pre}
	return doc
}

// TestReviewHooks_FixedPerModeList holds reviewHooks(), ApplyReviewSettings and
// VerifyReviewSettings to the fixed per-mode lists: in each mode reviewHooks()
// names exactly the listed hooks with the listed identities, apply on an empty
// instance writes exactly those PreToolUse entries, a document carrying all of
// them verifies, and a document missing any one fails verification naming it.
func TestReviewHooks_FixedPerModeList(t *testing.T) {
	if len(requiredHookNames) != len(reviewModes) {
		t.Fatalf("fixed lists cover %d modes, reviewModes has %d", len(requiredHookNames), len(reviewModes))
	}
	for _, mode := range reviewModes {
		t.Run(mode.name, func(t *testing.T) {
			inst := t.TempDir()
			want := requiredHooks(t, inst, mode.sandbox, mode.ask)

			var gotNames, wantNames []string
			for _, h := range reviewHooks(inst, mode.sandbox) {
				gotNames = append(gotNames, h.name)
			}
			for _, h := range want {
				wantNames = append(wantNames, h.name)
			}
			if strings.Join(gotNames, ",") != strings.Join(wantNames, ",") {
				t.Fatalf("reviewHooks names:\n got  %q\n want %q", gotNames, wantNames)
			}
			for i, h := range reviewHooks(inst, mode.sandbox) {
				if h.matcher != want[i].matcher || h.command != want[i].command {
					t.Errorf("%s: reviewHooks identity (%q, %q), want (%q, %q)", h.name, h.matcher, h.command, want[i].matcher, want[i].command)
				}
				if built := h.build(); hookCommand(built) != want[i].command || built["matcher"] != want[i].matcher {
					t.Errorf("%s: the entry reviewHooks installs doesn't carry its identity: %v", h.name, built)
				}
			}

			if err := ApplyReviewSettings(inst, mode.sandbox, mode.ask); err != nil {
				t.Fatalf("ApplyReviewSettings: %v", err)
			}
			got := readSettings(t, inst)
			if n := len(preToolUseEntries(got)); n != len(want) {
				t.Errorf("apply on an empty instance wrote %d PreToolUse entries, want %d", n, len(want))
			}
			for _, h := range want {
				if n := countPreToolUseHook(got, h.matcher, h.command); n != 1 {
					t.Errorf("%s: %d entries after apply, want 1", h.name, n)
				}
			}

			if err := VerifyReviewSettings(fullReviewDoc(t, inst, mode.sandbox, mode.ask, ""), inst, mode.sandbox, mode.ask); err != nil {
				t.Errorf("a document carrying every listed hook must verify: %v", err)
			}
			for _, h := range want {
				err := VerifyReviewSettings(fullReviewDoc(t, inst, mode.sandbox, mode.ask, h.name), inst, mode.sandbox, mode.ask)
				if wantErr := h.name + " PreToolUse hook"; err == nil || !strings.Contains(err.Error(), wantErr) {
					t.Errorf("document without %s: error = %v, want one naming it", h.name, err)
				}
			}
		})
	}
}

// TestEgressDeny_StagedWithOldMatcher: a review staged while the egress-deny
// matcher still carried the dead mcp__ token holds an entry the current
// verification doesn't accept as the egress deny. The re-apply before a
// continuation keeps that entry and adds the current one beside it, after which
// the settings verify and a second re-apply changes nothing.
func TestEgressDeny_StagedWithOldMatcher(t *testing.T) {
	const oldMatcher = "WebFetch|WebSearch|mcp__"
	for _, mode := range reviewModes {
		if !mode.sandbox {
			continue
		}
		t.Run(mode.name, func(t *testing.T) {
			inst := t.TempDir()
			old := commandHook(oldMatcher, hookCommand(egressDenyHook()))
			doc := fullReviewDoc(t, inst, mode.sandbox, mode.ask, "egress-deny", old)
			if err := VerifyReviewSettings(doc, inst, mode.sandbox, mode.ask); err == nil || !strings.Contains(err.Error(), "egress-deny") {
				t.Fatalf("settings with only the old egress matcher: error = %v, want one naming the egress deny", err)
			}
			writeSettingsDoc(t, inst, doc)
			if err := ApplyReviewSettings(inst, mode.sandbox, mode.ask); err != nil {
				t.Fatalf("re-apply: %v", err)
			}
			got := readSettings(t, inst)
			if n := countPreToolUseHook(got, oldMatcher, hookCommand(egressDenyHook())); n != 1 {
				t.Errorf("re-apply must keep the old egress entry, got %d", n)
			}
			if n := countPreToolUseHook(got, "WebFetch|WebSearch", hookCommand(egressDenyHook())); n != 1 {
				t.Errorf("re-apply must add the current egress deny once, got %d", n)
			}
			if err := VerifyReviewSettings(got, inst, mode.sandbox, mode.ask); err != nil {
				t.Errorf("settings must verify after the re-apply: %v", err)
			}
			path := filepath.Join(inst, ".claude", "settings.json")
			first, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := ApplyReviewSettings(inst, mode.sandbox, mode.ask); err != nil {
				t.Fatalf("second re-apply: %v", err)
			}
			if second, err := os.ReadFile(path); err != nil || !bytes.Equal(first, second) {
				t.Errorf("a second re-apply changed settings.json (err %v)", err)
			}
		})
	}
}

// writeSettingsDoc writes doc as inst/.claude/settings.json.
func writeSettingsDoc(t *testing.T, inst string, doc map[string]any) {
	t.Helper()
	dir := filepath.Join(inst, ".claude")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeJSON(t, filepath.Join(dir, "settings.json"), doc)
}

// impostorCase is one entry that shares a review hook's matcher but is not that hook.
type impostorCase struct {
	name    string
	hook    string // the review hook it tries to stand in for
	matcher string
	command string
}

// impostorCases lists, for a mode, an "exit 0" impostor for every hook the mode
// needs, plus filesystem-guard entries built for another root or the other mode and a
// document session's tool list.
func impostorCases(t *testing.T, inst string, sandbox, ask bool) []impostorCase {
	var cases []impostorCase
	for _, h := range requiredHooks(t, inst, sandbox, ask) {
		cases = append(cases, impostorCase{h.name + " exit 0", h.name, h.matcher, "exit 0"})
	}
	return append(cases,
		impostorCase{"filesystem-guard other root", "filesystem-guard", fsGuardMatcher, fsGuardCommand(inst+"-other", sandbox, "")},
		impostorCase{"filesystem-guard other mode", "filesystem-guard", fsGuardMatcher, fsGuardCommand(inst, !sandbox, "")},
		impostorCase{"tool-list of a document session", "tool-list", toolListMatcher, toolListCommand(true)},
	)
}

// TestReviewHooks_ImpostorCannotStandIn: for every review hook in every mode where it
// applies, an entry with niwa's matcher and a different command fails verification
// with an error naming the hook, and apply keeps it and adds niwa's hook beside it.
func TestReviewHooks_ImpostorCannotStandIn(t *testing.T) {
	for _, mode := range reviewModes {
		probe := t.TempDir()
		for _, ic := range impostorCases(t, probe, mode.sandbox, mode.ask) {
			t.Run(mode.name+"/"+ic.name, func(t *testing.T) {
				inst := t.TempDir()
				// Rebuild the case against this subtest's instance.
				command := strings.ReplaceAll(ic.command, probe, inst)
				impostor := commandHook(ic.matcher, command)
				doc := fullReviewDoc(t, inst, mode.sandbox, mode.ask, ic.hook, impostor)

				err := VerifyReviewSettings(doc, inst, mode.sandbox, mode.ask)
				if err == nil {
					t.Fatal("an impostor must not satisfy verification")
				}
				if !strings.Contains(err.Error(), ic.hook) {
					t.Errorf("error %q does not name the %s hook", err, ic.hook)
				}

				writeSettingsDoc(t, inst, doc)
				if err := ApplyReviewSettings(inst, mode.sandbox, mode.ask); err != nil {
					t.Fatalf("ApplyReviewSettings with an impostor present: %v", err)
				}
				got := readSettings(t, inst)
				if !hasPreToolUseHook(got, ic.matcher, command) {
					t.Error("apply must keep the impostor entry")
				}
				for _, h := range requiredHooks(t, inst, mode.sandbox, mode.ask) {
					if n := countPreToolUseHook(got, h.matcher, h.command); n != 1 {
						t.Errorf("%s: %d entries after apply, want 1", h.name, n)
					}
				}
				if err := VerifyReviewSettings(got, inst, mode.sandbox, mode.ask); err != nil {
					t.Errorf("settings must verify once niwa's hook is beside the impostor: %v", err)
				}
			})
		}
	}
}

// TestReviewHooks_ExtraHandlerKeysCannotStandIn: niwa's matcher and exact command
// with an extra handler key, niwa's command under another matcher, and niwa's entry
// under another hook event each fail verification, for every hook in every mode.
func TestReviewHooks_ExtraHandlerKeysCannotStandIn(t *testing.T) {
	extras := map[string]any{"async": true, "timeout": 0.001, "once": true, "if": "Bash(never)"}
	for _, mode := range reviewModes {
		inst := t.TempDir()
		for _, h := range requiredHooks(t, inst, mode.sandbox, mode.ask) {
			for key, val := range extras {
				variant := map[string]any{
					"matcher": h.matcher,
					"hooks": []any{map[string]any{
						"type":    "command",
						"command": h.command,
						key:       val,
					}},
				}
				doc := fullReviewDoc(t, inst, mode.sandbox, mode.ask, h.name, variant)
				if err := VerifyReviewSettings(doc, inst, mode.sandbox, mode.ask); err == nil {
					t.Errorf("%s/%s: an entry carrying %q must not satisfy verification", mode.name, h.name, key)
				}
			}

			other := commandHook(h.matcher+"|Read", h.command)
			if h.matcher == autoAllowMatcher {
				other = commandHook("Bash|Read", h.command)
			}
			doc := fullReviewDoc(t, inst, mode.sandbox, mode.ask, h.name, other)
			if err := VerifyReviewSettings(doc, inst, mode.sandbox, mode.ask); err == nil {
				t.Errorf("%s/%s: niwa's command under matcher %q must not satisfy verification", mode.name, h.name, other["matcher"])
			}

			doc = fullReviewDoc(t, inst, mode.sandbox, mode.ask, h.name)
			doc["hooks"].(map[string]any)["PostToolUse"] = []any{commandHook(h.matcher, h.command)}
			if err := VerifyReviewSettings(doc, inst, mode.sandbox, mode.ask); err == nil {
				t.Errorf("%s/%s: niwa's entry under PostToolUse must not satisfy verification", mode.name, h.name)
			}
		}
	}
}

// TestApplyReviewSettings_ReapplyIsByteStable: re-applying to an unchanged instance
// leaves settings.json byte-identical, with every niwa hook present exactly once.
func TestApplyReviewSettings_ReapplyIsByteStable(t *testing.T) {
	for _, mode := range reviewModes {
		t.Run(mode.name, func(t *testing.T) {
			inst := t.TempDir()
			// Pre-existing content of the kinds a provisioned instance carries.
			writeSettingsDoc(t, inst, map[string]any{
				"permissions": map[string]any{"deny": []any{"Bash(rm:*)"}},
				"hooks": map[string]any{
					"PreToolUse":  []any{commandHook("Bash", "exit 0")},
					"PostToolUse": []any{commandHook("Edit", "true")},
				},
				"env": map[string]any{"A": "1", "B": 2.5},
			})
			path := filepath.Join(inst, ".claude", "settings.json")
			if err := ApplyReviewSettings(inst, mode.sandbox, mode.ask); err != nil {
				t.Fatalf("first apply: %v", err)
			}
			first, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := ApplyReviewSettings(inst, mode.sandbox, mode.ask); err != nil {
				t.Fatalf("second apply: %v", err)
			}
			second, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(first, second) {
				t.Errorf("re-apply changed settings.json:\nfirst:\n%s\nsecond:\n%s", first, second)
			}
			got := readSettings(t, inst)
			for _, h := range requiredHooks(t, inst, mode.sandbox, mode.ask) {
				if n := countPreToolUseHook(got, h.matcher, h.command); n != 1 {
					t.Errorf("%s: %d entries, want 1", h.name, n)
				}
			}
		})
	}
}

// TestReviewSettings_RefuseDisableAllHooks: disableAllHooks set to anything but
// false fails verification, and apply refuses it from either instance settings file
// without removing it.
func TestReviewSettings_RefuseDisableAllHooks(t *testing.T) {
	values := map[string]any{"true": true, "string": "false", "number": 0.0, "null": nil, "object": map[string]any{}}
	for _, mode := range reviewModes {
		inst := t.TempDir()
		for name, v := range values {
			doc := fullReviewDoc(t, inst, mode.sandbox, mode.ask, "")
			doc["disableAllHooks"] = v
			err := VerifyReviewSettings(doc, inst, mode.sandbox, mode.ask)
			if err == nil || !strings.Contains(err.Error(), "disableAllHooks") {
				t.Errorf("%s: disableAllHooks=%s: error = %v, want one naming disableAllHooks", mode.name, name, err)
			}
		}
		passing := fullReviewDoc(t, inst, mode.sandbox, mode.ask, "")
		if err := VerifyReviewSettings(passing, inst, mode.sandbox, mode.ask); err != nil {
			t.Errorf("%s: absent disableAllHooks must pass: %v", mode.name, err)
		}
		passing["disableAllHooks"] = false
		if err := VerifyReviewSettings(passing, inst, mode.sandbox, mode.ask); err != nil {
			t.Errorf("%s: disableAllHooks=false must pass: %v", mode.name, err)
		}

		for _, file := range []string{"settings.json", "settings.local.json"} {
			t.Run(mode.name+"/"+file, func(t *testing.T) {
				inst := t.TempDir()
				dir := filepath.Join(inst, ".claude")
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(dir, file)
				body := []byte(`{"disableAllHooks": true}`)
				if err := os.WriteFile(path, body, 0o644); err != nil {
					t.Fatal(err)
				}
				err := ApplyReviewSettings(inst, mode.sandbox, mode.ask)
				if err == nil || !strings.Contains(err.Error(), "disableAllHooks") {
					t.Fatalf("apply: error = %v, want one naming disableAllHooks", err)
				}
				after, rerr := os.ReadFile(path)
				if rerr != nil || !bytes.Equal(after, body) {
					t.Errorf("apply must leave %s as it was, got %q (err %v)", file, after, rerr)
				}
			})
		}

		t.Run(mode.name+"/false passes", func(t *testing.T) {
			inst := t.TempDir()
			dir := filepath.Join(inst, ".claude")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			for _, file := range []string{"settings.json", "settings.local.json"} {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(`{"disableAllHooks": false}`), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := ApplyReviewSettings(inst, mode.sandbox, mode.ask); err != nil {
				t.Errorf("disableAllHooks=false must not refuse: %v", err)
			}
		})
	}
}
