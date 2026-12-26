package watch

import (
	"errors"
	"strings"
	"testing"
)

// TestCheckReviewSavedOptionsRequiresStrictAllowlist pins that a sandboxed
// review's saved options carry the strictAllowlist stanza in their --settings
// document. Without it, a flagless wake re-applies a document that lets Claude
// Code ask about a host off the allowlist, and nobody is there to answer.
func TestCheckReviewSavedOptionsRequiresStrictAllowlist(t *testing.T) {
	// The secret-looking marker stands in for an environment value: no
	// refusal may print it.
	const secret = "s3cr3t-marker"
	inst := t.TempDir()
	places := testReadPlaces(inst)
	envOnly := testLaunchText(inst, `{"NIWA_REAP_KEY":"`+secret+`"}`, nil, testPlainPlaces(inst))
	withStanza := testLaunchText(inst, `{"NIWA_REAP_KEY":"`+secret+`"}`, nil, places)

	refused := putLaunchOption(t, places, []string{"--name", "watch_acme_widget_7", "--strict-mcp-config", "--settings", envOnly})
	err := CheckReviewSavedOptions(refused, inst, true, places)
	var soe *SavedOptionsError
	if err == nil {
		t.Fatalf("sandboxed saved options whose --settings lacks sandbox.network.strictAllowlist=true were accepted, so a wake leaves Claude Code asking about an unlisted host")
	}
	if !errors.As(err, &soe) || soe.Flag != "--settings" {
		t.Fatalf("sandboxed saved options without sandbox.network.strictAllowlist were refused on the wrong flag (want --settings), so the refusal doesn't name why Claude Code would keep asking about an unlisted host")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("refusal for a missing strictAllowlist (the check that stops Claude Code asking about an unlisted host) prints an env value")
	}

	accepted := putLaunchOption(t, places, []string{"--name", "watch_acme_widget_7", "--permission-mode", "dontAsk", "--strict-mcp-config", "--setting-sources", "user", "--settings", withStanza})
	if err := CheckReviewSavedOptions(accepted, inst, true, places); err != nil {
		var got *SavedOptionsError
		flag := ""
		if errors.As(err, &got) {
			flag = got.Flag
		}
		t.Fatalf("sandboxed saved options carrying sandbox.network.strictAllowlist=true were refused on %q, so no review that refuses instead of asking about an unlisted host could ever be woken", flag)
	}
}
