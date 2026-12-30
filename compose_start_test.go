package niwa_test

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/tsukumogami/niwa"
	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// launchDifferences is everything in which a composed launch may differ from
// what niwa dispatch does for the same request: what the session's process gets
// and what niwa records of it. The guide tells a program's author the same.
var launchDifferences = func() []launchDifference {
	const (
		settings  = `(arg --settings|launch record\.settings):`
		files     = `(` + settings + `|launch record)\.env\.`
		both      = `(env |` + files + `)`
		attribute = launchplan.ResourceAttributes + " "
		authority = `authority (record|copy)\.`
	)
	return []launchDifference{
		{`arg --bg`, "the program holds the session itself"},
		{`arg --session-id`, "the program chooses the id, and a dispatch reads it back after the start"},
		{`prompt.*`, "a dispatch puts text of niwa's in front of the task"},
		{`env SHELL`, "the shell the program names"},
		{`env CLAUDE_CODE_SHELL`, "the shell the program names, when the person's variables have one"},
		{`env CLAUDE_CODE_SIMPLE`, "it turns niwa's hooks off"},
		{`env CLAUDE_CODE_SAFE_MODE`, "it turns niwa's hooks off"},
		{`env NIWA_START_ID`, "a dispatch names no start"},
		{both + `KOTO_WAKE_WATCHER(_ON)?`, "niwa can't wake a session a program holds"},
		{files + `PASSED_THROUGH`, "no file holds a value of the caller's variables"},
		{both + attribute + `niwa\.host\.name`, "the program's name"},
		{both + attribute + `niwa\.authority\.level`, "the strictest level, whatever the machine and the workspace say"},
		{both + attribute + `shell`, "the caller's attributes give way to the ones in the person's settings"},
		{files + attribute + `.*`, "with the caller's attributes only, they and niwa's are in the variables alone"},
		{both + `(NIWA_DISPATCH_PROFILE|CLAUDE_CODE_AUTO_COMPACT_WINDOW)`, "no profile applies"},
		{settings + `\.disableBundledSkills`, "no profile applies"},
		{`launch record\.dispatch_profile`, "no profile applies"},
		{settings + `\.remoteControlAtStartup`, "the program is the way in"},
		{settings + `\.crossSessionInbound`, "a program's session can't accept other sessions' messages yet"},
		{settings + `\.hooks\.SessionStart\[0\]\.hooks\[0\]\.command`, "it runs the instance's link, which another niwa can take over"},
		{settings + `\.hooks\.SessionStart\[0\]\.matcher`, "it runs at a first start too, where it leaves the mark ConfirmHooks looks for"},
		{`launch record\.attribution\..*`, "nobody's dispatch"},
		{`lineage entry\.principal\..*`, "a program is no principal"},
		{authority + `(level|level_ceiling|grant_ceiling.*|dispatch)`, "the strictest level, no grant and no dispatch"},
		{authority + `(dispatch_source|mcp_servers_source|principal\..*|parent_session_source|root_share\..*)`, "nobody's share"},
	}
}()

type launchDifference struct {
	facts string // a pattern of whole names
	why   string
}

// startFacts is what a start gives the session's process and what the records
// say of it, each as a name and a value. Ids, folders and other values that
// differ from one run to the next have placeholders.
func (w *launchFixture) startFacts(t *testing.T, s agentStart, session, dispatchID, instance, message string) map[string]string {
	t.Helper()
	var lines []string
	add := func(name string, value any) { lines = append(lines, flatten(name, value)...) }
	document := func(name, path string) {
		var v any
		must(t, json.Unmarshal(contents(t, path), &v))
		add(name, v)
	}
	add("dir", s.Dir)
	for i := 0; i < len(s.Args); i++ {
		flag := s.Args[i]
		if flag == "--" {
			message = s.Args[i+1]
			break
		}
		if i+1 == len(s.Args) || strings.HasPrefix(s.Args[i+1], "--") {
			add("arg "+flag, true)
			continue
		}
		i++
		if flag == "--settings" && !strings.HasPrefix(s.Args[i], "{") {
			document("arg --settings:", s.Args[i])
			continue
		}
		add("arg "+flag, s.Args[i])
	}
	add("prompt", message)
	for _, kv := range s.Env {
		name, value, _ := strings.Cut(kv, "=")
		add("env "+name, value)
	}
	record, err := workspace.LaunchRecordPath(w.root, dispatchID)
	must(t, err)
	document("launch record", record)
	document("lineage entry", filepath.Join(workspace.LineageDir(w.root), dispatchID+".json"))
	document("authority record", workspace.AuthorityRecordPath(instance))
	document("authority copy", workspace.AuthorityCopyPath(w.root, dispatchID))

	facts := map[string]string{}
	for i := range lines {
		lines[i] = strings.ReplaceAll(lines[i], session, "<session>")
	}
	for _, line := range w.placeholders(lines) {
		name, value, _ := strings.Cut(line, " = ")
		if !strings.HasSuffix(name, launchplan.ResourceAttributes) {
			facts[name] += value + "\n"
			continue
		}
		for _, attribute := range strings.Split(strings.Trim(value, `"`), ",") {
			key, v, _ := strings.Cut(attribute, "=")
			facts[name+" "+key] = v
		}
	}
	return facts
}

// runAlone runs a program that isn't below this process, and so not below an
// agent that runs the tests: as the child of a shell whose own parent has ended.
// The shell waits for that before it starts the program, and leaves out the
// variables a shell sets.
func runAlone(t *testing.T, dir string, env []string, program string, args ...string) result {
	t.Helper()
	const child = `status=$2; while [ "$(ps -o ppid= -p $$ | tr -d ' ')" = "$1" ]; do sleep 0.02; done; shift 2
env -u PWD -u OLDPWD -u SHLVL -u _ "$@"
echo $? > "$status"`
	status := filepath.Join(t.TempDir(), "status")
	cmd := exec.Command("/bin/sh", append([]string{"-c", `child=$1; shift; /bin/sh -c "$child" child $$ "$@" &`, "parent", child, status, program}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, env, &stdout, &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	must(t, cmd.Start())
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
	// The program holds the pipes open until it ends.
	must(t, cmd.Wait())
	exit, err := strconv.Atoi(strings.TrimSpace(string(contents(t, status))))
	must(t, err)
	return result{stdout: stdout.String(), stderr: stderr.String(), exit: exit}
}

// A program in a module of its own prepares an instance, registers its session,
// composes the launch and starts the stand-in for Claude Code from it. What the
// stand-in gets, and what niwa records, is what niwa dispatch gives it and
// records for the same request, apart from the differences on the list.
func TestAComposedLaunchIsADispatchs(t *testing.T) {
	built, agent := buildNiwa(t), buildStandIn(t)
	program, err := outside()
	must(t, err)
	kinds := map[string]recordedKind{}
	for _, k := range recordedKinds() {
		kinds[k.name] = k
	}
	used := make([]bool, len(launchDifferences))
	for _, c := range []struct {
		name    string
		kind    recordedKind
		flags   []string
		request map[string]any
		change  func(t *testing.T, w *launchFixture)
	}{
		{name: "the workspace skips permissions", kind: kinds["skips-plain"]},
		{name: "the machine's settings", kind: kinds["asks-machine"], change: func(t *testing.T, w *launchFixture) {
			w.env = append(w.env, "CLAUDE_CODE_SIMPLE=1", "CLAUDE_CODE_SAFE_MODE=1", "CLAUDE_CODE_SHELL=/bin/zsh")
		}},
		{name: "the request over the machine", kind: kinds["skips-machine"],
			flags:   []string{"--model", "fast", "--permission-mode", "plan", "--name", "Recorded Task"},
			request: map[string]any{"Model": "fast", "PermissionMode": "plan", "Name": "Recorded Task"}},
		{name: "the workspace's profile", kind: kinds["asks-profile"]},
		{name: "no attributes in the person's settings", kind: kinds["asks-plain"], change: func(t *testing.T, w *launchFixture) {
			must(t, os.Remove(filepath.Join(w.home, ".claude", "settings.json")))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newLaunchFixture(t, built, agent, c.kind)
			if c.change != nil {
				c.change(t, w)
			}
			w.quiet(t, slices.Concat([]string{"dispatch", "--detach"}, c.flags, []string{"--", w.task})...)
			var dispatched agentStart
			for _, s := range w.newStarts(t) {
				if s.Args[0] == "--bg" {
					dispatched = s
				}
			}
			var want map[string]string
			for session, name := range w.mappings(t) {
				m, err := workspace.ReadSessionMapping(w.root, session)
				must(t, err)
				want = w.startFacts(t, dispatched, session, m.DispatchID, filepath.Join(w.root, name), "")
			}

			request := map[string]any{"Task": w.task}
			maps.Copy(request, c.request)
			options, err := json.Marshal(map[string]any{"WorkspaceRoot": w.root, "NiwaPath": w.niwa, "Shell": "/opt/their/shell", "Request": request})
			must(t, err)
			w.write(t, "options.json", string(options), 0o600)
			// The caller key of a session above it counts as an agent's.
			env := slices.DeleteFunc(slices.Clone(w.env), func(kv string) bool { return strings.HasPrefix(kv, "NIWA_REAP_KEY=") })
			out := runAlone(t, w.base, env, program, "-prepare", filepath.Join(w.base, "options.json"), "-program", "a.program", "-copy", "copy-1", "-session", registeredSession, "-start")
			if out.exit != 0 || out.stderr != "" {
				t.Fatalf("the program exits %d:\n%s", out.exit, out.stderr)
			}
			var started struct {
				Registration niwa.Registration
				Launch       niwa.Launch
				Output       string
			}
			must(t, json.Unmarshal([]byte(out.stdout), &started))
			var composed []agentStart
			for _, s := range w.newStarts(t) {
				if slices.Contains(s.Args, "--session-id") {
					composed = append(composed, s)
				}
			}
			if len(composed) != 1 || started.Output != startsOver+"\nstarted "+registeredSession+"\n" {
				t.Fatalf("the program started %d sessions, and the session printed %q", len(composed), started.Output)
			}
			// The flags that choose how the program talks to the session are its own.
			talk := []string{"--print", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json"}
			own := len(composed[0].Args) - len(talk)
			if own < 0 || !slices.Equal(composed[0].Args[own:], talk) {
				t.Fatalf("the program's own arguments aren't last: %q", composed[0].Args)
			}
			composed[0].Args = composed[0].Args[:own]
			message := string(contents(t, filepath.Join(w.bin, "first-message")))
			if message != w.task {
				t.Errorf("the first message is %q", message)
			}
			got := w.startFacts(t, composed[0], registeredSession, started.Registration.DispatchID, started.Registration.InstancePath, message)
			if marks := w.marksOf(t, started.Launch.StartID); !slices.Equal(marks, []string{"folder", "launch"}) {
				t.Errorf("the session's start left the marks %q", marks)
			}
			w.checkStart(t, composed[0], started.Launch, started.Registration)

			names := slices.Sorted(maps.Keys(want))
			for name := range got {
				if _, ok := want[name]; !ok {
					names = append(names, name)
				}
			}
			for _, name := range names {
				a, dispatchs := want[name]
				b, composeds := got[name]
				if a == b && dispatchs == composeds {
					continue
				}
				i := slices.IndexFunc(launchDifferences, func(d launchDifference) bool {
					return regexp.MustCompile("^" + d.facts + "$").MatchString(name)
				})
				if i < 0 {
					t.Errorf("%s: a dispatch has %q (%v), and the composed launch %q (%v)", name, a, dispatchs, b, composeds)
					continue
				}
				used[i] = true
			}
		})
	}
	for i, d := range launchDifferences {
		if !used[i] {
			t.Errorf("nothing differs in %s, which the list has: %s", d.facts, d.why)
		}
	}
}

// checkStart checks what the list lets differ, and what no dispatch has.
func (w *launchFixture) checkStart(t *testing.T, s agentStart, l niwa.Launch, reg niwa.Registration) {
	t.Helper()
	env := map[string]string{}
	for _, kv := range s.Env {
		name, value, _ := strings.Cut(kv, "=")
		if _, twice := env[name]; twice {
			t.Errorf("the variable %s is there twice", name)
		}
		env[name] = value
	}
	if env["SHELL"] != "/opt/their/shell" || env["CLAUDE_CODE_SHELL"] != "" && env["CLAUDE_CODE_SHELL"] != env["SHELL"] {
		t.Errorf("the session's shell is %q, and Claude Code's %q", env["SHELL"], env["CLAUDE_CODE_SHELL"])
	}
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(l.StartID) || env[config.StartIDEnv] != l.StartID {
		t.Errorf("the start's id is %q, and its variable %q", l.StartID, env[config.StartIDEnv])
	}
	if !strings.HasSuffix(env[launchplan.ResourceAttributes], ","+launchplan.AttrHostName+"=a.program") {
		t.Errorf("the attributes don't end with the program's name: %q", env[launchplan.ResourceAttributes])
	}
	for _, name := range []string{"KOTO_WAKE_WATCHER", "KOTO_WAKE_WATCHER_ON", "TAKEN_AWAY", "NIWA_DISPATCH_PROFILE", "CLAUDE_CODE_SIMPLE", "CLAUDE_CODE_SAFE_MODE"} {
		if value, ok := env[name]; ok {
			t.Errorf("the session has the variable %s, %q", name, value)
		}
	}
	for _, a := range s.Args {
		if strings.Contains(a, env["NIWA_CALLER_KEY"]) || strings.Contains(a, "first line") {
			t.Errorf("an argument holds the caller key or the task: %q", a)
		}
	}
	if l.Settings != launchreg.SettingsPath(reg.InstancePath) || !slices.Contains(s.Args, l.Settings) {
		t.Errorf("the settings file is %s, and the arguments are %q", l.Settings, s.Args)
	}
	record, err := workspace.ReadLaunchRecordChecked(w.root, reg.DispatchID)
	must(t, err)
	spec, _ := agentplan.For(agent.AgentClaude).LaunchSpec()
	if err := launchplan.CheckRecord(record, spec, nil, launchplan.Profile{}); err != nil {
		t.Errorf("niwa itself refuses the launch record: %v", err)
	}
	info, err := os.Stat(l.Settings)
	must(t, err)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("the settings file's mode is %v", info.Mode())
	}
	link := workspace.HookNiwaLink(w.root, filepath.Base(reg.InstancePath))
	if to, err := os.Readlink(link); err != nil || to != w.niwa {
		t.Errorf("the instance's link leads to %q, %v", to, err)
	}
	if text := string(contents(t, l.Settings)); !strings.Contains(text, link) || strings.Contains(text, w.niwa) {
		t.Errorf("the settings file's hook doesn't run the instance's link:\n%s", text)
	}
}
