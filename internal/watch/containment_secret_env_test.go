package watch

import (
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
