package niwa_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
)

// programs are what the launch tests run: niwa, the stand-in for Claude Code
// and the outside program, each built once.
type programs struct{ niwa, agent, outside string }

var builtPrograms = sync.OnceValues(func() (programs, error) {
	dir := filepath.Join(shared, "programs")
	p := programs{filepath.Join(dir, "niwa"), filepath.Join(dir, "agent"), filepath.Join(dir, "consumer")}
	for _, args := range [][]string{
		{"build", "-o", p.niwa, "-tags", "niwa_functional", "./cmd/niwa"},
		{"build", "-o", p.agent, "./test/standin/agent"},
	} {
		if out, err := exec.Command("go", args...).CombinedOutput(); err != nil {
			return p, fmt.Errorf("go %s: %w\n%s", strings.Join(args, " "), err, out)
		}
	}
	return p, nil
})

func launchPrograms(t *testing.T) programs {
	t.Helper()
	p, err := builtPrograms()
	must(t, err)
	return p
}

// outsideProgram builds the outside program too.
func outsideProgram(t *testing.T) programs {
	t.Helper()
	p := launchPrograms(t)
	if _, err := os.Stat(p.outside); err != nil {
		_, err := prepared(t).Go(t.Context(), nil, "build", "-o", p.outside, ".")
		must(t, err)
	}
	return p
}

const (
	heldSession = "99999999-9999-4999-8999-999999999999"
	theShell    = "/opt/shells/theirs"
)

// launchReply is what the outside program prints about a session it started.
type launchReply struct {
	Instance struct {
		Path, Name                         string
		PermissionMode, PermissionModeFrom string
		Warnings                           []string
		StepFailures                       []any
	}
	Registration struct{ DispatchID, SessionID, InstancePath string }
	Launch       struct {
		Dir, Program, Settings, PermissionMode, Model string
		PermissionModeFrom                            string
		Args, PluginDirs, Warnings                    []string
		DispatchID, StartID                           string
	}
	Output string
}

// request is what the outside program reads on its standard input.
func (w *launchFixture) request(t *testing.T, request map[string]any) []byte {
	t.Helper()
	in, err := json.Marshal(map[string]any{
		"Workspace": w.root, "Niwa": w.niwa, "Shell": theShell, "SessionID": heldSession, "Task": w.task,
		"LeaveOut": []string{"OTEL_RESOURCE_ATTRIBUTES", "ONLY_THE_PROGRAMS"},
		"Request":  request,
		"Holder":   example,
	})
	must(t, err)
	return in
}

// detachedRun is an outside program that isn't below this process, and so not
// below an agent that runs the tests.
type detachedRun struct {
	cmd            *exec.Cmd
	stdout, stderr bytes.Buffer
	status         string
}

// detached starts the outside program, in the mode its flag names, as a shell's
// child whose own parent has ended. The shell waits for that, so the program
// never sees its first parent, and the variables a shell sets are left out.
func (w *launchFixture) detached(t *testing.T, program, mode string, in []byte) *detachedRun {
	t.Helper()
	const child = `while [ "$(ps -o ppid= -p $$ | tr -d ' ')" = "$1" ]; do sleep 0.02; done
env -u PWD -u OLDPWD -u SHLVL -u _ "$2" "$4" <&3 3<&-
echo $? > "$3"`
	r := &detachedRun{status: filepath.Join(t.TempDir(), "status")}
	r.cmd = exec.Command("/bin/sh", "-c", `exec 3<&0; /bin/sh -c "$1" child $$ "$2" "$3" "$4" &`, "parent", child, program, r.status, mode)
	r.cmd.Dir, r.cmd.Env, r.cmd.Stdin = w.base, w.env, bytes.NewReader(in)
	r.cmd.Stdout, r.cmd.Stderr = &r.stdout, &r.stderr
	r.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	must(t, r.cmd.Start())
	t.Cleanup(r.kill)
	return r
}

// kill ends the program and everything it started.
func (r *detachedRun) kill() {
	_ = syscall.Kill(-r.cmd.Process.Pid, syscall.SIGKILL)
	_ = r.cmd.Wait()
}

// wait is what the program printed and its exit status.
func (r *detachedRun) wait(t *testing.T) result {
	t.Helper()
	// The program holds the pipes open until it ends.
	must(t, r.cmd.Wait())
	exit, err := strconv.Atoi(strings.TrimSpace(string(contents(t, r.status))))
	must(t, err)
	return result{stdout: r.stdout.String(), stderr: r.stderr.String(), exit: exit}
}

// startOutside has the outside program start a session, or start one again, and
// returns what it said, the stand-in's one recorded start of the session and the
// first message that reached it. The other starts are niwa's question for the
// version and the installs of the workspace's plugins.
func (w *launchFixture) startOutside(t *testing.T, program, mode string, in []byte) (launchReply, agentStart, string) {
	t.Helper()
	w.newStarts(t)
	out := w.detached(t, program, mode, in).wait(t)
	if out.exit != 0 || out.stderr != "" {
		t.Fatalf("the outside program exits %d:\n%s", out.exit, out.stderr)
	}
	var reply launchReply
	dec := json.NewDecoder(strings.NewReader(out.stdout))
	if err := dec.Decode(&reply); err != nil || dec.More() {
		t.Fatalf("the outside program's standard output isn't its one document: %v", err)
	}
	var sessions []agentStart
	for _, s := range w.newStarts(t) {
		switch {
		case slices.Equal(s.Args, []string{"--version"}):
		case s.Args[0] == "plugin" && !w.kind.asks:
			// A create installs the workspace's plugins, except where the
			// workspace leaves the person's configuration alone.
		default:
			sessions = append(sessions, s)
		}
	}
	if len(sessions) != 1 {
		t.Fatalf("the stand-in recorded %d starts beside the version question, want one: %+v", len(sessions), sessions)
	}
	return reply, sessions[0], string(contents(t, filepath.Join(w.bin, "first-message")))
}

// dispatched has niwa dispatch start a session for the same task, and returns
// its start.
func (w *launchFixture) dispatched(t *testing.T, args ...string) agentStart {
	t.Helper()
	w.newStarts(t)
	w.quiet(t, append(append([]string{"dispatch", "--detach"}, args...), "--", w.task)...)
	for _, s := range w.newStarts(t) {
		if len(s.Args) > 0 && s.Args[0] == "--bg" {
			return s
		}
	}
	t.Fatal("niwa dispatch started no session")
	return agentStart{}
}

// startFacts is what a start hands the agent: each argument, setting and
// variable by where it is and its name. A variable of the settings document is
// one the session gets, as the process's own are.
func startFacts(t *testing.T, w *launchFixture, s agentStart, message string) map[string]string {
	t.Helper()
	facts := map[string]string{}
	put := func(where, name, value string) { facts[where+" "+name] = value }
	for _, kv := range s.Env {
		name, value, _ := strings.Cut(kv, "=")
		put("env", name, value)
	}
	document := ""
	for i := 0; i < len(s.Args); i++ {
		flag, value := s.Args[i], ""
		if flag == "--" {
			put("arg", "prompt", s.Args[i+1])
			break
		}
		if i+1 < len(s.Args) && !strings.HasPrefix(s.Args[i+1], "--") {
			i++
			value = s.Args[i]
		}
		if flag == "--settings" {
			document = value
		}
		facts["arg "+flag] += value + "\n"
	}
	if message != "" {
		put("arg", "prompt", message)
	}
	if !strings.HasPrefix(document, "{") {
		document = string(contents(t, document))
	}
	var settings map[string]json.RawMessage
	must(t, json.Unmarshal([]byte(document), &settings))
	for name, raw := range settings {
		switch name {
		case "env", "hooks":
			var inner map[string]any
			must(t, json.Unmarshal(raw, &inner))
			for k, v := range inner {
				if name == "env" {
					put("env", k, fmt.Sprint(v))
					continue
				}
				text, err := json.Marshal(v)
				must(t, err)
				put("settings", "hooks."+k, string(text))
			}
		default:
			put("settings", name, string(raw))
		}
	}
	for name, value := range facts {
		value = instanceName.ReplaceAllString(value, "<instance>")
		facts[name] = nameSuffix.ReplaceAllString(value, "$1-<random>")
	}
	return facts
}

// TestComposedLaunchFirstStart has a program in a module of its own prepare an
// instance, register its session, compose the launch and start the stand-in
// from it, and compares what the stand-in got with what niwa dispatch gives it
// for the same request.
func TestComposedLaunchFirstStart(t *testing.T) {
	built := outsideProgram(t)
	differs := map[string]bool{}
	for _, d := range launchDifferences {
		differs[d.where+" "+d.name] = true
	}
	machine := "dispatch_model = \"opus\"\ndispatch_permission_mode = \"acceptEdits\"\nremote_control_on_dispatch = true\nkeep_alive_on_dispatch = true\n"
	for _, c := range []struct {
		kind       recordedKind
		flags      []string
		request    map[string]any
		mode, from string
		model      string
	}{
		{recordedKind{name: "the workspace skips permissions"}, nil, map[string]any{}, "bypassPermissions", "workspace", ""},
		{recordedKind{name: "the workspace asks", asks: true}, nil, map[string]any{}, "", "", ""},
		{recordedKind{name: "the machine's settings", machine: machine}, nil, map[string]any{}, "acceptEdits", "machine", "opus"},
		{recordedKind{name: "the machine's settings where the workspace asks", asks: true, machine: machine}, nil, map[string]any{}, "acceptEdits", "machine", "opus"},
		{recordedKind{name: "the request over the machine", machine: machine},
			[]string{"--model", "sonnet", "--permission-mode", "plan", "--name", "Recorded Task"},
			map[string]any{"Model": "sonnet", "PermissionMode": "plan", "Name": "Recorded Task"}, "plan", "request", "sonnet"},
		{recordedKind{name: "the request over the workspace"},
			[]string{"--model", "fast", "--permission-mode", "default"},
			map[string]any{"Model": "fast", "PermissionMode": "default"}, "default", "request", "haiku"},
	} {
		t.Run(c.kind.name, func(t *testing.T) {
			w := newLaunchFixture(t, built.niwa, built.agent, c.kind)
			want := startFacts(t, w, w.dispatched(t, c.flags...), "")
			w.env = append(w.env, "ONLY_THE_PROGRAMS=planted-in-the-program")
			reply, start, message := w.startOutside(t, built.outside, "-launch", w.request(t, c.request))
			got := startFacts(t, w, start, message)

			for _, name := range slices.Sorted(maps.Keys(want)) {
				if name == "arg prompt" {
					// What niwa puts in front of the task is on the list.
					if !strings.HasSuffix(want[name], w.task) {
						t.Errorf("the dispatch's prompt doesn't end in the task: %q", want[name])
					}
					continue
				}
				if value, ok := got[name]; !differs[name] && (!ok || value != want[name]) {
					t.Errorf("%s: a dispatch gives %q, and the composed launch %q (there: %v)", name, want[name], value, ok)
				}
			}
			for _, name := range slices.Sorted(maps.Keys(got)) {
				if _, ok := want[name]; !ok && !differs[name] {
					t.Errorf("%s: only the composed launch gives it, %q", name, got[name])
				}
			}
			if message != w.task {
				t.Errorf("the first message is %q, want the task %q", message, w.task)
			}
			if reply.Launch.PermissionMode != c.mode || strings.TrimSpace(got["arg --permission-mode"]) != c.mode {
				t.Errorf("the mode is %q and the argument %q, want %q", reply.Launch.PermissionMode, got["arg --permission-mode"], c.mode)
			}
			if i, l := reply.Instance, reply.Launch; i.PermissionMode != c.mode || i.PermissionModeFrom != c.from || l.PermissionModeFrom != c.from {
				t.Errorf("the instance has the mode %q from %q, and the launch's is from %q; want %q from %q", i.PermissionMode, i.PermissionModeFrom, l.PermissionModeFrom, c.mode, c.from)
			}
			if reply.Launch.Model != c.model || strings.TrimSpace(got["arg --model"]) != c.model {
				t.Errorf("the model is %q and the argument %q, want %q", reply.Launch.Model, got["arg --model"], c.model)
			}
			w.checkStart(t, built, reply, start)
		})
	}
}

// checkStart checks a start on its own: what it holds, what the records say of
// it, and that niwa lists it and keeps its instance.
func (w *launchFixture) checkStart(t *testing.T, built programs, reply launchReply, start agentStart) {
	t.Helper()
	env := map[string]string{}
	for _, kv := range start.Env {
		name, value, _ := strings.Cut(kv, "=")
		if _, twice := env[name]; twice {
			t.Errorf("the variable %s is there twice", name)
		}
		env[name] = value
	}
	id := reply.Registration.DispatchID
	for name, value := range map[string]string{
		"SHELL": theShell, "PASSED_THROUGH": "passed", "NOT_MENTIONED": "kept",
		"NIWA_REAP_KEY": id, "NIWA_DISPATCH_ID": id, "NIWA_DISPATCH_MODE": "auto", "NIWA_START_ID": reply.Launch.StartID,
	} {
		if env[name] != value || value == "" {
			t.Errorf("the variable %s is %q, want %q", name, env[name], value)
		}
	}
	for _, name := range []string{"TAKEN_AWAY", "ONLY_THE_PROGRAMS", "NIWA_DISPATCH_PROFILE", "CLAUDE_CODE_AUTO_COMPACT_WINDOW", "KOTO_WAKE_WATCHER"} {
		if value, ok := env[name]; ok {
			t.Errorf("the variable %s is there, %q", name, value)
		}
	}
	if start.Dir != reply.Instance.Path || reply.Launch.Dir != start.Dir || filepath.Dir(start.Dir) != w.root || !removalpass.IsDispatchInstanceName(reply.Instance.Name) {
		t.Errorf("the session runs in %s, and the instance is %s named %s", start.Dir, reply.Instance.Path, reply.Instance.Name)
	}
	for _, a := range start.Args {
		if strings.Contains(a, env["NIWA_CALLER_KEY"]) || strings.Contains(a, "first line") {
			t.Errorf("an argument holds the caller key or the task: %q", a)
		}
	}

	info, err := os.Stat(reply.Launch.Settings)
	must(t, err)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("the settings file's mode is %v", info.Mode())
	}
	var settings struct {
		Enabled  []string `json:"enabledMcpjsonServers"`
		Disabled []string `json:"disabledMcpjsonServers"`
	}
	must(t, json.Unmarshal(contents(t, reply.Launch.Settings), &settings))
	if !slices.Equal(settings.Enabled, []string{"first", "second"}) || settings.Disabled != nil {
		t.Errorf("the settings enable the tool servers %q and disable %q", settings.Enabled, settings.Disabled)
	}
	for path, f := range w.files(t) {
		if bytes.Contains(f.data, []byte("planted-in-the-program")) && path != "bin/runs.jsonl" {
			t.Errorf("%s holds a value only the program's own environment has", path)
		}
	}

	// The link is what every hook and NIWA_BIN name.
	link := filepath.Join(w.root, ".niwa-launch", "hook-niwa", reply.Instance.Name, "niwa")
	if to, err := os.Readlink(link); err != nil || to != w.niwa {
		t.Errorf("the instance's link leads to %q, %v; want %s", to, err, w.niwa)
	}
	if text := string(contents(t, reply.Launch.Settings)); !strings.Contains(text, link) || strings.Contains(text, w.niwa) || !strings.Contains(text, "command -v niwa") {
		t.Errorf("the settings file's hook doesn't look on the PATH first and then run the link:\n%s", text)
	}
	if text := string(contents(t, filepath.Join(start.Dir, ".claude", "settings.json"))); !strings.Contains(text, `"NIWA_BIN": "`+link+`"`) || strings.Contains(text, w.niwa) {
		t.Errorf("the instance's settings name another niwa than the link:\n%s", text)
	}

	var holder struct {
		Program    string `json:"program"`
		CopyID     string `json:"copy_id"`
		SessionID  string `json:"session_id"`
		DispatchID string `json:"dispatch_id"`
	}
	must(t, json.Unmarshal(contents(t, filepath.Join(w.root, ".niwa-launch", "holders", heldSession+".json")), &holder))
	if holder.Program != "example-host" || holder.CopyID != "copy-1" || holder.SessionID != heldSession || holder.DispatchID != id {
		t.Errorf("the holder record is %+v", holder)
	}

	listed := run(t, w.base, w.env, built.outside)
	var found *sessionlist.Row
	for _, r := range read(t, listed.stdout).Sessions {
		if r.Session.SessionID == heldSession {
			found = &r
		}
	}
	if found == nil || found.Session.DispatchID != id || found.Session.InstancePath != start.Dir {
		t.Errorf("the library's listing has the session as %+v", found)
	}

	w.pass(t, 25*time.Hour)
	if _, err := os.Stat(start.Dir); err != nil {
		t.Errorf("a pass a day later took the held instance: %v", err)
	}
}
