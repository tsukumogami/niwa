package watch

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// denyList returns permissions.deny from a settings document, or nil.
func denyList(doc map[string]any) []any {
	perms, _ := doc["permissions"].(map[string]any)
	deny, _ := perms["deny"].([]any)
	return deny
}

// TestApplyReviewSettings_WebFetchDenyPerMode: both sandboxed postures carry
// the WebFetch deny exactly once; the unsandboxed mode carries none.
func TestApplyReviewSettings_WebFetchDenyPerMode(t *testing.T) {
	for _, mode := range reviewModes {
		t.Run(mode.name, func(t *testing.T) {
			inst := t.TempDir()
			if err := ApplyReviewSettings(inst, mode.sandbox, mode.ask); err != nil {
				t.Fatalf("ApplyReviewSettings: %v", err)
			}
			deny := denyList(readSettings(t, inst))
			n := 0
			for _, d := range deny {
				if d == WebFetchDenyRule {
					n++
				}
			}
			want := 0
			if mode.sandbox {
				want = 1
			}
			if n != want {
				t.Errorf("%s appears %d times in permissions.deny, want %d", WebFetchDenyRule, n, want)
			}
		})
	}
}

// TestApplyReviewSettings_WebFetchDenyMergesAndIsIdempotent: the deny is
// merged into an existing deny list and permissions block without dropping
// their entries, and a re-apply leaves the file byte-identical.
func TestApplyReviewSettings_WebFetchDenyMergesAndIsIdempotent(t *testing.T) {
	for _, ask := range []bool{false, true} {
		inst := t.TempDir()
		claudeDir := filepath.Join(inst, ".claude")
		if err := os.MkdirAll(claudeDir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeJSON(t, filepath.Join(claudeDir, "settings.json"), map[string]any{
			"permissions": map[string]any{
				"deny":  []any{"Bash(rm:*)"},
				"allow": []any{"Read"},
			},
		})
		if err := ApplyReviewSettings(inst, true, ask); err != nil {
			t.Fatalf("ApplyReviewSettings(ask=%v): %v", ask, err)
		}
		got := readSettings(t, inst)
		deny := denyList(got)
		if !slices.Contains(deny, any("Bash(rm:*)")) || !slices.Contains(deny, any(WebFetchDenyRule)) {
			t.Errorf("ask=%v: deny list = %v, want the existing entry and %s", ask, deny, WebFetchDenyRule)
		}
		perms, _ := got["permissions"].(map[string]any)
		if allow, _ := perms["allow"].([]any); !slices.Contains(allow, any("Read")) {
			t.Errorf("ask=%v: permissions.allow lost its entry: %v", ask, allow)
		}

		path := filepath.Join(claudeDir, "settings.json")
		first, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := ApplyReviewSettings(inst, true, ask); err != nil {
			t.Fatalf("re-apply (ask=%v): %v", ask, err)
		}
		second, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(first, second) {
			t.Errorf("ask=%v: re-apply changed settings.json", ask)
		}
	}
}

// TestApplyReviewSettings_RefusesMalformedDeny: a permissions.deny that isn't
// an array can't take the entry, so the apply fails instead of replacing it.
func TestApplyReviewSettings_RefusesMalformedDeny(t *testing.T) {
	inst := t.TempDir()
	claudeDir := filepath.Join(inst, ".claude")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeJSON(t, filepath.Join(claudeDir, "settings.json"), map[string]any{
		"permissions": map[string]any{"deny": "WebFetch"},
	})
	err := ApplyReviewSettings(inst, true, false)
	if err == nil || !strings.Contains(err.Error(), "permissions.deny") {
		t.Fatalf("ApplyReviewSettings over a non-array deny = %v, want a permissions.deny refusal", err)
	}
}

// TestVerifyReviewSettings_RequiresWebFetchDeny: a sandboxed document without
// the deny fails verification naming it, in both postures; the unsandboxed
// mode doesn't require it.
func TestVerifyReviewSettings_RequiresWebFetchDeny(t *testing.T) {
	for _, mode := range reviewModes {
		t.Run(mode.name, func(t *testing.T) {
			inst := t.TempDir()
			doc := fullReviewDoc(t, inst, mode.sandbox, mode.ask, "")
			if err := VerifyReviewSettings(doc, inst, mode.sandbox, mode.ask); err != nil {
				t.Fatalf("full document must verify: %v", err)
			}
			if perms, ok := doc["permissions"].(map[string]any); ok {
				perms["deny"] = []any{"Bash(rm:*)"}
			}
			err := VerifyReviewSettings(doc, inst, mode.sandbox, mode.ask)
			if !mode.sandbox {
				if err != nil {
					t.Fatalf("unsandboxed mode must not require the WebFetch deny: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), WebFetchDenyRule) {
				t.Fatalf("document without the WebFetch deny: error = %v, want one naming %s", err, WebFetchDenyRule)
			}
		})
	}
}
