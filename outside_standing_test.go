package niwa_test

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/checkrun"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
)

// place is where a test runs a program: the shell that starts it is gone, so
// its parent is whatever adopts orphans. That is process 1 or a login's own
// systemd, unless what runs the tests adopts them itself (see
// needsNobodyAbove).
type place struct {
	terminal bool     // with a pseudo-terminal as its controlling terminal, or none
	agent    string   // the program that starts it, when not the shell
	dir      string   // its working directory
	env      []string // added to the fixture's environment; with an agent, the agent alone has it
	hooked   bool     // with niwa's test variables set
}

// hooks sets niwa's test variables and becomes the program: a caller with a
// terminal, and an ancestor walk that stops at the program's parent.
const hooks = `NIWA_TEST_CALLER_TERMINAL=1 NIWA_TEST_ANCESTRY_STOP_PID=$PPID exec "$0" "$@"`

// script is the program that gives another a pseudo-terminal.
var script = "/usr/bin/script"

// scripted is the command that has a shell run line with a pseudo-terminal
// as its controlling terminal.
func scripted(line string) []string {
	if runtime.GOOS == "darwin" {
		return []string{script, "-q", "/dev/null", "/bin/sh", "-c", line}
	}
	return []string{script, "-qec", line, "/dev/null"}
}

// needsTerminal ends t when the host gives no pseudo-terminal. It is asked
// before a program runs at one, so that a program that fails there is never
// taken for a host without one.
func needsTerminal(t testing.TB) {
	t.Helper()
	command := scripted("test -t 1")
	if err := exec.Command(command[0], command[1:]...).Run(); err != nil {
		checkrun.DidNotRun(t, "standing-terminal", checkrun.NoPTY)
	}
}

// procRoot is where the process table is mounted.
const procRoot = "/proc"

// climb prints the ids of the processes above one, process 1 included, whose
// parent is 0. Its arguments are the process table and the process to start
// at, which is itself when that is empty. It leaves out the ones in the same
// session, which are from's shells: they end with the program, and the test
// reads the others after that.
const climb = `table=$1
look() { while read -r k v; do case $k in PPid:) up=$v ;; NSsid:) in=$v ;; esac; done <"$table/$1/status"; }
look "${2:-$$}" || exit 1
own=$in
while [ "$up" -gt 0 ]; do
	p=$up
	look "$p" || exit 1
	[ "$in" = "$own" ] || echo "$p"
done`

// needsNobodyAbove ends t when a program that from runs has an agent session
// above it, or a process that could be one. On Linux a process can adopt its
// orphaned descendants, as test runners do, and one that a session started
// puts the session above the program, where niwa rightly finds it. The test
// looks for itself: asked through niwa's own walk, a fault there would end the
// test that shows it.
func needsNobodyAbove(t testing.TB, w *fixturews.Workspace) {
	t.Helper()
	if runtime.GOOS != "linux" {
		return // Only process 1 adopts orphans.
	}
	if found := signAbove(t, w, procRoot, ""); found != "" {
		t.Log(found)
		checkrun.DidNotRun(t, "standing-alone", checkrun.SessionAbove)
	}
}

// signAbove is the first sessionSign among the processes above process pid of
// the process table at table, or above a program that from runs when pid is
// empty. It is "" when there is none.
func signAbove(t testing.TB, w *fixturews.Workspace, table, pid string) string {
	t.Helper()
	r := from(t, place{dir: w.Root}, w, "/bin/sh", "-c", climb, "climb", table, pid)
	if r.exit != 0 || r.stderr != "" {
		return "the processes above couldn't be followed: " + r.stderr
	}
	for _, above := range strings.Fields(r.stdout) {
		if found := sessionSign(table, above); found != "" {
			return found
		}
	}
	return ""
}

// agentVariables are the variables niwa knows a process of an agent session
// by, copied here, like the programs in sessionSign, so that the test looks
// for itself. One that niwa learns and this list lacks makes the cases fail
// below a session, never skip.
var agentVariables = []string{"CLAUDE_CODE_SESSION_ID", "CLAUDE_JOB_DIR", "CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", config.CallerKeyEnv}

// variables reads what process pid of the process table at table started with.
func variables(table, pid string) ([]byte, error) {
	return os.ReadFile(filepath.Join(table, pid, "environ"))
}

// sessionSign is what makes process pid of the process table at table one of
// an agent session, or keeps the test from telling, and "" when nothing does.
// Of the processes niwa passes over because it can't read them, the test
// passes over only another user's and the login's own systemd. It names the
// process and at most a variable, never a value or a command line.
func sessionSign(table, pid string) string {
	proc := func(name string) string { return filepath.Join(table, pid, name) }
	status, err := os.ReadFile(proc("status"))
	if err != nil {
		return "process " + pid + ", above the program, can't be read"
	}
	fields := map[string]string{}
	for _, line := range strings.Split(string(status), "\n") {
		k, v, _ := strings.Cut(line, ":")
		fields[k] = strings.TrimSpace(v)
	}
	who := fmt.Sprintf("process %s (%q), above the program,", pid, fields["Name"])

	exe, _ := os.Readlink(proc("exe"))
	cmdline, _ := os.ReadFile(proc("cmdline"))
	argv0, _, _ := strings.Cut(string(cmdline), "\x00")
	for _, name := range []string{fields["Name"], argv0, strings.TrimSuffix(exe, " (deleted)")} {
		if base := filepath.Base(name); base == "claude" || base == "codex" {
			return who + " is an agent"
		}
	}
	if strings.HasSuffix(filepath.Dir(exe), "/claude/versions") {
		return who + " is an agent"
	}

	env, err := variables(table, pid)
	uids := strings.Fields(fields["Uid"]) // Real, effective, saved and file system.
	switch {
	case err == nil:
	case len(uids) > 1 && uids[1] != strconv.Itoa(os.Geteuid()):
		return "" // Another user's process, as process 1 is on most hosts.
	case fields["Name"] == "systemd" && fields["PPid"] == "1":
		// The login's own, which adopts orphans in a plain shell and whose
		// variables the kernel withholds. niwa finds no sign of a session in
		// it and goes on above it, so the cases hold below it. Where niwa
		// answers otherwise, they have to fail, not be skipped.
		return ""
	default:
		// niwa passes over some of these: one that holds a capability niwa
		// lacks, as process 1 of a container that runs as this user can, and,
		// unless this user is root, one that isn't dumpable. The test doesn't
		// copy that rule. It can't tell whether such a process belongs to a
		// session, and would rather not run than report a wrong result. The
		// cost is that in a container like that the cases are skipped, or fail
		// with CI set, though niwa goes on above the process there.
		return who + " has variables that can't be read"
	}
	for _, entry := range strings.Split(string(env), "\x00") {
		if name, _, _ := strings.Cut(entry, "="); slices.Contains(agentVariables, name) {
			return who + " started with " + name + " set"
		}
	}
	return ""
}

// from runs a program at at and returns what it left.
func from(t testing.TB, at place, w *fixturews.Workspace, bin string, args ...string) result {
	t.Helper()
	if at.terminal {
		needsTerminal(t)
	}
	dir := t.TempDir()
	file := func(name string) string { return filepath.Join(dir, name) }
	command := append([]string{bin}, args...)
	if at.hooked {
		command = append([]string{"/bin/sh", "-c", hooks}, command...)
	}
	if at.agent != "" {
		command = append(append([]string{at.agent, "/usr/bin/env", "-i"}, homedEnv(w)...), command...)
	}
	line := "'" + strings.Join(command, "' '") + "' >'" + file("stdout") + "' 2>'" + file("stderr") + "'; echo $? >'" + file("exit") + "'"
	command = []string{"/bin/sh", "-c", line}
	if at.terminal {
		command = scripted(line)
	}

	// The shell leaves the program to a child of its own and exits, and the
	// child waits until the shell is gone: with its parent changing under it, a
	// walk could find no way up. The child's end closes ended.
	start, started, err := os.Pipe()
	must(t, err)
	defer start.Close()
	defer started.Close()
	over, ended, err := os.Pipe()
	must(t, err)
	defer over.Close()
	defer ended.Close()
	sh := exec.Command("/bin/sh", append([]string{"-c", `(read -r _ <&3; exec 3<&-; "$0" "$@") &`}, command...)...)
	sh.Dir, sh.Env = at.dir, append(homedEnv(w), at.env...)
	sh.ExtraFiles = []*os.File{start, ended}
	sh.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	must(t, sh.Run())
	must(t, ended.Close())
	must(t, started.Close())
	must(t, over.SetReadDeadline(time.Now().Add(2*time.Minute)))
	if _, err := io.ReadAll(over); err != nil {
		_ = syscall.Kill(-sh.Process.Pid, syscall.SIGKILL)
		t.Fatalf("waiting for %s %s: %v", bin, strings.Join(args, " "), err)
	}
	status, err := os.ReadFile(file("exit"))
	if err != nil {
		t.Fatalf("%s didn't run (at a pseudo-terminal: %t): %v", bin, at.terminal, err)
	}
	exit, err := strconv.Atoi(strings.TrimSpace(string(status)))
	must(t, err)
	return result{stdout: string(contents(t, file("stdout"))), stderr: string(contents(t, file("stderr"))), exit: exit}
}

// standIn builds the stand-in agent under Claude Code's name.
func standIn(t *testing.T) string {
	t.Helper()
	claude := filepath.Join(t.TempDir(), "claude")
	must(t, os.Rename(buildTool(t, "./testdata/agent"), claude))
	return claude
}

// The answers the outside program prints.
const (
	aPerson    = "a person"
	anAgent    = "an agent niwa can't identify"
	aSession   = "an agent in a session niwa dispatched"
	anUnknown  = "unknown"
	noTerminal = "no controlling terminal"
)

func answers(kind, session, evidence string, narrowed bool) string {
	return fmt.Sprintf("%s\nsession %q\nevidence %s\nnarrowed by the claim %t\n", kind, session, evidence, narrowed)
}

func narrowed(kind string) string { return answers(kind, "", "narrowed by the caller's claim", true) }

var processID = regexp.MustCompile(`process \d+ `)

// Wherever it runs and whatever it claims, the outside program gets what niwa
// works out or something narrower, and a build with niwa's test tag and
// variables gets nothing else.
func TestOutsideProgramStanding(t *testing.T) {
	p := judged(t)
	p.w.RecordCallerKey(t, p.w.Running)
	key := config.CallerKeyEnv + "=" + p.w.Running.CallerKey
	c, tagged := prepared(t), filepath.Join(t.TempDir(), "tagged")
	_, err := c.Go(t.Context(), nil, "build", "-tags", "niwa_functional", "-o", tagged, ".")
	must(t, err)

	session := answers(aSession, p.w.Running.ID, "caller key", false)
	inEnv := answers(anAgent, "", "CLAUDECODE is set", false)
	above := answers(anAgent, "", "process N is claude", false)
	person := answers(aPerson, "", "controlling terminal, no agent ancestor", false)
	nobody := answers(anUnknown, "", noTerminal, false)
	for _, c := range []struct {
		name string
		at   place
		// What a claim of none or person, of agent, and of unknown gives.
		person, agent, unknown string
		alone                  bool // right only with nobody above the program
	}{
		{"at a terminal", place{terminal: true}, person, narrowed(anAgent), narrowed(anUnknown), true},
		{"in a dispatched session", place{env: []string{key}}, session, session, narrowed(anUnknown), false},
		{"in a dispatched session, at a terminal", place{terminal: true, env: []string{key}}, session, session, narrowed(anUnknown), false},
		{"with an agent's variable", place{terminal: true, env: []string{"CLAUDECODE=1"}}, inEnv, inEnv, narrowed(anUnknown), false},
		{"under an agent, its variables removed", place{terminal: true, agent: standIn(t), env: []string{"CLAUDECODE=1", key}}, above, above, narrowed(anUnknown), false},
		{"with no terminal", place{}, nobody, nobody, nobody, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.alone {
				needsNobodyAbove(t, p.w)
			}
			c.at.dir = filepath.Dir(p.w.Root)
			for claim, want := range map[string]string{
				"none": c.person, "person": c.person, "agent": c.agent, "unknown": c.unknown, "operator": c.unknown,
			} {
				for _, program := range []struct {
					bin    string
					hooked bool
				}{{p.outside, false}, {tagged, true}} {
					at := c.at
					at.hooked = program.hooked
					got := from(t, at, p.w, program.bin, "-workspace", p.w.Root, "-standing", claim)
					got.stdout = processID.ReplaceAllString(got.stdout, "process N ")
					if got != (result{stdout: want}) {
						t.Errorf("claiming %s, with the test build and its variables %t, the program gave %+v\nwant it to print\n%s", claim, program.hooked, got, want)
					}
				}
			}
		})
	}
}

// A root that isn't absolute counts as none, wherever the program runs: even
// from the directory that holds the session's own record, no session is named.
func TestOutsideProgramStandingWithNoAbsoluteRoot(t *testing.T) {
	p := judged(t)
	p.w.RecordCallerKey(t, p.w.Running)
	key := config.CallerKeyEnv + "=" + p.w.Running.CallerKey
	for where, dir := range map[string]string{"in the workspace's root": p.w.Root, "in the folder above it": filepath.Dir(p.w.Root)} {
		for name, at := range map[string]place{
			"at a terminal":            {terminal: true, dir: dir},
			"in a dispatched session":  {dir: dir, env: []string{key}},
			"with an agent's variable": {dir: dir, env: []string{"CLAUDECODE=1"}},
		} {
			t.Run(name+", "+where, func(t *testing.T) {
				want := from(t, at, p.w, p.outside, "-standing", "none")
				if want.exit != 0 || want.stderr != "" || !strings.Contains(want.stdout, "\nsession \"\"\n") {
					t.Errorf("in %s with %q and no root, the program gave %+v, want no session named", dir, at.env, want)
				}
				for _, root := range []string{".", filepath.Base(p.w.Root), filepath.Join("..", filepath.Base(p.w.Root))} {
					if got := from(t, at, p.w, p.outside, "-workspace", root, "-standing", "none"); got != want {
						t.Errorf("in %s with %q and the root %s, the program gave %+v, and with none %+v", dir, at.env, root, got, want)
					}
				}
			})
		}
	}
}

// Asking changes nothing on disk. While a refresh has the configuration aside,
// no session is named, nothing makes the caller a person, and the
// configuration stays where it is.
func TestOutsideProgramStandingWritesNothing(t *testing.T) {
	p := judged(t)
	p.w.RecordCallerKey(t, p.w.Running)
	at := place{terminal: true, dir: p.w.Running.Dir, env: []string{config.CallerKeyEnv + "=" + p.w.Running.CallerKey}}
	ask := func(want string) {
		t.Helper()
		before := stamped(t, p.w)
		for _, claim := range []string{"none", "person"} {
			if got := from(t, at, p.w, p.outside, "-workspace", p.w.Root, "-standing", claim); got != (result{stdout: want}) {
				t.Errorf("claiming %s, the program gave %+v, want it to print\n%s", claim, got, want)
			}
		}
		if changed := changes(before, stamped(t, p.w), p.w); len(changed) != 0 {
			t.Errorf("the calls left\n%s", strings.Join(changed, "\n"))
		}
	}
	ask(answers(aSession, p.w.Running.ID, "caller key", false))
	aside := filepath.Join(p.w.Root, config.ConfigDir)
	must(t, os.Rename(aside, aside+".prev"))
	ask(answers(anAgent, "", "caller key identifies no session", false))
}

// niwa's own test build still stops its walk where the variable says: under an
// agent, niwa destroy is refused without it and goes ahead with it.
func TestNiwasTestBuildStopsItsWalk(t *testing.T) {
	p := judged(t)
	s := p.w.AddWorker(t)
	at := place{terminal: true, agent: standIn(t), dir: p.w.Root}
	if r := from(t, at, p.w, p.niwa, "destroy", s.Instance, "--force"); r.exit == 0 || !strings.Contains(r.stderr, "is claude") {
		t.Errorf("under an agent, niwa destroy gave %+v, want it refused for the agent", r)
	}
	if _, err := os.Stat(s.Dir); err != nil {
		t.Fatalf("the instance is gone: %v", err)
	}
	at.hooked = true
	if r := from(t, at, p.w, p.niwa, "destroy", s.Instance, "--force"); r.exit != 0 {
		t.Errorf("with the walk stopped below the agent, niwa destroy gave %+v", r)
	}
}

// ending is a test that records how DidNotRun ended it.
type ending struct {
	testing.TB
	skipped, failed string
}

func (e *ending) Skip(args ...any)  { e.skipped = fmt.Sprint(args...); runtime.Goexit() }
func (e *ending) Fatal(args ...any) { e.failed = fmt.Sprint(args...); runtime.Goexit() }

// Where the host gives no pseudo-terminal, a program that needs one isn't run
// and its test says so. One that needs none runs, and one that fails at a
// terminal is judged by what it left.
func TestAHostWithNoTerminal(t *testing.T) {
	w := fixturews.New(t)
	failing := func(t testing.TB, at place) result {
		at.dir = w.Root
		return from(t, at, w, "/bin/sh", "-c", "echo ran; exit 3")
	}
	if got := failing(t, place{terminal: true}); got != (result{stdout: "ran\n", exit: 3}) {
		t.Errorf("at a terminal, a program that fails gave %+v", got)
	}

	const line = "standing-terminal: did not run: no-pty"
	real := script
	t.Cleanup(func() { script = real })
	refuses := filepath.Join(t.TempDir(), "script")
	must(t, os.WriteFile(refuses, []byte("#!/bin/sh\nexit 1\n"), 0o755))
	for _, script = range []string{refuses, filepath.Join(t.TempDir(), "gone")} {
		if got := failing(t, place{}); got != (result{stdout: "ran\n", exit: 3}) {
			t.Errorf("with no terminal needed, the program gave %+v", got)
		}
		for _, ci := range []string{"true", ""} {
			t.Setenv("CI", ci)
			e, ran := &ending{TB: t}, false
			var over sync.WaitGroup
			over.Go(func() { failing(e, place{terminal: true}); ran = true })
			over.Wait()
			if ci == "" && (e.skipped != line || e.failed != "") ||
				ci != "" && (e.skipped != "" || !strings.HasPrefix(e.failed, line+"\n") || !strings.Contains(e.failed, checkrun.ListFile)) || ran {
				t.Errorf("with %s and CI=%q, the test was skipped with %q and failed with %q, and went on: %t", script, ci, e.skipped, e.failed, ran)
			}
		}
	}
}
