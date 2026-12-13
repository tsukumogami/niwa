package watch

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestApplyReviewSettingsWithholdsSecretEnv pins the settings half of
// niwa#732: provisioning writes promoted, resolved values into the review
// instance root's settings env, which a review session started there loads.
// A secret-named entry is removed when the review settings are applied, the
// model credentials and plain entries stay, and a second apply changes
// nothing.
func TestApplyReviewSettingsWithholdsSecretEnv(t *testing.T) {
	for _, sandbox := range []bool{false, true} {
		inst := t.TempDir()
		writeSettingsDoc(t, inst, map[string]any{
			"env": map[string]any{
				"GH_TOKEN":                "fake",
				"KOTO_DECIDER_API_KEY":    "fake",
				"AWS_SECRET_ACCESS_KEY":   "fake",
				"ANTHROPIC_API_KEY":       "fake",
				"CLAUDE_CODE_OAUTH_TOKEN": "fake",
				"BUILD_LABEL":             "plain",
			},
		})
		if err := ApplyReviewSettings(inst, sandbox, false); err != nil {
			t.Fatalf("sandbox=%v: ApplyReviewSettings: %v", sandbox, err)
		}
		env, _ := readSettings(t, inst)["env"].(map[string]any)
		var leaked []string
		for _, n := range []string{"GH_TOKEN", "KOTO_DECIDER_API_KEY", "AWS_SECRET_ACCESS_KEY"} {
			if _, ok := env[n]; ok {
				leaked = append(leaked, n)
			}
		}
		sort.Strings(leaked)
		if len(leaked) > 0 {
			t.Errorf("sandbox=%v: a secret-named variable reaches the review session through its settings env: %s", sandbox, strings.Join(leaked, ", "))
		}
		for _, n := range []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN", "BUILD_LABEL"} {
			if _, ok := env[n]; !ok {
				t.Errorf("sandbox=%v: the settings env lost %s", sandbox, n)
			}
		}
	}
}

// TestApplyReviewSettingsReport_NamesWithheld: the report names each removed
// entry once, sorted, and nothing on a re-apply; an env left with nothing in
// it is removed, and the re-apply leaves the file byte-identical.
func TestApplyReviewSettingsReport_NamesWithheld(t *testing.T) {
	inst := t.TempDir()
	writeSettingsDoc(t, inst, map[string]any{"env": map[string]any{"GH_TOKEN": "fake", "db_password": "fake"}})
	got, err := ApplyReviewSettingsReport(inst, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "GH_TOKEN,db_password" {
		t.Errorf("withheld = %q, want GH_TOKEN, db_password", got)
	}
	if _, ok := readSettings(t, inst)["env"]; ok {
		t.Errorf("an env left empty stayed in the settings")
	}
	first, err := os.ReadFile(filepath.Join(inst, ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	again, err := ApplyReviewSettingsReport(inst, true, false)
	if err != nil || len(again) != 0 {
		t.Errorf("re-apply withheld %q (err %v), want nothing", again, err)
	}
	if second, _ := os.ReadFile(filepath.Join(inst, ".claude", "settings.json")); !bytes.Equal(first, second) {
		t.Errorf("a re-apply changed settings.json")
	}
}

// TestVerifyReviewSettings_RefusesSecretEnv: settings whose env still holds a
// secret-named entry fail the check, so a wake that finds one put back after
// the stage refuses rather than handing it to the session. The model
// credentials pass.
func TestVerifyReviewSettings_RefusesSecretEnv(t *testing.T) {
	inst := t.TempDir()
	if err := ApplyReviewSettings(inst, true, false); err != nil {
		t.Fatal(err)
	}
	settings := readSettings(t, inst)
	settings["env"] = map[string]any{"ANTHROPIC_API_KEY": "fake", "ANTHROPIC_AUTH_TOKEN": "fake", "CLAUDE_CODE_OAUTH_TOKEN": "fake"}
	if err := VerifyReviewSettings(settings, inst, true, false); err != nil {
		t.Errorf("model credentials refused: %v", err)
	}
	settings["env"] = map[string]any{"ANTHROPIC_API_KEY": "fake", "Slack_Bot_Token": "fake"}
	err := VerifyReviewSettings(settings, inst, true, false)
	if err == nil || !strings.Contains(err.Error(), "Slack_Bot_Token") {
		t.Fatalf("err = %v, want a refusal naming Slack_Bot_Token", err)
	}
	if strings.Contains(err.Error(), "fake") {
		t.Errorf("the refusal carries a value: %v", err)
	}
}
