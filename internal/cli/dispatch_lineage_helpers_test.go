package cli

import (
	"encoding/json"
	"testing"

	"github.com/tsukumogami/niwa/internal/launchplan"
)

// withoutLineageSettings returns a launch's pass-through with the lineage
// contributor's "env" key taken out of its settings document, and the
// document dropped altogether when nothing else was in it. Every Claude
// dispatch now carries that key, so the tests that predate it compare what
// they always compared -- their own contributor's key, and nothing else --
// while the lineage tests check the key itself. It fails the test when the
// document isn't JSON.
//
// The resumed hook's SessionStart entry goes the same way, and its hooks key
// with it when nothing else is under it: every Claude dispatch carries that
// too, and the resumed hook's own tests check it.
func withoutLineageSettings(t *testing.T, pass []string) []string {
	t.Helper()
	out, err := stripLineageSettings(pass)
	if err != nil {
		t.Fatalf("launch settings document is not JSON: %v", err)
	}
	return out
}

// withoutLineageSettingsQuiet is withoutLineageSettings for a capture that has
// no *testing.T in scope. A document that isn't JSON is returned unchanged, so
// the caller's own assertion reports it.
func withoutLineageSettingsQuiet(pass []string) []string {
	out, err := stripLineageSettings(pass)
	if err != nil {
		return pass
	}
	return out
}

func stripLineageSettings(pass []string) ([]string, error) {
	out := make([]string, 0, len(pass))
	for i := 0; i < len(pass); i++ {
		if pass[i] != "--settings" || i+1 >= len(pass) {
			out = append(out, pass[i])
			continue
		}
		var doc map[string]json.RawMessage
		if err := json.Unmarshal([]byte(pass[i+1]), &doc); err != nil {
			return nil, err
		}
		delete(doc, "env")
		if err := stripResumedHook(doc); err != nil {
			return nil, err
		}
		i++
		if len(doc) == 0 {
			continue
		}
		rendered, err := json.Marshal(doc)
		if err != nil {
			return nil, err
		}
		out = append(out, "--settings", string(rendered))
	}
	return out, nil
}

// stripResumedHook takes the resumed hook's SessionStart entry out of doc's
// hooks key, and the key out of doc when nothing else is left under it.
func stripResumedHook(doc map[string]json.RawMessage) error {
	raw, ok := doc[launchplan.HooksKey]
	if !ok {
		return nil
	}
	var hooks map[string]json.RawMessage
	if err := json.Unmarshal(raw, &hooks); err != nil {
		return err
	}
	delete(hooks, launchplan.ResumedHookEvent)
	if len(hooks) == 0 {
		delete(doc, launchplan.HooksKey)
		return nil
	}
	rendered, err := json.Marshal(hooks)
	if err != nil {
		return err
	}
	doc[launchplan.HooksKey] = rendered
	return nil
}

// settingsHooks is the hooks value of a launch settings document doc, with
// the resumed hook's entry taken out: nil when nothing else is there.
func settingsHooks(t *testing.T, doc string) json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(doc), &m); err != nil {
		t.Fatalf("launch settings document is not JSON: %v", err)
	}
	if err := stripResumedHook(m); err != nil {
		t.Fatalf("launch settings hooks: %v", err)
	}
	return m[launchplan.HooksKey]
}
