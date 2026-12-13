package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

func TestCallerKeySession(t *testing.T) {
	root := t.TempDir()
	key, copied := strings.Repeat("a", 64), strings.Repeat("b", 64)
	for _, m := range []workspace.SessionMapping{
		{SessionID: "a1a1a1a1-1111-4111-8111-a1a1a1a1a1a1", Origin: workspace.MappingOriginDispatch, CallerKeySHA256: callerKeyHash(key)},
		// A mapping copied under another id identifies nobody.
		{SessionID: "a2a2a2a2-2222-4222-8222-a2a2a2a2a2a2", Origin: workspace.MappingOriginDispatch, CallerKeySHA256: callerKeyHash(copied)},
		{SessionID: "a3a3a3a3-3333-4333-8333-a3a3a3a3a3a3", Origin: workspace.MappingOriginDispatch, CallerKeySHA256: callerKeyHash(copied)},
		// A hook-written mapping never identifies a caller.
		{SessionID: "a4a4a4a4-4444-4444-8444-a4a4a4a4a4a4", CallerKeySHA256: callerKeyHash(strings.Repeat("c", 64))},
	} {
		if err := workspace.WriteSessionMapping(root, m); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ name, key, want, reason string }{
		{"matching key", key, "a1a1a1a1-1111-4111-8111-a1a1a1a1a1a1", ""},
		{"no key", "", "", "no caller key is set"},
		{"malformed key", "ABC", "", "isn't one niwa dispatch mints"},
		{"unknown key", strings.Repeat("d", 64), "", "matches no session"},
		{"key of two mappings", copied, "", "more than one"},
		{"key of a hook mapping", strings.Repeat("c", 64), "", "matches no session"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id, reason := callerKeySession(root, tc.key)
			if id != tc.want || !strings.Contains(reason, tc.reason) {
				t.Errorf("= %q, %q; want %q, a reason saying %q", id, reason, tc.want, tc.reason)
			}
		})
	}
}

// TestShapeLaunchEnv_CallerKey: the worker gets the key dispatch minted for
// it in both halves, never an inherited one, and the launch record's values
// leave it out.
func TestShapeLaunchEnv_CallerKey(t *testing.T) {
	inherited := strings.Repeat("9", 64)
	minted := strings.Repeat("8", 64)
	base := []string{"HOME=/h", config.CallerKeyEnv + "=" + inherited}
	for _, tc := range []struct{ name, key, want string }{
		{"minted", minted, minted},
		{"none minted", "", ""},
		{"malformed", "nope", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proc, env := shapeLaunchEnv(base, launchEnvShape{CallerKey: tc.key})
			got := ""
			for _, kv := range proc {
				if v, ok := strings.CutPrefix(kv, config.CallerKeyEnv+"="); ok {
					if got != "" {
						t.Errorf("the process env carries the key twice")
					}
					got = v
				}
			}
			if got != tc.want {
				t.Errorf("process key = %q, want %q", got, tc.want)
			}
			b, err := json.Marshal(env)
			if err != nil {
				t.Fatal(err)
			}
			var doc map[string]string
			if err := json.Unmarshal(b, &doc); err != nil {
				t.Fatal(err)
			}
			if doc[config.CallerKeyEnv] != tc.want {
				t.Errorf("settings key = %q, want %q", doc[config.CallerKeyEnv], tc.want)
			}
			if _, ok := launchEnvValues(base, launchEnvShape{CallerKey: tc.key})[config.CallerKeyEnv]; ok {
				t.Error("the launch record's env values carry the caller key")
			}
		})
	}
}

func TestRecordedCallerKeyHash(t *testing.T) {
	key := strings.Repeat("a", 64)
	for _, tc := range []struct{ name, settings, want string }{
		{"carries a key", `{"env":{"` + config.CallerKeyEnv + `":"` + key + `"}}`, callerKeyHash(key)},
		{"pre-change document", `{"env":{"HOME":"/h"}}`, ""},
		{"no document", "", ""},
		{"unparseable", "{", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := recordedCallerKeyHash(tc.settings); got != tc.want {
				t.Errorf("= %q, want %q", got, tc.want)
			}
		})
	}
}
