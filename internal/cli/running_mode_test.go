package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/dispatchmode"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/launchreg"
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
	wideAfterVerdictLimit(t)
	hookDoc(t, inst, gatePayloadJSON(t, sessionID, "Bash", map[string]any{"command": "niwa dispatch 'do a thing'"}, mode, inst))
}

// launchedIn records the dispatcher as launched in mode in inst, with the
// agent's own record of its session beside it, as a real launch leaves both.
// For dispatcherUnknown the launch record is missing.
func launchedIn(t *testing.T, root, inst, mode string) {
	t.Helper()
	callerRecordDir(t, callerSessionID, inst)
	if mode == dispatcherUnknown {
		writeLineage(t, root, parentDispatchID, filepath.Base(inst), callerSessionID)
		return
	}
	if mode == dispatcherNoMode {
		mode = ""
	}
	if err := workspace.WriteLaunchRecord(root, workspace.LaunchRecord{
		DispatchID: parentDispatchID, SessionID: callerSessionID, InstanceName: filepath.Base(inst), Agent: string(agent.AgentClaude), PermissionMode: mode,
	}); err != nil {
		t.Fatal(err)
	}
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

// runningModeTable is the mode a worker gets for each launch mode and each mode
// seen since, under a machine setting of bypassPermissions. It is written out by
// hand from the guide, so it doesn't check the rule against itself.
var runningModeTable = []struct {
	launched string
	// want is by the mode seen, in the order of runningModesSeen.
	want [7]string
}{
	{"plan", [7]string{"plan", "plan", "plan", "plan", "plan", "plan", "plan"}},
	{"default", [7]string{"plan", "default", "default", "default", "default", "default", "default"}},
	{dispatcherNoMode, [7]string{"plan", "default", "default", "default", "default", "default", "default"}},
	{dispatcherUnknown, [7]string{"plan", "default", "default", "default", "default", "default", "default"}},
	{"acceptEdits", [7]string{"plan", "default", "acceptEdits", "default", "default", "acceptEdits", "default"}},
	{"auto", [7]string{"plan", "plan", "plan", "auto", "plan", "auto", "plan"}},
	{"dontAsk", [7]string{"plan", "plan", "plan", "plan", "dontAsk", "dontAsk", "plan"}},
	{"bypassPermissions", [7]string{"plan", "default", "acceptEdits", "auto", "dontAsk", "bypassPermissions", "default"}},
}

var runningModesSeen = [7]string{"plan", "default", "acceptEdits", "auto", "dontAsk", "bypassPermissions", "somethingNew"}

// Every launch mode with every mode seen since, the dispatcher's own and that
// of the calling session under a new id. The worker never gets more than the
// launch mode alone allows, and a named default starts where it's allowed.
func TestRunningMode_WithinBothModes(t *testing.T) {
	for _, row := range runningModeTable {
		for i, seen := range runningModesSeen {
			for _, newID := range []bool{false, true} {
				name, saw := row.launched+" then "+seen, "niwa last saw it in "
				run := func(host, flag string) modeDispatch { return dispatchSwitched(t, row.launched, host, flag, seen) }
				if newID {
					name += " under a new id"
					saw = "niwa last saw the calling session in "
					run = func(host, flag string) modeDispatch { return dispatchUnderNewID(t, row.launched, host, flag, seen) }
				}
				t.Run(name, func(t *testing.T) {
					want := row.want[i]
					d := run("bypassPermissions", "")
					if d.err != nil || d.mode != want {
						t.Errorf("the worker launches in %q, want %q: %v\n%s", d.mode, want, d.err, d.stderr)
					}
					if !slices.Contains(allowedChildModes[row.launched], d.mode) {
						t.Errorf("a launch in %s doesn't allow %q", row.launched, d.mode)
					}
					counts := slices.Contains([]string{"default", dispatcherNoMode, dispatcherUnknown, "acceptEdits"}, row.launched) &&
						(seen == "auto" || seen == "dontAsk")
					if text := saw + seen + ", which counts as default here"; strings.Contains(d.stderr, text) != counts {
						t.Errorf("says %q: %v, want %v\n%s", text, !counts, counts, d.stderr)
					}
					named := run("", "default")
					if ok := slices.Contains([]string{"default", "acceptEdits", "bypassPermissions"}, want); ok != (named.err == nil) || ok && named.mode != "default" {
						t.Errorf("--permission-mode default: mode %q, %v\n%s", named.mode, named.err, named.stderr)
					}
				})
			}
		}
	}
}

// A setting of default or acceptEdits isn't within auto or dontAsk, so a
// dispatcher launched in bypassPermissions and last seen in one of those starts
// its worker in it, as one launched in it does.
func TestRunningMode_BypassThenAnUnrankedMode(t *testing.T) {
	for _, seen := range []string{"auto", "dontAsk"} {
		for _, host := range []string{"", "default", "acceptEdits"} {
			switched := dispatchSwitched(t, "bypassPermissions", host, "", seen)
			launched := dispatchSwitched(t, seen, host, "", seen)
			if switched.err != nil || switched.mode != seen || launched.mode != seen {
				t.Errorf("seen in %s with a setting of %q: %q, and %q after a launch in it: %v\n%s", seen, host, switched.mode, launched.mode, switched.err, switched.stderr)
			}
		}
	}
}

// dispatchUnderNewID is one dispatch by a session launched in launched that
// goes on under an id nothing ties to the old one and is seen in seen there.
func dispatchUnderNewID(t *testing.T, launched, host, flag, seen string) modeDispatch {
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
	t.Setenv("CLAUDE_CODE_SESSION_ID", resumedSessionID)
	hookSeesSession(t, inst, resumedSessionID, seen)
	dispatchPermissionMode = flag
	var pass []string
	captureLaunchPassthrough(f, &pass)
	_, stderr, err := runDispatchCmd(t, "do a thing")
	return modeDispatch{mode: argvMode(t, pass), stderr: stderr, err: err, fakes: f, root: root}
}

// A seen auto that may be out of date counts as default too. The calling
// session's own does as soon as one dispatcher's launch mode calls for it, and
// two dispatchers launched in modes that don't compare still leave plan.
func TestRunningMode_CountsAsDefault(t *testing.T) {
	unsure := dispatchmode.Running{Seen: "auto", Unsure: "it was resumed"}
	for _, tt := range []struct {
		name string
		c    modeCap
		want string
	}{
		{"may be out of date", modeCap{Dispatchers: []dispatchmode.Dispatcher{{Mode: "default", Running: unsure}}}, "default"},
		{"own, one launched in default", modeCap{Dispatchers: []dispatchmode.Dispatcher{{Mode: "bypassPermissions"}, {Mode: "default"}}, Own: unsure}, "default"},
		{"own, the other first", modeCap{Dispatchers: []dispatchmode.Dispatcher{{Unknown: "no record"}, {Mode: "bypassPermissions"}}, Own: dispatchmode.Running{Seen: "dontAsk"}}, "default"},
		{"own, launched in bypassPermissions", modeCap{Dispatchers: []dispatchmode.Dispatcher{{Mode: "bypassPermissions"}}, Own: unsure}, "auto"},
		{"two launch modes that don't compare", modeCap{Dispatchers: []dispatchmode.Dispatcher{{Mode: "auto"}, {Mode: "acceptEdits"}}}, "plan"},
	} {
		tt.c.asHeld().RankSeen()
		if got := modecap.Widest(tt.c.asHeld().Modes()); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}

// With no mode set anywhere, dispatch says that the worker is held to default
// only when the mode last seen is why.
func TestRunningMode_NoModeSetSaysWhy(t *testing.T) {
	d := dispatchSwitched(t, "bypassPermissions", "", "", "default")
	if d.err != nil || d.mode != "default" || len(capLines(d.stderr)) != 1 {
		t.Errorf("mode %q, %v\n%s", d.mode, d.err, d.stderr)
	}
	requireAll(t, d.stderr, "launches with --permission-mode default, though no permission mode is set for it, because", "was launched in bypassPermissions, and niwa last saw it in default. A session")
	if d := dispatchSwitched(t, "bypassPermissions", "", "", "bypassPermissions"); d.err != nil || d.mode != "" || len(capLines(d.stderr)) != 0 {
		t.Errorf("still in bypassPermissions: mode %q, %v\n%s", d.mode, d.err, d.stderr)
	}
	for _, launched := range []string{"default", "acceptEdits", dispatcherNoMode} {
		for _, seen := range []string{"default", "auto"} {
			if d := dispatchSwitched(t, launched, "", "", seen); d.err != nil || d.mode != "default" || len(capLines(d.stderr)) != 0 || strings.Contains(d.stderr, "can't tell which") {
				t.Errorf("%s then %s: mode %q, %v\n%s", launched, seen, d.mode, d.err, d.stderr)
			}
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
	line := "niwa dispatch: niwa can't tell which permission mode dispatch " + parentDispatchID + " runs in now (its gate hook has recorded none), so dispatch went by the one it was launched with, acceptEdits\n"
	if strings.Count(d.stderr, "can't tell which") != 1 || !strings.Contains(d.stderr, line) {
		t.Errorf("missing or repeated %q in:\n%s", line, d.stderr)
	}

	d = dispatchSwitched(t, "acceptEdits", "bypassPermissions", "")
	if d.err != nil || d.mode != "acceptEdits" || strings.Count(d.stderr, "can't tell which") != 1 {
		t.Fatalf("mode %q, %v\n%s", d.mode, d.err, d.stderr)
	}
	requireAll(t, d.stderr, "was launched in acceptEdits, and niwa can't tell which mode it runs in now (its gate hook has recorded none)")

	d = dispatchSwitched(t, dispatcherNoMode, "default", "")
	if d.err != nil || d.mode != "default" || strings.Count(d.stderr, "can't tell which") != 1 {
		t.Fatalf("mode %q, %v\n%s", d.mode, d.err, d.stderr)
	}
	requireAll(t, d.stderr, "so dispatch went by the one it was launched with, which was none and counts as default\n")

	d = dispatchSwitched(t, "acceptEdits", "", "bypassPermissions")
	if d.err == nil || d.fakes.launchCalled != 0 {
		t.Fatalf("launched %d, %v\n%s", d.fakes.launchCalled, d.err, d.stderr)
	}
	requireAll(t, d.err.Error(), "was launched in acceptEdits, and niwa can't tell which mode it runs in now (its gate hook has recorded none)")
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
	if r, _ := readRunningMode(&dispatchRecords{root: root}, parentDispatchID, ""); r.Seen != "" || !strings.Contains(r.Unsure, "can't be read") {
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
	if r, _ := readRunningMode(&dispatchRecords{root: w.root}, showDispatchA, ""); r != (dispatchmode.Running{Seen: "plan", Unsure: "it was resumed, and its gate hook has recorded no mode since"}) {
		t.Errorf("before the resumed session is seen: %+v", r)
	}
	if err := workspace.RecordRunningMode(w.root, resumedSessionID, "auto", time.Now()); err != nil {
		t.Fatal(err)
	}
	if r, id := readRunningMode(&dispatchRecords{root: w.root}, showDispatchA, ""); r != (dispatchmode.Running{Seen: "auto"}) || id != resumedSessionID {
		t.Errorf("once it is: %+v, under %s", r, id)
	}
}

// A damaged record of a resumed session is no missing one, and dispatch says
// which it is, with a mode seen before the resume and without one.
func TestRunningMode_ResumedWithADamagedRecord(t *testing.T) {
	for _, before := range []string{"", "plan"} {
		gateTestEnv(t)
		w, inst := boundWorkspace(t)
		if err := workspace.WriteLaunchRecord(w.root, workspace.LaunchRecord{
			DispatchID: showDispatchA, SessionID: showSessionA, InstanceName: "ws-1", Agent: string(agent.AgentClaude), PermissionMode: "bypassPermissions",
		}); err != nil {
			t.Fatal(err)
		}
		resumedRecordDir(t, showSessionA, resumedSessionID, inst)
		if before != "" {
			if err := workspace.RecordRunningMode(w.root, showSessionA, before, time.Now()); err != nil {
				t.Fatal(err)
			}
		}
		if err := workspace.RecordRunningMode(w.root, resumedSessionID, "default", time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(workspace.RunningModeDir(w.root), resumedSessionID+".json"), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		want := dispatchmode.Running{Seen: before, Unsure: "it was resumed, and the record of its mode since can't be read"}
		if r, id := readRunningMode(&dispatchRecords{root: w.root}, showDispatchA, ""); r != want || id != resumedSessionID {
			t.Errorf("seen in %q before the resume: %+v, under %s", before, r, id)
		}
	}
}

// Dispatch reads the session records once, so a record damaged after that read
// doesn't hide the mode seen under the new id.
func TestRunningMode_ResumedByTheRecordsReadOnce(t *testing.T) {
	gateTestEnv(t)
	w, inst := boundWorkspace(t)
	if err := workspace.WriteLaunchRecord(w.root, workspace.LaunchRecord{
		DispatchID: showDispatchA, SessionID: showSessionA, InstanceName: "ws-1", Agent: string(agent.AgentClaude), PermissionMode: "bypassPermissions",
	}); err != nil {
		t.Fatal(err)
	}
	resumedRecordDir(t, showSessionA, resumedSessionID, inst)
	if err := workspace.RecordRunningMode(w.root, resumedSessionID, "plan", time.Now()); err != nil {
		t.Fatal(err)
	}
	records := &dispatchRecords{root: w.root}
	if _, err := records.lookup(showSessionA); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace.SessionsDir(w.root), showSessionA+".json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r, id := readRunningMode(records, showDispatchA, ""); r != (dispatchmode.Running{Seen: "plan"}) || id != resumedSessionID {
		t.Errorf("%+v, under %s", r, id)
	}
}

// A switch to a wider mode than the launch's doesn't let a worker be asked for
// in it by name.
func TestRunningMode_NamedModeRefusedAfterAWiderSwitch(t *testing.T) {
	for _, launched := range []string{"plan", "default", "acceptEdits", "auto", "dontAsk"} {
		d := dispatchSwitched(t, launched, "", "bypassPermissions", launched, "bypassPermissions")
		if d.err == nil || d.fakes.provisionCalled != 0 {
			t.Errorf("launched in %s: err %v, provisioned %d\n%s", launched, d.err, d.fakes.provisionCalled, d.stderr)
			continue
		}
		requireAll(t, d.err.Error(), "was launched in "+launched+", and niwa last saw it in bypassPermissions")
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

// The old id's mode is from before the change of id, so the line doesn't say
// that the dispatcher runs in it now. A dispatch that isn't narrowed prints no
// line because of that.
func TestRunningMode_NewIDOldModeNotCurrent(t *testing.T) {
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
			t.Errorf("named %v: the worker launches in %q, want default", named, got)
		}
		why := "the calling session runs under another id"
		if !named {
			why = "niwa can't tell whether it was resumed under a new id since"
		}
		requireAll(t, stderr, "dispatch "+parentDispatchID+" was launched in bypassPermissions, and niwa last saw it in bypassPermissions but can't tell which mode it runs in now ("+why+"); niwa last saw the calling session in default. ")
	}

	_, inst, _ := newIDSession(t, "bypassPermissions", true)
	hookSeesSession(t, inst, resumedSessionID, "bypassPermissions")
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if strings.Contains(stderr, "which permission mode") {
		t.Errorf("a dispatch that isn't narrowed prints a line about the running mode:\n%s", stderr)
	}
}

// For a session under a new id, the launch mode and the modes seen under both
// ids all count: the worker gets the strictest of them, and a wider one asked
// for by name is refused.
func TestRunningMode_NewIDHeldToTheStrictest(t *testing.T) {
	order := map[string]int{"plan": 0, "default": 1, "bypassPermissions": 2}
	seen := []string{"", "plan", "default", "bypassPermissions"}
	for _, launched := range []string{"default", "bypassPermissions"} {
		for _, old := range seen {
			for _, now := range seen {
				want := launched
				for _, mode := range []string{old, now} {
					if mode != "" && order[mode] < order[want] {
						want = mode
					}
				}
				root, inst, f := newIDSession(t, old, true)
				launchedIn(t, root, inst, launched)
				hookSeesSession(t, inst, resumedSessionID, now)
				at := fmt.Sprintf("launched in %q, seen in %q, then in %q under the new id", launched, old, now)

				dispatchPermissionMode = "bypassPermissions"
				_, stderr, err := runDispatchCmd(t, "do a thing")
				if refused := err != nil; refused != (want != "bypassPermissions") || refused && f.provisionCalled != 0 {
					t.Errorf("%s: bypassPermissions by name: err %v, provisioned %d\n%s", at, err, f.provisionCalled, stderr)
				}

				dispatchPermissionMode = ""
				var pass []string
				captureLaunchPassthrough(f, &pass)
				if _, stderr, err = runDispatchCmd(t, "do a thing"); err != nil {
					t.Fatalf("%s: %v\n%s", at, err, stderr)
				}
				if got := argvMode(t, pass); got != want {
					t.Errorf("%s: the worker launches in %q, want %q\n%s", at, got, want, stderr)
				}
			}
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
	requireAll(t, stderr, "and by the one niwa last saw the calling session in, bypassPermissions",
		"can't tell which permission mode the calling session runs in now (it changed, and the change couldn't be recorded), so dispatch went by the one niwa last saw it in, bypassPermissions\n")
}

// With no mode recorded under the new id, the old id's isn't called current.
func TestRunningMode_NewIDNotSeen(t *testing.T) {
	_, _, _ = newIDSession(t, "bypassPermissions", true)
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	requireAll(t, stderr, "can't tell which permission mode dispatch "+parentDispatchID+" runs in now (the calling session runs under another id, and this workspace has no record of its mode)")
}

// A damaged record under the new id is no missing one, whether or not a mode
// was seen under the old one.
func TestRunningMode_NewIDWithADamagedRecord(t *testing.T) {
	for _, first := range []string{"", "bypassPermissions"} {
		root, inst, _ := newIDSession(t, first, true)
		hookSeesSession(t, inst, resumedSessionID, "default")
		if err := os.WriteFile(filepath.Join(workspace.RunningModeDir(root), resumedSessionID+".json"), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, stderr, err := runDispatchCmd(t, "do a thing")
		if err != nil {
			t.Fatalf("seen in %q before: %v\n%s", first, err, stderr)
		}
		requireAll(t, stderr, "can't tell which permission mode dispatch "+parentDispatchID+" runs in now (the calling session runs under another id, and the record of it can't be read)")
	}
	// With no record under either id, the reason stays that there is none.
	newIDSession(t, "", true)
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	requireAll(t, stderr, "can't tell which permission mode dispatch "+parentDispatchID+" runs in now (its gate hook has recorded none)")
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
	if r, _ := readRunningMode(&dispatchRecords{root: root}, parentDispatchID, ""); r.Seen != "auto" || !strings.Contains(r.Unsure, "whether it was resumed") {
		t.Errorf("read %+v", r)
	}
	if r, _ := readRunningMode(&dispatchRecords{root: root}, parentDispatchID, callerSessionID); r != (dispatchmode.Running{Seen: "auto"}) {
		t.Errorf("as the calling session: %+v", r)
	}
}

// A word in the record that is no permission mode is read as one niwa doesn't
// know, and isn't passed on.
func TestRunningMode_UnknownWordOnRecord(t *testing.T) {
	root, _ := authorityWorkspace(t, r8aExample, "")
	if err := workspace.RecordRunningMode(root, callerSessionID, "yolo", time.Now()); err != nil {
		t.Fatal(err)
	}
	if r := dispatchmode.LastSeen(root, callerSessionID); r != (dispatchmode.Running{Seen: workspace.RunningModeUnrecognized}) {
		t.Errorf("read %+v", r)
	}
}

// With no launch mode and no running mode, dispatch says what it held the
// worker to.
func TestRunningMode_NothingKnown(t *testing.T) {
	c := &modeCap{Dispatchers: []dispatchmode.Dispatcher{{DispatchID: parentDispatchID, Unknown: "its launch record is missing", Running: dispatchmode.Running{Unsure: "its gate hook has recorded none"}}}}
	var warn strings.Builder
	c.noteRunningUnknown(&warn)
	requireAll(t, warn.String(), "so dispatch went by default, since it has no permission mode on record (its launch record is missing)\n")
}

// A dispatcher niwa can't name counts as default beside the mode the calling
// session was last seen in, and the line about that mode names both.
func TestRunningMode_SeenBesideADispatcherNotNamed(t *testing.T) {
	c := &modeCap{
		Dispatchers: []dispatchmode.Dispatcher{{Unknown: "no Claude Code session record names the calling session"}},
		Own:         dispatchmode.Running{Seen: "acceptEdits", Unsure: "it changed, and the change couldn't be recorded"},
	}
	var warn strings.Builder
	c.noteRunningUnknown(&warn)
	requireAll(t, warn.String(), "so dispatch went by the one niwa last saw it in, acceptEdits, and by default, since its dispatcher has no permission mode on record (no Claude Code session record names the calling session)\n")
}

// The line about the calling session's mode names what else dispatch went by:
// the modes of each dispatcher that has no line of its own, once.
func TestRunningMode_CallersLineNamesTheDispatchersModes(t *testing.T) {
	for _, c := range []struct{ launched, seen, also string }{
		{dispatcherNoMode, "default", "the one dispatch " + parentDispatchID + " was launched with, which was none and counts as default"},
		{"default", "default", "the one dispatch " + parentDispatchID + " was launched with, default"},
		{"acceptEdits", "default", "the one dispatch " + parentDispatchID + " was launched with, acceptEdits, and by the one niwa last saw dispatch " + parentDispatchID + " in, default"},
	} {
		t.Run(c.launched, func(t *testing.T) {
			resetParentFrom(t)
			root, f := authorityWorkspace(t, r8aExample, hostModeTOML("default"))
			inst := installedInstance(t, root, "test-ws-parent", parentRecord(t))
			levelCapRoutes[0].setup(t, root, inst)
			launchedIn(t, root, inst, c.launched)
			hookSees(t, inst, c.seen)
			t.Setenv("CLAUDE_CODE_SESSION_ID", resumedSessionID)
			hookSeesSession(t, inst, resumedSessionID, "acceptEdits")
			if err := os.WriteFile(filepath.Join(workspace.RunningModeDir(root), resumedSessionID+".tmp"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			var pass []string
			captureLaunchPassthrough(f, &pass)
			_, stderr, err := runDispatchCmd(t, "do a thing")
			if err != nil {
				t.Fatalf("%v\n%s", err, stderr)
			}
			requireAll(t, stderr, "can't tell which permission mode the calling session runs in now (it changed, and the change couldn't be recorded), so dispatch went by the one niwa last saw it in, acceptEdits, and by "+c.also+"\n")
			if n := strings.Count(stderr, "so dispatch went by"); n != 1 {
				t.Errorf("%d lines about a mode niwa can't tell, want one\n%s", n, stderr)
			}
		})
	}

	// A dispatcher with a line of its own isn't named again in this one.
	c := &modeCap{
		Dispatchers: []dispatchmode.Dispatcher{
			{DispatchID: parentDispatchID, Unknown: "its launch record is missing", Running: dispatchmode.Running{Unsure: "its gate hook has recorded none"}},
			{DispatchID: showDispatchA, Mode: "default", Running: dispatchmode.Running{Seen: "default"}},
		},
		Own: dispatchmode.Running{Seen: "acceptEdits", Unsure: "it changed, and the change couldn't be recorded"},
	}
	var warn strings.Builder
	c.noteRunningUnknown(&warn)
	requireAll(t, warn.String(), "so dispatch went by default, since it has no permission mode on record (its launch record is missing), and by the one niwa last saw the calling session in, acceptEdits\n",
		"so dispatch went by the one niwa last saw it in, acceptEdits, and by the one dispatch "+showDispatchA+" was launched with, default\n")
}

// With no line about the calling session's mode, the last dispatcher's line
// names the modes of each dispatcher that has none, and no other line does.
func TestRunningMode_LastLineNamesTheOtherDispatchersModes(t *testing.T) {
	const (
		unsure    = "its gate hook has recorded none"
		notNamed  = "no Claude Code session record names the calling session"
		byDefault = "by default, since the calling session has no permission mode on record (" + notNamed + ")"
	)
	withLine := func(id, mode string) dispatchmode.Dispatcher {
		return dispatchmode.Dispatcher{DispatchID: id, Mode: mode, Running: dispatchmode.Running{Unsure: unsure}}
	}
	line := func(id, by string) string {
		return "niwa dispatch: niwa can't tell which permission mode dispatch " + id + " runs in now (" + unsure + "), so dispatch went by " + by + "\n"
	}
	for name, c := range map[string]struct {
		dispatchers []dispatchmode.Dispatcher
		own         dispatchmode.Running
		want        string
	}{
		"one dispatcher": {
			dispatchers: []dispatchmode.Dispatcher{withLine(parentDispatchID, "bypassPermissions")},
			want:        line(parentDispatchID, "the one it was launched with, bypassPermissions"),
		},
		"the calling session counts as default": {
			dispatchers: []dispatchmode.Dispatcher{withLine(parentDispatchID, "bypassPermissions"), {Unknown: notNamed}},
			want:        line(parentDispatchID, "the one it was launched with, bypassPermissions, and "+byDefault),
		},
		"the calling session was seen too": {
			dispatchers: []dispatchmode.Dispatcher{withLine(parentDispatchID, "bypassPermissions"), {Unknown: notNamed}},
			own:         dispatchmode.Running{Seen: "acceptEdits"},
			want:        line(parentDispatchID, "the one it was launched with, bypassPermissions, and by the one niwa last saw the calling session in, acceptEdits, and "+byDefault),
		},
		"another dispatch, before the one with a line": {
			dispatchers: []dispatchmode.Dispatcher{{DispatchID: showDispatchA, Mode: "acceptEdits", Running: dispatchmode.Running{Seen: "default"}}, withLine(parentDispatchID, "bypassPermissions")},
			want:        line(parentDispatchID, "the one it was launched with, bypassPermissions, and by the one dispatch "+showDispatchA+" was launched with, acceptEdits, and by the one niwa last saw dispatch "+showDispatchA+" in, default"),
		},
		"two lines": {
			dispatchers: []dispatchmode.Dispatcher{withLine(parentDispatchID, "bypassPermissions"), {Unknown: notNamed}, withLine(showDispatchA, "acceptEdits")},
			want: line(parentDispatchID, "the one it was launched with, bypassPermissions") +
				line(showDispatchA, "the one it was launched with, acceptEdits, and "+byDefault),
		},
	} {
		t.Run(name, func(t *testing.T) {
			var warn strings.Builder
			(&modeCap{Dispatchers: c.dispatchers, Own: c.own}).noteRunningUnknown(&warn)
			if warn.String() != c.want {
				t.Errorf("printed\n%s\nwant\n%s", warn.String(), c.want)
			}
		})
	}
}

// An instance whose session record holds no dispatch id was made by a dispatch
// niwa can't name. In a named dispatcher's line that one isn't called the
// calling session, which is the named dispatcher itself here.
func TestRunningMode_LastLineNamesTheInstancesDispatcher(t *testing.T) {
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, "")
	own := installedInstance(t, root, "test-ws-own", strings.ReplaceAll(parentRecord(t), parentDispatchID, otherDispatchID))
	recordLaunchMode(t, root, otherDispatchID, "bypassPermissions")
	old := installedInstance(t, root, "test-ws-old", "")
	plainTerminalEnv(t)
	checkMapping(t, root, callerSessionID, own, workspace.MappingOriginDispatch, otherDispatchID)
	checkMapping(t, root, resumedSessionID, old, workspace.MappingOriginDispatch, "")
	t.Setenv("CLAUDE_CODE_SESSION_ID", callerSessionID)
	dispatchParentFrom, dispatchParentFromSet = old, true
	dispatchPermissionMode = "plan"
	var pass []string
	captureLaunchPassthrough(f, &pass)
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	requireAll(t, stderr, "niwa can't tell which permission mode dispatch "+otherDispatchID+" runs in now (",
		"), so dispatch went by the one it was launched with, bypassPermissions, and by default, since the dispatch that made the instance has no permission mode on record (niwa can't tell which dispatch made the instance this runs in)\n")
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
	if r, _ := readRunningMode(&dispatchRecords{root: w.root}, showDispatchA, showSessionA); r != (dispatchmode.Running{Seen: "plan"}) {
		t.Errorf("read %+v", r)
	}
	d := dispatchmode.Dispatcher{DispatchID: parentDispatchID, Unknown: "its launch record is missing", Running: dispatchmode.Running{Seen: "plan"}}
	c := &modeCap{Dispatchers: []dispatchmode.Dispatcher{d}}
	if c.asHeld().Permits("default") || !c.asHeld().Permits("plan") {
		t.Errorf("held to %v", c.asHeld().Modes())
	}
	requireAll(t, d.Describe(), "has no permission mode on record", "counts as default, and niwa last saw it in plan")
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
	if r, _ := readRunningMode(&dispatchRecords{root: root}, parentDispatchID, ""); r != (dispatchmode.Running{}) {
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
	held := func(r dispatchmode.Running) *modeCap {
		return &modeCap{Dispatchers: []dispatchmode.Dispatcher{{DispatchID: parentDispatchID, Mode: modecap.Bypass, Running: r}}}
	}
	if err := held(dispatchmode.Running{Seen: "auto"}).refuseWider("", agent.AgentCodex, spec.Flags); err == nil || !strings.Contains(err.Error(), "last saw it in auto") {
		t.Errorf("err = %v", err)
	}
	c := held(dispatchmode.Running{Unsure: "its gate hook has recorded none"})
	if err := c.refuseWider("", agent.AgentCodex, spec.Flags); err != nil {
		t.Errorf("refused: %v", err)
	}
	var warn strings.Builder
	c.narrow(&warn, "", launchplan.PermissionSourceNone, spec.Flags, "")
	requireAll(t, warn.String(), "can't tell which permission mode", "so dispatch went by the one it was launched with, bypassPermissions\n")
	// The worker has no permission mode of its own to compare.
	if strings.Contains(warn.String(), "compared") {
		t.Errorf("the line speaks of a comparison: %s", warn.String())
	}
}

// callerNotNamed is a chat in an instance a dispatch made, running dispatch
// from the workspace root: niwa can't say which dispatch started it.
func callerNotNamed(t *testing.T) *chatWorld {
	t.Helper()
	w := newChatWorld(t)
	w.record(chatPID, chatSession, "interactive", w.dispatched(w.root), "")
	return w
}

// When niwa can name no dispatch for the caller and saw no mode for it,
// dispatch says once that the running mode isn't known. The worker's mode is
// the one it had without the line.
func TestRunningMode_CallerNotNamed(t *testing.T) {
	const own = "niwa can't tell which mode the calling session runs in now (this workspace has no record of its mode)"

	w := callerNotNamed(t)
	mode, stderr := w.dispatch()
	if mode != "default" || strings.Count(stderr, "can't tell which mode") != 1 || strings.Contains(stderr, "can't tell which permission mode") {
		t.Errorf("narrowed: the worker launches in %q\n%s", mode, stderr)
	}
	requireAll(t, strings.Join(capLines(stderr), "\n"), own)

	w = callerNotNamed(t)
	dispatchPermissionMode = "plan"
	mode, stderr = w.dispatch()
	if mode != "plan" || strings.Count(stderr, "can't tell which") != 1 {
		t.Errorf("not narrowed: the worker launches in %q\n%s", mode, stderr)
	}
	requireAll(t, stderr, "niwa dispatch: niwa can't tell which permission mode the calling session runs in now (this workspace has no record of its mode), so dispatch went by default, since its dispatcher has no permission mode on record (")

	w = callerNotNamed(t)
	dispatchPermissionMode = "bypassPermissions"
	_, _, err := runDispatchCmd(t, "do a thing")
	if err == nil || w.fakes.launchCalled != 0 {
		t.Fatalf("refused: launched %d, %v", w.fakes.launchCalled, err)
	}
	requireAll(t, err.Error(), own)
}

// The line is for a session whose mode niwa can't tell. One it saw, one that
// has no permission modes and a person's own chat get none. Beside a
// dispatcher whose own line says it there is no second one, and that line
// names the default the calling session counts as.
func TestRunningMode_CallerNotNamedStaysQuiet(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(t *testing.T) *chatWorld
		want  int
		says  map[string][]string // by the --permission-mode flag
	}{
		"seen": {func(t *testing.T) *chatWorld {
			w := callerNotNamed(t)
			if err := workspace.RecordRunningMode(w.root, chatSession, "plan", time.Now()); err != nil {
				t.Fatal(err)
			}
			return w
		}, 0, nil},
		"a Codex session": {func(t *testing.T) *chatWorld {
			w := newChatWorld(t)
			w.codex(w.dispatched(w.root))
			return w
		}, 0, nil},
		"a person's chat": {newChatWorld, 0, nil},
		"beside a named dispatcher": {func(t *testing.T) *chatWorld {
			w := callerNotNamed(t)
			other := installedInstance(t, w.root, "test-ws-other", strings.ReplaceAll(parentRecord(t), parentDispatchID, otherDispatchID))
			recordLaunchMode(t, w.root, otherDispatchID, "bypassPermissions")
			chdir(t, other)
			return w
		}, 1, map[string][]string{
			"": { // narrowed, so its own line says why
				"dispatch " + otherDispatchID + " was launched in bypassPermissions, and niwa can't tell which mode it runs in now (",
				"; the calling session has no permission mode on record (",
			},
			"plan": {
				"niwa can't tell which permission mode dispatch " + otherDispatchID + " runs in now (",
				"), so dispatch went by the one it was launched with, bypassPermissions, and by default, since the calling session has no permission mode on record (",
			},
		}},
	} {
		for _, flag := range []string{"", "plan"} {
			t.Run(name+" "+flag, func(t *testing.T) {
				w := tc.setup(t)
				dispatchPermissionMode = flag
				mode, stderr := w.dispatch()
				if got := strings.Count(stderr, "can't tell which mode") + strings.Count(stderr, "can't tell which permission mode"); got != tc.want {
					t.Errorf("said %d times, want %d; the worker launches in %q\n%s", got, tc.want, mode, stderr)
				}
				requireAll(t, stderr, tc.says[flag]...)
			})
		}
	}
}

// A session another program registered has no launch record, and its instance has
// neither an authority record nor NIWA_DISPATCH_MODE, so the gate hook doesn't
// keep the mode it sees. Its worker is held to default, though the session runs
// in plan, and dispatch says that niwa can't tell the mode.
func TestRunningMode_SessionAProgramRegistered(t *testing.T) {
	for _, from := range []string{"its instance", "the workspace root"} {
		run := func(flag string) modeDispatch {
			root, f := authorityWorkspace(t, r8aExample, hostModeTOML("bypassPermissions"))
			inst := installedInstance(t, root, "test-ws-parent", "")
			key, err := launchreg.NewCallerKey()
			if err != nil {
				t.Fatal(err)
			}
			if err := launchreg.Register(t.Context(), launchreg.Registering{
				Root: root, Instance: inst, SessionID: callerSessionID, DispatchID: parentDispatchID,
				CallerKey: key, Agent: string(agent.AgentClaude), Program: "a-program", CopyID: "copy-1",
			}); err != nil {
				t.Fatal(err)
			}
			plainTerminalEnv(t)
			// Only a session niwa launches gets this one.
			t.Setenv(config.DispatchModeEnv, "")
			t.Setenv("CLAUDE_CODE_SESSION_ID", callerSessionID)
			t.Setenv(config.CallerKeyEnv, key)
			callerRecordDir(t, callerSessionID, inst)
			hookSees(t, inst, "plan")
			if from == "its instance" {
				chdir(t, inst)
			}
			dispatchPermissionMode = flag
			var pass []string
			captureLaunchPassthrough(f, &pass)
			_, stderr, err := runDispatchCmd(t, "do a thing")
			return modeDispatch{mode: argvMode(t, pass), stderr: stderr, err: err, fakes: f, root: root}
		}
		t.Run("from "+from, func(t *testing.T) {
			if d := run(""); d.err != nil || d.mode != "default" {
				t.Errorf("the worker launches in %q, want default: %v\n%s", d.mode, d.err, d.stderr)
			} else {
				requireAll(t, d.stderr, "the worker launches with --permission-mode default, not in bypassPermissions",
					"has no permission mode on record", "so it counts as default", "can't tell which mode")
			}
			if d := run("acceptEdits"); d.err == nil || d.fakes.launchCalled != 0 {
				t.Errorf("a mode wider than default isn't refused: launched %d, %v\n%s", d.fakes.launchCalled, d.err, d.stderr)
			}
		})
	}
}

// A session of another workspace has its mode on record there, so dispatch
// says only that this workspace has none.
func TestRunningMode_CallerOfAnotherWorkspace(t *testing.T) {
	for _, flag := range []string{"", "default"} {
		w := newChatWorld(t)
		other := w.secondWorkspace()
		inst := installedInstance(t, other, "test-ws-parent", parentRecord(t))
		checkMapping(t, other, chatSession, inst, workspace.MappingOriginDispatch, parentDispatchID)
		if err := workspace.RecordRunningMode(other, chatSession, "plan", time.Now()); err != nil {
			t.Fatal(err)
		}
		dispatchPermissionMode = flag
		mode, stderr := w.dispatch()
		if mode != "default" || strings.Contains(stderr, "recorded none") {
			t.Errorf("flag %q: the worker launches in %q\n%s", flag, mode, stderr)
		}
		requireAll(t, stderr, "the calling session runs in now (this workspace has no record of its mode)")
	}
}

// readRunningMode is dispatchmode.ReadOne over a dispatch's own records.
func readRunningMode(records *dispatchRecords, dispatchID, callerID string) (dispatchmode.Running, string) {
	return dispatchmode.ReadOne(records.root, records.lookup, dispatchID, callerID)
}
