package niwa_test

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
)

// otherInstance stands for the instance of a session dispatched before, in an
// argument that names one.
const otherInstance = "the other instance"

// recordedFlags is each flag of niwa dispatch that changes a launch or what is
// written about it, one at a time.
var recordedFlags = []struct {
	name string
	args []string
}{
	{"model", []string{"--model", "sonnet"}},
	{"model-category", []string{"--model", "fast"}},
	{"permission-mode-plan", []string{"--permission-mode", "plan"}},
	{"permission-mode-bypass", []string{"--permission-mode", "bypassPermissions"}},
	{"name", []string{"--name", "Recorded Task"}},
	{"throwaway", []string{"--throwaway"}},
	{"agent", []string{"--agent", "reviewer"}},
	{"profile", []string{"--profile", "narrow"}},
	{"no-profile", []string{"--no-profile"}},
	{"purpose", []string{"--purpose", "evaluation"}},
	{"skill", []string{"--skill", "demo:check"}},
	{"brief", []string{"--brief", "brief.md"}},
	{"first-read", []string{"--brief", "brief.md", "--first-read", "2"}},
	{"interactive", []string{"--interactive"}},
	{"accept-session-messages", []string{"--accept-session-messages"}},
	{"accept-session-messages-off", []string{"--accept-session-messages=false"}},
	{"keep-alive", []string{"--keep-alive"}},
	{"keep-alive-off", []string{"--keep-alive=false"}},
	{"environment", []string{"--environment", "environment.json"}},
	{"dispatch-role", []string{"--dispatch-role", "worker"}},
	{"label", []string{"--label", "recorded"}},
	{"level", []string{"--level", "supervised"}},
	{"grant", []string{"--grant", "close-issue"}},
	{"grant-reason", []string{"--grant", "close-issue", "--grant-reason", "close-issue=the recording needs it"}},
	{"role", []string{"--role", "closer"}},
	{"pass-on", []string{"--pass-on", "close-issue"}},
	{"parent-from", []string{"--parent-from", otherInstance}},
	{"no-dispatch", []string{"--no-dispatch"}},
	{"mcp-server", []string{"--mcp-server", "first"}},
	{"no-mcp-server", []string{"--no-mcp-server"}},
	{"harness", []string{"--harness", "codex"}},
	{"skip-admission", []string{"--skip-admission"}},
	{"parallel", []string{"--parallel", "1"}},
	{"json", []string{"--json"}},
}

// flagsWithoutCase is each flag of niwa dispatch that recordedFlags leaves out,
// and why.
var flagsWithoutCase = map[string]string{
	"detach": "every case gives it but \"dispatch attached\", which records what leaving it out does",
	"help":   "it prints the help and launches nothing",
}

// recordedKind is one kind of machine, workspace and caller a dispatch is
// recorded in.
type recordedKind struct {
	name    string
	asks    bool   // the workspace's sessions ask for permission
	machine string // the machine's settings, beside the ones every kind has
	profile bool   // the workspace has a default profile
	args    []string
	child   bool // a dispatched session dispatches
}

func recordedKinds() []recordedKind {
	var kinds []recordedKind
	for _, asks := range []bool{false, true} {
		prefix := "skips-"
		if asks {
			prefix = "asks-"
		}
		kinds = append(kinds,
			recordedKind{name: prefix + "plain", asks: asks},
			recordedKind{name: prefix + "machine", asks: asks, machine: "dispatch_model = \"opus\"\ndispatch_permission_mode = \"acceptEdits\"\nremote_control_on_dispatch = true\nkeep_alive_on_dispatch = true\naccept_session_messages_on_dispatch = true\n"},
			recordedKind{name: prefix + "profile", asks: asks, profile: true},
			recordedKind{name: prefix + "environment", asks: asks, args: []string{"--environment", "environment.json"}},
			recordedKind{name: prefix + "child", asks: asks, child: true},
		)
	}
	return kinds
}

// leftOutOnMacOS is what a run on macOS leaves out: these cases, in these
// kinds. Linux runs every case. The two systems compare with the same files,
// and what differs between them is how a caller's ancestors are read, a temp
// folder behind a link and the file system, so macOS keeps both kinds a
// dispatched session dispatches in, and in the others the cases with another
// instance, a launch environment, a removed instance and a long task, and pass-on,
// which a dispatched session is refused. A kind or a case added later runs on
// macOS until it is named here.
var leftOutOnMacOS = struct{ kinds, cases []string }{
	kinds: []string{
		"skips-plain", "skips-machine", "skips-profile", "skips-environment",
		"asks-plain", "asks-machine", "asks-profile", "asks-environment",
	},
	cases: []string{
		"model", "model-category", "permission-mode-plan", "permission-mode-bypass", "name", "throwaway", "agent", "profile",
		"no-profile", "purpose", "skill", "brief", "first-read", "interactive", "accept-session-messages",
		"accept-session-messages-off", "keep-alive", "keep-alive-off", "dispatch-role", "label", "level", "grant",
		"grant-reason", "role", "no-dispatch", "mcp-server", "no-mcp-server", "harness", "skip-admission",
		"json", "parallel", "resume with a prompt", "resume under a narrower mode", "dispatch attached",
	},
}

// everyRecordedCase is the variable that, set to anything, has a run on macOS
// leave nothing out.
const everyRecordedCase = "NIWA_TEST_EVERY_RECORDED_CASE"

// leftOut reports whether this run leaves out the case name of kind. A run that
// records leaves out none, since it writes whole files.
func leftOut(kind, name string) bool {
	return runtime.GOOS == "darwin" && !*record && os.Getenv(everyRecordedCase) == "" &&
		slices.Contains(leftOutOnMacOS.kinds, kind) && slices.Contains(leftOutOnMacOS.cases, name)
}

// TestDispatchRecorded runs niwa dispatch and then niwa resume against a
// stand-in for the agent, and compares what each handed over and wrote with
// testdata/dispatch, recorded before the code behind them moved out of the
// command package. Each file there holds one kind of dispatch in full, and
// under it, for each flag, only the lines that flag adds or takes away.
//
// A change to what niwa launches is recorded again with -record, and shows in
// the diff.
//
// On macOS it runs part of the cases (leftOutOnMacOS). To run them all there:
//
//	NIWA_TEST_EVERY_RECORDED_CASE=1 go test -v -run TestDispatchRecorded .
func TestDispatchRecorded(t *testing.T) {
	syscall.Umask(0o022)
	niwa, agent := buildNiwa(t), buildStandIn(t)
	kinds := recordedKinds()
	for _, name := range leftOutOnMacOS.kinds {
		if !slices.ContainsFunc(kinds, func(k recordedKind) bool { return k.name == name }) {
			t.Errorf("leftOutOnMacOS names the kind %q, which doesn't exist", name)
		}
	}
	checkEveryFlagHasACase(t, niwa)
	files, err := os.ReadDir(filepath.Join("testdata", "dispatch"))
	must(t, err)
	for _, f := range files {
		if !slices.ContainsFunc(kinds, func(k recordedKind) bool { return k.name+".txt" == f.Name() }) {
			t.Errorf("testdata/dispatch holds %s, which is no kind's recording", f.Name())
		}
	}
	var ran, left atomic.Int64
	t.Cleanup(func() {
		t.Logf("%s: %d recorded cases ran and %d were left out", runtime.GOOS, ran.Load(), left.Load())
	})
	for _, kind := range kinds {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join("testdata", "dispatch", kind.name+".txt")
			recorded := map[string][]string{}
			if !*record {
				recorded = readSections(t, path)
			}
			var mu sync.Mutex
			got := map[string][]string{}
			check := func(t *testing.T, section string, lines []string) {
				t.Helper()
				mu.Lock()
				got[section] = lines
				mu.Unlock()
				if *record {
					return
				}
				want, ok := recorded[section]
				if !ok {
					t.Fatalf("%s holds no %q", path, section)
				}
				if minus, plus := difference(want, lines), difference(lines, want); len(minus)+len(plus) > 0 || !slices.Equal(want, lines) {
					t.Errorf("%s, %s: differs from the recording\nrecorded only:\n%s\nnow only:\n%s", path, section, strings.Join(minus, "\n"), strings.Join(plus, "\n"))
				}
			}

			order := []string{"dispatch", "resume"}
			base := newLaunchFixture(t, niwa, agent, kind)
			dispatched := base.dispatch(t)
			check(t, "dispatch", dispatched)
			resumed := base.resume(t)
			check(t, "resume", resumed)

			var names []string
			t.Run("cases", func(t *testing.T) {
				run := func(name string, sections []string, test func(*testing.T, *launchFixture)) {
					names = append(names, name)
					order = append(order, sections...)
					if leftOut(kind.name, name) {
						left.Add(1)
						return
					}
					t.Run(name, func(t *testing.T) {
						t.Parallel()
						ran.Add(1)
						test(t, newLaunchFixture(t, niwa, agent, kind))
					})
				}
				for _, f := range recordedFlags {
					run(f.name, []string{"dispatch " + f.name, "resume " + f.name}, func(t *testing.T, w *launchFixture) {
						if f.name == "parallel" {
							w.watchClones(t)
						}
						check(t, "dispatch "+f.name, change(dispatched, w.dispatch(t, f.args...)))
						check(t, "resume "+f.name, change(resumed, w.resume(t)))
					})
				}
				for _, c := range []struct {
					name string
					run  func(*testing.T, *launchFixture) []string
				}{
					{"resume with a prompt", func(t *testing.T, w *launchFixture) []string {
						return w.resume(t, "carry on\nwith \"this\"")
					}},
					{"resume of a removed instance", func(t *testing.T, w *launchFixture) []string {
						must(t, os.RemoveAll(filepath.Join(w.root, w.instance)))
						return w.resume(t)
					}},
					{"resume under a narrower mode", func(t *testing.T, w *launchFixture) []string {
						w.writeMachine(t, "dispatch_permission_mode = \"plan\"\n")
						return w.resume(t)
					}},
				} {
					run(c.name, []string{c.name}, func(t *testing.T, w *launchFixture) {
						w.dispatch(t)
						check(t, c.name, change(resumed, c.run(t, w)))
					})
				}
				const long, attached = "dispatch with a long task", "dispatch attached"
				run(long, []string{long}, func(t *testing.T, w *launchFixture) {
					w.task = longTask(t)
					lines := w.dispatch(t)
					checkLongTaskFiled(t, dispatched, lines, w.task)
					check(t, long, change(dispatched, lines))
				})
				run(attached, []string{attached}, func(t *testing.T, w *launchFixture) {
					w.attached = true
					check(t, attached, change(dispatched, w.dispatch(t)))
				})
			})
			for _, name := range leftOutOnMacOS.cases {
				if !slices.Contains(names, name) {
					t.Errorf("leftOutOnMacOS names the case %q, which doesn't exist", name)
				}
			}
			for name := range recorded {
				if !slices.Contains(order, name) {
					t.Errorf("%s holds a section %q, which no case records", path, name)
				}
			}
			if *record && !t.Failed() {
				writeSections(t, path, order, got)
			}
		})
	}
}

// checkEveryFlagHasACase fails for each flag in the help of niwa dispatch that
// no case gives and flagsWithoutCase doesn't name, and for each one named there
// that has a case or doesn't exist.
func checkEveryFlagHasACase(t *testing.T, niwa string) {
	t.Helper()
	help := run(t, t.TempDir(), []string{"HOME=" + t.TempDir()}, niwa, "dispatch", "--help")
	_, own, ok := strings.Cut(help.stdout, "\nFlags:\n")
	if !ok {
		t.Fatalf("the help of niwa dispatch lists no flags:\n%s%s", help.stdout, help.stderr)
	}
	own, _, _ = strings.Cut(own, "\nGlobal Flags:\n")
	given, exists := map[string]bool{}, map[string]bool{}
	for _, f := range recordedFlags {
		for _, a := range f.args {
			if name, ok := strings.CutPrefix(a, "--"); ok {
				name, _, _ = strings.Cut(name, "=")
				given[name] = true
			}
		}
	}
	for _, m := range regexp.MustCompile(`(?m)^ +(?:-\w, )?--([a-z-]+)`).FindAllStringSubmatch(own, -1) {
		exists[m[1]] = true
		if !given[m[1]] && flagsWithoutCase[m[1]] == "" {
			t.Errorf("niwa dispatch has the flag --%s, which has no case in recordedFlags and no reason in flagsWithoutCase", m[1])
		}
	}
	for name := range flagsWithoutCase {
		if given[name] || !exists[name] {
			t.Errorf("flagsWithoutCase names --%s, which has a case or doesn't exist", name)
		}
	}
}

// launchFixture is one workspace niwa dispatches in, on a machine of its own.
type launchFixture struct {
	kind             recordedKind
	niwa             string
	base, home, root string
	bin              string
	task             string
	attached         bool
	dir              string   // where niwa runs
	env              []string // what it runs with
	instance         string   // the dispatched instance's name
	session          string   // the dispatched session
	starts           int      // the stand-in's starts already read
	clones           string   // where the git of watchClones leaves its marks
}

const launchTask = "first line\n--second \"line\" 'quoted' é\n"

// systemPrograms is what niwa, git and the tests' own scripts run from the
// machine by name.
var systemPrograms = []string{"env", "git", "mkdir", "ps", "rm", "sh", "sleep", "tr"}

// longTask can be passed to niwa on Linux, where one argument holds 131,072
// bytes with its ending NUL, and is too long to be passed on with niwa's own
// text ahead of it, about 1,550 bytes at the least. So niwa writes it to a
// file, which is what the case with it records.
func longTask(t *testing.T) string {
	t.Helper()
	const limit = 131072
	task := strings.Repeat(strings.Repeat("a long task ", 80)+"\n", 136)
	if size := len(task) + 1; size > limit {
		t.Fatalf("the long task is %d bytes with its NUL, over the %d one argument holds on Linux", size, limit)
	}
	return task
}

// checkLongTaskFiled fails unless niwa's own text, as it goes ahead of every
// task (dispatched holds it), makes task too long for one argument, and the
// dispatch that got lines wrote the task to a file.
func checkLongTaskFiled(t *testing.T, dispatched, lines []string, task string) {
	t.Helper()
	const limit = 131071
	size := len(task)
	for _, l := range dispatched {
		_, quoted, ok := strings.Cut(l, "start claude --bg #1 --|")
		if !ok {
			continue
		}
		text, err := strconv.Unquote(quoted[strings.Index(quoted, " ")+1:])
		must(t, err)
		if strings.HasPrefix(launchTask, text+"\n") {
			break
		}
		size += len(text) + 1
	}
	if size <= limit {
		t.Errorf("niwa's text and the long task are %d bytes, which fit in the %d one argument carries, so no file is needed", size, limit)
	}
	if !slices.ContainsFunc(lines, func(l string) bool {
		return strings.HasPrefix(l, "file ") && strings.Contains(l, "/.niwa/dispatch-prompts/")
	}) {
		t.Errorf("the long task wasn't written to a file; with niwa's text it's %d bytes, and one argument carries %d", size, limit)
	}
}

func newLaunchFixture(t *testing.T, niwa, agent string, kind recordedKind) *launchFixture {
	t.Helper()
	base, err := os.MkdirTemp("", "launch-")
	must(t, err)
	t.Cleanup(func() { must(t, os.RemoveAll(base)) })
	base, err = filepath.EvalSymlinks(base)
	must(t, err)
	w := &launchFixture{
		kind: kind, niwa: niwa, base: base, task: launchTask,
		home: filepath.Join(base, "home"), root: filepath.Join(base, "work"), bin: filepath.Join(base, "bin"),
	}
	w.dir = w.root

	must(t, os.MkdirAll(w.bin, 0o755))
	// All tests share the agent: a test may replace these names, but never write
	// to them in place.
	for _, name := range []string{"claude", "codex"} {
		must(t, os.Link(agent, filepath.Join(w.bin, name)))
	}
	// Nobody is logged in to GitHub.
	w.write(t, "bin/gh", "#!/bin/sh\necho 'the stand-in is not logged in' >&2\nexit 1\n", 0o755)
	// The one process the machine lists is the listing itself, in /.
	w.write(t, "bin/lsof", "#!/bin/sh\nprintf 'p%d\\000R%d\\000\\nfcwd\\000n/\\000\\n' $$ $PPID\n", 0o755)

	// No other program of the machine is on the PATH, so a real claude, codex,
	// gh or koto there is never reached. They're in a folder of their own: a
	// test that writes a program into bin must not write through a link.
	must(t, os.MkdirAll(filepath.Join(base, "system"), 0o755))
	for _, name := range systemPrograms {
		path := filepath.Join("/usr/bin", name)
		if _, err := os.Stat(path); err != nil {
			path = filepath.Join("/bin", name)
		}
		must(t, os.Symlink(path, filepath.Join(base, "system", name)))
	}

	w.repository(t, "app", map[string]string{"README.md": "app\n", "scripts/setup/01-ready.sh": "#!/bin/sh\necho ready\n"})
	w.repository(t, "market", map[string]string{
		".claude-plugin/marketplace.json":         `{"name":"market","plugins":[{"name":"demo","source":"./plugins/demo"}]}`,
		"plugins/demo/.claude-plugin/plugin.json": `{"name":"demo","version":"0.1.0"}`,
	})
	w.write(t, "carried/.claude-plugin/plugin.json", `{"name":"carried","version":"0.1.0"}`, 0o644)
	must(t, os.MkdirAll(filepath.Join(base, "tools"), 0o755))
	w.write(t, "work/environment.json", fmt.Sprintf(`{"path":[%q],"plugin_dirs":[%q]}`, filepath.Join(base, "tools"), filepath.Join(base, "carried")), 0o644)
	w.write(t, "work/brief.md", "one\ntwo\nthree\n", 0o644)
	w.write(t, "work/.niwa/workspace.toml", w.workspace(), 0o644)
	w.writeMachine(t, kind.machine)
	w.write(t, "home/.claude/settings.json", `{"env":{"OTEL_RESOURCE_ATTRIBUTES":"team=recorded"}}`, 0o600)
	// Claude Code keeps its process records in a sessions folder beside its jobs.
	must(t, os.MkdirAll(filepath.Join(w.home, ".claude", "sessions"), 0o755))

	// A session watcher is running already, so no dispatch starts one that
	// would outlive the test.
	must(t, hostdir.EnsureObserverTree(w.home))
	release, err := filelock.TryFileLock(hostdir.ObserverLockPath(w.home), "the recording")
	must(t, err)
	t.Cleanup(release)

	w.env = []string{
		"HOME=" + w.home,
		"PATH=" + w.bin + ":" + filepath.Join(base, "system"),
		"TMPDIR=" + base,
		"LANG=C",
		"SHELL=/bin/sh",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"NIWA_TEST_CALLER_TERMINAL=1",
		fmt.Sprintf("NIWA_TEST_ANCESTRY_STOP_PID=%d", os.Getpid()),
		recordsHomeVar + "=" + w.home,
		"OTEL_RESOURCE_ATTRIBUTES=shell=recorded",
		"PASSED_THROUGH=passed",
		"TAKEN_AWAY=taken",
		"NOT_MENTIONED=kept",
		// What a session niwa launched earlier would leave in the
		// environment.
		"NIWA_REAP_KEY=22222222-0000-4000-8000-000000000000",
		"NIWA_DISPATCH_PROFILE=stale",
		"NIWA_DISPATCH_MODE=stale",
		"NIWA_SESSION_STATE_DIR=/stale",
		"CLAUDE_CODE_AUTO_COMPACT_WINDOW=1",
		"KOTO_WAKE_WATCHER=stale",
	}
	if kind.child {
		w.becomeChild(t)
	}
	return w
}

// workspace is the workspace's configuration. The one that asks also leaves
// the person's Claude Code configuration alone, so its plugins are named on
// the command line.
func (w *launchFixture) workspace() string {
	var b strings.Builder
	b.WriteString("[workspace]\nname = \"work\"\n\n[groups.all]\n\n")
	for _, name := range []string{"app", "market"} {
		fmt.Fprintf(&b, "[repos.%s]\nurl = %q\ngroup = \"all\"\n\n", name, "file://"+filepath.Join(w.base, name+".git"))
	}
	permissions := "bypass"
	b.WriteString("[claude]\nplugins = [\"demo@market\"]\n")
	if w.kind.asks {
		permissions = "ask"
		b.WriteString("leave_user_config = true\n")
	}
	fmt.Fprintf(&b, "\n[[claude.marketplaces]]\nsource = \"repo:market/.claude-plugin/marketplace.json\"\n\n[claude.settings]\npermissions = %q\n", permissions)
	b.WriteString(`
[mcp.servers.first]
command = "first-server"

[mcp.servers.second]
command = "second-server"

[authority]
ceiling = ["merge-pr", "close-issue"]

[authority.roles.closer]
authorities = ["close-issue"]

[session.env]
vars = { DECLARED = "declared" }

[session.dispatch_env]
passthrough = ["PASSED_THROUGH", "NOT_SET"]
unset = ["TAKEN_AWAY"]

[session.dispatch_profiles.narrow]
drop_tools = ["Artifact"]
drop_account_connectors = true

[session.dispatch_profiles.usual]
drop_bundled_skills = true
auto_compact_window = 400000
`)
	if w.kind.profile {
		b.WriteString("\n[session]\ndefault_dispatch_profile = \"usual\"\n")
	}
	return b.String()
}

// writeMachine writes the machine's settings, with those of every kind.
func (w *launchFixture) writeMachine(t *testing.T, settings string) {
	t.Helper()
	w.write(t, "home/.config/niwa/config.toml", fmt.Sprintf("[global]\nprincipal = \"recorder\"\n%s\n[global.admission]\nenabled = false\n\n[registry.work]\nroot = %q\n", settings, w.root), 0o600)
}

func (w *launchFixture) write(t *testing.T, name, body string, mode os.FileMode) {
	t.Helper()
	path := filepath.Join(w.base, name)
	must(t, os.MkdirAll(filepath.Dir(path), 0o755))
	must(t, os.WriteFile(path, []byte(body), mode))
}

// repository makes <base>/<name>.git, a bare repository whose one commit holds
// files, always the same commit.
func (w *launchFixture) repository(t *testing.T, name string, files map[string]string) {
	t.Helper()
	tree := filepath.Join(w.base, "seed-"+name)
	for path, body := range files {
		mode := os.FileMode(0o644)
		if strings.HasSuffix(path, ".sh") {
			mode = 0o755
		}
		w.write(t, filepath.Join("seed-"+name, path), body, mode)
	}
	bare := filepath.Join(w.base, name+".git")
	must(t, os.MkdirAll(bare, 0o755))
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = tree
		cmd.Env = []string{
			"HOME=" + w.home, "PATH=/usr/bin:/bin",
			"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_CEILING_DIRECTORIES=" + w.base,
			"GIT_DIR=" + bare, "GIT_WORK_TREE=" + tree,
			"GIT_AUTHOR_NAME=recorder", "GIT_AUTHOR_EMAIL=recorder@example.com", "GIT_AUTHOR_DATE=2026-03-04T05:06:07Z",
			"GIT_COMMITTER_NAME=recorder", "GIT_COMMITTER_EMAIL=recorder@example.com", "GIT_COMMITTER_DATE=2026-03-04T05:06:07Z",
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	git("init", "--quiet", "--initial-branch=main")
	git("add", "--all")
	git("commit", "--quiet", "--message=initial")
	git("config", "core.bare", "true")
	must(t, os.RemoveAll(tree))
}

// watchClones has the next dispatch record whether niwa cloned two repositories
// at once, which nothing it prints or writes tells. It puts a git ahead of the
// machine's whose first clone into an instance waits, for up to five seconds,
// until a second one has started.
func (w *launchFixture) watchClones(t *testing.T) {
	t.Helper()
	w.clones = filepath.Join(w.bin, "clones")
	must(t, os.MkdirAll(w.clones, 0o755))
	w.write(t, "bin/git", fmt.Sprintf(`#!/bin/sh
git=%q
marks=%q
case " $* " in
*" clone "*"/all/"*) ;;
*) exec "$git" "$@" ;;
esac
if ! mkdir "$marks/first" 2>/dev/null; then
	[ -e "$marks/first-ended" ] || mkdir -p "$marks/together"
	exec "$git" "$@"
fi
n=0
while [ ! -e "$marks/together" ] && [ $n -lt 50 ]; do
	sleep 0.1
	n=$((n + 1))
done
"$git" "$@"
status=$?
mkdir "$marks/first-ended"
exit $status
`, filepath.Join(w.base, "system", "git"), w.clones), 0o755)
}

// clonedAtOnce reports whether the git of watchClones saw two clones at once.
func (w *launchFixture) clonedAtOnce(t *testing.T) bool {
	t.Helper()
	if _, err := os.Stat(filepath.Join(w.clones, "first-ended")); err != nil {
		t.Fatalf("niwa cloned nothing through the git the test put on its PATH: %v", err)
	}
	_, err := os.Stat(filepath.Join(w.clones, "together"))
	return err == nil
}

// becomeChild dispatches a session and goes on as that session: in its
// instance, with the environment it was launched with.
func (w *launchFixture) becomeChild(t *testing.T) {
	t.Helper()
	w.quiet(t, "dispatch", "--detach", "--name", "parent", "--role", "closer", "lead")
	for _, s := range w.newStarts(t) {
		if len(s.Args) > 0 && s.Args[0] == "--bg" {
			w.env = append(slices.Clone(s.Env), "CLAUDECODE=1", "CLAUDE_CODE_SESSION_ID=00000001-0000-4000-8000-000000000000")
			w.dir = s.Dir
		}
	}
	for _, name := range []string{"brief.md", "environment.json"} {
		data, err := os.ReadFile(filepath.Join(w.root, name))
		must(t, err)
		must(t, os.WriteFile(filepath.Join(w.dir, name), data, 0o644))
	}
}

// run runs niwa in a session of its own, so that it finds no terminal whether
// or not the tests were started at one.
func (w *launchFixture) run(t *testing.T, args ...string) result {
	t.Helper()
	cmd := exec.Command(w.niwa, args...)
	cmd.Dir, cmd.Env = w.dir, w.env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("niwa %s: %v", strings.Join(args, " "), err)
	}
	return result{stdout.String(), stderr.String(), cmd.ProcessState.ExitCode()}
}

// quiet runs niwa and fails the test unless it succeeds.
func (w *launchFixture) quiet(t *testing.T, args ...string) {
	t.Helper()
	if r := w.run(t, args...); r.exit != 0 {
		t.Fatalf("niwa %s: exit %d\n%s%s", strings.Join(args, " "), r.exit, r.stdout, r.stderr)
	}
}

// dispatch dispatches a session with the kind's own flags and args, and
// returns what it handed over and wrote. A flag of args the kind already
// gives replaces the kind's.
func (w *launchFixture) dispatch(t *testing.T, args ...string) []string {
	t.Helper()
	line := []string{"dispatch"}
	if !w.attached {
		line = append(line, "--detach")
	}
	if len(args) == 0 || len(w.kind.args) == 0 || args[0] != w.kind.args[0] {
		line = append(line, w.kind.args...)
	}
	args = slices.Clone(args)
	if i := slices.Index(args, otherInstance); i >= 0 {
		known := w.mappings(t)
		w.quiet(t, "dispatch", "--detach", "--role", "closer", "earlier")
		for session, instance := range w.mappings(t) {
			if known[session] == "" {
				args[i] = filepath.Join(w.root, instance)
			}
		}
	}
	line = append(append(line, args...), "--", w.task)
	before := w.mappings(t)
	lines := w.observe(t, line)
	for session, instance := range w.mappings(t) {
		if before[session] == "" {
			w.session, w.instance = session, instance
		}
	}
	return lines
}

// resume resumes the dispatched session after its job has gone, as it does
// when the person removes it from Claude Code's list, and returns what that
// handed over and wrote. A dispatch that was refused left nothing to resume.
func (w *launchFixture) resume(t *testing.T, args ...string) []string {
	t.Helper()
	if w.session == "" {
		return []string{"nothing to resume"}
	}
	must(t, os.RemoveAll(filepath.Join(w.home, ".claude", "jobs", w.session[:8])))
	transcripts := claudeconfig.ProjectDir(filepath.Join(w.home, ".claude"), filepath.Join(w.root, w.instance))
	must(t, os.MkdirAll(transcripts, 0o700))
	must(t, os.WriteFile(filepath.Join(transcripts, w.session+".jsonl"), []byte("{}\n"), 0o600))
	return w.observe(t, append([]string{"resume", w.session}, args...))
}

// mappings is the workspace's mapped sessions and the instance of each.
func (w *launchFixture) mappings(t *testing.T) map[string]string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(w.root, ".niwa", "sessions", "*.json"))
	must(t, err)
	found := map[string]string{}
	for _, p := range paths {
		data, err := os.ReadFile(p)
		must(t, err)
		var m struct {
			SessionID    string `json:"session_id"`
			InstanceName string `json:"instance_name"`
		}
		must(t, json.Unmarshal(data, &m))
		found[m.SessionID] = m.InstanceName
	}
	return found
}

// agentStart is one line the stand-in wrote about a start.
type agentStart struct {
	Program string
	Args    []string
	Env     []string
	Dir     string
}

// newStarts is the stand-in's starts since the last call.
func (w *launchFixture) newStarts(t *testing.T) []agentStart {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(w.bin, "runs.jsonl"))
	if os.IsNotExist(err) {
		return nil
	}
	must(t, err)
	var all []agentStart
	lines := bufio.NewScanner(bytes.NewReader(data))
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		var s agentStart
		must(t, json.Unmarshal(lines.Bytes(), &s))
		all = append(all, s)
	}
	must(t, lines.Err())
	found := all[w.starts:]
	w.starts = len(all)
	return found
}

// observe runs niwa and returns, one fact to a line, how it ended, what it
// printed, each start of an agent and each file it added, changed or removed.
func (w *launchFixture) observe(t *testing.T, args []string) []string {
	t.Helper()
	w.newStarts(t)
	before := w.files(t)
	r := w.run(t, args...)
	if strings.Contains(r.stderr, "signal: killed") {
		// niwa ends no agent it launches, so the machine did. What came of
		// that is no record of what niwa does.
		t.Fatalf("niwa %s: something outside the test killed what it started:\n%s", strings.Join(args, " "), r.stderr)
	}
	after := w.files(t)

	var lines []string
	add := func(name string, value any) { lines = append(lines, flatten(name, value)...) }
	add("exit", float64(r.exit))
	add("stdout", r.stdout)
	add("stderr", r.stderr)
	if w.clones != "" && args[0] == "dispatch" {
		add("two clones at once", w.clonedAtOnce(t))
	}
	numbers := map[string]int{}
	for _, s := range w.newStarts(t) {
		// A detached Codex runs beside niwa, so its place among the other
		// starts isn't fixed; its place among its own kind is.
		kind := s.Program
		if len(s.Args) > 0 {
			kind += " " + s.Args[0]
		}
		numbers[kind]++
		name := fmt.Sprintf("start %s #%d", kind, numbers[kind])
		add(name+" dir", s.Dir)
		// An argument that is a document or a text is told apart from the
		// others by the one before it, so a new flag moves no other line.
		shape := make([]string, len(s.Args))
		for i, a := range s.Args {
			shape[i] = strconv.Quote(a)
			if strings.HasPrefix(a, "{") || strings.Contains(a, "\n") {
				shape[i] = "..."
				add(name+" "+s.Args[max(i-1, 0)], a)
			}
		}
		lines = append(lines, name+" args = "+strings.Join(shape, " "))
		for _, kv := range s.Env {
			key, value, _ := strings.Cut(kv, "=")
			if key == recordsHomeVar {
				continue // The test's own, which niwa passes on.
			}
			add(name+" env "+key, value)
		}
	}
	for _, path := range slices.Sorted(maps.Keys(before)) {
		if _, ok := after[path]; !ok {
			lines = append(lines, "file "+path+" removed")
		}
	}
	for _, path := range slices.Sorted(maps.Keys(after)) {
		f := after[path]
		if old, ok := before[path]; ok && old.mode == f.mode && bytes.Equal(old.data, f.data) {
			continue
		}
		lines = append(lines, fmt.Sprintf("file %s mode %v", path, f.mode))
		if strings.HasSuffix(path, "/.niwa/instance.json") {
			var state map[string]any
			must(t, json.Unmarshal(f.data, &state))
			add("file "+path, byPath(state))
		} else if strings.HasSuffix(path, ".json") {
			add("file "+path, string(f.data))
		} else if len(f.data) > 0 {
			lines = append(lines, "file "+path+" "+w.sum(f.data))
		}
	}
	lines = w.placeholders(lines)
	slices.SortStableFunc(lines, func(a, b string) int { return strings.Compare(kindOf(a), kindOf(b)) })
	return lines
}

// kindOf orders the lines: how the command ended, then the starts, then the
// files, each by name, since an id a name holds had another place before it
// was replaced.
func kindOf(line string) string {
	switch {
	case strings.HasPrefix(line, "file "):
		return "3" + line
	case strings.HasPrefix(line, "start "):
		name, _, _ := strings.Cut(line, " #")
		return "2" + name
	}
	return "1"
}

type fileState struct {
	mode fs.FileMode
	data []byte
}

// unread is the folders whose contents aren't recorded: git's own, the copies
// of repositories niwa keeps beside the instances, niwa's own plugin, which
// changes with its text, and the fixture's own programs and inputs (bin,
// system, carried and tools). An instance's clones are read, since niwa writes
// settings in them.
var unread = regexp.MustCompile(`(^|/)(\.git|\.niwa/plugin/niwa|\.codex/skills/niwa|mirrors|marketplaces/(market|niwa))$|\.git$|^(bin|system|carried|tools)$`)

// files is the state of every file under the fixture, by its path there.
func (w *launchFixture) files(t *testing.T) map[string]fileState {
	t.Helper()
	found := map[string]fileState{}
	must(t, filepath.WalkDir(w.base, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(w.base, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			if unread.MatchString(rel) {
				found[rel+"/"] = fileState{mode: fs.ModeDir}
				return fs.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		f := fileState{mode: info.Mode()}
		// A link's own permissions differ between systems and mean nothing.
		if d.Type()&fs.ModeSymlink != 0 {
			f.mode = fs.ModeSymlink
		}
		if d.Type()&fs.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			f.data = []byte(target)
		} else if f.data, err = os.ReadFile(path); err != nil {
			return err
		}
		found[rel] = f
		return nil
	}))
	return found
}

// byPath is an instance's state with its files, which niwa lists in the order
// their repositories were ready, as a table by path.
func byPath(state map[string]any) map[string]any {
	files, _ := state["managed_files"].([]any)
	if files == nil {
		return state
	}
	table := map[string]any{}
	for _, f := range files {
		file, _ := f.(map[string]any)
		path, _ := file["path"].(string)
		delete(file, "path")
		table[path] = file
	}
	state["managed_files"] = table
	return state
}

// sum names a file's content once its volatile parts are replaced.
func (w *launchFixture) sum(data []byte) string {
	text := strings.Join(w.placeholders(strings.Split(string(data), "\n")), "\n")
	return fmt.Sprintf("holds %.8x", sha256.Sum256([]byte(text)))
}

// flatten is value as lines of "name = value": a document's by the path of
// each leaf, a text that holds a document or several lines the same way.
func flatten(name string, value any) []string {
	switch v := value.(type) {
	case map[string]any:
		if len(v) == 0 {
			return []string{name + " = {}"}
		}
		var lines []string
		for _, k := range slices.Sorted(maps.Keys(v)) {
			lines = append(lines, flatten(name+"."+k, v[k])...)
		}
		return lines
	case []any:
		if len(v) == 0 {
			return []string{name + " = []"}
		}
		var lines []string
		for i, e := range v {
			lines = append(lines, flatten(fmt.Sprintf("%s[%d]", name, i), e)...)
		}
		return lines
	case string:
		if strings.HasPrefix(strings.TrimSpace(v), "{") {
			var document map[string]any
			if json.Unmarshal([]byte(v), &document) == nil {
				return flatten(name+":", document)
			}
		}
		if text := strings.TrimSuffix(v, "\n"); strings.Contains(text, "\n") {
			var lines []string
			for i, l := range strings.Split(v, "\n") {
				lines = append(lines, fmt.Sprintf("%s|%03d %s", name, i+1, strconv.Quote(l)))
			}
			return lines
		}
		return []string{name + " = " + strconv.Quote(v)}
	}
	text, err := json.Marshal(value)
	if err != nil {
		return []string{name + " = " + err.Error()}
	}
	return []string{name + " = " + string(text)}
}

// volatileLaunch is what differs from one run or one machine to the next and
// isn't tied to another value of the run.
var volatileLaunch = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?(Z|[+-]\d\d:\d\d)`), "<time>"},
	{regexp.MustCompile(`((hash|sha256|source_fingerprint|version_token) = "(sha256:)?)[0-9a-f]{64}"`), `$1<sha256>"`},
	{regexp.MustCompile(`(prompt|PROMPT-EXCERPT)-[0-9a-f]{16}\b`), "$1-<random>"},
	// A message shows the end of a long path, and how long it is depends on
	// where the temporary folder is.
	{regexp.MustCompile(`(\.\.\.)?\\"[^" ]*/(<instance-\d+>/)`), `\"<cut>/$2`},
	{regexp.MustCompile(`size_bytes = \d+`), "size_bytes = <size>"},
	{regexp.MustCompile(`mtime_ns = \d+`), "mtime_ns = <time>"},
	{regexp.MustCompile(`\b\d+ [KMG]iB\b`), "<size>"},
	{regexp.MustCompile(`/locks/([a-z-]+)-[0-9a-f]{16,}\.lock`), "/locks/$1-<hash>.lock"},
	{regexp.MustCompile(`\b[0-9a-f]{40}\b`), "<commit>"},
	{regexp.MustCompile(`NIWA_TEST_ANCESTRY_STOP_PID = "\d+"`), `NIWA_TEST_ANCESTRY_STOP_PID = "<pid>"`},
}

var (
	anyID        = regexp.MustCompile(`\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	callerKey    = regexp.MustCompile(`NIWA_CALLER_KEY = "([0-9a-f]{64})"`)
	instanceName = regexp.MustCompile(`\b(work\+[a-z0-9_-]*?)([0-9a-f]{8})\b`)
	workspaceKey = regexp.MustCompile(`\bw-[0-9a-z]{8,}\b`)
)

// placeholders replaces every volatile value. A value that turns up twice gets
// the same placeholder both times, so a record that names another launch than
// the one handed over shows.
func (w *launchFixture) placeholders(lines []string) []string {
	text := strings.Join(lines, "\n")
	named := map[string]string{}
	name := func(value, as string) {
		if _, ok := named[value]; !ok {
			named[value] = as
		}
	}
	for i, m := range callerKey.FindAllStringSubmatch(text, -1) {
		sum := sha256.Sum256([]byte(m[1]))
		name(m[1], fmt.Sprintf("<key-%d>", i+1))
		name(hex.EncodeToString(sum[:]), fmt.Sprintf("<key-%d-hash>", i+1))
	}
	ids := 0
	for _, id := range anyID.FindAllString(text, -1) {
		if _, ok := named[id]; !ok && !strings.HasSuffix(id, "-0000-4000-8000-000000000000") {
			ids++
			name(id, fmt.Sprintf("<id-%d>", ids))
		}
	}
	var instances []string
	for _, m := range instanceName.FindAllStringSubmatch(text, -1) {
		if _, ok := named[m[0]]; !ok {
			as := fmt.Sprintf("<instance-%d>", len(instances)+1)
			instances = append(instances, as+" is "+m[1]+"<random>")
			name(m[0], as)
			// The session's name in a message ends the same way.
			name(m[2], fmt.Sprintf("<random-%d>", len(instances)))
		}
	}
	for _, key := range workspaceKey.FindAllString(text, -1) {
		name(key, "w-<workspace>")
	}
	// The longest first: one value can be part of another.
	for _, value := range slices.SortedFunc(maps.Keys(named), func(a, b string) int { return len(b) - len(a) }) {
		text = strings.ReplaceAll(text, value, named[value])
	}
	text = strings.ReplaceAll(text, w.niwa, "<niwa>")
	text = strings.ReplaceAll(text, w.base, "<base>")
	for _, v := range volatileLaunch {
		text = v.re.ReplaceAllString(text, v.with)
	}
	return append(instances, strings.Split(text, "\n")...)
}

// change is the lines that turn from into to: each line taken away under a
// minus, then each added under a plus. Where little is left of from, as when a
// command refuses, it's all of to, each line under an equals sign.
func change(from, to []string) []string {
	var lines []string
	for _, l := range difference(from, to) {
		lines = append(lines, "- "+l)
	}
	for _, l := range difference(to, from) {
		lines = append(lines, "+ "+l)
	}
	if len(to) < len(lines) {
		lines = nil
		for _, l := range to {
			lines = append(lines, "= "+l)
		}
	}
	return lines
}

// difference is the lines of a that b doesn't have as often.
func difference(a, b []string) []string {
	have := map[string]int{}
	for _, l := range b {
		have[l]++
	}
	var lines []string
	for _, l := range a {
		if have[l] > 0 {
			have[l]--
			continue
		}
		lines = append(lines, l)
	}
	return lines
}

// readSections reads a recording: under each line "== name", its lines.
func readSections(t *testing.T, path string) map[string][]string {
	t.Helper()
	data, err := os.ReadFile(path)
	must(t, err)
	sections := map[string][]string{}
	name := ""
	for _, l := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		if s, ok := strings.CutPrefix(l, "== "); ok {
			name = s
			if _, ok := sections[name]; ok {
				t.Errorf("%s holds the section %q twice", path, name)
			}
			sections[name] = nil
			continue
		}
		sections[name] = append(sections[name], l)
	}
	return sections
}

func writeSections(t *testing.T, path string, order []string, sections map[string][]string) {
	t.Helper()
	var b strings.Builder
	for _, name := range order {
		b.WriteString("== " + name + "\n")
		for _, l := range sections[name] {
			b.WriteString(l + "\n")
		}
	}
	must(t, os.MkdirAll(filepath.Dir(path), 0o755))
	must(t, os.WriteFile(path, []byte(b.String()), 0o644))
}
