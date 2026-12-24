package cli

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// -test.tests-from=<file> runs the tests the file names, one on each line, and no
// others:
//
//	go test ./internal/cli -test.tests-from=/path/to/names
//
// scripts/ci/unit-suite.sh picks each half of this package's tests with it.
// Their names in one -run argument would outgrow what Linux lets an argument
// hold. The path is read from this package's directory, so give a full one.
//
// It's an argument and not a variable, so a test that starts this program
// again doesn't hand it on. Its name starts with "test." like the testing
// package's own, because a command that a test runs without arguments reads
// this program's, and passes over only those. Write it with the "=": a path on
// its own would reach that command.
func init() {
	flag.Func("test.tests-from", "run the tests this `file` names, one on each line, instead of -run", func(path string) error {
		// Of two flags that pick the tests, the later would win without a word.
		files := 0
		for _, arg := range os.Args[1:] {
			switch name, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "="); name {
			case "test.run":
				return errors.New("-run is given too, and only one of them can pick the tests")
			case "test.tests-from":
				files++
			}
		}
		if files > 1 {
			return errors.New("it's given more than once, and only one file can pick the tests")
		}
		names, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		known, err := listOwnTests()
		if err != nil {
			return err
		}
		pattern, err := testsPattern(strings.Fields(string(names)), known)
		if err != nil {
			return err
		}
		return flag.Set("test.run", pattern)
	})
}

// testsPattern is the -run pattern for exactly these names. A name that isn't
// among the known ones is an error: -run would leave it out without a word.
func testsPattern(names, known []string) (string, error) {
	if len(names) == 0 {
		return "", errors.New("the file names no test")
	}
	isKnown := make(map[string]bool, len(known))
	for _, name := range known {
		isKnown[name] = true
	}
	var unknown []string
	for _, name := range names {
		if !isKnown[name] {
			unknown = append(unknown, name)
		}
	}
	if n := len(unknown); n > 0 {
		return "", fmt.Errorf("%d of the file's %d names are no test of this package: %s", n, len(names), strings.Join(unknown[:min(n, 10)], " "))
	}
	return "^(" + strings.Join(names, "|") + ")$", nil
}

// testName is what -run picks from: -list prints benchmarks too.
var testName = regexp.MustCompile(`^(Test|Example|Fuzz)`)

// listOwnTests asks this program, started again, for its tests. The testing
// package has no other way to say them.
func listOwnTests() ([]string, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	out, err := exec.Command(self, "-test.list=.").Output()
	if err != nil {
		return nil, fmt.Errorf("listing the package's tests: %w", err)
	}
	var names []string
	for _, line := range strings.Fields(string(out)) {
		if testName.MatchString(line) {
			names = append(names, line)
		}
	}
	return names, nil
}

// startSelf starts this test program again with these arguments and gives its
// output and whether it exited 0. It gets a temporary directory of its own,
// because one that refuses its arguments leaves TestMain's behind.
func startSelf(t *testing.T, args ...string) (string, bool) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, args...)
	cmd.Env = append(os.Environ(), "TMPDIR="+t.TempDir())
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return string(out), err == nil
}

func namesFile(t *testing.T, names ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "names")
	if err := os.WriteFile(path, []byte(strings.Join(names, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// started gives the top-level tests a -test.v output says were started.
func started(out string) []string {
	var names []string
	for _, line := range strings.Split(out, "\n") {
		if name, ok := strings.CutPrefix(line, "=== RUN   "); ok && !strings.Contains(name, "/") {
			names = append(names, name)
		}
	}
	return names
}

// The tests below start this one, whose name begins the next one's: a pattern
// without its ends would pick both.
func TestTestsPattern(t *testing.T) {
	known := []string{"TestA", "TestAB", "ExampleC", "FuzzD"}
	got, err := testsPattern([]string{"TestA", "FuzzD"}, known)
	if err != nil || got != "^(TestA|FuzzD)$" {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestTestsPatternRefuses(t *testing.T) {
	known := []string{"TestA", "TestAB"}
	for _, tc := range []struct {
		name  string
		names []string
		want  string
	}{
		{"no names", nil, "names no test"},
		{"one unknown name", []string{"TestA", "TestGone"}, "1 of the file's 2 names are no test of this package: TestGone"},
		{"only unknown names", []string{"TestGone", "TestLost"}, "2 of the file's 2 names are no test of this package: TestGone TestLost"},
		{"a pattern", []string{"Test.*"}, "Test.*"},
		{"a subtest", []string{"TestA/one"}, "TestA/one"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := testsPattern(tc.names, known)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %q, %v; want an error with %q", got, err, tc.want)
			}
		})
	}
}

func TestTestsFromRunsOnlyTheNamedTests(t *testing.T) {
	out, ok := startSelf(t, "-test.v", "-test.tests-from="+namesFile(t, "TestTestsPattern"))
	if got := started(out); !ok || len(got) != 1 || got[0] != "TestTestsPattern" {
		t.Errorf("exit 0 %v, started %q, want TestTestsPattern alone:\n%s", ok, got, out)
	}
}

// One name often enough makes a pattern past what Linux lets one argument hold,
// and still picks one test.
func TestTestsFromTakesMoreThanOneArgumentHolds(t *testing.T) {
	const argMax = 131071
	names := make([]string, argMax/len("TestTestsPattern")+1)
	for i := range names {
		names[i] = "TestTestsPattern"
	}
	if size := len(strings.Join(names, "|")); size <= argMax {
		t.Fatalf("the names take %d bytes, want more than %d", size, argMax)
	}
	out, ok := startSelf(t, "-test.v", "-test.tests-from="+namesFile(t, names...))
	if got := started(out); !ok || len(got) != 1 || got[0] != "TestTestsPattern" {
		t.Errorf("exit 0 %v, started %q, want TestTestsPattern alone; the output starts with:\n%s", ok, got, out[:min(len(out), 1000)])
	}
}

// The next test starts this one. Many tests run a command this way, and it then
// reads the arguments this program was started with.
func TestCommandWithoutArguments(t *testing.T) {
	cmd := &cobra.Command{Use: "bare", Args: cobra.NoArgs, SilenceUsage: true, Run: func(*cobra.Command, []string) {}}
	if err := cmd.Execute(); err != nil {
		t.Error(err)
	}
}

func TestTestsFromIsNoCommandArgument(t *testing.T) {
	out, ok := startSelf(t, "-test.v", "-test.tests-from="+namesFile(t, "TestCommandWithoutArguments"))
	if got := started(out); !ok || len(got) != 1 || got[0] != "TestCommandWithoutArguments" {
		t.Errorf("exit 0 %v, started %q, want TestCommandWithoutArguments alone to pass:\n%s", ok, got, out)
	}
}

func TestTestsFromRefuses(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	empty, unknown, good := namesFile(t), namesFile(t, "TestGone"), namesFile(t, "TestTestsPattern")
	for _, tc := range []struct {
		name string
		args []string
		want []string
	}{
		{"a missing file", []string{"-test.tests-from=" + missing}, []string{missing, "no such file"}},
		{"an empty file", []string{"-test.tests-from=" + empty}, []string{empty, "names no test"}},
		{"a file whose names don't exist", []string{"-test.tests-from=" + unknown}, []string{unknown, "TestGone"}},
		{"-run before it", []string{"-test.run=^TestTestsPattern$", "-test.tests-from=" + good}, []string{good, "-run is given too"}},
		{"-run after it", []string{"-test.tests-from=" + good, "-test.run", "^TestTestsPattern$"}, []string{good, "-run is given too"}},
		{"two files", []string{"-test.tests-from=" + good, "-test.tests-from=" + good}, []string{good, "more than once"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, ok := startSelf(t, append([]string{"-test.v"}, tc.args...)...)
			if got := started(out); ok || len(got) != 0 {
				t.Errorf("exit 0 %v, started %q, want a refusal and no test", ok, got)
			}
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("the output lacks %q:\n%s", want, out)
				}
			}
		})
	}
}

// Without the flag, -run and -list pick what they always did.
func TestTestsFromLeavesRunAndListAlone(t *testing.T) {
	out, ok := startSelf(t, "-test.v", "-test.run=^TestTestsPattern")
	if got := strings.Join(started(out), " "); !ok || got != "TestTestsPattern TestTestsPatternRefuses" {
		t.Errorf("-run: exit 0 %v, started %q:\n%s", ok, got, out)
	}
	out, ok = startSelf(t, "-test.list=^TestTestsPattern")
	if got := strings.Join(strings.Fields(out), " "); !ok || got != "TestTestsPattern TestTestsPatternRefuses" {
		t.Errorf("-list: exit 0 %v, printed %q", ok, got)
	}
}
