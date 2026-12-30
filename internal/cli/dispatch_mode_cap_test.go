package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/dispatchmode"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/modecap"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The dispatcher modes the tables run: every mode Claude Code has, a launch
// that passed none, and one niwa has no record of.
const (
	dispatcherNoMode  = "(no mode)"
	dispatcherUnknown = "(unrecorded)"
)

var allDispatcherModes = append(slices.Clone(config.DispatchPermissionModes), dispatcherNoMode, dispatcherUnknown)

// allowedChildModes is the rule written out by hand, so the table doesn't
// check modecap against itself.
var allowedChildModes = map[string][]string{
	"plan":              {"plan"},
	"default":           {"plan", "default"},
	"acceptEdits":       {"plan", "default", "acceptEdits"},
	"auto":              {"plan", "auto"},
	"dontAsk":           {"plan", "dontAsk"},
	"bypassPermissions": {"plan", "default", "acceptEdits", "auto", "dontAsk", "bypassPermissions"},
	dispatcherNoMode:    {"plan", "default"},
	dispatcherUnknown:   {"plan", "default"},
}

// heldMode is the mode a dispatcher in mode counts as.
func heldMode(mode string) string {
	if mode == dispatcherNoMode || mode == dispatcherUnknown {
		return "default"
	}
	return mode
}

// recordLaunchMode writes dispatchID's launch record in mode, and none for
// dispatcherUnknown.
func recordLaunchMode(t *testing.T, root, dispatchID, mode string) {
	t.Helper()
	if mode == dispatcherUnknown {
		return
	}
	if mode == dispatcherNoMode {
		mode = ""
	}
	if err := workspace.WriteLaunchRecord(root, workspace.LaunchRecord{
		DispatchID: dispatchID, SessionID: callerSessionID, Agent: string(agent.AgentClaude), PermissionMode: mode,
	}); err != nil {
		t.Fatal(err)
	}
}

// declareBypassPosture makes every instance the dispatch provisions record
// the `bypass` posture.
func declareBypassPosture() {
	prev := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, r, cwd, p, sep string, n int) (provisionResult, error) {
		res, err := prev(ctx, r, cwd, p, sep, n)
		if err == nil {
			err = workspace.SaveState(res.Path, &workspace.InstanceState{SchemaVersion: workspace.SchemaVersion, InstanceName: res.Name, Root: res.Path, ClaudePermissions: "bypass"})
		}
		return res, err
	}
}

// argvMode is the mode pass launches in, "" when it names none.
func argvMode(t *testing.T, pass []string) string {
	t.Helper()
	mode, n := "", 0
	for i, a := range pass {
		if a == "--permission-mode" && i+1 < len(pass) {
			mode = pass[i+1]
			n++
		}
	}
	if n > 1 {
		t.Fatalf("argv names a permission mode %d times: %v", n, pass)
	}
	return mode
}

// modeDispatch is one dispatch by a session dispatched in dispatcher's mode.
type modeDispatch struct {
	mode, stderr string
	err          error
	fakes        *dispatchFakes
	root         string
}

// dispatchUnder runs one dispatch from inside the dispatcher's instance, with
// the mode the machine setting gives, an explicit flag, and the posture.
func dispatchUnder(t *testing.T, dispatcher, host, flag string, posture bool) modeDispatch {
	t.Helper()
	resetParentFrom(t)
	body := ""
	if host != "" {
		body = hostModeTOML(host)
	}
	root, f := authorityWorkspace(t, r8aExample, body)
	inst := installedInstance(t, root, "test-ws-parent", parentRecord(t))
	recordLaunchMode(t, root, parentDispatchID, dispatcher)
	levelCapRoutes[0].setup(t, root, inst)
	if posture {
		declareBypassPosture()
	}
	dispatchPermissionMode = flag
	var pass []string
	captureLaunchPassthrough(f, &pass)
	_, stderr, err := runDispatchCmd(t, "do a thing")
	return modeDispatch{mode: argvMode(t, pass), stderr: stderr, err: err, fakes: f, root: root}
}

// capLines is the lines dispatch printed for a narrowed mode.
func capLines(stderr string) []string {
	var out []string
	for _, l := range strings.Split(stderr, "\n") {
		if strings.HasPrefix(l, "niwa dispatch: the worker launches with --permission-mode") {
			out = append(out, l)
		}
	}
	return out
}

func requireAll(t *testing.T, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("missing %q in:\n%s", w, text)
		}
	}
}

// Every dispatcher mode against every child mode, from the flag, the machine
// setting and the workspace posture, and against no mode from any of them.
func TestDispatchModeCap_EveryPair(t *testing.T) {
	for _, dispatcher := range allDispatcherModes {
		allowed := allowedChildModes[dispatcher]
		held := heldMode(dispatcher)
		for _, child := range config.DispatchPermissionModes {
			ok := slices.Contains(allowed, child)
			t.Run(dispatcher+"/flag "+child, func(t *testing.T) {
				got := dispatchUnder(t, dispatcher, "", child, false)
				if ok {
					if got.err != nil || got.mode != child || len(capLines(got.stderr)) != 0 {
						t.Fatalf("mode %q, err %v, want %s and no line\n%s", got.mode, got.err, child, got.stderr)
					}
					return
				}
				if got.err == nil {
					t.Fatalf("a %s dispatcher started a worker in %s", dispatcher, got.mode)
				}
				requireAll(t, got.err.Error(), `--permission-mode "`+child+`"`, parentDispatchID, held, "a person")
				if got.fakes.provisionCalled != 0 || got.fakes.launchCalled != 0 {
					t.Errorf("the refused dispatch provisioned %d and launched %d", got.fakes.provisionCalled, got.fakes.launchCalled)
				}
			})
			t.Run(dispatcher+"/machine setting "+child, func(t *testing.T) {
				requireSetting(t, dispatchUnder(t, dispatcher, child, "", false), dispatcher, child, ok,
					"from [global] dispatch_permission_mode in ")
			})
		}
		t.Run(dispatcher+"/bypass posture", func(t *testing.T) {
			requireSetting(t, dispatchUnder(t, dispatcher, "", "", true), dispatcher, "bypassPermissions",
				slices.Contains(allowed, "bypassPermissions"), "from the workspace's declared permissions posture")
		})
		t.Run(dispatcher+"/no mode", func(t *testing.T) {
			got := dispatchUnder(t, dispatcher, "", "", false)
			if got.err != nil {
				t.Fatal(got.err)
			}
			if slices.Contains(allowed, "default") {
				// Spelled out, since Claude Code's own settings may name a
				// wider default. A bypassPermissions dispatcher changes nothing.
				want := "default"
				if held == "bypassPermissions" {
					want = ""
				}
				if got.mode != want || len(capLines(got.stderr)) != 0 {
					t.Fatalf("mode %q, want %q\n%s", got.mode, want, got.stderr)
				}
				return
			}
			if got.mode != held || len(capLines(got.stderr)) != 1 {
				t.Fatalf("mode %q, want %s and one line\n%s", got.mode, held, got.stderr)
			}
			requireAll(t, capLines(got.stderr)[0], held, "not in default", parentDispatchID)
		})
	}
}

// requireSetting checks a worker whose mode a setting gave.
func requireSetting(t *testing.T, got modeDispatch, dispatcher, child string, ok bool, source string) {
	t.Helper()
	if got.err != nil {
		t.Fatalf("a setting's mode was refused: %v", got.err)
	}
	lines := capLines(got.stderr)
	if ok {
		if got.mode != child || len(lines) != 0 {
			t.Fatalf("mode %q, want %s and no line\n%s", got.mode, child, got.stderr)
		}
		return
	}
	held := heldMode(dispatcher)
	if got.mode != held || len(lines) != 1 {
		t.Fatalf("mode %q with %d lines, want %s and one\n%s", got.mode, len(lines), held, got.stderr)
	}
	requireAll(t, lines[0], "--permission-mode "+held, "not in "+child+" "+source, parentDispatchID, "a person")
	if dispatcher == dispatcherUnknown {
		requireAll(t, lines[0], "no permission mode on record", "its launch record is missing", "a person has to", "dispatch the calling session's work again so that its mode is recorded")
	}
	// The setting's own line would claim a mode the worker isn't in.
	if len(permissionLines(got.stderr)) != 0 {
		t.Errorf("the setting's line is printed beside the narrowing:\n%s", got.stderr)
	}
}

// The wider of a flag and a setting can't hide behind the other: a flag
// inside the dispatcher's mode wins over a wider setting, with no line.
func TestDispatchModeCap_FlagWithinBeatsWiderSetting(t *testing.T) {
	got := dispatchUnder(t, "auto", "bypassPermissions", "plan", true)
	if got.err != nil || got.mode != "plan" || len(capLines(got.stderr)) != 0 {
		t.Fatalf("mode %q, err %v\n%s", got.mode, got.err, got.stderr)
	}
}

// heldUnder is the widest mode a worker under d alone gets.
func heldUnder(d dispatchmode.Dispatcher) string {
	return modecap.Widest((&modeCap{Dispatchers: []dispatchmode.Dispatcher{d}}).asHeld().Modes())
}

// A launch record that fails its checks is no record, whatever mode it holds.
func TestDispatchModeCap_FailingRecordIsUnknown(t *testing.T) {
	path := func(root string) string {
		return filepath.Join(workspace.LaunchDir(root), parentDispatchID+".json")
	}
	for name, damage := range map[string]func(t *testing.T, root string){
		"not json": func(t *testing.T, root string) {
			if err := os.WriteFile(path(root), []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"readable by others": func(t *testing.T, root string) {
			if err := os.Chmod(path(root), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"a symlink": func(t *testing.T, root string) {
			moved := filepath.Join(t.TempDir(), "record.json")
			if err := os.Rename(path(root), moved); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(moved, path(root)); err != nil {
				t.Fatal(err)
			}
		},
		"a mode Claude Code doesn't have": func(t *testing.T, root string) {
			recordLaunchMode(t, root, parentDispatchID, "yolo")
		},
	} {
		t.Run(name, func(t *testing.T) {
			root, _ := authorityWorkspace(t, r8aExample, "")
			recordLaunchMode(t, root, parentDispatchID, "bypassPermissions")
			if d := dispatchmode.Launched(root, parentDispatchID); heldUnder(d) != "bypassPermissions" {
				t.Fatalf("the intact record reads as %+v", d)
			}
			damage(t, root)
			if d := dispatchmode.Launched(root, parentDispatchID); d.Unknown == "" || heldUnder(d) != "default" {
				t.Errorf("the damaged record reads as %+v", d)
			}
		})
	}
}

// With two dispatchers the worker is within both.
func TestDispatchModeCap_TwoDispatchers(t *testing.T) {
	for _, tc := range []struct{ caller, instance, want string }{
		{"bypassPermissions", "auto", "auto"},
		{"auto", "bypassPermissions", "auto"},
		{"acceptEdits", "default", "default"},
		{"auto", "acceptEdits", "plan"},
		{"auto", dispatcherUnknown, "plan"},
		{"bypassPermissions", dispatcherUnknown, "default"},
		{"bypassPermissions", "bypassPermissions", "bypassPermissions"},
	} {
		t.Run(tc.caller+" caller in a "+tc.instance+" instance", func(t *testing.T) {
			resetParentFrom(t)
			root, f := authorityWorkspace(t, r8aExample, hostModeTOML("bypassPermissions"))
			own := installedInstance(t, root, "test-ws-own", strings.ReplaceAll(parentRecord(t), parentDispatchID, otherDispatchID))
			inst := installedInstance(t, root, "test-ws-parent", parentRecord(t))
			recordLaunchMode(t, root, otherDispatchID, tc.caller)
			recordLaunchMode(t, root, parentDispatchID, tc.instance)
			plainTerminalEnv(t)
			checkMapping(t, root, callerSessionID, own, workspace.MappingOriginDispatch, otherDispatchID)
			t.Setenv("CLAUDE_CODE_SESSION_ID", callerSessionID)
			dispatchParentFrom, dispatchParentFromSet = inst, true
			var pass []string
			captureLaunchPassthrough(f, &pass)
			_, stderr, err := runDispatchCmd(t, "do a thing")
			if err != nil {
				t.Fatalf("%v\n%s", err, stderr)
			}
			if got := argvMode(t, pass); got != tc.want {
				t.Errorf("mode %q, want %q\n%s", got, tc.want, stderr)
			}
		})
	}
}

// An instance's dispatch niwa can't name isn't the calling session, which is
// a named dispatcher here. The narrowing line and the refusal say which of the
// two has no mode on record.
func TestDispatchModeCap_NamesTheInstancesDispatch(t *testing.T) {
	const maker = ": the dispatch that made the instance has no permission mode on record (niwa can't tell which dispatch made the instance this runs in), so it counts as default"
	for name, flag := range map[string]string{"narrowed": "", "refused": "bypassPermissions"} {
		t.Run(name, func(t *testing.T) {
			resetParentFrom(t)
			root, f := authorityWorkspace(t, r8aExample, hostModeTOML("bypassPermissions"))
			own := installedInstance(t, root, "test-ws-own", strings.ReplaceAll(parentRecord(t), parentDispatchID, otherDispatchID))
			old := installedInstance(t, root, "test-ws-old", "")
			recordLaunchMode(t, root, otherDispatchID, "bypassPermissions")
			plainTerminalEnv(t)
			checkMapping(t, root, callerSessionID, own, workspace.MappingOriginDispatch, otherDispatchID)
			checkMapping(t, root, resumedSessionID, old, workspace.MappingOriginDispatch, "")
			t.Setenv("CLAUDE_CODE_SESSION_ID", callerSessionID)
			dispatchParentFrom, dispatchParentFromSet = old, true
			dispatchPermissionMode = flag
			var pass []string
			captureLaunchPassthrough(f, &pass)
			_, stderr, err := runDispatchCmd(t, "do a thing")
			if flag != "" {
				if err == nil {
					t.Fatalf("a worker in %s wasn't refused\n%s", flag, stderr)
				}
				requireAll(t, err.Error(), maker)
				return
			}
			if err != nil {
				t.Fatalf("%v\n%s", err, stderr)
			}
			if got := argvMode(t, pass); got != "default" {
				t.Errorf("mode %q, want default\n%s", got, stderr)
			}
			requireAll(t, stderr, maker)
		})
	}
}

// A Codex worker has a sandbox, not a permission mode, so only a dispatcher
// that may do anything starts one.
func TestDispatchModeCap_CodexWorkerNeedsABypassDispatcher(t *testing.T) {
	for _, dispatcher := range allDispatcherModes {
		t.Run(dispatcher, func(t *testing.T) {
			dispatchHarness = "codex"
			t.Cleanup(func() { dispatchHarness = "" })
			spec, ok := enginebase.DispatchLaunchSpec(agent.AgentCodex)
			if !ok {
				t.Fatal("no Codex launch spec")
			}
			root, _ := authorityWorkspace(t, r8aExample, "")
			recordLaunchMode(t, root, parentDispatchID, dispatcher)
			c := &modeCap{Dispatchers: []dispatchmode.Dispatcher{dispatchmode.Launched(root, parentDispatchID)}}
			err := c.refuseWider("", agent.AgentCodex, spec.Flags)
			if dispatcher == "bypassPermissions" {
				if err != nil {
					t.Fatalf("a bypass dispatcher was refused: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("not refused")
			}
			requireAll(t, err.Error(), "codex worker", "only a dispatcher in bypassPermissions", heldMode(dispatcher), parentDispatchID, "a person")
		})
	}
	// The whole command: refused before anything exists.
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, "")
	inst := installedInstance(t, root, "test-ws-parent", parentRecord(t))
	recordLaunchMode(t, root, parentDispatchID, "auto")
	levelCapRoutes[0].setup(t, root, inst)
	dispatchHarness = "codex"
	if _, _, err := runDispatchCmd(t, "do a thing"); err == nil || !strings.Contains(err.Error(), "codex worker") {
		t.Fatalf("err = %v", err)
	}
	if f.provisionCalled != 0 || f.launchCalled != 0 {
		t.Errorf("the refused dispatch provisioned %d and launched %d", f.provisionCalled, f.launchCalled)
	}
}

// A Codex session has no permission mode, so as a dispatcher its mode is
// unknown, even though its record holds none.
func TestDispatchModeCap_CodexDispatcherIsUnknown(t *testing.T) {
	root, _ := authorityWorkspace(t, r8aExample, "")
	if err := workspace.WriteLaunchRecord(root, workspace.LaunchRecord{
		DispatchID: parentDispatchID, SessionID: callerSessionID, Agent: string(agent.AgentCodex),
	}); err != nil {
		t.Fatal(err)
	}
	if d := dispatchmode.Launched(root, parentDispatchID); d.Unknown == "" || !strings.Contains(d.Unknown, "codex") {
		t.Errorf("a Codex dispatcher reads as %+v", d)
	}
}

// With no dispatcher, and with one in bypassPermissions, the command line and
// what is printed are the ones a dispatch had before the cap: the mode is
// what launchplan.DerivePermissionMode gives, untouched.
func TestDispatchModeCap_UnchangedCommandLines(t *testing.T) {
	flags := claudeLaunchSpec().Flags
	for _, c := range []*modeCap{nil, {}, {Dispatchers: []dispatchmode.Dispatcher{{DispatchID: parentDispatchID, Mode: "bypassPermissions"}}}} {
		for _, explicit := range append([]string{"", "notAMode"}, config.DispatchPermissionModes...) {
			for _, host := range append([]string{""}, config.DispatchPermissionModes...) {
				for _, posture := range []string{"", "ask", "bypass"} {
					mode, source := launchplan.DerivePermissionMode(explicit, host, posture, flags)
					if err := c.refuseWider(explicit, agent.AgentClaude, flags); err != nil {
						t.Fatalf("refused %q: %v", explicit, err)
					}
					var out bytes.Buffer
					gotMode, gotSource := c.narrow(&out, mode, source, flags, "cfg")
					if gotMode != mode || gotSource != source || out.Len() != 0 {
						t.Errorf("explicit %q host %q posture %q: %q from %v, want %q from %v; printed %q", explicit, host, posture, gotMode, gotSource, mode, source, out.String())
					}
				}
			}
		}
	}
	person := runHostDispatch(t, hostDispatch{host: hostModeTOML("bypassPermissions")}).mustSucceed(t)
	if argvMode(t, person.pass) != "bypassPermissions" || len(capLines(person.stderr)) != 0 {
		t.Errorf("a person's dispatch changed: %v\n%s", person.pass, person.stderr)
	}
}

// The capped mode is the one on the worker's own launch record, so it holds
// what that worker dispatches in turn.
func TestDispatchModeCap_GrandchildIsHeldToo(t *testing.T) {
	child := dispatchUnder(t, "auto", "bypassPermissions", "", false)
	if child.err != nil {
		t.Fatal(child.err)
	}
	rec, found, err := workspace.ReadAuthorityRecord(child.fakes.instancePath)
	if err != nil || !found {
		t.Fatalf("the worker has no authority record: %v", err)
	}
	if d := dispatchmode.Launched(child.root, rec.DispatchID); d.Unknown != "" || d.Mode != "auto" {
		t.Fatalf("the worker's launch record reads as %+v, want auto", d)
	}
	resetParentFrom(t)
	chdir(t, child.fakes.instancePath)
	var pass []string
	captureLaunchPassthrough(child.fakes, &pass)
	_, stderr, err := runDispatchCmd(t, "do a smaller thing")
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if got := argvMode(t, pass); got != "auto" {
		t.Errorf("the grandchild launched in %q, want auto\n%s", got, stderr)
	}
}

// A dispatch never writes its dispatcher's launch record, so a session can't
// raise its own mode by dispatching.
func TestDispatchModeCap_DispatchLeavesItsDispatchersRecord(t *testing.T) {
	for _, flag := range []string{"", "bypassPermissions", "plan"} {
		got := dispatchUnder(t, "auto", "bypassPermissions", flag, true)
		if d := dispatchmode.Launched(got.root, parentDispatchID); d.Mode != "auto" {
			t.Errorf("after a dispatch with --permission-mode %q the dispatcher's record reads %+v", flag, d)
		}
	}
}

// A worker narrowed to a mode resume and retask refuse hears so in the line
// that narrows it. One narrowed to a mode they can order doesn't.
func TestDispatchModeCap_SaysWhenTheWorkerCantBeResumed(t *testing.T) {
	for mode, noted := range map[string]bool{"auto": true, "dontAsk": true, "acceptEdits": false, "default": false, "plan": false} {
		t.Run(mode, func(t *testing.T) {
			got := dispatchUnder(t, mode, "bypassPermissions", "", false)
			lines := capLines(got.stderr)
			if got.err != nil || got.mode != mode || len(lines) != 1 {
				t.Fatalf("launched in %q, %v, want %s and one line\n%s", got.mode, got.err, mode, got.stderr)
			}
			note := "niwa resume and niwa retask refuse a worker launched in " + mode
			if strings.Contains(lines[0], note) != noted {
				t.Errorf("the line says %q: %v, want %v\n%s", note, !noted, noted, lines[0])
			}
		})
	}
}

// resume and retask take the mode from the record and current policy, and
// only ever tighten it, so running one on itself can't raise a session's
// mode, whatever the machine setting says by then. A recorded auto or dontAsk
// isn't one they can order: TestResume_RefusesAModeItCantOrder and
// TestRetask_RefusesAModeItCantOrder.
func TestStricterPermissionMode_NeverRaisesARecordedMode(t *testing.T) {
	order := claudeLaunchSpec().PermissionModes
	for _, recorded := range append([]string{""}, order...) {
		for _, current := range append([]string{"", "auto", "dontAsk"}, order...) {
			if mode, _ := launchplan.StricterPermissionMode(order, recorded, current); !modecap.Permits([]modecap.Dispatcher{{Mode: recorded}}, mode) {
				t.Errorf("recorded %q under current policy %q gives %q", recorded, current, mode)
			}
		}
	}
}

// wakeNote asks modecap which modes resume and retask can order, and they ask
// the launch spec, so the two have to name the same ones.
func TestWakeNote_MatchesTheModesResumeCanOrder(t *testing.T) {
	order := claudeLaunchSpec().PermissionModes
	for _, mode := range config.DispatchPermissionModes {
		if got, want := wakeNote(mode) == "", slices.Contains(order, mode); got != want {
			t.Errorf("%s: no note %v, but resume can order it: %v", mode, got, want)
		}
	}
}

// check reports auto and dontAsk, which dispatch launches in but resume can't
// order. A mode Claude Code doesn't have stays unrecorded.
func TestRecordLaunchPermission_EveryClaudeMode(t *testing.T) {
	rec := workspace.LaunchRecord{Agent: string(agent.AgentClaude)}
	for _, mode := range config.DispatchPermissionModes {
		rec.PermissionMode = mode
		if got := authcheck.RecordLaunchPermission(rec); got != (authority.LaunchPermission{Found: true, Mode: mode}) {
			t.Errorf("%s reads as %+v", mode, got)
		}
	}
	rec.PermissionMode = "yolo"
	if got := authcheck.RecordLaunchPermission(rec); got.Found {
		t.Errorf("an unknown mode reads as %+v", got)
	}
	rec.Agent, rec.PermissionMode = string(agent.AgentCodex), "auto"
	if got := authcheck.RecordLaunchPermission(rec); got.Found {
		t.Errorf("a Claude mode on a Codex record reads as %+v", got)
	}
}
