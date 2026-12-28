// Package verificationmap holds only tests. They check
// .claude/shirabe-extensions/verification-map.json, the map of local checks
// /work-on runs, against the workflow job it names.
//
// That job, "Test (ubuntu-latest)", runs no suite. It needs the jobs that do,
// has no condition, and so passes only when all of them passed. What is held
// here is that job, the ones it needs, and that each suite runs in one of them.
//
// A `hosted` entry says a pull-request job runs the tests a local command
// does. A run leaves the command to that job from the start, and trusts it to
// settle one that timed out here. At run time only the job's name and result
// are read, so nothing there would notice the job running something else. This
// test holds the text that decides what the job runs to the text someone
// compared with the local commands: any edit to it fails here until someone
// compares them again. That text is the workflow's and, for the unit suite,
// the scripts in unitScripts, which are held by hash.
//
// Nothing there would notice that a change doesn't start the workflow either:
// the command would be left to a job that never runs. So checkFilter proves,
// from the globs on both sides, that every path that selects such a command
// starts it. The proof is stricter than the filter: it refuses some filters
// that would work, and passes none that wouldn't. A filter it accepts:
//   - starts with '**';
//   - names each exclusion in the words of a map entry that selects nothing
//     left to the hosted job;
//   - puts a file back only below the exclusions, in the map's words, since
//     the last pattern that matches a file decides;
//   - quotes every pattern with ' and has no '**/' and no wildcard but * and
//     **, which are all that GitHub and the map read alike.
package verificationmap

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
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

// The parts of the Tests workflow that decide whether the jobs run and what they
// test, without their comments. They don't cover the trigger's paths, which
// checkFilter reads, what another step does to the checkout or the environment
// first, or what `make test-functional` itself runs.
const (
	pullRequestText = `  pull_request:
    branches: [main]
    types: [opened, synchronize, reopened, ready_for_review]
`

	workflowEnvText = `env:
  CI_INJECT_DOWNLOAD_FAILURE: ${{ github.event_name == 'workflow_dispatch' && inputs.inject-download-failure && 'true' || 'false' }}
`

	// The jobs collectJob waits for, without their steps. No "if", "needs" or
	// "continue-on-error": they start at once, on a draft too, and a failure
	// counts.
	unitJobText = `  linux-unit:
    name: Test (Linux unit, ${{ matrix.part }})
    runs-on: ubuntu-latest
    strategy:
      fail-fast: false
      matrix:
        part:
          - other packages
          - internal/cli 1 of 3
          - internal/cli 2 of 3
          - internal/cli 3 of 3
`

	functionalJobText = `  linux-functional:
    name: Test (Linux functional)
    runs-on: ubuntu-latest
`

	checksJobText = `  linux-checks:
    name: Test (Linux checks)
    runs-on: ubuntu-latest
`

	// The job a run reads, all of it. With no "if", GitHub skips it unless every
	// job it needs passed. With always() it would run and pass beside a failure.
	collectJobText = `  test:
    name: Test (ubuntu-latest)
    needs: [linux-unit, linux-functional, linux-checks]
    runs-on: ubuntu-latest
    steps:
      - name: Every Linux job passed
        run: echo "The unit suite, the functional suite and the short checks passed"
`

	checkoutStep = `      - name: Checkout
        uses: actions/checkout@de0fac2e4500dabe0009e67214ff5f5447ce83dd  # v6.0.2
        with:
          persist-credentials: false
`

	unitStep = `      - name: Test (sentinel HOME)
        env:
          NIWA_SHELLOPS_REQUIRE_SHELLS: '1'
          PART: ${{ matrix.part }}
        run: |
          umask 0002 && HOME="$SENTINEL_HOME" XDG_STATE_HOME="$SENTINEL_STATE" XDG_CONFIG_HOME="$SENTINEL_CONFIG" scripts/ci/unit-suite.sh "$PART"
`

	functionalStep = `      - name: Functional tests
        run: HOME="$SENTINEL_HOME" XDG_STATE_HOME="$SENTINEL_STATE" XDG_CONFIG_HOME="$SENTINEL_CONFIG" make test-functional
`
)

const (
	unitCommand   = "scripts/ci/unit-suite.sh"
	unitJob       = "linux-unit"
	functionalJob = "linux-functional"
	checksJob     = "linux-checks"
	collectJob    = "test"
)

// guardSteps are the steps around a suite that show it wrote neither to the
// caller's folders nor to the checkout. Both jobs that run one have the same.
var guardSteps = []string{
	"Point HOME and XDG_STATE_HOME at sentinels",
	"Install zsh",
	"Snapshot repository state",
	"Verify the suite left the sentinels alone",
	"Verify the suite left the checkout alone",
}

// unitScripts are the scripts that decide which tests the unit step runs and
// whether a failure fails it, with the SHA-256 of each one's text without its
// comments. go-test-report.sh isn't here: it only prints, and unit-suite.sh
// keeps go test's own status. Nor are the lists of pinned tests and of tests
// that read docs/, which can move a test from one part to another but not out
// of all of them, nor internal/cli's flag -test.tests-from: unit-suite.sh
// compares what a part ran with its names. Nor are macos-packages.sh, which picks
// packages for the macOS jobs only, and macos-removal.sh, which picks and runs
// internal/removal's two halves there.
var unitScripts = map[string]string{
	"scripts/ci/unit-suite.sh":  "3c898098720d9fc525fa1b3ee15852cfd1f10b4f52d969db93d36129a0344a3b",
	"scripts/ci/check-split.sh": "7e09b7f8167fedd33af1408fc1e17ee2dbdaefb3bbbb71b316c395e7590131d6",
	"scripts/ci/cli-shard.sh":   "cc19e3c702777ee81de903ccfb5a1e568485eac8cec762e7996afef6957e1849",
}

// pairing is a local command and the hosted one that was compared with it.
// The differences found are listed in the prose half of the map.
type pairing struct {
	local string       // the row's argv, joined with spaces
	runs  string       // the entry's `runs`
	steps []hostedStep // the steps that together run the same tests
}

type hostedStep struct{ job, text string }

// The hosted unit script leaves two tests out by name. They need the niwa
// binary, and the functional step runs them.
var compared = map[string]pairing{
	"go-test-race": {
		local: unitCommand,
		runs:  unitCommand,
		steps: []hostedStep{{unitJob, unitStep}, {functionalJob, functionalStep}},
	},
	"docs-cli-scan": {
		local: "go test -count=1 -timeout 30m ./internal/cli/ -test.tests-from=../../scripts/ci/cli-docs-tests.txt",
		runs:  unitCommand,
		steps: []hostedStep{{unitJob, unitStep}},
	},
	"functional": {
		local: `sh -c H=$(git rev-parse HEAD) && S=$(git status --porcelain) && NIWA_TEST_TAGS='~@codex-discovery && ~@codex-live && ~@claude-integration' make test-functional && [ "$(git rev-parse HEAD)" = "$H" ] && [ "$(git status --porcelain)" = "$S" ]`,
		runs:  "make test-functional",
		steps: []hostedStep{{functionalJob, functionalStep}},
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

type entry struct {
	Paths    []string `json:"paths"`
	Commands []string `json:"commands"`
}

type verificationMap struct {
	Commands map[string]command `json:"commands"`
	Entries  []entry            `json:"entries"`
	Default  []string           `json:"default"`
}

func readRepo(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot, path))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func readMap(t *testing.T) verificationMap {
	t.Helper()
	var m verificationMap
	if err := json.Unmarshal([]byte(readRepo(t, mapPath)), &m); err != nil {
		t.Fatalf("%s: %v", mapPath, err)
	}
	return m
}

func TestHostedEntriesMatchTheWorkflow(t *testing.T) {
	m, workflow := readMap(t), readRepo(t, testsYML)
	for id, c := range m.Commands {
		if _, ok := compared[id]; !ok && len(c.Hosted) > 0 {
			t.Errorf("%s has a hosted entry that nothing here checks: compare the two commands and add it to `compared`", id)
		}
	}
	for id := range compared {
		if err := checkHosted(id, m.Commands[id], workflow); err != nil {
			t.Error(err)
		}
	}
	if err := checkParts(workflow, readRepo(t, unitCommand)); err != nil {
		t.Error(err)
	}
	if err := checkCollected(workflow); err != nil {
		t.Error(err)
	}
	if err := checkFilter(m, workflow); err != nil {
		t.Error(err)
	}
	if err := checkKotoTests(m); err != nil {
		t.Error(err)
	}
	for path := range unitScripts {
		if err := checkScript(path, readRepo(t, path)); err != nil {
			t.Error(err)
		}
	}
}

// checkScript says that a script of the unit step isn't the one compared with
// the local commands, or nil when it is.
func checkScript(path, text string) error {
	if got := fmt.Sprintf("%x", sha256.Sum256([]byte(withoutComments(text)))); got != unitScripts[path] {
		return fmt.Errorf("%s changed. Compare what the unit step runs with the local commands, list any new difference in %s, then put its new hash in `unitScripts`: %s", path, prosePath, got)
	}
	return nil
}

// scriptPart is one of the parts unit-suite.sh knows, on a line of its own.
var scriptPart = regexp.MustCompile(`(?m)^  "([^"]+)"$`)

// checkParts says which part of the suites has no Linux job or more than one,
// or nil when each has one.
func checkParts(workflow, script string) error {
	_, list, _ := strings.Cut(script, "\nparts=(\n")
	list, _, ok := strings.Cut(list, "\n)\n")
	known := scriptPart.FindAllStringSubmatch(list, -1)
	if !ok || len(known) != strings.Count(list, "\n")+1 {
		return fmt.Errorf("can't read the list `parts` of %s", unitCommand)
	}
	lines := strings.SplitAfter(withoutComments(workflow), "\n")
	matrix := block(strings.SplitAfter(block(lines, "  "+unitJob+":\n"), "\n"), "        part:\n")
	jobs := map[string]int{}
	for _, l := range strings.Split(matrix, "\n")[1:] {
		if l != "" {
			jobs[strings.TrimPrefix(l, "          - ")]++
		}
	}
	for _, part := range known {
		if n := jobs[part[1]]; n != 1 {
			return fmt.Errorf("%s: %d jobs of %s run the part %q of %s, and one has to", testsYML, n, unitJob, part[1], unitCommand)
		}
		delete(jobs, part[1])
	}
	for part := range jobs {
		return fmt.Errorf("%s: %s has a job for %q, which is no part of %s", testsYML, unitJob, part, unitCommand)
	}
	// The macOS jobs run the functional suite too, in shards of their own.
	linux := strings.Replace(strings.Join(lines, ""), block(lines, "  macos-functional:\n"), "", 1)
	for _, suite := range []string{unitCommand, "make test-functional"} {
		if n := strings.Count(linux, suite); n != 1 {
			return fmt.Errorf("%s: the Linux jobs run %q in %d places, and it has to be one", testsYML, suite, n)
		}
	}
	return nil
}

// checkCollected says which Linux job collectJob doesn't need, or nil when it
// needs every job but itself and the macOS ones, which don't run on a draft.
func checkCollected(workflow string) error {
	lines := strings.SplitAfter(withoutComments(workflow), "\n")
	var needs string
	for _, l := range strings.Split(block(lines, "  "+collectJob+":\n"), "\n") {
		if v, ok := strings.CutPrefix(l, "    needs: "); ok {
			needs = v
		}
	}
	needed := strings.Split(strings.Trim(needs, "[]"), ", ")
	for _, l := range strings.SplitAfter(block(lines, "jobs:\n"), "\n") {
		key := jobLine.FindStringSubmatch(l)
		if key == nil || key[1] == collectJob || strings.HasPrefix(key[1], "macos-") {
			continue
		}
		if !slices.Contains(needed, key[1]) {
			return fmt.Errorf("%s: %q doesn't need the job %s, so it passes when that one fails: add it to `needs`", testsYML, testJob, key[1])
		}
	}
	return nil
}

// alwaysStart are the files whose edits this package checks, the rest of
// scripts/ci, whose tests linux-checks runs, and the action the workflow's
// downloads go through. The recipes are here because they always started it:
// the map's own check of one runs only on a developer's machine. A change to one of these alone has to start the workflow, whatever
// the map selects for it.
var alwaysStart = []string{mapPath, prosePath, testsYML, "internal/verificationmap/**", "scripts/ci/**", ".github/actions/ci-download/**", ".tsuku-recipes/**"}

// checkFilter says which path can select a command the map leaves to the
// hosted job without starting its workflow, or nil when none can.
func checkFilter(m verificationMap, workflow string) error {
	filter, err := pathsFilter(workflow)
	if err != nil {
		return err
	}
	for _, glob := range alwaysStart {
		if err := starts(filter, glob); err != nil {
			return fmt.Errorf("a change to %s alone has to start the workflow, and %w", glob, err)
		}
	}
	leaves := func(commands []string) string {
		for _, id := range commands {
			if c := m.Commands[id]; len(c.Hosted) > 0 && !c.LocalOnly {
				return id
			}
		}
		return ""
	}
	named := map[string]bool{}
	for _, e := range m.Entries {
		id := leaves(e.Commands)
		for _, glob := range e.Paths {
			named[glob] = true
			if id == "" {
				continue
			}
			if err := starts(filter, glob); err != nil {
				return fmt.Errorf("%s selects %s, which the map leaves to the hosted job, and %w", glob, id, err)
			}
		}
	}
	// A path no entry names selects the default, so what the filter leaves out
	// has to be a path some entry names.
	if id := leaves(m.Default); id != "" {
		if err := starts(filter, "**"); err != nil {
			for _, p := range filter {
				if glob, out := strings.CutPrefix(p, "!"); out && !named[glob] {
					return fmt.Errorf("%s leaves out %s, which no entry of the map names in those words, so a file there can select the default's %s, which the map leaves to the hosted job", testsYML, glob, id)
				}
			}
			if filter[0] != "**" {
				return fmt.Errorf("the paths of %s have to start with '**': a file no entry names selects the default's %s, which the map leaves to the hosted job", testsYML, id)
			}
		}
	}
	return nil
}

// pathsFilter returns the patterns of the pull_request trigger's paths.
func pathsFilter(workflow string) ([]string, error) {
	trigger := block(strings.SplitAfter(withoutComments(workflow), "\n"), "  pull_request:\n")
	list := block(strings.SplitAfter(trigger, "\n"), "    paths:\n")
	var filter []string
	for _, l := range strings.Split(list, "\n")[1:] {
		if l == "" {
			continue
		}
		p, ok := strings.CutPrefix(l, "      - '")
		p, end := strings.CutSuffix(p, "'")
		if !ok || !end {
			return nil, fmt.Errorf("%s: can't read %q as a quoted pattern of pull_request's paths", testsYML, l)
		}
		// GitHub reads these characters as wildcards, and lets `**/` match no
		// directory at all; the map does neither.
		if glob := strings.TrimPrefix(p, "!"); strings.ContainsAny(glob, "?+[]!\\'") || strings.Contains(glob, "**/") {
			return nil, fmt.Errorf("%s: pull_request's paths have %q, which GitHub and the map read differently: use only * and **, as in '**.go' for every Go file", testsYML, p)
		}
		filter = append(filter, p)
	}
	if len(filter) == 0 {
		return nil, fmt.Errorf("%s: pull_request has no paths this test can read", testsYML)
	}
	return filter, nil
}

// starts says why some path the glob matches may not start the workflow, or
// nil when each one does. GitHub reads the patterns in order and the last one
// that matches a file decides. Only `**` or the glob itself counts as matching
// all the glob's paths, and an exclusion counts against it unless no path can
// match both.
func starts(filter []string, glob string) error {
	err := fmt.Errorf("no pattern of %s's pull_request paths is '**' or %q itself", testsYML, glob)
	for _, p := range filter {
		out, excluded := strings.CutPrefix(p, "!")
		switch {
		case excluded && !apart(out, glob):
			err = fmt.Errorf("%s's pull_request paths leave out %s with no later pattern that is %q itself: drop that exclusion, or put %[3]q back below it", testsYML, out, glob)
		case !excluded && (p == "**" || p == glob):
			err = nil
		}
	}
	return err
}

// apart reports whether what comes before each glob's first `*` already keeps
// any path from matching both.
func apart(a, b string) bool {
	a, _, _ = strings.Cut(a, "*")
	b, _, _ = strings.Cut(b, "*")
	return !strings.HasPrefix(a, b) && !strings.HasPrefix(b, a)
}

// The koto tests of each package skip on the runners, which have no koto.
var (
	kotoTestsCLI   = []string{"TestReviewNeedAgainstKoto", "TestReviewFollowup_ClearAgainstKoto"}
	kotoTestsWatch = []string{"TestNeedClientAgainstKoto", "TestSharedWaitItemAgainstKoto"}
	kotoTests      = slices.Concat(kotoTestsCLI, kotoTestsWatch)
)

// checkKotoTests says why a change that leaves their packages to the hosted
// job may not run the koto tests here, or nil when it does.
func checkKotoTests(m verificationMap) error {
	c := m.Commands["koto-tests"]
	run := strings.Join(c.Run, " ")
	for _, want := range []string{
		"-run '^(" + strings.Join(kotoTests, "|") + ")$' ./internal/cli/ ./internal/watch/",
		fmt.Sprintf("grep -c '^--- PASS: ')\" = %d ]", len(kotoTests)),
	} {
		if !strings.Contains(run, want) {
			return fmt.Errorf("koto-tests has to run and count the koto tests: its command doesn't have %q", want)
		}
	}
	if !c.LocalOnly {
		return fmt.Errorf("koto-tests has to be local_only: the runners have no koto")
	}
	lists := [][]string{m.Default}
	for _, e := range m.Entries {
		lists = append(lists, e.Commands)
	}
	for _, l := range lists {
		if (slices.Contains(l, "go-test-race") || slices.Contains(l, "docs-cli-scan")) && !slices.Contains(l, "koto-tests") {
			return fmt.Errorf("the map selects %q without koto-tests, so the koto tests would run nowhere", l)
		}
	}
	return nil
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
	if c.LocalOnly {
		return fmt.Errorf("%s: local_only keeps the command here, so a run would never leave it to the hosted job", id)
	}
	lines := strings.SplitAfter(withoutComments(workflow), "\n")
	for _, l := range lines {
		if key, _, _ := strings.Cut(l, ":"); l != "" && l[0] != ' ' && !slices.Contains(topLevelKeys, key) {
			return fmt.Errorf("%s: the top level of %s has %q, and this test knows only the keys %s, written without quotes: `defaults` there, however it's spelled, can change how every step runs. If the new key changes nothing the job runs, add it to `topLevelKeys`", id, testsYML, strings.TrimSpace(l), strings.Join(topLevelKeys, ", "))
		}
	}
	// checkFilter reads the paths.
	trigger := block(lines, "  pull_request:\n")
	trigger = strings.Replace(trigger, block(strings.SplitAfter(trigger, "\n"), "    paths:\n"), "", 1)
	for _, part := range []struct{ what, got, want string }{
		{"pull_request trigger, apart from its paths,", trigger, pullRequestText},
		{"env", block(lines, "env:\n"), workflowEnvText},
		{unitJob + " job, apart from its steps,", settings(lines, unitJob), unitJobText},
		{functionalJob + " job, apart from its steps,", settings(lines, functionalJob), functionalJobText},
		{checksJob + " job, apart from its steps,", settings(lines, checksJob), checksJobText},
		{collectJob + " job, which waits for the others,", block(lines, "  "+collectJob+":\n"), collectJobText},
	} {
		if part.got != part.want {
			return changed(id, part.what, part.got, part.want)
		}
	}
	for _, s := range p.steps {
		for _, want := range []string{checkoutStep, s.text} {
			name, _, _ := strings.Cut(want, "\n")
			if got := step(lines, s.job, name); got != want {
				return changed(id, strings.TrimSpace(name)+" step of "+s.job, got, want)
			}
		}
	}
	for _, name := range guardSteps {
		unit, functional := step(lines, unitJob, "      - name: "+name), step(lines, functionalJob, "      - name: "+name)
		if unit == "" || unit != functional {
			return fmt.Errorf("%s: %s: the step %q has to be in both %s and %s, and the same in both", id, testsYML, name, unitJob, functionalJob)
		}
	}
	if !strings.Contains(p.steps[0].text, p.runs) {
		return fmt.Errorf("%s: the step doesn't have the command %q", id, p.runs)
	}
	if err := checkJobNames(lines); err != nil {
		return fmt.Errorf("%s: %w", id, err)
	}
	return nil
}

// settings returns all of a job but its steps. Keys can follow the steps.
func settings(lines []string, job string) string {
	text := block(lines, "  "+job+":\n")
	return strings.Replace(text, block(strings.SplitAfter(text, "\n"), "    steps:\n"), "", 1)
}

// step returns the step of a job that starts with that line.
func step(lines []string, job, first string) string {
	return block(strings.SplitAfter(block(lines, "  "+job+":\n"), "\n"), first+"\n")
}

// topLevelKeys are the keys the workflow has at its top level. None of them is
// `defaults`.
var topLevelKeys = []string{"name", "on", "env", "permissions", "concurrency", "jobs"}

// jobLine is a job's first line, with its key.
var jobLine = regexp.MustCompile(`^  ([A-Za-z_][A-Za-z0-9_-]*):\n$`)

// checkJobNames says which job but `test` could show up under the name a run
// reads, or nil when none can. There's no YAML parser here, so it takes one
// spelling and refuses the rest. A name is compared only up to its first
// expression, since what that gives isn't known here. A name testJob starts
// with is refused too: GitHub adds a matrix's values to "Test".
func checkJobNames(lines []string) error {
	jobs := strings.SplitAfter(block(lines, "jobs:\n"), "\n")
	for _, l := range jobs[1:] {
		if l == "" || strings.HasPrefix(l, "   ") {
			continue
		}
		key := jobLine.FindStringSubmatch(l)
		if key == nil {
			return fmt.Errorf("%s: can't read %q as a job's first line: write the key without quotes, two spaces in, with nothing after its colon", testsYML, strings.TrimSpace(l))
		}
		if key[1] == collectJob {
			continue
		}
		name := ""
		for _, l := range strings.Split(block(jobs, l), "\n") {
			if v, ok := strings.CutPrefix(l, "    name: "); ok {
				v, _, _ = strings.Cut(v, " #")
				name = strings.TrimSpace(v)
			}
		}
		if name == "" || strings.ContainsAny(name[:1], "\"'|>&*!{[") {
			return fmt.Errorf("%s: can't read the name of the job %s: give it a line `name: ...` four spaces in, on one line and without quotes", testsYML, key[1])
		}
		if known, _, _ := strings.Cut(name, "${{"); strings.HasPrefix(testJob, known) {
			return fmt.Errorf("%s: the job %s, named %q, could show up as %q too, and a run that reads that name couldn't tell the two apart: give it a name that differs before any ${{ }}", testsYML, key[1], name, testJob)
		}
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
// ways that would leave a check to a job that doesn't run it, or keep it here.
func TestHostedCheckCatchesDrift(t *testing.T) {
	workflow := readRepo(t, testsYML)
	for _, tc := range []struct{ name, id, old, new, want string }{
		{"the job is renamed", "go-test-race", "    name: Test (ubuntu-latest)\n", "    name: Test Linux\n", "test job, which waits"},
		{"the job skips drafts", "go-test-race", "    name: Test (ubuntu-latest)\n", "    name: Test (ubuntu-latest)\n    if: github.event.pull_request.draft == false\n", "test job, which waits"},
		{"the job runs whatever the others did", "functional", "linux-checks]\n", "linux-checks]\n    if: always()\n", "test job, which waits"},
		{"the job doesn't wait for the unit suite", "go-test-race", "needs: [linux-unit, ", "needs: [", "test job, which waits"},
		{"the job doesn't wait for the functional suite", "functional", "linux-unit, linux-functional, ", "linux-unit, ", "test job, which waits"},
		{"the job doesn't wait for the short checks", "docs-cli-scan", ", linux-checks]", "]", "test job, which waits"},
		{"the unit jobs skip drafts", "go-test-race", "    name: Test (Linux unit, ${{ matrix.part }})\n", "    name: Test (Linux unit, ${{ matrix.part }})\n    if: github.event.pull_request.draft == false\n", "linux-unit job"},
		{"a part has no job", "docs-cli-scan", "          - internal/cli 2 of 3\n", "", "linux-unit job"},
		{"a condition follows the steps", "go-test-race", "  linux-functional:\n", "    if: false\n  linux-functional:\n", "linux-unit job"},
		{"a failure is ignored, set after the steps", "docs-cli-scan", "  linux-functional:\n", "    continue-on-error: true\n  linux-functional:\n", "linux-unit job"},
		{"env follows the steps", "functional", "  linux-checks:\n", "    env:\n      GOFLAGS: -short\n  linux-checks:\n", "linux-functional job"},
		{"defaults follow the steps", "functional", "  linux-checks:\n", "    defaults:\n      run:\n        shell: bash {0}\n  linux-checks:\n", "linux-functional job"},
		{"a failure of the short checks is ignored", "go-test-race", "    name: Test (Linux checks)\n", "    name: Test (Linux checks)\n    continue-on-error: true\n", "linux-checks job"},
		{"a suite's job doesn't look at the checkout afterwards", "functional", "      - name: Verify the suite left the checkout alone\n", "      - name: Look at the checkout\n", "has to be in both"},
		{"pull requests no longer start it", "go-test-race", "  pull_request:\n", "  pull_request_target:\n", "pull_request trigger"},
		{"a second filter joins the paths", "go-test-race", "ready_for_review]\n", "ready_for_review]\n    paths-ignore: ['docs/**']\n", "pull_request trigger"},
		{"the step runs one package", "go-test-race", " scripts/ci/unit-suite.sh \"$PART\"\n", " go test -race ./internal/watch\n", "Test (sentinel HOME)"},
		{"the step ignores the script's result", "docs-cli-scan", " scripts/ci/unit-suite.sh \"$PART\"\n", " scripts/ci/unit-suite.sh \"$PART\" || true\n", "Test (sentinel HOME)"},
		{"every unit job runs the same part", "go-test-race", "PART: ${{ matrix.part }}", "PART: other packages", "Test (sentinel HOME)"},
		{"the script can exit before the command", "docs-cli-scan", "          umask 0002", "          if git diff --quiet; then exit 0; fi\n          umask 0002", "Test (sentinel HOME)"},
		{"nothing runs the two tests skipped by name", "go-test-race", "make test-functional\n", "make test-functional-critical\n", "Functional tests"},
		{"the job checks out another commit", "functional", "persist-credentials: false\n", "persist-credentials: false\n          ref: main\n", "name: Checkout"},
		{"every step's shell changes", "functional", "\njobs:\n", "\ndefaults:\n  run:\n    shell: bash {0}\njobs:\n", "`defaults`"},
		{"every step's shell changes, the key in quotes", "functional", "\njobs:\n", "\n\"defaults\":\n  run:\n    shell: bash {0}\njobs:\n", "`defaults`"},
		{"every step's shell changes, a space before the colon", "functional", "\njobs:\n", "\ndefaults :\n  run:\n    shell: bash {0}\njobs:\n", "`defaults`"},
		{"a second job has the name", "go-test-race", "\njobs:\n", "\njobs:\n  other:\n    name: Test (ubuntu-latest)\n", "the job other"},
		{"a second job has the name, with a comment", "go-test-race", "\njobs:\n", "\njobs:\n  other:\n    name: Test (ubuntu-latest) # again\n", "the job other"},
		{"a second job gets the name from its matrix", "docs-cli-scan", "\njobs:\n", "\njobs:\n  other:\n    name: Test\n    strategy:\n      matrix:\n        os: [ubuntu-latest]\n", "the job other"},
		{"a second job gets the name from an expression", "functional", "\njobs:\n", "\njobs:\n  other:\n    name: Test (${{ matrix.os }})\n", "the job other"},
		{"a second job has the name in quotes", "functional", "\njobs:\n", "\njobs:\n  other:\n    name: \"Test (ubuntu-latest)\"\n", "can't read the name of the job other"},
		{"a second job's name is on the next line", "functional", "\njobs:\n", "\njobs:\n  other:\n    name: >-\n      Test (ubuntu-latest)\n", "can't read the name of the job other"},
		{"a second job has no name, so its key is one", "functional", "\njobs:\n", "\njobs:\n  Test:\n    runs-on: ubuntu-latest\n", "can't read the name of the job Test"},
		{"a second job's key is in quotes", "functional", "\njobs:\n", "\njobs:\n  \"other\":\n    name: Test (ubuntu-latest)\n", "as a job's first line"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(workflow, tc.old) {
				t.Fatalf("the workflow no longer has %q; update this case", tc.old)
			}
			wantError(t, checkHosted(tc.id, readMap(t).Commands[tc.id], strings.ReplaceAll(workflow, tc.old, tc.new)), tc.want)
		})
	}
	for _, tc := range []struct {
		name string
		edit func(*command)
		want string
	}{
		{"the row keeps the command local again", func(c *command) { c.LocalOnly = true }, "local_only keeps the command here"},
		{"the local command changes", func(c *command) { c.Run = append(c.Run, "-tags=x") }, "the local command is now"},
		{"the row names another job", func(c *command) { c.Hosted = []hostedJob{{testsYML, "Test (macos-latest)", unitCommand}} }, "the hosted entry is"},
		{"the hosted entry is gone", func(c *command) { c.Hosted = nil }, "the hosted entry is"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := readMap(t).Commands["go-test-race"]
			tc.edit(&c)
			wantError(t, checkHosted("go-test-race", c, workflow), tc.want)
		})
	}
}

// TestPartsCheckCatchesDrift edits a copy of the workflow or of the unit script
// the ways that would leave a part without a job, run one twice, or let the job
// a run reads pass without a Linux job.
func TestPartsCheckCatchesDrift(t *testing.T) {
	const first, second = "          - internal/cli 1 of 3\n", "          - internal/cli 2 of 3\n"
	for _, tc := range []struct{ name, path, old, new, want string }{
		{"a part has no job", testsYML, second, "", `0 jobs of linux-unit run the part "internal/cli 2 of 3"`},
		{"a part has two jobs", testsYML, second, first + second, `2 jobs of linux-unit run the part "internal/cli 1 of 3"`},
		{"a job runs a part that isn't there", testsYML, second, second + "          - internal/cli 4 of 3\n", `"internal/cli 4 of 3", which is no part`},
		{"the script gets a part more", unitCommand, "  \"other packages\"\n", "  \"other packages\"\n  \"internal/gate\"\n", `0 jobs of linux-unit run the part "internal/gate"`},
		{"a second job runs the unit suite", testsYML, "        run: go vet ./...\n", "        run: scripts/ci/unit-suite.sh\n", "in 2 places"},
		{"a second job runs the functional suite", testsYML, "        run: go vet ./...\n", "        run: make test-functional\n", "in 2 places"},
		{"no job runs the functional suite", testsYML, "XDG_CONFIG_HOME=\"$SENTINEL_CONFIG\" make test-functional\n", "true\n", "in 0 places"},
		{"a new job isn't waited for", testsYML, "\njobs:\n", "\njobs:\n  linux-new:\n    name: Test (Linux new)\n", "doesn't need the job linux-new"},
		{"the functional job isn't waited for", testsYML, "linux-unit, linux-functional, ", "linux-unit, ", "doesn't need the job linux-functional"},
		{"nothing is waited for", testsYML, "    needs: [linux-unit, linux-functional, linux-checks]\n", "", "doesn't need the job linux-unit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := map[string]string{testsYML: readRepo(t, testsYML), unitCommand: readRepo(t, unitCommand)}
			edited := strings.Replace(text[tc.path], tc.old, tc.new, 1)
			if edited == text[tc.path] {
				t.Fatalf("%s no longer has %q; update this case", tc.path, tc.old)
			}
			text[tc.path] = edited
			err := checkParts(text[testsYML], text[unitCommand])
			if err == nil {
				err = checkCollected(text[testsYML])
			}
			wantError(t, err, tc.want)
		})
	}
}

// TestScriptCheckCatchesDrift edits a copy of a script of the unit step the
// ways that would leave a test out or hide a failure. A comment can change.
func TestScriptCheckCatchesDrift(t *testing.T) {
	const suite, split, shard = "scripts/ci/unit-suite.sh", "scripts/ci/check-split.sh", "scripts/ci/cli-shard.sh"
	for _, tc := range []struct{ name, path, old, new, want string }{
		{"the first run skips another test", suite, "-skip '^(TestFeatures|", "-skip '^(TestApply|TestFeatures|", "changed"},
		{"one third isn't run", suite, `for part in 1 2 3; do run_part "$part" & done`, `for part in 1 2; do run_part "$part" & done`, "changed"},
		{"a failed run passes", suite, `exit "$failed"`, "exit 0", "changed"},
		{"a part that ran other tests passes", suite, `fault="it didn't run the tests it was given"`, `fault=""`, "changed"},
		{"a test outside the docs list may read docs", suite, `fault="a test outside cli-docs-tests.txt reads docs/"`, `fault=""`, "changed"},
		{"a lost test only prints", split, `[ "$faults" -eq 0 ] || exit 1`, `[ "$faults" -eq 0 ] || exit 0`, "changed"},
		{"the split drops tests", shard, "number(name) % parts", "number(name) % 5", "changed"},
		{"the macOS check has three parts", suite, "macos_parts=4", "macos_parts=3", "changed"},
		{"a comment changes", suite, "# No -e:", "# Without -e:", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := readRepo(t, tc.path)
			if !strings.Contains(text, tc.old) {
				t.Fatalf("%s no longer has %q; update this case", tc.path, tc.old)
			}
			err := checkScript(tc.path, strings.Replace(text, tc.old, tc.new, 1))
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			wantError(t, err, tc.want)
		})
	}
}

// TestFilterCheckCatchesDrift edits a copy of the workflow's path filter or of
// the map the ways that would leave a check to a job that never starts.
func TestFilterCheckCatchesDrift(t *testing.T) {
	const goFiles = "      - '**.go'\n"
	leftOut := func(pattern string) func(string, *verificationMap) string {
		return func(w string, _ *verificationMap) string {
			return strings.Replace(w, goFiles, "      - '!"+pattern+"'\n"+goFiles, 1)
		}
	}
	replace := func(old, new string) func(string, *verificationMap) string {
		return func(w string, _ *verificationMap) string { return strings.Replace(w, old, new, 1) }
	}
	// A later pattern overrides an earlier one, so a line that puts files back
	// does nothing above the exclusions.
	early := func(line string) func(string, *verificationMap) string {
		const first = "      - '!.github/**'\n"
		return func(w string, _ *verificationMap) string {
			push, pr, _ := strings.Cut(w, "  pull_request:\n") // push lists some of the same lines
			return push + "  pull_request:\n" + strings.Replace(strings.Replace(pr, line, "", 1), first, line+first, 1)
		}
	}
	selects := func(id string, paths ...string) func(string, *verificationMap) string {
		return func(w string, m *verificationMap) string {
			m.Entries = append(m.Entries, entry{paths, []string{id}})
			return w
		}
	}
	for _, tc := range []struct {
		name string
		edit func(workflow string, m *verificationMap) string
		want string
	}{
		{"the filter leaves out documents", leftOut("docs/**"), "docs/** selects docs-cli-scan"},
		{"the filter leaves out part of an entry's paths", leftOut("internal/cli/testdata/**"), "internal/** selects go-test-race"},
		{"an exclusion starts with a wildcard, so it might match any path", leftOut("**.md"), "alone has to start the workflow"},
		{"the filter leaves out a path no entry names", leftOut("README.md"), "README.md, which no entry of the map names"},
		{"the filter leaves out the map", leftOut(".claude/**"), mapPath + " alone has to start the workflow"},
		{"the filter leaves out its own file", replace(goFiles+"      - '.github/workflows/test.yml'\n", goFiles), testsYML + " alone has to start the workflow"},
		{"Go files aren't put back", replace(goFiles, ""), "**.go selects go-test-race"},
		{"Go files are put back too early", early(goFiles), "**.go selects go-test-race"},
		{"the filter leaves out the recipe", leftOut(".tsuku-recipes/**"), ".tsuku-recipes/** alone has to start the workflow"},
		{"its own file is put back too early", early("      - '.github/workflows/test.yml'\n"), testsYML + " alone has to start the workflow"},
		{"the download action is put back too early", early("      - '.github/actions/ci-download/**'\n"), "ci-download/** alone has to start the workflow"},
		{"the unit step's scripts are put back too early", early("      - 'scripts/ci/**'\n"), "scripts/ci/** alone has to start the workflow"},
		{"the filter lists every path the map names", func(w string, m *verificationMap) string {
			var list strings.Builder
			for _, e := range append([]entry{{Paths: alwaysStart}}, m.Entries...) {
				for _, glob := range e.Paths {
					fmt.Fprintf(&list, "      - '%s'\n", glob)
				}
			}
			return strings.Replace(w, "      - '**'\n", list.String(), 1)
		}, "have to start with '**'"},
		{"the filter has a wildcard the map lacks", leftOut("doc?/**"), "read differently"},
		{"the filter has a pattern the map reads otherwise", leftOut("**/README.md"), "read differently"},
		{"the paths are gone", replace("    paths:\n      - '**'\n", "    paths-ignore:\n      - 'docs/**'\n"), "no paths this test can read"},
		{"an entry selects a check for a script", selects("go-test-race", "scripts/hooks/**"), "scripts/hooks/** selects go-test-race"},
		{"an entry selects a check for a workflow", selects("docs-cli-scan", ".github/workflows/release.yml"), ".github/workflows/release.yml selects docs-cli-scan"},
		{"an entry no longer names what the filter leaves out", func(w string, m *verificationMap) string {
			m.Entries = m.Entries[:len(m.Entries)-1]
			return w
		}, "which no entry of the map names"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, m := readRepo(t, testsYML), readMap(t)
			entries := len(m.Entries)
			after := tc.edit(before, &m)
			if after == before && len(m.Entries) == entries {
				t.Fatal("the edit changed nothing; update this case")
			}
			wantError(t, checkFilter(m, after), tc.want)
		})
	}
}

// TestKotoCheckCatchesDrift edits a copy of the map the ways that would leave
// the koto tests run nowhere.
func TestKotoCheckCatchesDrift(t *testing.T) {
	edit := func(f func(*command)) func(*verificationMap) {
		return func(m *verificationMap) {
			c := m.Commands["koto-tests"]
			f(&c)
			m.Commands["koto-tests"] = c
		}
	}
	for _, tc := range []struct {
		name string
		edit func(*verificationMap)
		want string
	}{
		{"the row is gone", func(m *verificationMap) { delete(m.Commands, "koto-tests") }, "has to run and count"},
		{"a test is no longer named", edit(func(c *command) { c.Run[2] = strings.Replace(c.Run[2], "|"+kotoTests[3], "", 1) }), "has to run and count"},
		{"a skipped test passes", edit(func(c *command) { c.Run[2] = strings.Replace(c.Run[2], "= 4 ]", "-ge 0 ]", 1) }), "has to run and count"},
		{"the row can go to a hosted job", edit(func(c *command) { c.LocalOnly = false }), "has to be local_only"},
		{"the default leaves it out", func(m *verificationMap) { m.Default = []string{"go-test-race"} }, "without koto-tests"},
		{"an entry leaves it out", func(m *verificationMap) {
			m.Entries = append(m.Entries, entry{[]string{"plugins/**"}, []string{"docs-cli-scan"}})
		}, "without koto-tests"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := readMap(t)
			tc.edit(&m)
			wantError(t, checkKotoTests(m), tc.want)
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
	"internal/cli/*_test.go":   append([]string{"TestListAgentMCPServers_RealCodexWritesNoConfig"}, kotoTestsCLI...),
	"internal/watch/*_test.go": append([]string{"TestKotoStore_SessionViewLetsInstalledKotoStatusRun"}, kotoTestsWatch...),
	"test/functional/features/*.feature": {
		"a dispatched Codex worker keeps its granted posture across a resume",
		"a reap moves a named file into a kept set on another volume",
		"a kept set on a volume attached read-only keeps the unit with nothing moved",
		"a move that would leave the kept set's volume under the free-disk floor keeps the unit with nothing moved",
		"niwa reap keeps a clean unit whose listed session's job directory is on another device",
	},
}

// TestSkippedTestsAreNamed keeps the prose's list of what skips on the runner
// naming tests that exist.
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

// TestKotoCommandRefusesSkips runs the koto-tests command with a stand-in for
// go: without a usable koto the tests skip and go test still exits 0, and a
// test whose subtests all skip even reads as passed.
func TestKotoCommandRefusesSkips(t *testing.T) {
	run := readMap(t).Commands["koto-tests"].Run
	var pass, skip strings.Builder
	for _, name := range kotoTests {
		fmt.Fprintf(&pass, "--- PASS: %s (0.01s)\n", name)
		fmt.Fprintf(&skip, "--- SKIP: %s (0.00s)\n", name)
	}
	for _, tc := range []struct {
		name, output, exit string
		want               string // empty when the command has to pass
	}{
		{"every test passes", pass.String(), "0", ""},
		{"every test skips", skip.String(), "0", "koto is missing or too old"},
		{"only a subtest skips", pass.String() + "    --- SKIP: " + kotoTests[3] + "/clear (0.00s)\n", "0", "koto is missing or too old"},
		{"a test is missing", strings.SplitN(pass.String(), "\n", 2)[1], "0", "not every koto test ran and passed"},
		{"a test fails", pass.String(), "1", "not every koto test ran and passed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			script := "#!/bin/sh\ncat <<'EOF'\n" + tc.output + "EOF\nexit " + tc.exit + "\n"
			if err := os.WriteFile(filepath.Join(dir, "go"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(run[0], run[1:]...)
			cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			out, err := cmd.CombinedOutput()
			if tc.want == "" {
				if err != nil {
					t.Fatalf("the command failed: %v\n%s", err, out)
				}
				return
			}
			if err == nil || !strings.Contains(string(out), tc.want) {
				t.Fatalf("error %v, want a failure that says %q:\n%s", err, tc.want, out)
			}
		})
	}
}

// makeWithFakeGo runs make in the repository with a stand-in for go, a shell
// script, so nothing is built or tested. FLOCK is empty: a functional suite
// may be running in this checkout.
func makeWithFakeGo(t *testing.T, script string, args ...string) (string, error) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("make", append([]string{"-C", repoRoot, "FLOCK="}, args...)...)
	cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// TestFunctionalTargetChecksDecidingTime: on Linux make test-functional checks
// the deciding time and runs the suite, whichever fails, and names what did. A
// dry run runs neither. The tagged unit tests, which the target runs first,
// pass here: TestTaggedTargetRefusesTestsThatDidNotRun has their failures.
func TestFunctionalTargetChecksDecidingTime(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the target checks the deciding time on Linux only")
	}
	for _, tc := range []struct{ name, timing, suite, failed string }{
		{"both pass", "0", "0", ""},
		{"the timing fails", "1", "0", "test-deciding-time"},
		{"the suite fails", "0", "1", "the functional suite"},
		{"both fail", "1", "1", "test-deciding-time and the functional suite"},
	} {
		script := "case \"$*\" in\n" +
			"list*niwa_functional*) echo \"$PWD/internal/buildinfo/testbuild_functional_test.go\";;\n" +
			"*niwa_functional*TestFunctional_*) echo '--- PASS: TestFunctional_IsTestBuildWithTheTag (0.00s)';;\n" +
			"*TestDecidingIsQuick*) echo '--- PASS: TestDecidingIsQuick (2.00s)'; exit " + tc.timing + ";;\n" +
			"*./test/functional/*) echo 'the suite ran'; exit " + tc.suite + ";;\nesac\n"
		t.Run(tc.name, func(t *testing.T) {
			out, err := makeWithFakeGo(t, script, "test-functional")
			if (err == nil) != (tc.failed == "") {
				t.Errorf("error %v, want what failed to be %q", err, tc.failed)
			}
			want := []string{"--- PASS: TestDecidingIsQuick", "the suite ran\n"}
			if tc.failed != "" {
				want = append(want, "test-functional: failed: "+tc.failed+"\n")
			}
			for _, w := range want {
				if !strings.Contains(out, w) {
					t.Errorf("the output doesn't have %q:\n%s", w, out)
				}
			}
		})
	}
	if out, err := makeWithFakeGo(t, "echo 'go ran'\n", "-n", "test-functional"); err != nil || strings.Contains(out, "\ngo ran\n") {
		t.Errorf("a dry run: error %v, and it must not run go:\n%s", err, out)
	}
}

// TestDecidingTimeTargetRefusesSkips: TestDecidingIsQuick skips under the race
// detector, so this check is the only one CI makes of its limit, and go test
// exits 0 when the test skips or no longer exists.
func TestDecidingTimeTargetRefusesSkips(t *testing.T) {
	const mean = "    watcher_bringback_test.go:1: 5ms a pass over 50 sessions\n"
	for _, tc := range []struct {
		name, output, exit string
		pass               bool
	}{
		{"it passes", "--- PASS: TestDecidingIsQuick (2.00s)\n" + mean + "PASS\n", "0", true},
		{"it skips", "--- SKIP: TestDecidingIsQuick (0.00s)\nPASS\n", "0", false},
		{"it was renamed", "testing: warning: no tests to run\nPASS\n", "0", false},
		{"it fails", "--- FAIL: TestDecidingIsQuick (6.00s)\n" + mean + "FAIL\n", "1", false},
		{"the package fails after it", "--- PASS: TestDecidingIsQuick (2.00s)\n" + mean + "FAIL\n", "1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := makeWithFakeGo(t, "cat <<'EOF'\n"+tc.output+"EOF\nexit "+tc.exit+"\n", "test-deciding-time")
			if (err == nil) != tc.pass {
				t.Fatalf("error %v, want a pass: %v\n%s", err, tc.pass, out)
			}
			if !strings.Contains(out, tc.output) {
				t.Errorf("the target hides go test's output:\n%s", out)
			}
		})
	}
}
