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

// Beside the mode, a session's options name the user's settings alone, once.
func TestCheckSessionOptions_SettingSources(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		ok   bool
	}{
		"pair":          {[]string{"--setting-sources", "user"}, true},
		"joined":        {[]string{"--setting-sources=user"}, true},
		"missing":       {nil, false},
		"with project":  {[]string{"--setting-sources", "user,project"}, false},
		"project alone": {[]string{"--setting-sources=project"}, false},
		"empty":         {[]string{"--setting-sources="}, false},
		"no value":      {[]string{"--setting-sources"}, false},
		"twice":         {[]string{"--setting-sources", "user", "--setting-sources", "user"}, false},
		"then another":  {[]string{"--setting-sources", "user", "--setting-sources=local"}, false},
	} {
		err := CheckSessionOptions(append([]string{"--permission-mode", "dontAsk"}, tc.args...))
		if (err == nil) != tc.ok || err != nil && !strings.Contains(err.Error(), "--setting-sources") {
			t.Errorf("%s: CheckSessionOptions with %q = %v, want ok %v", name, tc.args, err, tc.ok)
		}
	}
}

func TestCheckSessionOptions_Mode(t *testing.T) {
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
		if err := CheckSessionOptions(append([]string{"--setting-sources", "user"}, tc.args...)); (err == nil) != tc.ok {
			t.Errorf("%s: CheckSessionOptions(%q) = %v, want ok %v", name, tc.args, err, tc.ok)
		}
	}
}

// A continuation re-applies the saved options, so they have to name the mode.
func TestSavedOptionsRequireTheMode(t *testing.T) {
	inst := t.TempDir()
	places := testPlainPlaces(inst)
	base := putLaunchOption(t, places, []string{"--name", "watch_acme_widget_7", "--setting-sources", "user", "--settings", testLaunchText(inst, `{}`, nil, places)})
	if err := CheckReviewSavedOptions(append(base[:len(base):len(base)], "--permission-mode", "dontAsk"), inst, false, places); err != nil {
		t.Errorf("saved options with the mode are refused: %v", err)
	}
	for _, extra := range [][]string{
		nil,
		{"--permission-mode", "default"},
		{"--permission-mode=bypassPermissions"},
		{"--permission-mode", "dontAsk", "--permission-mode", "dontAsk"},
	} {
		err := CheckReviewSavedOptions(append(base[:len(base):len(base)], extra...), inst, false, places)
		if err == nil || !strings.Contains(err.Error(), "--permission-mode") {
			t.Errorf("saved options with %q: %v, want a refusal naming --permission-mode", extra, err)
		}
	}
	noSources := putLaunchOption(t, places, []string{"--permission-mode", "dontAsk", "--settings", testLaunchText(inst, `{}`, nil, places)})
	if err := CheckReviewSavedOptions(noSources, inst, false, places); err == nil || !strings.Contains(err.Error(), "--setting-sources") {
		t.Errorf("saved options without the setting sources: %v, want a refusal naming --setting-sources", err)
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

// In the mode every call that needs approval is refused, so a hook has to
// approve Bash where the sandbox holds it, and only there.
func TestReviewHooksApproveWhatTheModeWouldRefuse(t *testing.T) {
	for sandbox, want := range map[bool]int{true: 1, false: 0} {
		inst := t.TempDir()
		if err := ApplyReviewSettings(inst, sandbox, testReadPlaces(inst)); err != nil {
			t.Fatal(err)
		}
		if n := countPreToolUseHook(readSettings(t, inst), autoAllowMatcher, hookCommand(autoAllowHook())); n != want {
			t.Errorf("sandbox=%v: %d auto-allow hooks, want %d", sandbox, n, want)
		}
	}
}

// Settings staged in the sandbox keep it when they are applied again without
// it, and verify under the new value only once that is done.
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
}
