package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/modecap"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// hookSees runs `niwa gate hook` in inst for one tool call of the dispatcher's
// session in mode, as Claude Code does before each of them.
func hookSees(t *testing.T, inst, mode string) {
	t.Helper()
	hookSeesSession(t, inst, callerSessionID, mode)
}

func hookSeesSession(t *testing.T, inst, sessionID, mode string) {
	t.Helper()
	prev := gateWatchdog
	gateWatchdog = time.Minute
	defer func() { gateWatchdog = prev }()
	slowRecordLimit(t)
	hookDoc(t, inst, gatePayloadJSON(t, sessionID, "Bash", map[string]any{"command": "niwa dispatch 'do a thing'"}, mode, inst))
}

// launchedIn records the dispatcher as launched in mode in inst, with the
// agent's own record of its session beside it, as a real launch leaves both.
func launchedIn(t *testing.T, root, inst, mode string) {
	t.Helper()
	if err := workspace.WriteLaunchRecord(root, workspace.LaunchRecord{
		DispatchID: parentDispatchID, SessionID: callerSessionID, InstanceName: filepath.Base(inst), Agent: string(agent.AgentClaude), PermissionMode: mode,
	}); err != nil {
		t.Fatal(err)
	}
	callerRecordDir(t, callerSessionID, inst)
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
	levelCapRoutes[0].setup(t, root, inst)
	launchedIn(t, root, inst, launched)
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
	requireAll(t, d.stderr, "launches with --permission-mode default", "not in bypassPermissions from [global] dispatch_permission_mode",
		"dispatch "+parentDispatchID+" was launched in bypassPermissions, and niwa last saw it in default")
	if strings.Contains(d.stderr, "can't tell which") {
		t.Errorf("a mode the hook saw is called unknown:\n%s", d.stderr)
	}
}

// Asking by name for the mode the session has left is refused before anything
// is created.
func TestRunningMode_NamedModeRefusedAfterASwitch(t *testing.T) {
	d := dispatchSwitched(t, "bypassPermissions", "", "bypassPermissions", "default")
	if d.err == nil {
		t.Fatalf("not refused\n%s", d.stderr)
	}
	requireAll(t, d.err.Error(), `--permission-mode "bypassPermissions" isn't within`, "niwa last saw it in default")
	if d.fakes.provisionCalled != 0 || d.fakes.launchCalled != 0 {
		t.Errorf("the refused dispatch provisioned %d and launched %d", d.fakes.provisionCalled, d.fakes.launchCalled)
	}
	// A mode within both starts.
	if d := dispatchSwitched(t, "bypassPermissions", "", "plan", "default"); d.err != nil || d.mode != "plan" {
		t.Errorf("mode %q, %v", d.mode, d.err)
	}
}

// Every launch mode with every running mode: the worker is within both, so a
// wider running mode never widens it.
func TestRunningMode_WithinBothModes(t *testing.T) {
	for _, launched := range config.DispatchPermissionModes {
		for _, seen := range append(slices.Clone(config.DispatchPermissionModes), "somethingNew") {
			t.Run(launched+" then "+seen, func(t *testing.T) {
				d := dispatchSwitched(t, launched, "bypassPermissions", "", seen)
				if d.err != nil {
					t.Fatalf("%v\n%s", d.err, d.stderr)
				}
				within := allowedChildModes[seen]
				if seen == "somethingNew" {
					within = allowedChildModes[dispatcherUnknown]
				}
				if !slices.Contains(allowedChildModes[launched], d.mode) || !slices.Contains(within, d.mode) {
					t.Errorf("the worker launches in %q\n%s", d.mode, d.stderr)
				}
				// The widest one within both, by the order the guide gives.
				want := ""
				for _, m := range []string{"plan", "dontAsk", "auto", "default", "acceptEdits", "bypassPermissions"} {
					if slices.Contains(allowedChildModes[launched], m) && slices.Contains(within, m) {
						want = m
					}
				}
				if launched == "bypassPermissions" && seen != "somethingNew" {
					want = seen
				}
				if seen == "bypassPermissions" {
					want = launched
				}
				if d.mode != want {
					t.Errorf("the worker launches in %q, want %q\n%s", d.mode, want, d.stderr)
				}
			})
		}
	}
}

// A dispatch sees the switch back.
func TestRunningMode_SwitchedBack(t *testing.T) {
	d := dispatchSwitched(t, "bypassPermissions", "bypassPermissions", "", "default", "bypassPermissions")
	if d.err != nil || d.mode != "bypassPermissions" || len(capLines(d.stderr)) != 0 || strings.Contains(d.stderr, "can't tell which") {
		t.Errorf("mode %q, %v\n%s", d.mode, d.err, d.stderr)
	}
}

// A session still in its launch mode reads as it did before.
func TestRunningMode_SameModeSaysNothingNew(t *testing.T) {
	d := dispatchSwitched(t, "auto", "bypassPermissions", "", "auto")
	if d.err != nil || d.mode != "auto" {
		t.Fatalf("mode %q, %v", d.mode, d.err)
	}
	requireAll(t, d.stderr, "dispatch "+parentDispatchID+" runs in auto. A session")
}

// With no running mode on record the launch mode holds, and dispatch says so
// once, whether or not it narrowed the worker.
func TestRunningMode_NotSeen(t *testing.T) {
	d := dispatchSwitched(t, "acceptEdits", "default", "")
	if d.err != nil || d.mode != "default" {
		t.Fatalf("mode %q, %v", d.mode, d.err)
	}
	line := "niwa dispatch: niwa can't tell which permission mode dispatch " + parentDispatchID + " runs in now (its gate hook has recorded none), so the worker's was compared with the one it was launched with, acceptEdits\n"
	if strings.Count(d.stderr, "can't tell which") != 1 || !strings.Contains(d.stderr, line) {
		t.Errorf("missing or repeated %q in:\n%s", line, d.stderr)
	}

	d = dispatchSwitched(t, "acceptEdits", "bypassPermissions", "")
	if d.err != nil || d.mode != "acceptEdits" || strings.Count(d.stderr, "can't tell which") != 1 {
		t.Fatalf("mode %q, %v\n%s", d.mode, d.err, d.stderr)
	}
	requireAll(t, d.stderr, "was launched in acceptEdits, and niwa can't tell which mode it runs in now (its gate hook has recorded none)")
}

// A change the hook couldn't record leaves the stricter mode it had seen, and
// dispatch says both what it compared and that it can't be sure.
func TestRunningMode_FailedWriteKeepsTheStricterMode(t *testing.T) {
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, hostModeTOML("bypassPermissions"))
	inst := installedInstance(t, root, "test-ws-parent", parentRecord(t))
	levelCapRoutes[0].setup(t, root, inst)
	launchedIn(t, root, inst, "bypassPermissions")
	hookSees(t, inst, "plan")
	// Something in the temporary file's place that can't be removed.
	if err := os.MkdirAll(filepath.Join(workspace.RunningModeDir(root), callerSessionID+".tmp", "in-the-way"), 0o700); err != nil {
		t.Fatal(err)
	}
	hookSees(t, inst, "bypassPermissions")
	var pass []string
	captureLaunchPassthrough(f, &pass)
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if got := argvMode(t, pass); got != "plan" {
		t.Errorf("the worker launches in %q, want plan\n%s", got, stderr)
	}
	requireAll(t, stderr, "was launched in bypassPermissions, and niwa last saw it in plan but can't tell which mode it runs in now (it changed, and the change couldn't be recorded)")
}

func TestRunningMode_DamagedRecordSaysSo(t *testing.T) {
	root, _ := authorityWorkspace(t, r8aExample, "")
	recordLaunchMode(t, root, parentDispatchID, "auto")
	if err := workspace.RecordRunningMode(root, callerSessionID, "auto", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace.RunningModeDir(root), callerSessionID+".json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r, _ := readRunningMode(root, parentDispatchID, ""); r.seen != "" || !strings.Contains(r.unsure, "can't be read") {
		t.Errorf("a damaged record reads as %+v", r)
	}
}

// A session resumed under a new id is read under that one. Until it is seen
// there, the mode from before the resume still counts, as one that may have
// changed.
func TestRunningMode_ResumedUnderANewID(t *testing.T) {
	gateTestEnv(t)
	w, inst := boundWorkspace(t)
	if err := workspace.WriteLaunchRecord(w.root, workspace.LaunchRecord{
		DispatchID: showDispatchA, SessionID: showSessionA, InstanceName: "ws-1", Agent: string(agent.AgentClaude), PermissionMode: "bypassPermissions",
	}); err != nil {
		t.Fatal(err)
	}
	resumedRecordDir(t, showSessionA, resumedSessionID, inst)
	if err := workspace.RecordRunningMode(w.root, showSessionA, "plan", time.Now()); err != nil {
		t.Fatal(err)
	}
	if r, _ := readRunningMode(w.root, showDispatchA, ""); r.seen != "plan" || !strings.Contains(r.unsure, "resumed") {
		t.Errorf("before the resumed session is seen: %+v", r)
	}
	if err := workspace.RecordRunningMode(w.root, resumedSessionID, "auto", time.Now()); err != nil {
		t.Fatal(err)
	}
	if r, id := readRunningMode(w.root, showDispatchA, ""); r != (runningMode{seen: "auto"}) || id != resumedSessionID {
		t.Errorf("once it is: %+v, under %s", r, id)
	}
}

// newIDSession is a dispatcher launched in bypassPermissions and seen in first,
// whose session then goes on under an id nothing ties to the old one, as after
// /clear. With named, the agent's record still names the old id.
func newIDSession(t *testing.T, first string, named bool) (root, inst string, f *dispatchFakes) {
	t.Helper()
	resetParentFrom(t)
	root, f = authorityWorkspace(t, r8aExample, hostModeTOML("bypassPermissions"))
	inst = installedInstance(t, root, "test-ws-parent", parentRecord(t))
	levelCapRoutes[0].setup(t, root, inst)
	if named {
		launchedIn(t, root, inst, "bypassPermissions")
	} else {
		recordLaunchMode(t, root, parentDispatchID, "bypassPermissions")
	}
	hookSees(t, inst, first)
	t.Setenv("CLAUDE_CODE_SESSION_ID", resumedSessionID)
	return root, inst, f
}

// The calling session's own mode counts when niwa can't tie its id to the
// dispatcher's, so the mode of the old id never stands alone for it.
func TestRunningMode_NewIDNotTied(t *testing.T) {
	for _, named := range []bool{true, false} {
		_, inst, f := newIDSession(t, "bypassPermissions", named)
		hookSeesSession(t, inst, resumedSessionID, "default")
		var pass []string
		captureLaunchPassthrough(f, &pass)
		_, stderr, err := runDispatchCmd(t, "do a thing")
		if err != nil {
			t.Fatalf("named %v: %v\n%s", named, err, stderr)
		}
		if got := argvMode(t, pass); got != "default" {
			t.Errorf("named %v: the worker launches in %q, want default\n%s", named, got, stderr)
		}
		requireAll(t, stderr, "launches with --permission-mode default", "; niwa last saw the calling session in default. A session")

		_, inst, f = newIDSession(t, "bypassPermissions", named)
		hookSeesSession(t, inst, resumedSessionID, "default")
		dispatchPermissionMode = "bypassPermissions"
		_, stderr, err = runDispatchCmd(t, "do a thing")
		if err == nil || !strings.Contains(err.Error(), "niwa last saw the calling session in default") || f.provisionCalled != 0 {
			t.Errorf("named %v: err %v, provisioned %d\n%s", named, err, f.provisionCalled, stderr)
		}
	}
}

// Both modes count, so the old id's stricter one still limits the worker, and
// a change under the new id that couldn't be recorded is said.
func TestRunningMode_NewIDBesideTheOld(t *testing.T) {
	root, inst, f := newIDSession(t, "plan", false)
	hookSeesSession(t, inst, resumedSessionID, "bypassPermissions")
	if err := os.WriteFile(filepath.Join(workspace.RunningModeDir(root), resumedSessionID+".tmp"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var pass []string
	captureLaunchPassthrough(f, &pass)
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if got := argvMode(t, pass); err != nil || got != "plan" {
		t.Errorf("the worker launches in %q, want plan: %v\n%s", got, err, stderr)
	}
	requireAll(t, stderr, "niwa last saw it in plan but can't tell which mode it runs in now (niwa can't tell whether it was resumed under a new id since)",
		"niwa last saw the calling session in bypassPermissions but can't tell which mode it runs in now (it changed, and the change couldn't be recorded)")

	// The same for a worker that isn't narrowed.
	root, inst, f = newIDSession(t, "bypassPermissions", false)
	hookSeesSession(t, inst, resumedSessionID, "bypassPermissions")
	if err := os.WriteFile(filepath.Join(workspace.RunningModeDir(root), resumedSessionID+".tmp"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	captureLaunchPassthrough(f, &pass)
	_, stderr, err = runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	requireAll(t, stderr, "and with the one niwa last saw the calling session in, bypassPermissions",
		"can't tell which permission mode the calling session runs in now (it changed, and the change couldn't be recorded), so the worker's was compared with the one niwa last saw it in, bypassPermissions")
}

// With no mode recorded under the new id, the old id's isn't called current.
func TestRunningMode_NewIDNotSeen(t *testing.T) {
	_, _, _ = newIDSession(t, "bypassPermissions", true)
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	requireAll(t, stderr, "can't tell which permission mode dispatch "+parentDispatchID+" runs in now (the calling session runs under another id, and its gate hook has recorded none)")
}

// The calling session's id counts for each agent that has permission modes,
// and for no other.
func TestRunningMode_CallersThatHaveModes(t *testing.T) {
	for _, ag := range agent.All() {
		spec, ok := enginebase.DispatchLaunchSpec(ag)
		if !ok {
			continue
		}
		want := ""
		if authcheck.TakesClaudeModes(spec.Flags) {
			want = callerSessionID
		}
		if got := modeSessionID(callerSession{Var: callerSessionID, varName: spec.Lineage.ParentSessionEnv}); got != want {
			t.Errorf("%s: %q, want %q", ag, got, want)
		}
	}
}

// When the agent's records don't say which id the session has now, and the
// caller doesn't either, the mode last seen isn't called current.
func TestRunningMode_IDUnknown(t *testing.T) {
	root, _ := authorityWorkspace(t, r8aExample, "")
	recordLaunchMode(t, root, parentDispatchID, "auto")
	if err := workspace.RecordRunningMode(root, callerSessionID, "auto", time.Now()); err != nil {
		t.Fatal(err)
	}
	if r, _ := readRunningMode(root, parentDispatchID, ""); r.seen != "auto" || !strings.Contains(r.unsure, "whether it was resumed") {
		t.Errorf("read %+v", r)
	}
	if r, _ := readRunningMode(root, parentDispatchID, callerSessionID); r != (runningMode{seen: "auto"}) {
		t.Errorf("as the calling session: %+v", r)
	}
}

// A word in the record that is no permission mode counts as default and never
// reaches the worker.
func TestRunningMode_UnknownWordOnRecord(t *testing.T) {
	root, _ := authorityWorkspace(t, r8aExample, "")
	if err := workspace.RecordRunningMode(root, callerSessionID, "yolo", time.Now()); err != nil {
		t.Fatal(err)
	}
	if r := lastSeenMode(root, callerSessionID); r != (runningMode{seen: workspace.RunningModeUnrecognized}) {
		t.Errorf("read %+v", r)
	}
}

// With no launch mode and no running mode, dispatch says what it held the
// worker to.
func TestRunningMode_NothingKnown(t *testing.T) {
	c := &modeCap{dispatchers: []dispatcherMode{{dispatchID: parentDispatchID, unknown: "its launch record is missing", running: runningMode{unsure: "its gate hook has recorded none"}}}}
	var warn strings.Builder
	c.noteRunningUnknown(&warn)
	requireAll(t, warn.String(), "compared with default, since it has no permission mode on record (its launch record is missing)\n")
}

// Without a readable launch record the lineage entry names the session, and
// its running mode still counts.
func TestRunningMode_LaunchRecordMissing(t *testing.T) {
	w, _, _ := captureWorkspace(t)
	if err := workspace.CompleteLineageEntry(w.root, showDispatchA, showSessionA); err != nil {
		t.Fatal(err)
	}
	if err := workspace.RecordRunningMode(w.root, showSessionA, "plan", time.Now()); err != nil {
		t.Fatal(err)
	}
	if r, _ := readRunningMode(w.root, showDispatchA, showSessionA); r != (runningMode{seen: "plan"}) {
		t.Errorf("read %+v", r)
	}
	d := dispatcherMode{dispatchID: parentDispatchID, unknown: "its launch record is missing", running: runningMode{seen: "plan"}}
	c := &modeCap{dispatchers: []dispatcherMode{d}}
	if c.permits("default") || !c.permits("plan") {
		t.Errorf("held to %v", c.modes())
	}
	requireAll(t, d.describe(), "has no permission mode on record", "counts as default, and niwa last saw it in plan")
}

// A Codex session has no permission mode to switch, so nothing is said of one.
func TestRunningMode_CodexDispatcherHasNone(t *testing.T) {
	root, _ := authorityWorkspace(t, r8aExample, "")
	if err := workspace.WriteLaunchRecord(root, workspace.LaunchRecord{
		DispatchID: parentDispatchID, SessionID: callerSessionID, Agent: string(agent.AgentCodex),
	}); err != nil {
		t.Fatal(err)
	}
	if err := workspace.RecordRunningMode(root, callerSessionID, "plan", time.Now()); err != nil {
		t.Fatal(err)
	}
	if r, _ := readRunningMode(root, parentDispatchID, ""); r != (runningMode{}) {
		t.Errorf("a Codex dispatcher runs in %+v", r)
	}
}

// Only a dispatcher in bypassPermissions starts a Codex worker, and one that
// was switched away from it isn't. With the running mode unknown, the start
// says so.
func TestRunningMode_CodexWorker(t *testing.T) {
	spec, ok := enginebase.DispatchLaunchSpec(agent.AgentCodex)
	if !ok {
		t.Fatal("no Codex launch spec")
	}
	held := func(r runningMode) *modeCap {
		return &modeCap{dispatchers: []dispatcherMode{{dispatchID: parentDispatchID, mode: modecap.Bypass, running: r}}}
	}
	if err := held(runningMode{seen: "auto"}).refuseWider("", agent.AgentCodex, spec.Flags); err == nil || !strings.Contains(err.Error(), "last saw it in auto") {
		t.Errorf("err = %v", err)
	}
	c := held(runningMode{unsure: "its gate hook has recorded none"})
	if err := c.refuseWider("", agent.AgentCodex, spec.Flags); err != nil {
		t.Errorf("refused: %v", err)
	}
	var warn strings.Builder
	c.narrow(&warn, "", permissionSourceNone, spec.Flags, "")
	requireAll(t, warn.String(), "can't tell which permission mode", "launched with, bypassPermissions")
}
