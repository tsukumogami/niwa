package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
)

func TestWriteInstanceContext(t *testing.T) {
	root := guardInstance(t)
	var out bytes.Buffer
	if err := writeInstanceContext(&out, root, instanceHookPayload{}); err != nil {
		t.Fatal(err)
	}
	var inj sessionStartInjection
	if err := json.Unmarshal(out.Bytes(), &inj); err != nil {
		t.Fatalf("output is not the SessionStart JSON: %v\n%s", err, out.String())
	}
	if inj.HookSpecificOutput.HookEventName != hookEventSessionStart {
		t.Errorf("hookEventName = %q", inj.HookSpecificOutput.HookEventName)
	}
	text := inj.HookSpecificOutput.AdditionalContext
	for _, want := range []string{"This directory is a niwa instance root.", "public/niwa", "public/koto", "<repo>/<slug>"} {
		if !strings.Contains(text, want) {
			t.Errorf("context lacks %q:\n%s", want, text)
		}
	}

	out.Reset()
	if err := writeInstanceContext(&out, t.TempDir(), instanceHookPayload{}); err != nil || out.Len() != 0 {
		t.Errorf("outside an instance: want no output, got %q (%v)", out.String(), err)
	}
}

func TestBuildSessionStartInjection_IncludesRootContext(t *testing.T) {
	root := guardInstance(t)
	encoded, err := buildSessionStartInjection(root, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var inj sessionStartInjection
	if err := json.Unmarshal(encoded, &inj); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(inj.HookSpecificOutput.AdditionalContext, "This directory is a niwa instance root.") {
		t.Errorf("ephemeral injection should carry the layout context:\n%s", inj.HookSpecificOutput.AdditionalContext)
	}
}

// hookDispatch dispatches one worker through the dispatch fakes, as --role
// coordinator with permission mode plan, under the workspace policy body,
// and returns the workspace root, the worker's instance and its launch. No
// koto is on PATH and no koto dispatcher is set, so the hook's koto notice
// stays out of the way unless a test asks for it.
func hookDispatch(t *testing.T, body string) (root, inst string, req launchRequest) {
	t.Helper()
	stubKoto(t, false, nil)
	t.Setenv(config.KotoDispatcherAnchorEnv, "")
	t.Setenv(config.KotoDispatcherPrefixEnv, "")
	plainTerminalEnv(t)
	testCallerRecordsRoot(t)
	root, f := authorityWorkspace(t, body, "")
	var reqs []launchRequest
	captureLaunchRequest(f, &reqs)
	dispatchRoles = []string{"coordinator"}
	dispatchPermissionMode = "plan"
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	if len(reqs) != 1 {
		t.Fatalf("launches = %d, want 1", len(reqs))
	}
	return root, f.instancePath, reqs[0]
}

// hookContext runs the instance-root SessionStart hook in inst for a payload
// naming sessionID and source, and returns the additionalContext it printed.
func hookContext(t *testing.T, inst, sessionID, source string) string {
	t.Helper()
	var out bytes.Buffer
	payload := instanceHookPayload{HookEventName: hookEventSessionStart, SessionID: sessionID, Cwd: inst, Source: source}
	if err := writeInstanceContext(&out, inst, payload); err != nil {
		t.Fatalf("source %q: the hook failed: %v", source, err)
	}
	var inj sessionStartInjection
	if err := json.Unmarshal(out.Bytes(), &inj); err != nil {
		t.Fatalf("source %q: output is not the SessionStart JSON: %v\n%s", source, err, out.String())
	}
	return inj.HookSpecificOutput.AdditionalContext
}

// TestInstanceContextBlockOnCompact: after compaction the instance-root hook
// hands a bound dispatched session its authority block again, once, after
// the layout context, and it is the block the launch delivered.
func TestInstanceContextBlockOnCompact(t *testing.T) {
	_, inst, req := hookDispatch(t, r8aExample)
	text := hookContext(t, inst, dispatchTestSessionID, "compact")
	if n := strings.Count(text, authority.BlockHeader); n != 1 {
		t.Fatalf("the context holds the block header %d times, want once:\n%s", n, text)
	}
	if want := launchBlock(t, req); !strings.HasSuffix(text, "\n\n"+want) {
		t.Errorf("the context doesn't end with the launch's block:\n%s\nwant it to end with:\n%s", text, want)
	}
	if !strings.HasPrefix(text, "This directory is a niwa instance root.") {
		t.Errorf("the layout context doesn't come first:\n%s", text)
	}
}
