package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// TestInstanceContextLeavesOutAFailedDispatcherCorrection (niwa#1686): koto
// names the launch record's dispatcher already, and the correction niwa runs
// to compare its prefix exits 3, as it does when koto's storage fails. The
// agent can't act on that, so the hook's additionalContext says nothing about
// koto.
func TestInstanceContextLeavesOutAFailedDispatcherCorrection(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := writeKotoTestRecord(t, kotoTestEnv(testDispatcherPrefix))
	if err := os.MkdirAll(filepath.Join(root, workspace.StateDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, workspace.StateDir, workspace.WorkspaceConfigFile), []byte("[workspace]\nname = \"w\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	inst := filepath.Join(root, "w+-0123abcd")
	if err := os.MkdirAll(filepath.Join(inst, "public", "niwa", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := workspace.SaveState(inst, &workspace.InstanceState{SchemaVersion: workspace.SchemaVersion}); err != nil {
		t.Fatal(err)
	}

	koto := &fakeOrigin{dispatcher: testDispatcher, prefix: testDispatcherPrefix}
	corrections := 0
	stubKoto(t, true, func(args []string) ([]byte, int, error) {
		if args[0] == "session" && args[1] == "anchor" {
			corrections++
			return []byte(`{"command":"session anchor correct","error":"bucket unreachable"}`), kotoInfrastructureError, nil
		}
		return koto.run(args)
	})

	var out strings.Builder
	payload := instanceHookPayload{HookEventName: hookEventSessionStart, SessionID: kotoTestSessionID, Cwd: inst, Source: "startup"}
	if err := writeInstanceContext(&out, inst, payload); err != nil {
		t.Fatal(err)
	}
	if corrections != 1 {
		t.Fatalf("the correction ran %d times, want once", corrections)
	}
	var inj sessionStartInjection
	if err := json.Unmarshal([]byte(out.String()), &inj); err != nil {
		t.Fatal(err)
	}
	text := inj.HookSpecificOutput.AdditionalContext
	if !strings.Contains(text, "This directory is a niwa instance root.") {
		t.Errorf("the hook lost its context: %s", text)
	}
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, "koto") {
			t.Errorf("the agent's context has a line about koto: %s", line)
		}
	}
}
