package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/gate"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The process ids of the fake tree above niwa. They are past what any system
// this runs on hands out, so no real process answers for one.
const (
	chatShellPID    = 500_000_001 // the shell the chat ran niwa in
	chatPID         = 500_000_002 // the calling chat's claude process
	terminalPID     = 500_000_003 // the shell a person started it from
	loginPID        = 500_000_004 // another user's process, unreadable to us
	outerChatPID    = 500_000_005 // a claude process further up, when there is one
	chatSession     = "c1c1c1c1-2222-4222-8222-c1c1c1c1c1c1"
	outerSession    = "d2d2d2d2-3333-4333-8333-d2d2d2d2d2d2"
	chatJob         = "abcd1234"
	otherDispatchID = "22222222-3333-4444-8555-666666666666"
)

// chatWorld is an interactive chat a person opened from a terminal, running
// `niwa dispatch` at the workspace root, with every process and record it
// leaves. A test changes one thing about it.
type chatWorld struct {
	t       *testing.T
	root    string
	fakes   *dispatchFakes
	home    string
	records string
	tree    map[int]callerplace.ProcInfo
}

func newChatWorld(t *testing.T) *chatWorld {
	t.Helper()
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, hostModeTOML("bypassPermissions"))
	plainTerminalEnv(t)
	// A suite run from a dispatched session has the mode set.
	t.Setenv(config.DispatchModeEnv, "")
	t.Setenv("CLAUDE_CODE_SESSION_ID", chatSession)
	t.Setenv("CLAUDECODE", "1")
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "cli")
	w := &chatWorld{t: t, root: root, fakes: f, records: filepath.Join(t.TempDir(), "sessions"), home: t.TempDir()}
	if err := os.MkdirAll(w.records, 0o700); err != nil {
		t.Fatal(err)
	}
	w.tree = map[int]callerplace.ProcInfo{
		os.Getpid():  {PPid: chatShellPID, Start: 60, Argv0: "niwa", Comm: "niwa"},
		chatShellPID: {PPid: chatPID, Start: 50, Argv0: "/bin/bash", Comm: "bash", EnvNames: []string{"HOME", "CLAUDECODE", "CLAUDE_CODE_SESSION_ID"}},
		chatPID:      {PPid: terminalPID, Start: 40, Argv0: "claude", Comm: "claude", EnvNames: []string{"HOME"}},
		terminalPID:  {PPid: loginPID, Start: 30, Argv0: "-bash", Comm: "bash", EnvNames: []string{"HOME"}},
		loginPID:     {PPid: 0, Start: 10, Comm: "sshd", Withheld: true},
	}
	w.record(chatPID, chatSession, "interactive", root, "")
	prevProc, prevDir, prevHome := modeCapProc, modeCapSessionsDir, dispatchAccountHome
	modeCapProc = func(pid int) (callerplace.ProcInfo, error) {
		info, ok := w.tree[pid]
		if !ok {
			return info, errors.New("no such process")
		}
		return info, nil
	}
	modeCapSessionsDir = func() string { return w.records }
	dispatchAccountHome = func() (string, error) { return w.home, nil }
	t.Cleanup(func() { modeCapProc, modeCapSessionsDir, dispatchAccountHome = prevProc, prevDir, prevHome })
	t.Cleanup(callerplace.StubSessionRecord(chatPID, w.records))
	return w
}

// record writes Claude Code's session record for pid.
func (w *chatWorld) record(pid int, session, kind, cwd, job string) {
	w.t.Helper()
	body := fmt.Sprintf(`{"pid":%d,"sessionId":%q,"jobId":%q,"kind":%q,"cwd":%q,"procStart":%q}`, pid, session, job, kind, cwd, callerplace.StubRecordProcStart())
	if err := os.WriteFile(filepath.Join(w.records, fmt.Sprintf("%d.json", pid)), []byte(body), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

// change edits one process of the tree.
func (w *chatWorld) change(pid int, edit func(*callerplace.ProcInfo)) {
	info := w.tree[pid]
	edit(&info)
	w.tree[pid] = info
}

// under puts an outer claude process above the terminal the chat runs in.
func (w *chatWorld) under(kind, cwd string) {
	w.change(terminalPID, func(p *callerplace.ProcInfo) { p.PPid = outerChatPID })
	w.tree[outerChatPID] = callerplace.ProcInfo{PPid: loginPID, Start: 20, Argv0: "claude", Comm: "claude"}
	w.record(outerChatPID, outerSession, kind, cwd, "")
}

// dispatched installs an instance a dispatch made, recorded in auto.
func (w *chatWorld) dispatched(root string) string {
	w.t.Helper()
	inst := installedInstance(w.t, root, "test-ws-parent", parentRecord(w.t))
	recordLaunchMode(w.t, root, parentDispatchID, "auto")
	return inst
}

// secondWorkspace is another workspace the account's machine config registers.
func (w *chatWorld) secondWorkspace() string {
	w.t.Helper()
	other := setupDispatchWorkspace(w.t)
	path := filepath.Join(w.home, ".config", "niwa", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(fmt.Sprintf("[registry.other]\nroot = %q\nsource = \"o/r\"\n", other)), 0o600); err != nil {
		w.t.Fatal(err)
	}
	return other
}

// dispatch runs one dispatch, whose machine setting asks for
// bypassPermissions, and returns the mode the worker launched in.
func (w *chatWorld) dispatch() (mode, stderr string) {
	w.t.Helper()
	var pass []string
	captureLaunchPassthrough(w.fakes, &pass)
	_, stderr, err := runDispatchCmd(w.t, "do a thing")
	if err != nil {
		w.t.Fatalf("%v\n%s", err, stderr)
	}
	return argvMode(w.t, pass), stderr
}

// A chat a person opened has no dispatcher, so its worker takes the machine
// setting's mode, as it did before the cap.
func TestDispatchModeCap_UndispatchedChatIsNotCapped(t *testing.T) {
	for name, setup := range map[string]func(w *chatWorld){
		"at the workspace root": func(w *chatWorld) {},
		"in an instance niwa create made": func(w *chatWorld) {
			w.record(chatPID, chatSession, "interactive", installedInstance(w.t, w.root, "test-ws-mine", ""), "")
		},
		"beside another session's dispatch": func(w *chatWorld) {
			checkMapping(w.t, w.root, callerSessionID, w.dispatched(w.root), workspace.MappingOriginDispatch, parentDispatchID)
			w.secondWorkspace()
		},
		"started from another chat's own terminal, with nothing inherited": func(w *chatWorld) {
			w.under("interactive", w.root)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newChatWorld(t)
			setup(w)
			mode, stderr := w.dispatch()
			if mode != "bypassPermissions" || len(capLines(stderr)) != 0 {
				t.Errorf("the worker launched in %q, want the machine setting's mode\n%s", mode, stderr)
			}
		})
	}
}

// Anything that might be a dispatched session, or a chat one started, counts
// as default. Each case changes one thing about the chat above.
func TestDispatchModeCap_UnprovenCallerIsDefault(t *testing.T) {
	cases := []struct {
		name  string
		setup func(w *chatWorld)
		why   string
	}{
		// A dispatched session whose session id changed since its launch.
		{"its id changed, and it runs dispatch from the root", func(w *chatWorld) {
			w.record(chatPID, chatSession, "interactive", w.dispatched(w.root), "")
		}, "it runs in an instance niwa dispatch made"},
		{"its id changed, and its instance's authority record is gone", func(w *chatWorld) {
			inst := w.dispatched(w.root)
			checkMapping(w.t, w.root, callerSessionID, inst, workspace.MappingOriginDispatch, parentDispatchID)
			if err := os.Remove(workspace.AuthorityRecordPath(inst)); err != nil {
				w.t.Fatal(err)
			}
			w.record(chatPID, chatSession, "interactive", inst, "")
		}, "it runs in an instance niwa dispatch made"},
		{"its id changed, and only a launch record names its job", func(w *chatWorld) {
			if err := workspace.WriteLaunchRecord(w.root, workspace.LaunchRecord{
				DispatchID: parentDispatchID, SessionID: chatJob + "-1111-4111-8111-e1e1e1e1e1e1", Agent: string(agent.AgentClaude), PermissionMode: "auto",
			}); err != nil {
				w.t.Fatal(err)
			}
			w.record(chatPID, chatSession, "interactive", w.root, chatJob)
		}, "a niwa launch record names it"},
		{"it was dispatched in another registered workspace", func(w *chatWorld) {
			other := w.secondWorkspace()
			inst := installedInstance(w.t, other, "test-ws-parent", parentRecord(w.t))
			checkMapping(w.t, other, chatSession, inst, workspace.MappingOriginDispatch, parentDispatchID)
		}, "a niwa session mapping names it"},

		// A chat started from inside a dispatched session.
		{"a dispatched session is above it", func(w *chatWorld) {
			w.under("interactive", w.dispatched(w.root))
		}, "it runs in an instance niwa dispatch made"},
		{"a background session is above it", func(w *chatWorld) {
			w.under("bg", w.root)
		}, "background session"},
		{"the terminal it runs in was opened by an agent session that is gone", func(w *chatWorld) {
			w.change(terminalPID, func(p *callerplace.ProcInfo) { p.EnvNames = append(p.EnvNames, "CLAUDECODE") })
		}, "it was started from inside another agent session"},
		{"it started with a dispatched session's caller key", func(w *chatWorld) {
			w.change(chatPID, func(p *callerplace.ProcInfo) { p.EnvNames = append(p.EnvNames, config.CallerKeyEnv) })
		}, "it was started from inside another agent session"},
		{"a Codex session is above it", func(w *chatWorld) {
			w.change(terminalPID, func(p *callerplace.ProcInfo) { p.Comm = "codex" })
		}, "another agent's session"},

		// An ancestor niwa can't read, or cleared variables.
		{"an ancestor is gone", func(w *chatWorld) { delete(w.tree, terminalPID) }, "can't read every process"},
		{"an ancestor's variables can't be read", func(w *chatWorld) {
			w.change(terminalPID, func(p *callerplace.ProcInfo) { p.EnvUnreadable = true })
		}, "can't read every process"},
		{"an ancestor's pid was reused", func(w *chatWorld) {
			w.change(terminalPID, func(p *callerplace.ProcInfo) { p.Start = 45 })
		}, "can't read every process"},
		{"a claude process above it has no record", func(w *chatWorld) {
			w.under("interactive", w.root)
			if err := os.Remove(filepath.Join(w.records, fmt.Sprintf("%d.json", outerChatPID))); err != nil {
				w.t.Fatal(err)
			}
		}, "no session record niwa can use"},
		{"it cleared its session variable", func(w *chatWorld) { w.t.Setenv("CLAUDE_CODE_SESSION_ID", "") }, "variables are missing"},
		{"it names another session in its variable", func(w *chatWorld) { w.t.Setenv("CLAUDE_CODE_SESSION_ID", outerSession) }, "name different sessions"},
		{"its environment says it was dispatched", func(w *chatWorld) { w.t.Setenv(config.DispatchModeEnv, "auto") }, config.DispatchModeEnv + " is set"},

		// What can't be told apart from a chat a dispatched session started.
		{"it is a background session nobody dispatched", func(w *chatWorld) {
			w.record(chatPID, chatSession, "bg", w.root, chatJob)
		}, "background session"},

		// A store that can't be read may name it.
		{"a launch record can't be read", func(w *chatWorld) {
			recordLaunchMode(w.t, w.root, otherDispatchID, "auto")
			if err := os.WriteFile(filepath.Join(workspace.LaunchDir(w.root), otherDispatchID+".json"), []byte("{"), 0o600); err != nil {
				w.t.Fatal(err)
			}
		}, "launch record " + otherDispatchID},
		{"a session mapping in another workspace can't be read", func(w *chatWorld) {
			dir := filepath.Join(w.secondWorkspace(), ".niwa", "sessions")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				w.t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, outerSession+".json"), []byte("{"), 0o600); err != nil {
				w.t.Fatal(err)
			}
		}, "a session mapping under"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newChatWorld(t)
			tc.setup(w)
			mode, stderr := w.dispatch()
			lines := capLines(stderr)
			if mode != "default" || len(lines) != 1 {
				t.Fatalf("the worker launched in %q with %d lines, want default and one\n%s", mode, len(lines), stderr)
			}
			requireAll(t, lines[0], tc.why, "no permission mode on record", "counts as default", "a person has to")
		})
	}
}

// A dispatched session with no launch record never passes for a chat nobody
// dispatched, whichever way niwa finds its dispatch.
func TestDispatchModeCap_DispatchedWithoutARecordIsDefault(t *testing.T) {
	for _, route := range levelCapRoutes {
		t.Run(route.name, func(t *testing.T) {
			w := newChatWorld(t)
			inst := installedInstance(t, w.root, "test-ws-parent", parentRecord(t))
			route.setup(t, w.root, inst)
			mode, stderr := w.dispatch()
			if mode != "default" || len(capLines(stderr)) == 0 {
				t.Fatalf("the worker launched in %q, want default and a line\n%s", mode, stderr)
			}
			requireAll(t, capLines(stderr)[0], "its launch record is missing or fails its checks")
		})
	}
}

// A dispatched session whose id changed, running dispatch from another
// dispatch's instance, is held by that dispatch and by its own unknown mode.
func TestDispatchModeCap_ChangedIDInsideAnotherInstance(t *testing.T) {
	w := newChatWorld(t)
	w.record(chatPID, chatSession, "interactive", w.dispatched(w.root), "")
	other := installedInstance(t, w.root, "test-ws-other", strings.ReplaceAll(parentRecord(t), parentDispatchID, otherDispatchID))
	recordLaunchMode(t, w.root, otherDispatchID, "bypassPermissions")
	chdir(t, other)
	if mode, stderr := w.dispatch(); mode != "default" {
		t.Errorf("the worker launched in %q, want default\n%s", mode, stderr)
	}
}

// With no terminal niwa can't tell a scheduled job from a process an agent
// detached, so its mode is unknown, and the line names the setting that makes
// a listed account's jobs a person's.
func TestDispatchModeCap_NoTerminal(t *testing.T) {
	resetParentFrom(t)
	_, f := authorityWorkspace(t, r8aExample, hostModeTOML("bypassPermissions"))
	plainTerminalEnv(t)
	noTerminal(t)
	var pass []string
	captureLaunchPassthrough(f, &pass)
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if mode := argvMode(t, pass); mode != "default" || len(capLines(stderr)) != 1 {
		t.Fatalf("a job with no terminal launched a worker in %q\n%s", mode, stderr)
	}
	requireAll(t, capLines(stderr)[0], "no controlling terminal", "unattended_person_commands")
}

// The gate reads the mode check reports. A session launched in auto or
// dontAsk now has it on record, so an ask it would have left to a person who
// later switched the session to a prompting mode is a deny, as it already was
// for a session launched in bypassPermissions.
func TestLaunchPermission_AutoAndDontAskReachTheGate(t *testing.T) {
	root, _ := authorityWorkspace(t, r8aExample, "")
	for _, mode := range []string{"auto", "dontAsk"} {
		recordLaunchMode(t, root, parentDispatchID, mode)
		if got := launchPermission(root, parentDispatchID); !got.Found || got.Mode != mode {
			t.Errorf("%s reads as %+v", mode, got)
		}
	}
	recordLaunchMode(t, root, parentDispatchID, "yolo")
	if got := launchPermission(root, parentDispatchID); got != (authority.LaunchPermission{DispatchedAt: got.DispatchedAt}) {
		t.Errorf("an unknown mode reads as %+v", got)
	}
}

// The deny itself: a release this session doesn't hold asks a person while the launch record
// holds a prompting mode, and is denied once it holds auto or dontAsk, even
// though the session now runs in default.
func TestGateHook_AskIsDeniedAfterAnAutoLaunch(t *testing.T) {
	gateTestEnv(t)
	w, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	for mode, want := range map[string]string{
		"acceptEdits": gate.VerdictAsk,
		"auto":        gate.VerdictDeny,
		"dontAsk":     gate.VerdictDeny,
	} {
		rec := workspace.LaunchRecord{Agent: "claude", PermissionMode: mode, DispatchID: showDispatchA, SessionID: showSessionA, InstanceName: "ws-1"}
		if err := workspace.WriteLaunchRecord(w.root, rec); err != nil {
			t.Fatal(err)
		}
		wantVerdict(t, "launched in "+mode, bash(t, inst, showSessionA, "gh release create v1", "default"), want)
	}
}
