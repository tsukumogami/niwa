package watch

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func putSettingsFile(t *testing.T, inst, name, doc string) {
	t.Helper()
	dir := filepath.Join(inst, ".claude")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Both values of watch_sandbox write the one mode, over whatever the workspace had, and the
// check refuses settings without it.
func TestReviewSettingsNameTheMode(t *testing.T) {
	for _, mode := range reviewModes {
		inst := t.TempDir()
		putSettingsFile(t, inst, "settings.json", `{"permissions":{"defaultMode":"bypassPermissions","deny":["Bash(rm:*)"]}}`)
		if err := ApplyReviewSettings(inst, mode.sandbox, testReadPlaces(inst)); err != nil {
			t.Fatalf("%+v: %v", mode, err)
		}
		got := readSettings(t, inst)
		perms := got["permissions"].(map[string]any)
		if perms["defaultMode"] != ReviewPermissionMode {
			t.Errorf("%+v: defaultMode = %v, want %s", mode, perms["defaultMode"], ReviewPermissionMode)
		}
		if deny, _ := perms["deny"].([]any); len(deny) == 0 || deny[0] != "Bash(rm:*)" {
			t.Errorf("%+v: the workspace's deny rule was dropped: %v", mode, perms["deny"])
		}
		if got["disableAllHooks"] != false {
			t.Errorf("%+v: disableAllHooks = %v, want false", mode, got["disableAllHooks"])
		}
		if err := VerifyReviewSettings(got, inst, mode.sandbox, testReadPlaces(inst)); err != nil {
			t.Errorf("%+v: the written settings don't verify: %v", mode, err)
		}

		for _, bad := range []any{"default", "bypassPermissions", "", nil} {
			perms["defaultMode"] = bad
			if err := VerifyReviewSettings(got, inst, mode.sandbox, testReadPlaces(inst)); err == nil {
				t.Errorf("%+v: settings with defaultMode %v verify", mode, bad)
			}
		}
		delete(perms, "defaultMode")
		if err := VerifyReviewSettings(got, inst, mode.sandbox, testReadPlaces(inst)); err == nil {
			t.Errorf("%+v: settings with no defaultMode verify", mode)
		}
		perms["defaultMode"] = ReviewPermissionMode
		delete(got, "disableAllHooks")
		if err := VerifyReviewSettings(got, inst, mode.sandbox, testReadPlaces(inst)); err == nil {
			t.Errorf("%+v: settings that leave disableAllHooks to another file verify", mode)
		}
	}
}

func TestReviewSettingsRefuseWhatCannotCarryTheMode(t *testing.T) {
	inst := t.TempDir()
	putSettingsFile(t, inst, "settings.json", `{"permissions":"all"}`)
	if err := ApplyReviewSettings(inst, false, testReadPlaces(inst)); err == nil {
		t.Error("settings whose permissions isn't an object were accepted")
	}

	for doc, refused := range map[string]bool{
		`{"permissions":{"defaultMode":"bypassPermissions"}}`: true,
		`{"permissions":{"defaultMode":7}}`:                   true,
		`{"permissions":"all"}`:                               true,
		`{"permissions":{"defaultMode":"dontAsk"}}`:           false,
		`{"permissions":{"deny":["Read(x)"]}}`:                false,
		`{}`:                                                  false,
	} {
		inst := t.TempDir()
		putSettingsFile(t, inst, "settings.local.json", doc)
		if err := CheckReviewSettingsSources(inst); (err != nil) != refused {
			t.Errorf("settings.local.json %s: CheckReviewSettingsSources = %v, want refused %v", doc, err, refused)
		}
		if err := ApplyReviewSettings(inst, true, testReadPlaces(inst)); (err != nil) != refused {
			t.Errorf("settings.local.json %s: ApplyReviewSettings = %v, want refused %v", doc, err, refused)
		}
	}
}

func TestCheckSessionPermissionMode(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		ok   bool
	}{
		"pair":                 {[]string{"--name", "x", "--permission-mode", "dontAsk"}, true},
		"joined":               {[]string{"--permission-mode=dontAsk", "--name", "x"}, true},
		"missing":              {[]string{"--name", "x"}, false},
		"none":                 {nil, false},
		"another mode":         {[]string{"--permission-mode", "bypassPermissions"}, false},
		"another case":         {[]string{"--permission-mode", "dontask"}, false},
		"empty":                {[]string{"--permission-mode="}, false},
		"no value":             {[]string{"--name", "x", "--permission-mode"}, false},
		"twice":                {[]string{"--permission-mode", "dontAsk", "--permission-mode", "dontAsk"}, false},
		"then another":         {[]string{"--permission-mode", "dontAsk", "--permission-mode=default"}, false},
		"skips permissions":    {[]string{"--permission-mode", "dontAsk", "--dangerously-skip-permissions"}, false},
		"allows skipping them": {[]string{"--permission-mode", "dontAsk", "--allow-dangerously-skip-permissions"}, false},
	} {
		if err := CheckSessionPermissionMode(tc.args); (err == nil) != tc.ok {
			t.Errorf("%s: CheckSessionPermissionMode(%q) = %v, want ok %v", name, tc.args, err, tc.ok)
		}
	}
}

// A continuation re-applies the saved options, so they have to name the mode.
func TestSavedOptionsRequireTheMode(t *testing.T) {
	base := []string{"--name", "watch_acme_widget_7", "--settings", `{"env":{}}`}
	if err := CheckReviewSavedOptions(append(base[:len(base):len(base)], "--permission-mode", "dontAsk"), "/i", false, &ReadPlaces{}); err != nil {
		t.Errorf("saved options with the mode are refused: %v", err)
	}
	for _, extra := range [][]string{
		nil,
		{"--permission-mode", "default"},
		{"--permission-mode=bypassPermissions"},
		{"--permission-mode", "dontAsk", "--permission-mode", "dontAsk"},
	} {
		err := CheckReviewSavedOptions(append(base[:len(base):len(base)], extra...), "/i", false, &ReadPlaces{})
		if err == nil || !strings.Contains(err.Error(), "--permission-mode") {
			t.Errorf("saved options with %q: %v, want a refusal naming --permission-mode", extra, err)
		}
	}
	pair, err := LaunchOptionsDigest([]string{"--permission-mode", "dontAsk"})
	if err != nil {
		t.Fatal(err)
	}
	joined, err := LaunchOptionsDigest([]string{"--permission-mode=dontAsk"})
	if err != nil || pair != joined {
		t.Errorf("the two spellings digest differently: %s, %s (%v)", pair, joined, err)
	}
	if other, _ := LaunchOptionsDigest([]string{"--permission-mode", "default"}); other == pair {
		t.Error("another mode has the same digest")
	}
}

func fsPayload(t *testing.T, tool, path, cwd string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"tool_name": tool, "tool_input": map[string]any{"file_path": path}, "cwd": cwd})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func fsApprove(t *testing.T, payload, root, store, approve string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := GuardFSApprove(strings.NewReader(payload), &out, &errOut, root, store, approve)
	return code, out.String(), errOut.String()
}

func TestGuardFSApproveInside(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	for _, p := range []string{DefaultDraftRelPath, "pr-clone/a/b.go"} {
		code, out, _ := fsApprove(t, fsPayload(t, "Write", filepath.Join(root, p), root), root, "", ApproveInside)
		if code != 0 || !strings.Contains(out, `"permissionDecision":"allow"`) {
			t.Errorf("%s: exit %d, stdout %q; want an allow", p, code, out)
		}
	}
	for _, p := range []string{filepath.Join(outside, "x"), "~/.bashrc", filepath.Join(root, ".claude", "settings.json"), filepath.Join(root, ".niwa", "instance.json"), ""} {
		code, out, errOut := fsApprove(t, fsPayload(t, "Write", p, root), root, "", ApproveInside)
		if code != 2 || out != "" || errOut == "" {
			t.Errorf("%q: exit %d, stdout %q, stderr %q; want a refusal and no decision", p, code, out, errOut)
		}
	}
}

func TestGuardFSApproveDraftOnly(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "pr-clone", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	drafts := []string{"watch-review-draft.md", "watch-review-draft.json"}
	allowed := func(p, cwd string) bool {
		code, out, _ := fsApprove(t, fsPayload(t, "Write", p, cwd), root, "", ApproveDraft)
		if code == 0 != strings.Contains(out, `"permissionDecision":"allow"`) {
			t.Errorf("%s: exit %d with stdout %q", p, code, out)
		}
		return code == 0
	}
	for _, d := range drafts {
		p := filepath.Join(root, d)
		if !allowed(p, root) || !allowed(d, root) {
			t.Errorf("%s is refused before it exists", d)
		}
		if err := os.WriteFile(p, []byte("draft"), 0o644); err != nil {
			t.Fatal(err)
		}
		if !allowed(p, root) {
			t.Errorf("%s is refused once it exists", d)
		}
	}
	for _, p := range []string{
		filepath.Join(root, "notes.md"), filepath.Join(root, "WATCH-REVIEW-DRAFT.md"),
		filepath.Join(root, "watch-review-draft.md", "x"),
		filepath.Join(root, "pr-clone", "watch-review-draft.md"),
		filepath.Join(root, "pr-clone", ".git", "config"), filepath.Join(t.TempDir(), "watch-review-draft.md"),
	} {
		if allowed(p, root) {
			t.Errorf("%s is allowed", p)
		}
	}
	// A relative name lands in the session's working directory.
	if allowed("watch-review-draft.md", filepath.Join(root, "pr-clone")) {
		t.Error("a relative draft name from another directory is allowed")
	}

	for _, d := range drafts {
		p := filepath.Join(root, d)
		target := filepath.Join(root, "pr-clone", ".git", "config")
		if err := os.WriteFile(target, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
		if allowed(p, root) {
			t.Errorf("%s is allowed through a link", d)
		}
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(target, p); err != nil {
			t.Fatal(err)
		}
		if allowed(p, root) {
			t.Errorf("%s is allowed with a second hard link", d)
		}
	}
}

func TestGuardFSApproveUnknownValueRefuses(t *testing.T) {
	root := t.TempDir()
	for _, v := range []string{"", "all", "Inside"} {
		if code, out, _ := fsApprove(t, fsPayload(t, "Write", filepath.Join(root, "x"), root), root, "", v); code != 2 || out != "" {
			t.Errorf("--approve %q: exit %d, stdout %q; want a refusal", v, code, out)
		}
	}
}

// In the mode every call that needs approval is refused, so the hooks have to
// approve what the rules let through, in each value of watch_sandbox.
func TestReviewHooksApproveWhatTheModeWouldRefuse(t *testing.T) {
	for _, tc := range []struct {
		sandbox   bool
		approve   string
		autoAllow int
	}{{true, "--approve inside", 1}, {false, "--approve draft", 0}} {
		inst := t.TempDir()
		if err := ApplyReviewSettings(inst, tc.sandbox, testReadPlaces(inst)); err != nil {
			t.Fatal(err)
		}
		got := readSettings(t, inst)
		cmd := preToolUseCommand(t, got, fsGuardMatcher)
		if !strings.Contains(cmd, tc.approve) || strings.Contains(cmd, "--ask-outside") {
			t.Errorf("sandbox=%v: the write guard runs %q, want %s", tc.sandbox, cmd, tc.approve)
		}
		if n := countPreToolUseHook(got, autoAllowMatcher, hookCommand(autoAllowHook())); n != tc.autoAllow {
			t.Errorf("sandbox=%v: %d auto-allow hooks, want %d", tc.sandbox, n, tc.autoAllow)
		}
	}
}

// A review staged in the sandbox and continued after watch_sandbox was turned
// off keeps its sandbox, whose Bash is approved, and may write only its draft
// files. Its settings verify under the new value only once a continuation has
// applied them.
func TestReviewSettingsAfterTheSandboxIsTurnedOff(t *testing.T) {
	inst := t.TempDir()
	if err := ApplyReviewSettings(inst, true, testReadPlaces(inst)); err != nil {
		t.Fatal(err)
	}
	staged := readSettings(t, inst)
	if err := VerifyReviewSettings(staged, inst, false, testReadPlaces(inst)); err == nil {
		t.Error("settings staged under required verify under off before a continuation")
	}
	if err := ApplyReviewSettings(inst, false, testReadPlaces(inst)); err != nil {
		t.Fatal(err)
	}
	got := readSettings(t, inst)
	if err := VerifyReviewSettings(got, inst, false, testReadPlaces(inst)); err != nil {
		t.Errorf("the re-applied settings don't verify: %v", err)
	}
	was, _ := json.Marshal(staged["sandbox"])
	now, _ := json.Marshal(got["sandbox"])
	if staged["sandbox"] == nil || !bytes.Equal(was, now) {
		t.Errorf("the sandbox changed from %s to %s", was, now)
	}
	if !hasPreToolUseHook(got, fsGuardMatcher, fsGuardCommand(inst, false, "")) {
		t.Error("no guard holds the review to its draft files")
	}
}
