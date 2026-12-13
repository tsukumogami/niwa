package cli

import (
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

// Fake values only. A failure message names variables, never their values,
// since the test process may hold the developer's own credentials too.
const watchSecretFake = "fake-value-for-the-withhold-test"

// reviewModelCredentials are the names a review session needs to reach the
// model, which every launch keeps.
var reviewModelCredentials = []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"}

// credentialShaped reports whether name has a shape niwa's declared env lists
// refuse as a credential.
func credentialShaped(name string) bool {
	err := config.ValidateSessionEnvName(name)
	return err != nil && strings.Contains(err.Error(), "looks like a credential")
}

// withheldNamesIn lists the credential-shaped names in env that aren't model
// credentials, sorted.
func withheldNamesIn(names []string) []string {
	var out []string
	for _, n := range names {
		if credentialShaped(n) && !slices.Contains(reviewModelCredentials, n) {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// setReviewCallerEnv sets the caller environment the review tests launch
// from: secret-named variables a review must not get, the model credentials
// and plain variables it must.
func setReviewCallerEnv(t *testing.T) {
	t.Helper()
	for _, n := range []string{"GH_TOKEN", "GITHUB_TOKEN", "DEPLOY_SECRET", "AWS_ACCESS_KEY_ID", "OPENAI_API_KEY", "db_password"} {
		t.Setenv(n, watchSecretFake)
	}
	for _, n := range reviewModelCredentials {
		t.Setenv(n, watchSecretFake)
	}
	t.Setenv("ANTHROPIC_BASE_URL", "http://127.0.0.1:1")
	t.Setenv("LANG", "C.UTF-8")
}

// TestWatchReviewWithholdsSecretNamedEnv pins niwa#732: a secret-named
// variable in the caller's environment never reaches a review session that
// niwa watch stages, in its process environment or its settings env, and the
// variables the session needs to run (the model credentials, PATH, HOME and
// the rest of the plain environment) still do.
func TestWatchReviewWithholdsSecretNamedEnv(t *testing.T) {
	setReviewCallerEnv(t)
	req := watchLaunchRequest(t.TempDir(), "review it", nil, watchLaunchEnv(t.TempDir(), "watch-reap-key"))

	var procNames []string
	for _, kv := range req.Env {
		n, _, _ := strings.Cut(kv, "=")
		procNames = append(procNames, n)
	}
	if got := withheldNamesIn(procNames); len(got) > 0 {
		t.Errorf("a secret-named variable reaches the review session's process environment: %s", strings.Join(got, ", "))
	}
	var settingsNames []string
	for n := range settingsEnv(t, req.Passthrough) {
		settingsNames = append(settingsNames, n)
	}
	if got := withheldNamesIn(settingsNames); len(got) > 0 {
		t.Errorf("a secret-named variable reaches the review session's settings env: %s", strings.Join(got, ", "))
	}

	for _, n := range append([]string{"ANTHROPIC_BASE_URL", "LANG", "PATH", "HOME"}, reviewModelCredentials...) {
		if _, ok := envLookup(req.Env, n); !ok {
			t.Errorf("the review session lost %s, which it needs to run", n)
		}
	}
	if v, _ := envLookup(req.Env, config.ReapKeyEnv); v != "watch-reap-key" {
		t.Errorf("the review session lost its reap key")
	}
}
