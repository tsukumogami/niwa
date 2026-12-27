package cli

import (
	"testing"
	"time"
)

// hookSees runs `niwa gate hook` in inst for one tool call of the dispatcher's
// session in mode, as Claude Code does before each of them.
func hookSees(t *testing.T, inst, mode string) {
	t.Helper()
	prev := gateWatchdog
	gateWatchdog = time.Minute
	defer func() { gateWatchdog = prev }()
	hookDoc(t, inst, gatePayloadJSON(t, callerSessionID, "Bash", map[string]any{"command": "niwa dispatch 'do a thing'"}, mode, inst))
}

// dispatchSwitched is one dispatch by a session launched in launched whose
// tool calls the gate hook then saw in each of seen, in order.
func dispatchSwitched(t *testing.T, launched, host, flag string, seen ...string) modeDispatch {
	t.Helper()
	resetParentFrom(t)
	body := ""
	if host != "" {
		body = hostModeTOML(host)
	}
	root, f := authorityWorkspace(t, r8aExample, body)
	inst := installedInstance(t, root, "test-ws-parent", parentRecord(t))
	recordLaunchMode(t, root, parentDispatchID, launched)
	levelCapRoutes[0].setup(t, root, inst)
	for _, mode := range seen {
		hookSees(t, inst, mode)
	}
	dispatchPermissionMode = flag
	var pass []string
	captureLaunchPassthrough(f, &pass)
	_, stderr, err := runDispatchCmd(t, "do a thing")
	return modeDispatch{mode: argvMode(t, pass), stderr: stderr, err: err, fakes: f, root: root}
}

// A session launched in bypassPermissions and switched to default starts its
// worker within default, and dispatch says what it was held to and why.
func TestRunningMode_SwitchedToAStricterMode(t *testing.T) {
	d := dispatchSwitched(t, "bypassPermissions", "bypassPermissions", "", "bypassPermissions", "default")
	if d.err != nil {
		t.Fatalf("%v\n%s", d.err, d.stderr)
	}
	if d.mode != "default" {
		t.Errorf("the worker launches in %q, not in a mode within `default`\n%s", d.mode, d.stderr)
	}
	if len(capLines(d.stderr)) != 1 {
		t.Errorf("dispatch doesn't print which mode the worker was held to:\n%s", d.stderr)
	}
}
