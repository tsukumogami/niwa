package watch

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A review's need and its wait live in koto's store under the developer's
// KOTO_HOME, outside the review's instance. A sandboxed review's agent can't
// write, change or end them: the OS sandbox the review's settings carry
// grants no write path outside the instance and no network or unix socket,
// and the filesystem guard on Write and Edit refuses a path in the store.
//
// This checks the settings niwa writes and the guard's decision. Whether
// Claude Code's sandbox enforces those settings on a live review can't run
// here; it is recorded for scripted calls and for reviews whose job state
// read done, and claimed no further.
func TestReviewSandbox_KotoStoreOutOfReach(t *testing.T) {
	// The settings name the instance by its resolved path; on macOS the
	// temp dir sits under /var, a symlink to /private/var.
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	inst := filepath.Join(home, "ws", "ws-review-1")
	if err := os.MkdirAll(inst, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ApplyReviewSettings(inst, true, testReadPlaces(inst)); err != nil {
		t.Fatalf("ApplyReviewSettings: %v", err)
	}
	got := readSettings(t, inst)
	if err := VerifyReviewSettings(got, inst, true, testReadPlaces(inst)); err != nil {
		t.Fatalf("the settings don't verify: %v", err)
	}

	sb, _ := got["sandbox"].(map[string]any)
	if sb["enabled"] != true || sb["failIfUnavailable"] != true || sb["allowUnsandboxedCommands"] != false {
		t.Fatalf("sandbox = %v; want it enabled, failing when unavailable, with no unsandboxed commands", sb)
	}
	network, _ := sb["network"].(map[string]any)
	if domains, ok := network["allowedDomains"].([]any); !ok || len(domains) != 0 {
		t.Fatalf("network = %v; want no allowed domain", network)
	}
	for k := range network {
		if k != "allowedDomains" {
			t.Fatalf("network carries %q; want no socket or proxy allowance", k)
		}
	}
	fsBlock, _ := sb["filesystem"].(map[string]any)
	for k, v := range fsBlock {
		if k == "allowRead" || k == "denyRead" {
			continue
		}
		if k != "denyWrite" {
			t.Fatalf("filesystem carries %q = %v; a review gets no write path outside its instance", k, v)
		}
		paths, _ := v.([]any)
		for _, p := range paths {
			if s, _ := p.(string); !strings.HasPrefix(s, inst+string(filepath.Separator)) && s != inst {
				t.Fatalf("denyWrite names %q, outside the instance", s)
			}
		}
	}

	stores := map[string]string{
		"the default KOTO_HOME": DeveloperKotoHome(func(string) string { return "" }, home),
		"a KOTO_HOME the developer set": DeveloperKotoHome(func(k string) string {
			if k == "KOTO_HOME" {
				return filepath.Join(home, "elsewhere", "koto")
			}
			return ""
		}, home),
	}
	for name, store := range stores {
		if strings.HasPrefix(store, inst) {
			t.Fatalf("%s: the koto store %s is inside the instance", name, store)
		}
		for _, target := range []string{
			filepath.Join(store, "sessions", "anchor-0f0f0f0f", "state.jsonl"),
			filepath.Join(store, "sessions", "anchor-0f0f0f0f", "wait.json"),
		} {
			in, _ := json.Marshal(map[string]any{
				"tool_name":  "Write",
				"tool_input": map[string]any{"file_path": target},
				"cwd":        inst,
			})
			var out, errOut bytes.Buffer
			if code := GuardFSDecision(bytes.NewReader(in), &out, &errOut, inst, false); code != 2 {
				t.Errorf("%s: a write to %s exited %d, want the hard deny", name, target, code)
			}
			out.Reset()
			if code := GuardFSDecision(bytes.NewReader(in), &out, &errOut, inst, true); code != 0 || !strings.Contains(out.String(), `"ask"`) {
				t.Errorf("%s: in the ask posture a write to %s gave %d %q, want an ask", name, target, code, out.String())
			}
		}
	}
}
