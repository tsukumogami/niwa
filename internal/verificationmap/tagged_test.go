package verificationmap

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The unit tests behind the niwa_functional tag run in CI only through
// make test-functional: in the test job, whose steps hosted_test.go compares,
// and in this macOS job. internal/testhook's guard checks that the target
// leaves no tagged test out.
const macOSJobText = `  macos-functional:
    name: Test (macOS functional, ${{ matrix.shard }} of 4)
    if: github.event_name == 'push' || github.event_name == 'workflow_dispatch' || github.event.pull_request.draft == false
    runs-on: macos-latest
    strategy:
      fail-fast: false
      matrix:
        shard: [1, 2, 3, 4]
`

func TestTheMacOSJobRunsTheTaggedTests(t *testing.T) {
	workflow := readRepo(t, testsYML)
	if err := checkMacOSJob(workflow); err != nil {
		t.Error(err)
	}
	for what, edit := range map[string][2]string{
		"the job is gone":       {"  macos-functional:\n", "  macos-other:\n"},
		"it runs on Linux":      {"    runs-on: macos-latest\n    strategy:\n      fail-fast: false\n      matrix:\n        shard:", "    runs-on: ubuntu-latest\n    strategy:\n      fail-fast: false\n      matrix:\n        shard:"},
		"it runs another suite": {"make test-functional\n", "make test-functional-critical\n"},
	} {
		edited := strings.ReplaceAll(workflow, edit[0], edit[1])
		if edited == workflow {
			t.Errorf("%s: the edit changes nothing", what)
		}
		if checkMacOSJob(edited) == nil {
			t.Errorf("%s: the check passes", what)
		}
	}
}

// checkMacOSJob says why the macOS job may not run make test-functional, or
// nil when it does.
func checkMacOSJob(workflow string) error {
	job := block(strings.SplitAfter(withoutComments(workflow), "\n"), "  macos-functional:\n")
	lines := strings.SplitAfter(job, "\n")
	if got := strings.Replace(job, block(lines, "    steps:\n"), "", 1); got != macOSJobText {
		return changed("the tagged unit tests", "macos-functional job, apart from its steps,", got, macOSJobText)
	}
	if got := block(lines, "      - name: Functional tests\n"); got != functionalStep {
		return changed("the tagged unit tests", "functional step of macos-functional", got, functionalStep)
	}
	return nil
}

// fakeTaggedGo is a stand-in for go that lists one untagged test file and one
// tagged file, holding TestFunctional_A and TestFunctional_B, and answers the
// tagged test run with output and exit. The other test runs pass.
func fakeTaggedGo(t *testing.T, output, exit string) string {
	t.Helper()
	dir := t.TempDir()
	for name, src := range map[string]string{
		"plain_test.go":  "package a\n\nfunc TestPlain(t *testing.T) {}\n",
		"tagged_test.go": "package a\n\nfunc TestMain(m *testing.M) {}\n\nfunc TestFunctional_A(t *testing.T) {}\n\nfunc TestFunctional_B(t *testing.T) {}\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return "case \"$*\" in\n" +
		"list*niwa_functional*) echo '" + dir + "/plain_test.go'; echo '" + dir + "/tagged_test.go';;\n" +
		"list*) echo '" + dir + "/plain_test.go';;\n" +
		"test*niwa_functional*) cat <<'EOF'\n" + output + "EOF\nexit " + exit + ";;\n" +
		"*TestDecidingIsQuick*) echo '--- PASS: TestDecidingIsQuick (2.00s)';;\n" +
		"*./test/functional/*) echo 'the suite ran';;\nesac\n"
}

// TestTaggedTargetRefusesTestsThatDidNotRun: go test exits 0 when -run matches
// nothing and when a test skips.
func TestTaggedTargetRefusesTestsThatDidNotRun(t *testing.T) {
	const a, b = "--- PASS: TestFunctional_A (0.00s)\n", "--- PASS: TestFunctional_B (0.00s)\n"
	for _, tc := range []struct {
		name, output, exit, missing string
		pass                        bool
	}{
		{"both pass", a + b + "PASS\n", "0", "", true},
		{"one skips", a + "--- SKIP: TestFunctional_B (0.00s)\nPASS\n", "0", "TestFunctional_B", false},
		{"a subtest skips", a + "    --- SKIP: TestFunctional_A/x (0.00s)\n" + b + "PASS\n", "0", "", false},
		{"one wasn't picked", b + "PASS\n", "0", "TestFunctional_A", false},
		{"none was picked", "testing: warning: no tests to run\nPASS\n", "0", "TestFunctional_A", false},
		{"one fails", a + "--- FAIL: TestFunctional_B (0.00s)\nFAIL\n", "1", "TestFunctional_B", false},
		{"the package fails after them", a + b + "FAIL\n", "1", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := fakeTaggedGo(t, tc.output, tc.exit)
			out, err := makeWithFakeGo(t, script, "test-tagged")
			if (err == nil) != tc.pass {
				t.Fatalf("error %v, want a pass: %v\n%s", err, tc.pass, out)
			}
			if !strings.Contains(out, tc.output) {
				t.Errorf("the target hides go test's output:\n%s", out)
			}
			if tc.missing != "" && !strings.Contains(out, "test-tagged: "+tc.missing+" didn't run and pass\n") {
				t.Errorf("the output doesn't name %s:\n%s", tc.missing, out)
			}
			// CI calls the functional target, which has to fail with it and
			// still run the suite.
			out, err = makeWithFakeGo(t, script, "test-functional")
			if (err == nil) != tc.pass || !strings.Contains(out, "the suite ran\n") {
				t.Errorf("test-functional: error %v, want a pass: %v, and the suite run:\n%s", err, tc.pass, out)
			}
			if !tc.pass && !strings.Contains(out, "test-functional: failed: test-tagged\n") {
				t.Errorf("test-functional doesn't name test-tagged:\n%s", out)
			}
		})
	}
	t.Run("no tagged file is found", func(t *testing.T) {
		script := "case \"$1\" in test) printf '" + strings.ReplaceAll(a, "\n", "\\n") + "';; esac\n"
		if out, err := makeWithFakeGo(t, script, "test-tagged"); err == nil {
			t.Errorf("the target passes:\n%s", out)
		}
	})
}
