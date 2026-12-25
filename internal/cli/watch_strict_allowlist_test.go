package cli

import (
	"encoding/json"
	"testing"

	"github.com/tsukumogami/niwa/internal/launchplan"
)

// reviewLaunchSettingsDoc returns the decoded --settings document from a launch's
// passthrough, or nil when the launch carries none. It never prints the
// document: it can hold env values.
func reviewLaunchSettingsDoc(t *testing.T, passthrough []string) map[string]any {
	t.Helper()
	flag := claudeLaunchSpec().Flags.Settings
	for i := 0; i < len(passthrough); i++ {
		if passthrough[i] != flag || i+1 >= len(passthrough) {
			continue
		}
		var doc map[string]any
		if err := json.Unmarshal([]byte(passthrough[i+1]), &doc); err != nil {
			t.Fatalf("review launch %s value isn't a JSON object: %v", flag, err)
		}
		return doc
	}
	return nil
}

// TestWatchReviewLaunchCarriesStrictAllowlist pins that a sandboxed review
// launch tells Claude Code to refuse a host off the allowlist rather than ask
// about it, and that an unsandboxed launch carries no sandbox key.
func TestWatchReviewLaunchCarriesStrictAllowlist(t *testing.T) {
	sandboxed := watchReviewLaunch(t.TempDir(), "slug", "p", "", true, launchplan.EnvShape{ReapKey: "k"})
	doc := reviewLaunchSettingsDoc(t, sandboxed.Passthrough)
	if doc == nil {
		t.Fatalf("sandboxed review launch carries no --settings document, so Claude Code falls back to asking about an unlisted host")
	}
	sb, _ := doc["sandbox"].(map[string]any)
	network, _ := sb["network"].(map[string]any)
	if v, ok := network["strictAllowlist"].(bool); !ok || !v {
		t.Fatalf("sandboxed review launch settings lack sandbox.network.strictAllowlist=true (got %v), so Claude Code falls back to asking about an unlisted host", network["strictAllowlist"])
	}

	unsandboxed := watchReviewLaunch(t.TempDir(), "slug", "p", "", false, launchplan.EnvShape{ReapKey: "k"})
	if doc := reviewLaunchSettingsDoc(t, unsandboxed.Passthrough); doc != nil {
		if _, ok := doc["sandbox"]; ok {
			t.Fatalf("unsandboxed review launch settings carry a sandbox key; only a sandboxed launch should refuse instead of asking about an unlisted host")
		}
	}
}
