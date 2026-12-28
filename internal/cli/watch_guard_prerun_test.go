package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/watch"
)

// A review or document session runs the `niwa watch guard-*` hooks on its tool
// calls and reads what a refusing one prints. So a guard prints only its own
// answer, and it never starts, replaces or stops the session watcher.

const (
	guardHelperArgsEnv    = "NIWA_TEST_GUARD_HELPER_ARGS"
	guardHelperHomeEnv    = "NIWA_TEST_GUARD_HELPER_HOME"
	guardHelperTouchedEnv = "NIWA_TEST_GUARD_HELPER_TOUCHED"
)

// TestGuardHelperProcess isn't a test of its own: started by runNiwaCommand in
// a child process, it runs the niwa command line it is given, since a guard
// ends its process. The watcher functions are replaced by ones that write down
// that they ran.
func TestGuardHelperProcess(t *testing.T) {
	line := os.Getenv(guardHelperArgsEnv)
	if line == "" {
		return
	}
	var args []string
	if err := json.Unmarshal([]byte(line), &args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(97)
	}
	// TestMain gave this process a home of its own.
	os.Setenv("HOME", os.Getenv(guardHelperHomeEnv))
	touched := func(name string) error {
		return os.WriteFile(filepath.Join(os.Getenv(guardHelperTouchedEnv), name), nil, 0o600)
	}
	installedNiwaVersion = func() string { return "v0.66.0" }
	probeWatcherVersion = func(int) (string, error) { return "0.59.1", nil }
	readWatcherProcess = func(int) (string, []string, error) {
		return "/proc/4242/exe", []string{"/opt/niwa-0.59.1/niwa", "observe", "run"}, nil
	}
	spawnObserver = func(string) error { return touched("started") }
	stopWatcher = func(int) error { return touched("stopped") }
	rootCmd.SetArgs(args)
	Execute()
	os.Exit(0)
}

// niwaRun is what one command printed, how it ended, and which of "started"
// and "stopped" it did to the session watcher.
type niwaRun struct {
	stdout, stderr string
	code           int
	watcher        []string
}

func runNiwaCommand(t *testing.T, home, cwd, stdin string, args ...string) niwaRun {
	t.Helper()
	line, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	touched := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestGuardHelperProcess$", "-test.count=1")
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(), guardHelperArgsEnv+"="+string(line), guardHelperTouchedEnv+"="+touched,
		guardHelperHomeEnv+"="+home, "TMPDIR="+t.TempDir())
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	var exit *exec.ExitError
	if err := cmd.Run(); err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	run := niwaRun{stdout: stdout.String(), stderr: stderr.String(), code: cmd.ProcessState.ExitCode()}
	entries, err := os.ReadDir(touched)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		run.watcher = append(run.watcher, e.Name())
	}
	return run
}

// guardHost is a home and a workspace with one instance.
type guardHost struct{ home, root, inst string }

func newGuardHost(t *testing.T) guardHost {
	t.Helper()
	home, root := noticeWorkspace(t)
	inst := filepath.Join(root, "inst")
	writeTestFile(t, filepath.Join(inst, ".niwa", "instance.json"), "{}")
	return guardHost{home: home, root: root, inst: inst}
}

// The tool list's hook refuses every tool, listed or not, in a session whose
// environment doesn't turn attachments off.
func TestGuardToolsNeedsAttachmentsOff(t *testing.T) {
	h := newGuardHost(t)
	for value, want := range map[string]int{"1": 0, "true": 0, "0": 2, "false": 2, "": 2} {
		t.Setenv(watch.AttachmentsOffEnv, value)
		run := runNiwaCommand(t, h.home, h.inst, h.payload(t, "TaskList", nil), "watch", "guard-tools")
		if run.code != want || (want == 2) != strings.Contains(run.stderr, "runs without "+watch.AttachmentsOffEnv) {
			t.Errorf("%q: exit %d, stderr %q, want exit %d", value, run.code, run.stderr, want)
		}
	}
	if err := os.Unsetenv(watch.AttachmentsOffEnv); err != nil {
		t.Fatal(err)
	}
	if run := runNiwaCommand(t, h.home, h.inst, h.payload(t, "TaskList", nil), "watch", "guard-tools"); run.code != 2 {
		t.Errorf("unset: exit %d, want 2", run.code)
	}
}

// The hook refuses every tool in a session that has a credential-shaped
// variable, set to a value or empty, whose name isn't on its list. It names
// the variable, the line to run and what to do for passes run from a schedule,
// and never shows a value.
func TestGuardToolsNeedsCredentialsListed(t *testing.T) {
	h := newGuardHost(t)
	t.Setenv(watch.AttachmentsOffEnv, "1")
	t.Setenv("NIWA_REAP_KEY", watchSecretFake)
	t.Setenv("ANTHROPIC_API_KEY", watchSecretFake)
	for name, tc := range map[string]struct {
		set    map[string]string
		listed string
		args   []string
		want   string // "" when the tool is allowed
	}{
		"none":                 {nil, "", nil, ""},
		"listed":               {map[string]string{"FOO_TOKEN": watchSecretFake}, "BAR_KEY FOO_TOKEN", nil, ""},
		"not listed":           {map[string]string{"FOO_TOKEN": watchSecretFake}, "BAR_KEY", nil, "\n  FOO_TOKEN= niwa watch --once\n"},
		"empty and not listed": {map[string]string{"FOO_TOKEN": ""}, "BAR_KEY", nil, "\n  FOO_TOKEN= niwa watch --once\n"},
		"two":                  {map[string]string{"FOO_TOKEN": watchSecretFake, "BAR_KEY": watchSecretFake}, "NIWA_CALLER_KEY", nil, "\n  BAR_KEY= FOO_TOKEN= niwa watch --once\n"},
		"a longer name listed": {map[string]string{"FOO_TOKEN": watchSecretFake}, "MY_FOO_TOKEN", nil, "\n  FOO_TOKEN= niwa watch --once\n"},
		"no list":              {map[string]string{"FOO_TOKEN": watchSecretFake}, "", nil, "\n  FOO_TOKEN= niwa watch --once\n"},
		"a document":           {map[string]string{"FOO_TOKEN": watchSecretFake}, "", []string{"--document"}, "\n  FOO_TOKEN= niwa watch --once\n"},
		"no Bash":              {map[string]string{"FOO_TOKEN": watchSecretFake}, "", []string{"--no-bash"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(watch.WithheldNamesEnv, tc.listed)
			for n, v := range tc.set {
				t.Setenv(n, v)
			}
			run := runNiwaCommand(t, h.home, h.inst, h.payload(t, "TaskList", nil), append([]string{"watch", "guard-tools"}, tc.args...)...)
			if strings.Contains(run.stdout+run.stderr, watchSecretFake) {
				t.Error("the hook printed a value")
			}
			if tc.want == "" {
				if run.code != 0 {
					t.Errorf("exit %d, stderr %q, want the tool allowed", run.code, run.stderr)
				}
				return
			}
			if run.code != 2 || !strings.Contains(run.stderr, tc.want) {
				t.Errorf("exit %d, stderr %q, want exit 2 and the line %q", run.code, run.stderr, tc.want)
			}
			for _, part := range []string{"discard this session with niwa watch discard", "From a schedule: set the same in the environment"} {
				if !strings.Contains(run.stderr, part) {
					t.Errorf("stderr %q doesn't say %q", run.stderr, part)
				}
			}
			again := "once the pull request's head moves"
			if slices.Contains(tc.args, "--document") {
				again = "accepted again in a new commit"
			}
			if !strings.Contains(run.stderr, again) {
				t.Errorf("stderr %q doesn't say when the session is staged again (%q)", run.stderr, again)
			}
		})
	}
}

// Only the refusal of a review with an older list says its commit is staged
// again: a document isn't, and neither is a review this niwa staged.
func TestGuardToolsSaysWhenTheSessionIsStagedAgain(t *testing.T) {
	const sameCommit = "stages that commit again"
	current := strings.Join(namesWithheldFromCommands(nil), " ")
	for name, tc := range map[string]struct {
		listed   string
		document bool
		want     string
	}{
		"an older list":           {"NIWA_CALLER_KEY", false, sameCommit},
		"this niwa's list":        {current, false, freshReviewAfterDiscard},
		"a document, older list":  {"NIWA_CALLER_KEY", true, "accepted again in a new commit"},
		"a document, this niwa's": {current, true, "accepted again in a new commit"},
	} {
		got := unlistedCredentialsText([]string{"FOO_TOKEN"}, tc.listed, tc.document)
		if !strings.Contains(got, tc.want) || strings.Contains(got, sameCommit) != (tc.want == sameCommit) {
			t.Errorf("%s: %q, want it to say %q", name, got, tc.want)
		}
	}
}

// The refusal gives a command only for names a shell can assign, and nothing to
// set for a name every newly staged session has on its list.
func TestGuardToolsAdviceFitsTheName(t *testing.T) {
	const byHand, schedule, takeOut = " niwa watch --once", "From a schedule", "take it out of the environment"
	h := newGuardHost(t)
	t.Setenv(watch.AttachmentsOffEnv, "1")
	for name, tc := range map[string]struct {
		set       []string
		has, lack []string
	}{
		"a shell can't set it": {[]string{"my.api_key"}, []string{"(my.api_key)", takeOut}, []string{byHand, schedule, "my.api_key="}},
		"both kinds": {[]string{"FOO_TOKEN", "ODD.NAME_KEY"},
			[]string{"(FOO_TOKEN, ODD.NAME_KEY)", "\n  FOO_TOKEN= niwa watch --once\n", schedule, "Setting ODD.NAME_KEY for a pass doesn't help"},
			[]string{"ODD.NAME_KEY="}},
		"staged before niwa listed it": {[]string{"CLAUDE_CODE_MESSAGING_TOKEN"},
			[]string{"(CLAUDE_CODE_MESSAGING_TOKEN)", "discard this session with niwa watch discard",
				"if it has no draft for the pull request's current commit, a later pass stages that commit again", "leave the file there"},
			[]string{byHand, schedule, takeOut}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(watch.WithheldNamesEnv, "NIWA_CALLER_KEY")
			for _, n := range tc.set {
				t.Setenv(n, watchSecretFake)
			}
			run := runNiwaCommand(t, h.home, h.inst, h.payload(t, "Bash", map[string]string{"command": "ls"}), "watch", "guard-tools")
			if run.code != 2 || strings.Contains(run.stdout+run.stderr, watchSecretFake) {
				t.Errorf("exit %d, want 2 and no value printed", run.code)
			}
			for _, s := range tc.has {
				if !strings.Contains(run.stderr, s) {
					t.Errorf("stderr %q doesn't say %q", run.stderr, s)
				}
			}
			for _, s := range tc.lack {
				if strings.Contains(run.stderr, s) {
					t.Errorf("stderr %q says %q", run.stderr, s)
				}
			}
		})
	}
}

func (h guardHost) payload(t *testing.T, tool string, input map[string]string) string {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse", "tool_name": tool, "tool_input": input, "cwd": h.inst,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// guardCall is a guard's command line with a payload it refuses and one it
// allows.
type guardCall struct {
	args            []string
	refused, allows string
}

func guardCalls(t *testing.T, h guardHost) map[string]guardCall {
	t.Helper()
	return map[string]guardCall{
		"guard-bash": {
			refused: h.payload(t, "Bash", map[string]string{"command": "niwa retask one"}),
			allows:  h.payload(t, "Bash", map[string]string{"command": "ls"}),
		},
		"guard-tools": {
			refused: h.payload(t, "WebFetch", map[string]string{"url": "https://example.com"}),
			allows:  h.payload(t, "TaskList", nil),
		},
		"guard-skill": {
			args:    []string{"--root", h.inst, "--plugin", "docs"},
			refused: h.payload(t, "Skill", map[string]string{"skill": "other:brief"}),
			allows:  h.payload(t, "Skill", map[string]string{"skill": "docs:brief"}),
		},
	}
}

// TestWatchGuardsAreRegisteredAsGuards: every `niwa watch guard-*` command is
// in watchGuardCmds, which the root's hook reads, and the cases below cover
// each of them.
func TestWatchGuardsAreRegisteredAsGuards(t *testing.T) {
	var named, registered []string
	for _, c := range watchCmd.Commands() {
		if strings.HasPrefix(c.Name(), "guard-") {
			named = append(named, c.Name())
			if !isWatchGuardCommand(c) {
				t.Errorf("niwa watch %s isn't in watchGuardCmds; register it with addWatchGuards", c.Name())
			}
		} else if isWatchGuardCommand(c) {
			t.Errorf("niwa watch %s counts as a guard", c.Name())
		}
	}
	for _, c := range watchGuardCmds {
		registered = append(registered, c.Name())
	}
	calls := guardCalls(t, newGuardHost(t))
	for _, name := range named {
		if _, ok := calls[name]; !ok {
			t.Errorf("guardCalls has no case for niwa watch %s", name)
		}
	}
	slices.Sort(named)
	slices.Sort(registered)
	if len(named) == 0 || !slices.Equal(named, registered) || len(calls) != len(named) {
		t.Errorf("guards by name %v, registered %v, %d cases", named, registered, len(calls))
	}
}

// unreadable takes every permission from path until the test ends.
func unreadable(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, info.Mode().Perm()) })
}

// TestWatchGuardsPrintOnlyTheirAnswer runs every guard, on a call it refuses
// and one it allows, on hosts where another niwa command has something to say
// or to do first. Each answer is the one the guard gives on a host with
// nothing to report. No guard reads a configuration file, so one that can't be
// read or parsed changes nothing either.
func TestWatchGuardsPrintOnlyTheirAnswer(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file with no permissions")
	}
	watched := func(t *testing.T, h guardHost) {
		if err := os.Rename(filepath.Join(watchedHome(t), ".niwa"), filepath.Join(h.home, ".niwa")); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(watch.AttachmentsOffEnv, "1") // as in every session
	workspaceFile := func(h guardHost) string { return filepath.Join(h.root, ".niwa", "workspace.toml") }
	hosts := []struct {
		name string
		set  func(t *testing.T, h guardHost)
		// says is how the line another command prints there starts, and does
		// what that command does to the watcher.
		says string
		does []string
	}{
		{"nothing to report", func(*testing.T, guardHost) {}, "", nil},
		{"a failing watch schedule", func(t *testing.T, h guardHost) {
			installNoticeSchedule(t, h.home, h.root)
			recordNoticePasses(t, h.home, h.root, "boom", failures(3)...)
		}, "niwa: watch has failed 3 passes in a row", nil},
		{"a watched folder that can't be read", func(t *testing.T, h guardHost) {
			watched(t, h)
			unreadable(t, hostdir.ObserverWatchedDir(h.home))
		}, observerRestartFailedLine, nil},
		{"no watcher running", watched, observerRestartedLine, []string{"started"}},
		{"an older watcher running", func(t *testing.T, h guardHost) {
			watched(t, h)
			release, err := filelock.TryFileLock(hostdir.ObserverLockPath(h.home), "niwa observe run 4242")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(release)
		}, "niwa: replaced the session watcher", []string{"started", "stopped"}},
		{"a workspace file that can't be read", func(t *testing.T, h guardHost) {
			unreadable(t, workspaceFile(h))
		}, "", nil},
		{"a workspace file that doesn't parse", func(t *testing.T, h guardHost) {
			writeTestFile(t, workspaceFile(h), "this is [not toml")
		}, "", nil},
	}
	for _, host := range hosts {
		t.Run(host.name, func(t *testing.T) {
			h := newGuardHost(t)
			host.set(t, h)
			spawned := func() bool {
				_, err := os.Lstat(hostdir.ObserverSpawnedPath(h.home))
				if err != nil && !errors.Is(err, fs.ErrNotExist) {
					t.Fatal(err)
				}
				return err == nil
			}
			for name, call := range guardCalls(t, h) {
				args := append([]string{"watch", name}, call.args...)
				refused := runNiwaCommand(t, h.home, h.inst, call.refused, args...)
				if refused.code != 2 || refused.stdout != "" || !strings.HasPrefix(refused.stderr, "niwa watch") || strings.Count(refused.stderr, "\n") != 1 {
					t.Errorf("%s refusing: exit %d, stdout %q, stderr %q; want exit 2 and only its reason", name, refused.code, refused.stdout, refused.stderr)
				}
				allowed := runNiwaCommand(t, h.home, h.inst, call.allows, args...)
				if allowed.code != 0 || allowed.stderr != "" {
					t.Errorf("%s allowing: exit %d, stderr %q; want exit 0 and nothing", name, allowed.code, allowed.stderr)
				}
				undecided := runNiwaCommand(t, h.home, h.inst, "not a payload", args...)
				if undecided.code == 0 || undecided.stdout != "" || !strings.HasPrefix(undecided.stderr, "niwa watch") || strings.Count(undecided.stderr, "\n") != 1 {
					t.Errorf("%s with a payload it can't read: exit %d, stdout %q, stderr %q; want a refusal and only its reason", name, undecided.code, undecided.stdout, undecided.stderr)
				}
				for _, r := range []niwaRun{refused, allowed, undecided} {
					if len(r.watcher) != 0 || spawned() {
						t.Errorf("%s touched the session watcher: %v", name, r.watcher)
					}
				}
			}
			// Last, since it may start a watcher: the host does make another
			// command speak or act.
			other := runNiwaCommand(t, h.home, h.inst, "", "observe", "log")
			if host.says == "" {
				if other.stderr != "" {
					t.Errorf("niwa observe log printed %q, want nothing", other.stderr)
				}
			} else if !strings.HasPrefix(other.stderr, host.says) {
				t.Errorf("niwa observe log printed %q, want a line starting %q", other.stderr, host.says)
			}
			if !slices.Equal(other.watcher, host.does) {
				t.Errorf("niwa observe log did %v to the watcher, want %v", other.watcher, host.does)
			}
		})
	}
}
