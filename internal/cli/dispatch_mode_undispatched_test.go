package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/authcheck"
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
	ptyHostPID      = 500_000_006 // the process Claude Code hosts a background session in
	daemonPID       = 500_000_007 // its daemon, the parent of every such host
	chatJob         = "abcd1234"
	outerJob        = "beef5678"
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
	w.record(outerChatPID, outerSession, kind, cwd, outerJob)
}

// background makes the calling chat a background session, in the processes
// Claude Code runs one in: a host and its daemon, neither with a record.
func (w *chatWorld) background(cwd string) {
	w.record(chatPID, chatSession, "bg", cwd, chatJob)
	w.change(chatPID, func(p *callerplace.ProcInfo) { p.PPid = ptyHostPID })
	w.tree[ptyHostPID] = callerplace.ProcInfo{PPid: daemonPID, Start: 30, Argv0: "claude", Comm: "claude"}
	w.tree[daemonPID] = callerplace.ProcInfo{PPid: loginPID, Start: 25, Argv0: "claude", Comm: "claude"}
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

// noLimitLines is the lines dispatch printed for a chat it can't place.
func noLimitLines(stderr string) []string {
	var out []string
	for _, l := range strings.Split(stderr, "\n") {
		if strings.HasPrefix(l, "niwa dispatch: no limit was applied") {
			out = append(out, l)
		}
	}
	return out
}

// A background chat with no sign of a dispatch gets what it got before the
// cap, from the setting and from the flag, and one line says no limit applied.
func TestDispatchModeCap_UnplacedChatIsNotCapped(t *testing.T) {
	for name, setup := range map[string]func(w *chatWorld){
		"a background session": func(w *chatWorld) { w.background(w.root) },
		"a resumed one, which has its own job directory set": func(w *chatWorld) {
			w.background(w.root)
			for _, pid := range []int{chatPID, ptyHostPID} {
				w.change(pid, func(p *callerplace.ProcInfo) { p.EnvNames = append(p.EnvNames, "CLAUDE_JOB_DIR") })
			}
		},
		"one whose daemon an agent session happened to start": func(w *chatWorld) {
			w.background(w.root)
			w.change(daemonPID, func(p *callerplace.ProcInfo) { p.EnvNames = append(p.EnvNames, "CLAUDECODE") })
		},
		"one beside another session's dispatch": func(w *chatWorld) {
			w.background(w.root)
			checkMapping(w.t, w.root, callerSessionID, w.dispatched(w.root), workspace.MappingOriginDispatch, parentDispatchID)
		},
		"an interactive chat under a background session": func(w *chatWorld) {
			w.under("bg", w.root)
		},
	} {
		for _, flag := range []string{"", "acceptEdits"} {
			t.Run(name+"/"+flag, func(t *testing.T) {
				w := newChatWorld(t)
				setup(w)
				want := "bypassPermissions"
				if flag != "" {
					dispatchPermissionMode, want = flag, flag
				}
				mode, stderr := w.dispatch()
				if mode != want || len(capLines(stderr)) != 0 {
					t.Errorf("the worker launched in %q, want %q as before the cap\n%s", mode, want, stderr)
				}
				lines := noLimitLines(stderr)
				if len(lines) != 1 {
					t.Fatalf("%d lines say no limit applied, want one\n%s", len(lines), stderr)
				}
				requireAll(t, lines[0], "background session", "nothing records which session started it")
			})
		}
	}
}

// A dispatched session, recorded in auto, can't pass for an unplaced chat:
// not by clearing or changing its variables, not from another folder, and not
// with a new session id. What names it is its own process's session record.
func TestDispatchModeCap_DispatchedSessionCantLoseItsLimit(t *testing.T) {
	vars := map[string]func(t *testing.T){
		"variables kept":                   func(t *testing.T) {},
		"session variable cleared":         func(t *testing.T) { t.Setenv("CLAUDE_CODE_SESSION_ID", "") },
		"session variable changed":         func(t *testing.T) { t.Setenv("CLAUDE_CODE_SESSION_ID", outerSession) },
		"markers cleared, session kept":    func(t *testing.T) { t.Setenv("CLAUDECODE", ""); t.Setenv("CLAUDE_CODE_ENTRYPOINT", "") },
		"every variable cleared":           plainTerminalEnv,
		"another session's caller key set": func(t *testing.T) { t.Setenv(config.CallerKeyEnv, strings.Repeat("a", 64)) },
	}
	folders := map[string]func(w *chatWorld) string{
		"the workspace root":   func(w *chatWorld) string { return w.root },
		"another instance":     func(w *chatWorld) string { return installedInstance(w.t, w.root, "test-ws-mine", "") },
		"outside its instance": func(w *chatWorld) string { return filepath.Join(w.root, ".niwa") },
	}
	sessions := map[string]string{"same id": chatSession, "new id": chatJob + "-1111-4111-8111-e1e1e1e1e1e1"}
	for vname, clear := range vars {
		for fname, folder := range folders {
			for sname, mapped := range sessions {
				t.Run(vname+"/"+fname+"/"+sname, func(t *testing.T) {
					w := newChatWorld(t)
					inst := w.dispatched(w.root)
					checkMapping(t, w.root, mapped, inst, workspace.MappingOriginDispatch, parentDispatchID)
					// Its recorded folder has moved out of the instance too, so
					// only the mapping and the launch record tie it to one.
					w.background(w.root)
					agentAncestor(t)
					clear(t)
					chdir(t, folder(w))
					mode, stderr := w.dispatch()
					if mode != "auto" && mode != "default" && mode != "plan" {
						t.Errorf("the worker launched in %q\n%s", mode, stderr)
					}
					if len(noLimitLines(stderr)) != 0 || len(capLines(stderr)) == 0 {
						t.Errorf("want the limit named, not lifted\n%s", stderr)
					}
				})
			}
		}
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
		{"a dispatched background session is above it", func(w *chatWorld) {
			w.under("bg", w.dispatched(w.root))
		}, "it runs in an instance niwa dispatch made"},
		{"it is a background session running in a dispatched instance", func(w *chatWorld) {
			w.background(w.dispatched(w.root))
		}, "it runs in an instance niwa dispatch made"},
		{"it is a background session started with an agent session's variables", func(w *chatWorld) {
			w.background(w.root)
			w.change(chatPID, func(p *callerplace.ProcInfo) { p.EnvNames = append(p.EnvNames, "CLAUDE_CODE_SESSION_ID") })
		}, "it was started from inside another agent session"},
		{"a dispatched session is above a background session's host", func(w *chatWorld) {
			w.background(w.root)
			w.change(daemonPID, func(p *callerplace.ProcInfo) { p.PPid = outerChatPID })
			w.tree[outerChatPID] = callerplace.ProcInfo{PPid: loginPID, Start: 20, Argv0: "claude", Comm: "claude"}
			w.record(outerChatPID, outerSession, "interactive", w.dispatched(w.root), "")
		}, "it runs in an instance niwa dispatch made"},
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

		{"its record is of a kind that isn't a chat", func(w *chatWorld) {
			w.record(chatPID, chatSession, "print", w.root, chatJob)
		}, "doesn't record as a chat"},
		{"it is a background session with no job id", func(w *chatWorld) {
			w.record(chatPID, chatSession, "bg", w.root, "")
		}, "doesn't record as a chat"},

		// A store that can't be read may name it.
		{"a launch record can't be read", func(w *chatWorld) {
			recordLaunchMode(w.t, w.root, otherDispatchID, "auto")
			if err := os.WriteFile(filepath.Join(workspace.LaunchDir(w.root), otherDispatchID+".json"), []byte("{"), 0o600); err != nil {
				w.t.Fatal(err)
			}
		}, filepath.Join(workspace.LaunchDirName, otherDispatchID+".json") + " can't be read"},
		{"a session mapping in another workspace can't be read", func(w *chatWorld) {
			dir := filepath.Join(w.secondWorkspace(), ".niwa", "sessions")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				w.t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, outerSession+".json"), []byte("{"), 0o600); err != nil {
				w.t.Fatal(err)
			}
		}, filepath.Join(".niwa", "sessions", outerSession+".json") + " can't be read"},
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

// default is what a caller with no terminal is held to, so asking for it by
// name is no refusal.
func TestDispatchModeCap_NoTerminalMayAskForDefault(t *testing.T) {
	resetParentFrom(t)
	_, f := authorityWorkspace(t, r8aExample, hostModeTOML("bypassPermissions"))
	plainTerminalEnv(t)
	noTerminal(t)
	dispatchPermissionMode = "default"
	var pass []string
	captureLaunchPassthrough(f, &pass)
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("--permission-mode default was refused: %v\n%s", err, stderr)
	}
	if mode := argvMode(t, pass); mode != "default" || len(capLines(stderr)) != 0 {
		t.Errorf("the worker launched in %q\n%s", mode, stderr)
	}
}

// A background chat opened at the workspace root is given an instance by the
// SessionStart hook, whose mapping names no origin. It isn't a dispatch, so
// the chat is unplaced from that instance and from the root, and having no
// terminal doesn't make it a scheduled job.
func TestDispatchModeCap_HookProvisionedChatIsUnplaced(t *testing.T) {
	for _, from := range []string{"its instance", "the root"} {
		for _, terminal := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/terminal %v", from, terminal), func(t *testing.T) {
				w := newChatWorld(t)
				inst := installedInstance(t, w.root, "test-ws-"+chatJob, "")
				if err := workspace.WriteSessionMapping(w.root, workspace.SessionMapping{
					SessionID: chatSession, InstanceName: filepath.Base(inst), InstancePath: inst, Created: time.Now(),
				}); err != nil {
					t.Fatal(err)
				}
				w.background(w.root)
				if from == "its instance" {
					w.background(inst)
					chdir(t, inst)
				}
				if !terminal {
					noTerminal(t)
				}
				mode, stderr := w.dispatch()
				if mode != "bypassPermissions" || len(capLines(stderr)) != 0 || len(noLimitLines(stderr)) != 1 {
					t.Errorf("the worker launched in %q, want the setting's mode and one line\n%s", mode, stderr)
				}
			})
		}
	}
}

// codex makes the calling chat a Codex one whose process runs in cwd and
// started with the variables in env.
func (w *chatWorld) codex(cwd string, env ...string) {
	w.t.Helper()
	plainTerminalEnv(w.t)
	w.t.Setenv(codexThreadEnv, chatSession)
	agentAncestor(w.t)
	if err := os.Remove(filepath.Join(w.records, fmt.Sprintf("%d.json", chatPID))); err != nil {
		w.t.Fatal(err)
	}
	w.change(chatShellPID, func(p *callerplace.ProcInfo) { p.EnvNames = []string{"HOME"} })
	w.change(chatPID, func(p *callerplace.ProcInfo) {
		p.Argv0, p.Comm, p.EnvNames = "codex", "codex", append([]string{"HOME"}, env...)
	})
	prev := modeCapCwd
	modeCapCwd = func(_ string, pid int) (string, error) {
		if pid != chatPID {
			return "", errors.New("no such process")
		}
		return cwd, nil
	}
	w.t.Cleanup(func() { modeCapCwd = prev })
}

// A Codex chat with no sign of a dispatch starts Claude and Codex workers as
// it did before the cap, and one line says no limit applied.
func TestDispatchModeCap_CodexChatIsUnplaced(t *testing.T) {
	t.Run("a Claude worker", func(t *testing.T) {
		w := newChatWorld(t)
		w.codex(w.root)
		mode, stderr := w.dispatch()
		lines := noLimitLines(stderr)
		if mode != "bypassPermissions" || len(capLines(stderr)) != 0 || len(lines) != 1 {
			t.Fatalf("the worker launched in %q\n%s", mode, stderr)
		}
		requireAll(t, lines[0], "Codex session", "nothing records who started it")
	})
	t.Run("a Codex worker", func(t *testing.T) {
		w := newChatWorld(t)
		w.codex(w.root)
		dispatchHarness = "codex"
		_, stderr, err := runDispatchCmd(t, "do a thing")
		if err != nil || w.fakes.launchCalled != 1 || len(noLimitLines(stderr)) != 1 {
			t.Fatalf("launched %d, err %v\n%s", w.fakes.launchCalled, err, stderr)
		}
	})
}

// A dispatched Codex session's own process started with a caller key and runs
// in its instance. Clearing the key for a command, or dispatching from
// another folder, changes neither, and anything niwa can't read is no proof.
func TestDispatchModeCap_DispatchedCodexSessionIsDefault(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(w *chatWorld)
		why   string
	}{
		"it cleared its key and moved to the root": {func(w *chatWorld) {
			w.codex(w.root, config.CallerKeyEnv)
		}, startedInside},
		"its key is gone and its process is in its instance": {func(w *chatWorld) {
			w.codex(w.dispatched(w.root))
		}, "it runs in an instance niwa dispatch made"},
		"it was resumed elsewhere with no key": {func(w *chatWorld) {
			checkMapping(w.t, w.root, chatSession, w.dispatched(w.root), workspace.MappingOriginDispatch, parentDispatchID)
			w.codex(w.root)
		}, "a niwa session mapping names it"},
		"it cleared its thread variable": {func(w *chatWorld) {
			w.codex(w.root)
			w.t.Setenv(codexThreadEnv, "")
		}, missingVariables},
		"a process above it started with a caller key": {func(w *chatWorld) {
			w.codex(w.root)
			w.change(terminalPID, func(p *callerplace.ProcInfo) { p.EnvNames = append(p.EnvNames, config.CallerKeyEnv) })
		}, startedInside},
		"a Claude session is above it": {func(w *chatWorld) {
			w.under("interactive", w.root)
			w.codex(w.root)
		}, otherAgentAbove},
		"a process above it can't be read": {func(w *chatWorld) {
			w.codex(w.root)
			delete(w.tree, terminalPID)
		}, unreadAncestor},
		"its variables are withheld": {func(w *chatWorld) {
			w.codex(w.root)
			w.change(chatPID, func(p *callerplace.ProcInfo) { p.EnvNames, p.Withheld = nil, true })
		}, "can't read the variables"},
		"its folder can't be read": {func(w *chatWorld) {
			w.codex("")
		}, "can't read the folder"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newChatWorld(t)
			tc.setup(w)
			mode, stderr := w.dispatch()
			if mode != "default" || len(capLines(stderr)) != 1 || len(noLimitLines(stderr)) != 0 {
				t.Fatalf("the worker launched in %q, want default and one line\n%s", mode, stderr)
			}
			requireAll(t, capLines(stderr)[0], tc.why, "counts as default")
		})
	}
}

// The folder read is the real one on every platform: macOS takes it from lsof,
// which it must find whatever the caller's PATH holds.
func TestModeCapCwd_ReadsARunningProcess(t *testing.T) {
	want, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	chdir(t, want)
	t.Setenv("PATH", t.TempDir())
	if got, err := modeCapCwd(root, os.Getpid()); err != nil || got != want {
		t.Errorf("read %q, %v, want %q", got, err, want)
	}
}

// The account's config names the workspaces whose records could name the
// caller. With it unreadable, niwa hasn't looked everywhere.
func TestDispatchModeCap_UnreadableAccountConfigIsDefault(t *testing.T) {
	for name, setup := range map[string]func(w *chatWorld){
		"a Claude chat": func(w *chatWorld) {},
		"a Codex chat":  func(w *chatWorld) { w.codex(w.root) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newChatWorld(t)
			setup(w)
			w.secondWorkspace()
			path := filepath.Join(w.home, ".config", "niwa", "config.toml")
			if err := os.WriteFile(path, []byte("[registry"), 0o600); err != nil {
				t.Fatal(err)
			}
			mode, stderr := w.dispatch()
			if mode != "default" || len(capLines(stderr)) != 1 {
				t.Fatalf("the worker launched in %q, want default and one line\n%s", mode, stderr)
			}
			requireAll(t, capLines(stderr)[0], "can't read "+path)
		})
	}
}

// With no mode from any source, a caller nothing ties to a dispatch still has
// none passed, so its worker takes the default mode the person's own Claude
// Code settings name. Only a caller held to a mode has default spelled out.
func TestDispatchModeCap_NoModeStaysUnsetWithoutADispatcher(t *testing.T) {
	t.Run("a person at a terminal", func(t *testing.T) {
		resetParentFrom(t)
		_, f := authorityWorkspace(t, r8aExample, "")
		plainTerminalEnv(t)
		var pass []string
		captureLaunchPassthrough(f, &pass)
		_, stderr, err := runDispatchCmd(t, "do a thing")
		if err != nil {
			t.Fatalf("%v\n%s", err, stderr)
		}
		if mode := argvMode(t, pass); mode != "" || len(capLines(stderr)) != 0 || len(noLimitLines(stderr)) != 0 {
			t.Errorf("the worker launched in %q, want no mode passed and no line\n%s", mode, stderr)
		}
	})
	for name, tc := range map[string]struct {
		setup   func(w *chatWorld)
		mode    string
		noLimit int
	}{
		"an interactive chat a person opened": {func(w *chatWorld) {}, "", 0},
		"a background chat":                   {func(w *chatWorld) { w.background(w.root) }, "", 1},
		"a Codex chat":                        {func(w *chatWorld) { w.codex(w.root) }, "", 1},
		"a chat in a dispatched instance":     {func(w *chatWorld) { w.record(chatPID, chatSession, "interactive", w.dispatched(w.root), "") }, "default", 0},
		"a caller with no terminal": {func(w *chatWorld) {
			plainTerminalEnv(w.t)
			noTerminal(w.t)
		}, "default", 0},
	} {
		t.Run(name, func(t *testing.T) {
			w := newChatWorld(t)
			setHostConfig(t, "")
			tc.setup(w)
			mode, stderr := w.dispatch()
			if mode != tc.mode || len(capLines(stderr)) != 0 || len(noLimitLines(stderr)) != tc.noLimit {
				t.Errorf("the worker launched in %q, want %q and %d lines\n%s", mode, tc.mode, tc.noLimit, stderr)
			}
		})
	}
}

// The gate reads the mode check reports. A session launched in auto or
// dontAsk now has it on record, so an ask it would have left to a person who
// later switched the session to a prompting mode is a deny, as it already was
// for a session launched in bypassPermissions.
func TestLaunchPermission_AutoAndDontAskReachTheGate(t *testing.T) {
	root, _ := authorityWorkspace(t, r8aExample, "")
	for _, mode := range []string{"auto", "dontAsk"} {
		recordLaunchMode(t, root, parentDispatchID, mode)
		if got := authcheck.LaunchPermission(root, parentDispatchID); !got.Found || got.Mode != mode {
			t.Errorf("%s reads as %+v", mode, got)
		}
	}
	recordLaunchMode(t, root, parentDispatchID, "yolo")
	if got := authcheck.LaunchPermission(root, parentDispatchID); got != (authority.LaunchPermission{DispatchedAt: got.DispatchedAt}) {
		t.Errorf("an unknown mode reads as %+v", got)
	}
}

// The deny itself: a release this session doesn't hold asks a person while
// the launch record holds a prompting mode, and is denied once it holds auto
// or dontAsk, even though the session now runs in default.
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
