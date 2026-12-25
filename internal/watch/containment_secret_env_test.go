package watch

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// TestApplyReviewSettingsWithholdsSecretEnv pins the settings half of
// niwa#732: provisioning writes promoted, resolved values into the review
// instance root's settings env, which a review session started there loads.
// A secret-named entry is removed when the review settings are applied, and so
// is any other entry off the review allowlist (BUILD_LABEL); the model
// credentials stay.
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
		if err := ApplyReviewSettings(inst, sandbox, testReadPlaces(inst)); err != nil {
			t.Fatalf("sandbox=%v: ApplyReviewSettings: %v", sandbox, err)
		}
		env, _ := readSettings(t, inst)["env"].(map[string]any)
		var leaked []string
		for _, n := range []string{"GH_TOKEN", "KOTO_DECIDER_API_KEY", "AWS_SECRET_ACCESS_KEY", "BUILD_LABEL"} {
			if _, ok := env[n]; ok {
				leaked = append(leaked, n)
			}
		}
		sort.Strings(leaked)
		if len(leaked) > 0 {
			t.Errorf("sandbox=%v: a variable off the review allowlist reaches the review session through its settings env: %s", sandbox, strings.Join(leaked, ", "))
		}
		for _, n := range []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN"} {
			if _, ok := env[n]; !ok {
				t.Errorf("sandbox=%v: the settings env lost %s", sandbox, n)
			}
		}
	}
}

// writeJSONFile writes doc as JSON at rel under dir, creating parents.
func writeJSONFile(t *testing.T, dir, rel string, doc map[string]any) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// filesHolding lists the files under dir, relative to it, whose bytes contain
// marker.
func filesHolding(t *testing.T, dir, marker string) []string {
	t.Helper()
	var hits []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if bytes.Contains(data, []byte(marker)) {
			rel, _ := filepath.Rel(dir, p)
			hits = append(hits, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return hits
}

// TestWithholdReviewSecrets_EverySettingsFile: a review instance whose root
// settings.json and a repository's settings.local.json both hold env entries
// off the review allowlist, secret-named or not, comes out of the stage strip
// with none of their values in any file under the instance, the model
// credential and NIWA_BIN kept, the settings' other keys kept, every removed
// name reported once, and a second run changing nothing. Settings files in the
// PR clone are the PR author's and are left alone.
func TestWithholdReviewSecrets_EverySettingsFile(t *testing.T) {
	inst := t.TempDir()
	const rootSecret, repoSecret, oddValue = "root-secret-7f3a", "repo-secret-9c1d", "odd-value-0a6e"
	writeJSONFile(t, inst, ".claude/settings.json", map[string]any{"env": map[string]any{
		"GH_TOKEN": rootSecret, "ANTHROPIC_API_KEY": "model-kept", "NIWA_BIN": "/usr/bin/niwa", "BUILD_LABEL": oddValue,
	}})
	writeJSONFile(t, inst, "public/app/.claude/settings.local.json", map[string]any{
		"env":         map[string]any{"DEPLOY_SECRET": repoSecret, "AWS_REGION": repoSecret, "ZEBRA_WIDGET": oddValue},
		"permissions": map[string]any{"allow": []any{"Read"}},
	})
	if err := workspace.SaveState(inst, &workspace.InstanceState{SchemaVersion: workspace.SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	putManaged(t, inst, "public/app/.claude/settings.local.json", fileText(t, filepath.Join(inst, "public/app/.claude/settings.local.json")))
	writeJSONFile(t, inst, DefaultCloneRelDir+"/.claude/settings.json", map[string]any{"env": map[string]any{"PR_TOKEN": "pr-author"}})

	got, err := WithholdReviewSecrets(inst)
	if err != nil {
		t.Fatal(err)
	}
	if want := "AWS_REGION,BUILD_LABEL,DEPLOY_SECRET,GH_TOKEN,ZEBRA_WIDGET"; strings.Join(got, ",") != want {
		t.Errorf("withheld = %q, want %s", got, want)
	}
	for _, marker := range []string{rootSecret, repoSecret, oddValue} {
		if hits := filesHolding(t, inst, marker); len(hits) > 0 {
			t.Errorf("a settings value off the review allowlist reaches a file in the review instance: %s", strings.Join(hits, ", "))
		}
	}
	rootEnv, _ := readSettings(t, inst)["env"].(map[string]any)
	for _, n := range []string{"ANTHROPIC_API_KEY", "NIWA_BIN"} {
		if _, ok := rootEnv[n]; !ok {
			t.Errorf("the root settings env lost %s", n)
		}
	}
	repoData, err := os.ReadFile(filepath.Join(inst, "public", "app", ".claude", "settings.local.json"))
	if err != nil {
		t.Fatal(err)
	}
	var repoDoc map[string]any
	if err := json.Unmarshal(repoData, &repoDoc); err != nil {
		t.Fatal(err)
	}
	if _, ok := repoDoc["env"]; ok {
		t.Errorf("an env left empty stayed in the repository settings")
	}
	if _, ok := repoDoc["permissions"]; !ok {
		t.Errorf("the repository settings lost their other keys")
	}
	if hits := filesHolding(t, inst, "pr-author"); len(hits) != 1 {
		t.Errorf("the PR clone's settings were changed: %v", hits)
	}
	if err := CheckReviewSecrets(inst); err != nil {
		t.Errorf("CheckReviewSecrets after the strip: %v", err)
	}
	again, err := WithholdReviewSecrets(inst)
	if err != nil || len(again) != 0 {
		t.Errorf("second run withheld %q (err %v), want nothing", again, err)
	}
}

// TestCheckReviewSecrets_RefusesOneBack: a secret-named entry put back into a
// repository's settings.local.json after the stage is refused, naming the file
// and the variable, never the value.
func TestCheckReviewSecrets_RefusesOneBack(t *testing.T) {
	inst := t.TempDir()
	writeJSONFile(t, inst, "public/app/.claude/settings.local.json", map[string]any{"env": map[string]any{
		"ANTHROPIC_AUTH_TOKEN": "model-kept", "Slack_Bot_Token": "value-9e2b",
	}})
	err := CheckReviewSecrets(inst)
	if err == nil {
		t.Fatal("a secret-named settings entry passed the check")
	}
	for _, want := range []string{"public/app/.claude/settings.local.json", "Slack_Bot_Token"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal %q doesn't name %s", err, want)
		}
	}
	if strings.Contains(err.Error(), "value-9e2b") || strings.Contains(err.Error(), "model-kept") {
		t.Errorf("the refusal carries a value: %v", err)
	}
}

// TestVerifyReviewSettings_RefusesSecretEnv: settings whose env still holds a
// secret-named entry fail the check, so a wake that finds one put back after
// the stage refuses rather than handing it to the session. The model
// credentials pass.
func TestVerifyReviewSettings_RefusesSecretEnv(t *testing.T) {
	inst := t.TempDir()
	if err := ApplyReviewSettings(inst, true, testReadPlaces(inst)); err != nil {
		t.Fatal(err)
	}
	settings := readSettings(t, inst)
	settings["env"] = map[string]any{"ANTHROPIC_API_KEY": "fake", "ANTHROPIC_AUTH_TOKEN": "fake", "CLAUDE_CODE_OAUTH_TOKEN": "fake"}
	if err := VerifyReviewSettings(settings, inst, true, testReadPlaces(inst)); err != nil {
		t.Errorf("model credentials refused: %v", err)
	}
	settings["env"] = map[string]any{"ANTHROPIC_API_KEY": "fake", "Slack_Bot_Token": "fake"}
	err := VerifyReviewSettings(settings, inst, true, testReadPlaces(inst))
	if err == nil || !strings.Contains(err.Error(), "Slack_Bot_Token") {
		t.Fatalf("err = %v, want a refusal naming Slack_Bot_Token", err)
	}
	if strings.Contains(err.Error(), "fake") {
		t.Errorf("the refusal carries a value: %v", err)
	}
}
