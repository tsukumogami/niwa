package config

import (
	"strings"
	"testing"
)

// TestReviewWithheldEnvName: every credential shape is withheld from a watch
// review in any letter case, the model credentials are not, and neither is a
// plain name.
func TestReviewWithheldEnvName(t *testing.T) {
	for _, name := range []string{"GH_TOKEN", "github_token", "KOTO_DECIDER_API_KEY", "DEPLOY_SECRET", "DB_PASSWORD", "db_passwd", "NPM_PAT", "OPENAI_APIKEY", "GCP_CREDENTIALS", "AWS_ACCESS_KEY_ID", "aws_region", "TEST_ANTHROPIC_API_KEY", "anthropic_api_key"} {
		if !ReviewWithheldEnvName(name) {
			t.Errorf("%s isn't withheld", name)
		}
	}
	for _, name := range append([]string{"PATH", "HOME", "ANTHROPIC_BASE_URL", "ANTHROPIC_MODEL", "LANG", "TOKEN_COUNT"}, ModelCredentialEnvNames...) {
		if ReviewWithheldEnvName(name) {
			t.Errorf("%s is withheld", name)
		}
	}
}

// TestValidateSessionEnvName_CredentialMessage: the refusal still names the
// shape it matched.
func TestValidateSessionEnvName_CredentialMessage(t *testing.T) {
	for name, want := range map[string]string{
		"build_token":   "it looks like a credential (ends _TOKEN)",
		"AWS_PROFILE":   "it looks like a credential (starts AWS_)",
		"SOME_PASSWORD": "it looks like a credential (ends _PASSWORD)",
	} {
		err := ValidateSessionEnvName(name)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", name, err, want)
		}
	}
	if !CredentialShapedName("x_key") || CredentialShapedName("KEYS") {
		t.Errorf("CredentialShapedName disagrees with the shapes")
	}
}
