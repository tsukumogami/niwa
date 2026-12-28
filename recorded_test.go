package niwa_test

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
	"github.com/tsukumogami/niwa/internal/workspace"
)

var record = flag.Bool("record", false, "write testdata/recorded from the niwa this checkout builds instead of comparing with it")

// buildTool builds pkg of this module into a temporary directory of the test's
// own and returns the binary's path.
func buildTool(t *testing.T, pkg string, args ...string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), filepath.Base(pkg))
	must(t, goBuild(bin, pkg, args...))
	return bin
}

func goBuild(bin, pkg string, args ...string) error {
	cmd := exec.Command("go", append(append([]string{"build", "-o", bin}, args...), pkg)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("building %s: %w\n%s", pkg, err, out)
	}
	return nil
}

// buildNiwa gives niwa with the test build's seams, which let a run stop its
// ancestor walk at this process.
func buildNiwa(t *testing.T) string {
	t.Helper()
	return builtNiwa.path(t)
}

// buildStandIn gives the stand-in for Claude Code and Codex.
func buildStandIn(t *testing.T) string {
	t.Helper()
	return builtStandIn.path(t)
}

// niwaEnv is the whole environment of a buildNiwa binary run on w: the
// fixture's, and the variable that stops the binary's ancestor walk at this
// process, so it never reads what started the test.
func niwaEnv(w *fixturews.Workspace) []string {
	return append(homedEnv(w), fmt.Sprintf("NIWA_TEST_ANCESTRY_STOP_PID=%d", os.Getpid()))
}

// recordsHomeVar names the home a buildNiwa binary looks for the agents'
// session records under, since HOME doesn't.
const recordsHomeVar = "NIWA_TEST_CALLER_RECORDS_HOME"

// homedEnv is the fixture's environment, with its home as the one for session
// records too.
func homedEnv(w *fixturews.Workspace) []string {
	return append(w.Env(), recordsHomeVar+"="+w.Home)
}

// The niwa a test runs on a fixture, and the test itself, look for session
// records in the fixture's home.
func TestSessionRecordsAreTheFixtures(t *testing.T) {
	w := fixturews.New(t)
	if env, want := niwaEnv(w), recordsHomeVar+"="+w.Home; !slices.Contains(env, want) {
		t.Errorf("niwa runs on a fixture with %q, want %s in it", env, want)
	}
	w.Use(t)
	if got := removalpass.CallerRecordsHome(); got != w.Home {
		t.Errorf("the test looks for session records under %q, want %q", got, w.Home)
	}
}

// result is what one run of a program left.
type result struct {
	stdout, stderr string
	exit           int
}

// run runs a program in dir with env as its whole environment.
func run(t *testing.T, dir string, env []string, bin string, args ...string) result {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir, cmd.Env = dir, env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("running %s %s: %v", bin, strings.Join(args, " "), err)
	}
	return result{stdout.String(), stderr.String(), cmd.ProcessState.ExitCode()}
}

// TestReadCommandsMatchTheRecording runs the read commands on the fixture
// workspace and compares what each prints and its exit status with
// testdata/recorded, which holds what they printed while the code behind them
// was still part of the command package. The recording holds a placeholder for
// each temporary path, host fact and time of the run.
func TestReadCommandsMatchTheRecording(t *testing.T) {
	niwa := buildNiwa(t)
	verdict := func(instance string) []string { return []string{"reap", "--verdict-only", "--json", instance} }
	check := func(id, dir string, points ...string) []string {
		args := []string{"authority", "check", "--json", "--session", id, "-C", dir}
		for _, p := range points {
			args = append(args, "--point", p)
		}
		return args
	}
	// lock holds s's instance lock for the case, as another program would.
	lock := func(session func(*fixturews.Workspace) fixturews.Session) func(*testing.T, *fixturews.Workspace) {
		return func(t *testing.T, w *fixturews.Workspace) {
			release, err := filelock.TryFileLock(workspace.InstanceLockPath(w.Home, session(w).Dir), "another holder (pid 1)")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(release)
		}
	}
	running := func(w *fixturews.Workspace) fixturews.Session { return w.Running }
	stopped := func(w *fixturews.Workspace) fixturews.Session { return w.Stopped }
	other := func(w *fixturews.Workspace) fixturews.Session { return w.OtherSession }
	// damage adds an instance no session record names, and a session record
	// that can't be read.
	damage := func(t *testing.T, w *fixturews.Workspace) {
		w.AddInstance(t, w.Root, "fixture-unnamed")
		w.DamageRecord(t, w.Root)
	}
	root := func(w *fixturews.Workspace) string { return w.Root }
	for _, c := range []struct {
		name  string
		setup func(*testing.T, *fixturews.Workspace)
		dir   func(*fixturews.Workspace) string
		args  func(*fixturews.Workspace) []string
	}{
		{"sessions", nil, root, func(*fixturews.Workspace) []string { return []string{"sessions", "--json"} }},
		{"authority-check", nil, func(w *fixturews.Workspace) string { return w.Running.Dir }, func(w *fixturews.Workspace) []string {
			return []string{"authority", "check", "--json", "--session", w.Running.ID, "-C", w.Running.Dir}
		}},
		{"authority-check-stopped", nil, root, func(w *fixturews.Workspace) []string { return check(w.Stopped.ID, w.Stopped.Dir) }},
		{"authority-check-other", nil, root, func(w *fixturews.Workspace) []string { return check(w.OtherSession.ID, w.OtherSession.Dir) }},
		{"authority-check-points", nil, root, func(w *fixturews.Workspace) []string {
			return check(w.Running.ID, w.Running.Dir, "merge-pr", "close", "cut-release", "review")
		}},
		{"authority-check-unknown", nil, root, func(w *fixturews.Workspace) []string {
			return check("99999999-0000-4000-8000-000000000009", w.Running.Dir, "merge-pr")
		}},
		{"reap-verdict-only", nil, root, func(*fixturews.Workspace) []string { return []string{"reap", "--verdict-only", "--json"} }},
		{"verdict-running", nil, root, func(w *fixturews.Workspace) []string { return verdict(w.Running.Instance) }},
		{"verdict-stopped", nil, root, func(w *fixturews.Workspace) []string { return verdict(w.Stopped.Instance) }},
		{"verdict-other", nil, func(w *fixturews.Workspace) string { return w.Other }, func(w *fixturews.Workspace) []string { return verdict(w.OtherSession.Instance) }},
		{"verdict-running-locked", lock(running), root, func(w *fixturews.Workspace) []string { return verdict(w.Running.Instance) }},
		{"verdict-stopped-locked", lock(stopped), root, func(w *fixturews.Workspace) []string { return verdict(w.Stopped.Instance) }},
		{"verdict-other-locked", lock(other), func(w *fixturews.Workspace) string { return w.Other }, func(w *fixturews.Workspace) []string { return verdict(w.OtherSession.Instance) }},
		{"verdict-damaged-named", damage, root, func(w *fixturews.Workspace) []string { return verdict(w.Stopped.Instance) }},
		{"verdict-damaged-unnamed", damage, root, func(*fixturews.Workspace) []string { return verdict("fixture-unnamed") }},
		{"verdict-no-instance", nil, root, func(*fixturews.Workspace) []string { return verdict("fixture-absent") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := fixturews.New(t)
			if c.setup != nil {
				c.setup(t, w)
			}
			args := c.args(w)
			r := run(t, c.dir(w), niwaEnv(w), niwa, args...)
			got := placeholders(fmt.Sprintf("niwa %s\nexit %d\n--- standard output\n%s--- standard error\n%s", strings.Join(args, " "), r.exit, r.stdout, r.stderr), w)
			path := filepath.Join("testdata", "recorded", c.name+".txt")
			if *record {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if got != string(want) {
				t.Errorf("niwa %s printed\n%s\nrecorded\n%s", strings.Join(args, " "), got, want)
			}
		})
	}
}

// volatile is what differs from one run or one host to the next: when the
// verdict's mark would be written and by which build.
var volatile = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`"marked_at": "[^"]+"`), `"marked_at": "<time>"`},
	{regexp.MustCompile(`"niwa": "[^"]+"`), `"niwa": "<version>"`},
}

// placeholders replaces every volatile value and the fixture's temporary
// directory.
func placeholders(s string, w *fixturews.Workspace) string {
	s = strings.ReplaceAll(s, filepath.Dir(w.Root), "<base>")
	for _, v := range volatile {
		s = v.re.ReplaceAllString(s, v.with)
	}
	// A verdict read visits a workspace's instances in a random order, so its
	// units are compared in the order of their names.
	units := unit.FindAllString(s, -1)
	slices.Sort(units)
	return unit.ReplaceAllStringFunc(s, func(string) string {
		first := units[0]
		units = units[1:]
		return first
	})
}

// unit is one element of the document's units, without the comma after it.
// Its first member is the instance's name.
var unit = regexp.MustCompile(`(?m)^    \{\n      "instance": .*\n(?:      .*\n)*    \}`)
