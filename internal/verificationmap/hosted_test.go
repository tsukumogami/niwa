// Package verificationmap holds only tests. They check
// .claude/shirabe-extensions/verification-map.json, the map of local checks
// /work-on runs, against the workflow job it names.
//
// A `hosted` entry says a pull-request job runs the tests a local command
// does, and a run trusts it to settle a local command that timed out. At run
// time only the job's name and result are read, so nothing there would notice
// the job running something else. This test holds the text that decides what
// the job runs to the text someone compared with the local commands: any edit
// to it fails here until someone compares them again.
//
// A change to the map alone doesn't start the Tests workflow; the next change
// that does runs this test over it.
package verificationmap

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const (
	repoRoot  = "../.."
	mapPath   = ".claude/shirabe-extensions/verification-map.json"
	prosePath = ".claude/shirabe-extensions/work-on.md"
	testsYML  = ".github/workflows/test.yml"
	testJob   = "Test (ubuntu-latest)"
)

// The parts of the Tests workflow that decide whether the job runs and what it
// tests, without their comments. They don't cover what another step does to the
// checkout or the environment first, or what `make test-functional` itself
// runs.
const (
	pullRequestText = `  pull_request:
    branches: [main]
    types: [opened, synchronize, reopened, ready_for_review]
    paths:
      - '**/*.go'
      - 'go.mod'
      - 'go.sum'
      - 'Makefile'
      - 'install.sh'
      - 'test/functional/**'
      - '.github/workflows/test.yml'
      - '.github/actions/ci-download/**'
      - '.tsuku-recipes/**'
      - 'docs/guides/**'
      - 'docs/designs/DESIGN-session-watcher.md'
`

	workflowEnvText = `env:
  CI_INJECT_DOWNLOAD_FAILURE: ${{ github.event_name == 'workflow_dispatch' && inputs.inject-download-failure && 'true' || 'false' }}
`

	// No "if", "needs" or "continue-on-error": the job runs on a draft too.
	// The matrix gives the check its name, "Test (ubuntu-latest)".
	jobText = `  test:
    name: Test
    runs-on: ${{ matrix.os }}
    strategy:
      fail-fast: false
      matrix:
        os: [ubuntu-latest]
`

	checkoutStep = `      - name: Checkout
        uses: actions/checkout@de0fac2e4500dabe0009e67214ff5f5447ce83dd  # v6.0.2
        with:
          persist-credentials: false
`

	unitStep = `      - name: Test (sentinel HOME)
        if: matrix.os == 'ubuntu-latest'
        env:
          NIWA_SHELLOPS_REQUIRE_SHELLS: '1'
        run: |
          echo "functional suite not run: covered by the functional job"
          umask 0002 && HOME="$SENTINEL_HOME" XDG_STATE_HOME="$SENTINEL_STATE" XDG_CONFIG_HOME="$SENTINEL_CONFIG" go test -race -timeout 20m -skip '^(TestFeatures|TestDispatchAuthorityRefusalExitsNonZeroDirect)$' ./...
`

	functionalStep = `      - name: Functional tests
        run: HOME="$SENTINEL_HOME" XDG_STATE_HOME="$SENTINEL_STATE" XDG_CONFIG_HOME="$SENTINEL_CONFIG" make test-functional
`
)

const unitCommand = `go test -race -timeout 20m -skip '^(TestFeatures|TestDispatchAuthorityRefusalExitsNonZeroDirect)$' ./...`

// pairing is a local command and the hosted one that was compared with it.
// The differences found are listed in the prose half of the map.
type pairing struct {
	local string   // the row's argv, joined with spaces
	runs  string   // the entry's `runs`
	steps []string // the steps that together run the same tests
}

// The hosted unit command leaves two tests out by name. They need the niwa
// binary, and the functional step runs them.
var compared = map[string]pairing{
	"go-test-race": {
		local: "go test -race -timeout 30m ./...",
		runs:  unitCommand,
		steps: []string{unitStep, functionalStep},
	},
	"docs-cli-scan": {
		local: "go test -count=1 -timeout 30m ./internal/cli/",
		runs:  unitCommand,
		steps: []string{unitStep},
	},
	"functional": {
		local: `sh -c H=$(git rev-parse HEAD) && S=$(git status --porcelain) && NIWA_TEST_TAGS='~@codex-discovery && ~@codex-live && ~@claude-integration' make test-functional && [ "$(git rev-parse HEAD)" = "$H" ] && [ "$(git status --porcelain)" = "$S" ]`,
		runs:  "make test-functional",
		steps: []string{functionalStep},
	},
}

type hostedJob struct {
	Workflow string `json:"workflow"`
	Job      string `json:"job"`
	Runs     string `json:"runs"`
}

type command struct {
	Run       []string    `json:"run"`
	LocalOnly bool        `json:"local_only"`
	Hosted    []hostedJob `json:"hosted"`
}

func readRepo(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot, path))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func readCommands(t *testing.T) map[string]command {
	t.Helper()
	var m struct {
		Commands map[string]command `json:"commands"`
	}
	if err := json.Unmarshal([]byte(readRepo(t, mapPath)), &m); err != nil {
		t.Fatalf("%s: %v", mapPath, err)
	}
	return m.Commands
}

func TestHostedEntriesMatchTheWorkflow(t *testing.T) {
	commands, workflow := readCommands(t), readRepo(t, testsYML)
	for id, c := range commands {
		if _, ok := compared[id]; !ok && len(c.Hosted) > 0 {
			t.Errorf("%s has a hosted entry that nothing here checks: compare the two commands and add it to `compared`", id)
		}
	}
	for id := range compared {
		if err := checkHosted(id, commands[id], workflow); err != nil {
			t.Error(err)
		}
	}
}

// checkHosted says why the row's hosted entry can't be trusted to settle its
// command, or nil when it can.
func checkHosted(id string, c command, workflow string) error {
	p := compared[id]
	if got := strings.Join(c.Run, " "); got != p.local {
		return fmt.Errorf("%s: the local command is now %q: compare it with the hosted one, then update `compared`", id, got)
	}
	if want := []hostedJob{{testsYML, testJob, p.runs}}; !reflect.DeepEqual(c.Hosted, want) {
		return fmt.Errorf("%s: the hosted entry is %+v, and the one compared with the local command is %+v: compare the two commands again, then update `compared`", id, c.Hosted, want)
	}
	// A path can select the command without starting the workflow, which has a
	// path filter. A command left to the job from the start would then pass
	// with nothing having run it.
	if !c.LocalOnly {
		return fmt.Errorf("%s: a row with a hosted entry has to be local_only", id)
	}
	lines := strings.SplitAfter(withoutComments(workflow), "\n")
	for _, l := range lines {
		if strings.HasPrefix(l, "defaults:") {
			return fmt.Errorf("%s: the workflow sets `defaults`, which can change how every step runs", id)
		}
	}
	job := block(lines, "  test:\n")
	// Keys can follow the steps, so what's compared is all of the job but them.
	settings := strings.Replace(job, block(strings.SplitAfter(job, "\n"), "    steps:\n"), "", 1)
	for _, part := range []struct{ what, got, want string }{
		{"pull_request trigger", block(lines, "  pull_request:\n"), pullRequestText},
		{"env", block(lines, "env:\n"), workflowEnvText},
		{"test job, apart from its steps,", settings, jobText},
	} {
		if part.got != part.want {
			return changed(id, part.what, part.got, part.want)
		}
	}
	for _, want := range append([]string{checkoutStep}, p.steps...) {
		name, _, _ := strings.Cut(want, "\n")
		if got := block(strings.SplitAfter(job, "\n"), name+"\n"); got != want {
			return changed(id, strings.TrimSpace(name), got, want)
		}
	}
	if !strings.Contains(p.steps[0], p.runs) {
		return fmt.Errorf("%s: the step doesn't have the command %q", id, p.runs)
	}
	return nil
}

func changed(id, what, got, want string) error {
	return fmt.Errorf("%s: the %s of %s changed. Compare what the job runs with the local command, list any new difference in %s, then update the text here.\ngot:\n%s\nwant:\n%s",
		id, what, testsYML, prosePath, got, want)
}

// withoutComments drops blank lines and lines that are only a comment.
func withoutComments(text string) string {
	var b strings.Builder
	for _, l := range strings.SplitAfter(text, "\n") {
		if t := strings.TrimSpace(l); t != "" && t[0] != '#' {
			b.WriteString(l)
		}
	}
	return b.String()
}

// block returns the first line equal to first and the lines below it that are
// indented further, or "" when there is no such line.
func block(lines []string, first string) string {
	indent := func(l string) int { return len(l) - len(strings.TrimLeft(l, " ")) }
	for i, l := range lines {
		if l != first {
			continue
		}
		end := i + 1
		for end < len(lines) && indent(lines[end]) > indent(first) {
			end++
		}
		return strings.Join(lines[i:end], "")
	}
	return ""
}

// TestHostedCheckCatchesDrift edits a copy of the workflow or of the row the
// ways that would leave a timed-out check to a job that doesn't run it.
func TestHostedCheckCatchesDrift(t *testing.T) {
	workflow := readRepo(t, testsYML)
	for _, tc := range []struct{ name, id, old, new, want string }{
		{"the job is renamed", "go-test-race", "    name: Test\n", "    name: Unit\n", "test job"},
		{"the job skips drafts", "go-test-race", "    name: Test\n", "    name: Test\n    if: github.event.pull_request.draft == false\n", "test job"},
		{"a condition follows the steps", "go-test-race", "  macos-unit:\n", "    if: false\n  macos-unit:\n", "test job"},
		{"a failure is ignored, set after the steps", "docs-cli-scan", "  macos-unit:\n", "    continue-on-error: true\n  macos-unit:\n", "test job"},
		{"env follows the steps", "functional", "  macos-unit:\n", "    env:\n      GOFLAGS: -short\n  macos-unit:\n", "test job"},
		{"defaults follow the steps", "functional", "  macos-unit:\n", "    defaults:\n      run:\n        shell: bash {0}\n  macos-unit:\n", "test job"},
		{"pull requests no longer start it", "go-test-race", "  pull_request:\n", "  pull_request_target:\n", "pull_request trigger"},
		{"the path filter changes", "go-test-race", "- '**/*.go'\n", "- 'cmd/**'\n", "pull_request trigger"},
		{"the command runs one package", "go-test-race", "NonZeroDirect)$' ./...", "NonZeroDirect)$' ./internal/watch", "Test (sentinel HOME)"},
		{"the command skips another test", "docs-cli-scan", "-skip '^(TestFeatures|", "-skip '^(TestApply|TestFeatures|", "Test (sentinel HOME)"},
		{"the script can exit before the command", "docs-cli-scan", "          umask 0002", "          if git diff --quiet; then exit 0; fi\n          umask 0002", "Test (sentinel HOME)"},
		{"nothing runs the two tests skipped by name", "go-test-race", "make test-functional\n", "make test-functional-critical\n", "Functional tests"},
		{"the job checks out another commit", "functional", "persist-credentials: false\n", "persist-credentials: false\n          ref: main\n", "name: Checkout"},
		{"every step's shell changes", "functional", "\njobs:\n", "\ndefaults:\n  run:\n    shell: bash {0}\njobs:\n", "`defaults`"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(workflow, tc.old) {
				t.Fatalf("the workflow no longer has %q; update this case", tc.old)
			}
			wantError(t, checkHosted(tc.id, readCommands(t)[tc.id], strings.ReplaceAll(workflow, tc.old, tc.new)), tc.want)
		})
	}
	for _, tc := range []struct {
		name string
		edit func(*command)
		want string
	}{
		{"the local command changes", func(c *command) { c.Run = append(c.Run, "-tags=x") }, "the local command is now"},
		{"the row names another job", func(c *command) { c.Hosted = []hostedJob{{testsYML, "Test (macos-latest)", unitCommand}} }, "the hosted entry is"},
		{"the hosted entry is gone", func(c *command) { c.Hosted = nil }, "the hosted entry is"},
		{"the row is no longer local_only", func(c *command) { c.LocalOnly = false }, "has to be local_only"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := readCommands(t)["go-test-race"]
			tc.edit(&c)
			wantError(t, checkHosted("go-test-race", c, workflow), tc.want)
		})
	}
}

func wantError(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("passed, want an error with %q", want)
	}
	first, _, _ := strings.Cut(err.Error(), "\n")
	if !strings.Contains(first, want) {
		t.Fatalf("got %q, want an error with %q", first, want)
	}
	t.Log(first)
}

// skippedThere are the tests and scenarios the prose names as skipping on the
// Linux runner. Nothing here notices a new one.
var skippedThere = map[string][]string{
	"internal/cli/*_test.go": {
		"TestReviewNeedAgainstKoto", "TestReviewFollowup_ClearAgainstKoto",
		"TestListAgentMCPServers_RealCodexWritesNoConfig",
	},
	"internal/watch/*_test.go": {"TestNeedClientAgainstKoto", "TestSharedWaitItemAgainstKoto",
		"TestKotoStore_SessionViewLetsInstalledKotoStatusRun"},
	"test/functional/features/*.feature": {
		"a dispatched Codex worker keeps its granted posture across a resume",
		"a reap moves a named file into a kept set on another volume",
		"a kept set on a volume attached read-only keeps the unit with nothing moved",
		"a move that would leave the kept set's volume under the free-disk floor keeps the unit with nothing moved",
		"niwa reap keeps a clean unit whose listed session's job directory is on another device",
	},
}

// TestSkippedTestsAreNamed keeps the prose naming tests that exist: its
// command to run a renamed one would match nothing.
func TestSkippedTestsAreNamed(t *testing.T) {
	prose := strings.Join(strings.Fields(readRepo(t, prosePath)), " ")
	for glob, names := range skippedThere {
		files, err := filepath.Glob(filepath.Join(repoRoot, glob))
		if err != nil {
			t.Fatal(err)
		}
		var src strings.Builder
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			src.Write(b)
		}
		for _, name := range names {
			if !strings.Contains(src.String(), "\nfunc "+name+"(t *testing.T)") &&
				!strings.Contains(src.String(), "Scenario: "+name+"\n") {
				t.Errorf("%s has no %q: update skippedThere and %s", glob, name, prosePath)
			}
			if !strings.Contains(prose, name) {
				t.Errorf("%s doesn't name %q", prosePath, name)
			}
		}
	}
}
