package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/launchplan"
)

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
			proc, env := launchplan.ShapeEnv(base, launchplan.EnvShape{CallerKey: tc.key})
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
			if _, ok := launchplan.EnvValues(base, launchplan.EnvShape{CallerKey: tc.key})[config.CallerKeyEnv]; ok {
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
