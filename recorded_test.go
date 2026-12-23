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

	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
)

var record = flag.Bool("record", false, "write testdata/recorded from the niwa this checkout builds instead of comparing with it")

// buildTool builds pkg of this module into a temporary directory and returns
// the binary's path.
func buildTool(t *testing.T, pkg string, args ...string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), filepath.Base(pkg))
	cmd := exec.Command("go", append(append([]string{"build", "-o", bin}, args...), pkg)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building %s: %v\n%s", pkg, err, out)
	}
	return bin
}

// buildNiwa builds niwa with the test build's seams, which let a run stop its
// ancestor walk at this process.
func buildNiwa(t *testing.T) string {
	t.Helper()
	return buildTool(t, "./cmd/niwa", "-tags", "niwa_functional")
}

// niwaEnv is the whole environment of a buildNiwa binary run on w: the
// fixture's, and the variable that stops the binary's ancestor walk at this
// process, so it never reads what started the test.
func niwaEnv(w *fixturews.Workspace) []string {
	return append(w.Env(), fmt.Sprintf("NIWA_TEST_ANCESTRY_STOP_PID=%d", os.Getpid()))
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

// TestReadCommandsMatchTheRecording runs three read commands on the fixture
// workspace and compares what each prints and its exit status with
// testdata/recorded, which holds what they printed while the sessions listing
// was still part of the command package. The recording holds a placeholder for
// each temporary path, host fact and time of the run.
func TestReadCommandsMatchTheRecording(t *testing.T) {
	niwa := buildNiwa(t)
	w := fixturews.New(t)
	for _, c := range []struct {
		name, dir string
		args      []string
	}{
		{"sessions", w.Root, []string{"sessions", "--json"}},
		{"authority-check", w.Running.Dir, []string{"authority", "check", "--json", "--session", w.Running.ID, "-C", w.Running.Dir}},
		{"reap-verdict-only", w.Root, []string{"reap", "--verdict-only", "--json"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := run(t, c.dir, niwaEnv(w), niwa, c.args...)
			got := placeholders(fmt.Sprintf("niwa %s\nexit %d\n--- standard output\n%s--- standard error\n%s", strings.Join(c.args, " "), r.exit, r.stdout, r.stderr), w)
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
				t.Errorf("niwa %s printed\n%s\nrecorded\n%s", strings.Join(c.args, " "), got, want)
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
