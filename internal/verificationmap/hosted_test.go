// Package verificationmap holds only tests. They check
// .claude/shirabe-extensions/verification-map.json, the map of local checks
// /work-on runs, against the workflows it names.
//
// A `hosted` entry says a pull-request job runs the tests a local command
// does, and a run trusts it to settle a local command that timed out. At run
// time only the job's name and result are checked, so this test checks the
// rest. A change to the map alone doesn't start the Tests workflow; the next
// change that does runs this test over it.
package verificationmap

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mvdan.cc/sh/v3/syntax"
)

const (
	repoRoot  = "../.."
	mapPath   = ".claude/shirabe-extensions/verification-map.json"
	prosePath = ".claude/shirabe-extensions/work-on.md"
	testsYML  = ".github/workflows/test.yml"
)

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

type verificationMap struct {
	Commands map[string]command `json:"commands"`
	Entries  []struct {
		Paths    []string `json:"paths"`
		Commands []string `json:"commands"`
	} `json:"entries"`
	Default []string `json:"default"`
}

// binaryTests are the tests a hosted `go test` may skip by name. Without
// NIWA_TEST_BINARY they skip locally too, and the job has to run them with
// the binary in a step of its own (binarySuite).
const binaryTests = "^(TestFeatures|TestDispatchAuthorityRefusalExitsNonZeroDirect)$"

const binarySuite = "make test-functional"

// startGaps are the paths that select a command without all of them starting
// the workflow its hosted entry names. The command has to be local_only: it
// then always starts here, and a timed-out one waits on a job that never
// reports and fails, where a command left to that job from the start would
// pass with nothing having run it.
var startGaps = map[string][]string{
	"go-test-race":  {defaultList, "cmd/**", "internal/**"},
	"docs-cli-scan": {"docs/**"},
}

// defaultList stands for the map's default list, which any path can select.
const defaultList = "the default list"

// kotoTests are the tests, by package, that skip on a runner because it has no
// koto. The prose half of the map tells whoever settles a timeout on hosted
// CI to run them by hand.
var kotoTests = map[string][]string{
	"internal/cli":   {"TestReviewNeedAgainstKoto", "TestReviewFollowup_ClearAgainstKoto"},
	"internal/watch": {"TestNeedClientAgainstKoto", "TestSharedWaitItemAgainstKoto"},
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
	m := readMap(t)
	for _, id := range []string{"go-test-race", "docs-cli-scan"} {
		if len(m.Commands[id].Hosted) == 0 {
			t.Errorf("%s names no hosted job, so a run where it times out can't be settled by CI", id)
		}
	}
	for id, c := range m.Commands {
		for _, h := range c.Hosted {
			if err := checkHosted(m, id, h, readRepo(t, h.Workflow)); err != nil {
				t.Errorf("%s: hosted %s / %s: %v", id, h.Workflow, h.Job, err)
			}
		}
	}
}

// TestKotoTestsExist keeps the commands in the prose naming real tests: a
// renamed one would match nothing.
func TestKotoTestsExist(t *testing.T) {
	prose := readRepo(t, prosePath)
	for pkg, names := range kotoTests {
		files, err := filepath.Glob(filepath.Join(repoRoot, pkg, "*_test.go"))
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
			if !strings.Contains(src.String(), "\nfunc "+name+"(t *testing.T)") {
				t.Errorf("%s has no test %s: update kotoTests and %s", pkg, name, prosePath)
			}
			if !strings.Contains(prose, name) {
				t.Errorf("%s doesn't name %s", prosePath, name)
			}
		}
	}
}

// checkHosted says why the job a hosted entry names can't stand in for the
// command, or nil when it can.
func checkHosted(m verificationMap, id string, h hostedJob, workflowText string) error {
	wf, err := parseWorkflow(workflowText)
	if err != nil {
		return err
	}
	if err := startsForEveryChange(m, id, wf); err != nil {
		return err
	}
	j, leg, err := findJob(wf, h.Job)
	if err != nil {
		return err
	}
	// A draft runs a job only when nothing holds it back, and the hosted
	// result is read while the pull request is still a draft.
	for _, k := range []string{"if", "needs", "continue-on-error", "uses", "defaults", "unreadable"} {
		if v, ok := j.keys[k]; ok {
			return fmt.Errorf("the job has `%s: %s`, so it may not run, or not fail, on every pull request", k, v)
		}
	}
	ran := false
	for _, s := range j.steps {
		if stepRuns(s, leg, h.Runs) {
			ran = true
		}
	}
	if !ran {
		return fmt.Errorf("no step that always runs has the command %q", h.Runs)
	}
	return sameTests(m.Commands[id].Run, h.Runs, j, leg)
}

// startsForEveryChange holds the map to the workflow's triggers: a change that
// selects the command starts the workflow, or the command is local_only and
// the gap is one startGaps lists.
func startsForEveryChange(m verificationMap, id string, wf *workflow) error {
	if len(wf.other) > 0 {
		return fmt.Errorf("the pull_request trigger has filters not read here: %v", wf.other)
	}
	if wf.branches != nil && !slices.Contains(wf.branches, "main") {
		return fmt.Errorf("the workflow doesn't run on pull requests to main")
	}
	for _, typ := range []string{"opened", "synchronize"} {
		if wf.types != nil && !slices.Contains(wf.types, typ) {
			return fmt.Errorf("the pull_request trigger leaves out %q", typ)
		}
	}
	for _, p := range wf.paths {
		if strings.HasPrefix(p, "!") {
			return fmt.Errorf("the path filter excludes %q, which isn't read here", p)
		}
	}
	for _, gap := range gaps(m, id, wf) {
		if !m.Commands[id].LocalOnly {
			return fmt.Errorf("%s selects it without always starting the workflow, so it has to be local_only", gap)
		}
		if !slices.Contains(startGaps[id], gap) {
			return fmt.Errorf("%s selects it, and the workflow's path filter doesn't list that", gap)
		}
	}
	return nil
}

// gaps returns what selects the command and isn't in the workflow's path
// filter as a whole.
func gaps(m verificationMap, id string, wf *workflow) []string {
	if wf.paths == nil {
		return nil
	}
	var out []string
	if slices.Contains(m.Default, id) {
		out = append(out, defaultList)
	}
	for _, e := range m.Entries {
		if !slices.Contains(e.Commands, id) {
			continue
		}
		for _, p := range e.Paths {
			// The map spells "any .go file" `**.go`; GitHub spells it `**/*.go`.
			if strings.HasPrefix(p, "**.") {
				p = "**/*" + p[2:]
			}
			if !slices.Contains(wf.paths, p) {
				out = append(out, p)
			}
		}
	}
	return out
}

func findJob(wf *workflow, name string) (job, string, error) {
	var found []job
	var leg string
	for _, j := range wf.jobs {
		for i, l := range j.legs {
			if l == name {
				found = append(found, j)
				if i < len(j.oses) {
					leg = j.oses[i]
				}
			}
		}
	}
	if len(found) != 1 {
		return job{}, "", fmt.Errorf("%d jobs of the workflow report as %q, want one", len(found), name)
	}
	return found[0], leg, nil
}

// stepRuns reports whether the step always runs the command in the given
// matrix leg, with its failure failing the job.
func stepRuns(s step, leg, want string) bool {
	if cond, ok := s.keys["if"]; ok && (leg == "" || cond != "matrix.os == '"+leg+"'") {
		return false
	}
	for _, k := range []string{"continue-on-error", "working-directory", "shell"} {
		if _, ok := s.keys[k]; ok {
			return false
		}
	}
	wantArgs, err := commandsOf(want)
	if err != nil || len(wantArgs) != 1 {
		return false
	}
	got, err := commandsOf(s.run)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(got, func(a []string) bool { return slices.Equal(a, wantArgs[0]) })
}

// commandsOf returns the argv of each command a script runs in the open:
// statements and `&&` chains, with variable assignments before a command
// dropped. A command under `||`, `!`, `&`, a pipe, a condition or a loop, or
// one with an expansion in its arguments, isn't returned.
func commandsOf(script string) ([][]string, error) {
	f, err := syntax.NewParser().Parse(strings.NewReader(script), "")
	if err != nil {
		return nil, err
	}
	var out [][]string
	var walk func(*syntax.Stmt)
	walk = func(s *syntax.Stmt) {
		if s.Negated || s.Background {
			return
		}
		switch c := s.Cmd.(type) {
		case *syntax.BinaryCmd:
			if c.Op == syntax.AndStmt {
				walk(c.X)
				walk(c.Y)
			}
		case *syntax.CallExpr:
			var argv []string
			for _, w := range c.Args {
				v, ok := literal(w)
				if !ok {
					return
				}
				argv = append(argv, v)
			}
			if len(argv) > 0 {
				out = append(out, argv)
			}
		}
	}
	for _, s := range f.Stmts {
		walk(s)
	}
	return out, nil
}

func literal(w *syntax.Word) (string, bool) {
	var b strings.Builder
	for _, p := range w.Parts {
		switch p := p.(type) {
		case *syntax.Lit:
			b.WriteString(p.Value)
		case *syntax.SglQuoted:
			b.WriteString(p.Value)
		default:
			return "", false
		}
	}
	return b.String(), true
}

// goTest is a `go test` argv taken apart.
type goTest struct {
	race     bool
	skip     string
	packages []string
}

// parseGoTest reads the flags the two sides use. Any other flag, -run, -tags
// and -short among them, changes which tests run or how, so it's an error
// until someone decides what it means here.
func parseGoTest(argv []string) (goTest, error) {
	var g goTest
	if len(argv) < 2 || argv[0] != "go" || argv[1] != "test" {
		return g, fmt.Errorf("%q isn't a go test command, and nothing here can compare its tests", argv)
	}
	for i := 2; i < len(argv); i++ {
		switch a := argv[i]; {
		case a == "-race":
			g.race = true
		case a == "-count=1":
			// Go's test cache off: the same tests.
		case (a == "-timeout" || a == "-skip") && i+1 < len(argv):
			i++
			if a == "-skip" {
				g.skip = argv[i]
			}
		case strings.HasPrefix(a, "-"):
			return g, fmt.Errorf("the flag %q isn't read here", a)
		default:
			g.packages = append(g.packages, a)
		}
	}
	return g, nil
}

// sameTests holds the hosted command to every test the local one selects.
func sameTests(local []string, runs string, j job, leg string) error {
	l, err := parseGoTest(local)
	if err != nil {
		return fmt.Errorf("the local command: %w", err)
	}
	cmds, err := commandsOf(runs)
	if err != nil || len(cmds) != 1 {
		return fmt.Errorf("`runs` isn't one command: %q", runs)
	}
	h, err := parseGoTest(cmds[0])
	if err != nil {
		return fmt.Errorf("the hosted command: %w", err)
	}
	if l.race && !h.race {
		return fmt.Errorf("the local command runs the race detector and the hosted one doesn't")
	}
	for _, p := range l.packages {
		if !slices.Contains(h.packages, p) && !slices.Contains(h.packages, "./...") {
			return fmt.Errorf("the hosted command doesn't run the package %s: it runs %v", p, h.packages)
		}
	}
	if h.skip == l.skip {
		return nil
	}
	if h.skip != binaryTests {
		return fmt.Errorf("the hosted command skips %q, which the local one runs", h.skip)
	}
	for _, s := range j.steps {
		if stepRuns(s, leg, binarySuite) {
			return nil
		}
	}
	return fmt.Errorf("the hosted command skips %q and no step of the job runs `%s`", h.skip, binarySuite)
}

// TestHostedCheckCatchesDrift edits a copy of the real workflow, or of the
// map, the ways that would leave the local check to a job that doesn't do it.
func TestHostedCheckCatchesDrift(t *testing.T) {
	const race = "go-test-race"
	text := readRepo(t, testsYML)
	base := readMap(t)
	if len(base.Commands[race].Hosted) == 0 {
		t.Fatal("go-test-race names no hosted job")
	}
	h := base.Commands[race].Hosted[0]
	if err := checkHosted(base, race, h, text); err != nil {
		t.Fatalf("the workflow as committed: %v", err)
	}

	unitStep := "- name: Test (sentinel HOME)\n        if: matrix.os == 'ubuntu-latest'\n"
	for _, tc := range []struct {
		name, old, new, want string
	}{
		{"the job is renamed", "    name: Test\n", "    name: Unit\n", "report as"},
		{"the matrix leg is renamed", "os: [ubuntu-latest]", "os: [ubuntu-24.04]", "report as"},
		{"pull requests no longer start it", "  pull_request:\n    branches", "  pull_request_target:\n    branches", "doesn't run on pull_request"},
		{"a push no longer starts it again", "types: [opened, synchronize, ", "types: [opened, ", "leaves out"},
		{"the path filter drops go files", "- '**/*.go'\n", "- 'cmd/**'\n", "path filter doesn't list"},
		{"the job skips drafts", "    name: Test\n", "    name: Test\n    if: github.event.pull_request.draft == false\n", "`if:"},
		{"the job can't fail the check", "    name: Test\n", "    name: Test\n    continue-on-error: true\n", "continue-on-error"},
		{"the step is conditional", unitStep, strings.Replace(unitStep, "matrix.os == 'ubuntu-latest'", "github.event_name == 'push'", 1), "no step that always runs"},
		{"the step's failure is ignored", unitStep, unitStep + "        continue-on-error: true\n", "no step that always runs"},
		{"the command runs one package", "NonZeroDirect)$' ./...", "NonZeroDirect)$' ./internal/cli", "no step that always runs"},
		{"the command's failure is swallowed", "NonZeroDirect)$' ./...", "NonZeroDirect)$' ./... || true", "no step that always runs"},
		{"the command skips another test", "-skip '^(TestFeatures|", "-skip '^(TestApply|TestFeatures|", "no step that always runs"},
		{"nothing runs the skipped tests", "make test-functional\n", "make test-functional-critical\n", "no step of the job runs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(text, tc.old) {
				t.Fatalf("the workflow no longer has %q; update this case", tc.old)
			}
			err := checkHosted(base, race, h, strings.ReplaceAll(text, tc.old, tc.new))
			wantError(t, err, tc.want)
		})
	}

	// The entry and the workflow changed together still have to match the
	// local command.
	for _, tc := range []struct {
		name, old, new, want string
	}{
		{"both narrow the packages", "./...", "./internal/cli", "doesn't run the package"},
		{"both drop the race detector", "go test -race", "go test", "race detector"},
		{"both skip another test", "-skip '^(TestFeatures|", "-skip '^(TestApply|TestFeatures|", "which the local one runs"},
		{"both select by name", "go test -race -timeout 20m", "go test -race -run TestApply -timeout 20m", `"-run" isn't read`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			moved := h
			moved.Runs = strings.Replace(h.Runs, tc.old, tc.new, 1)
			err := checkHosted(base, race, moved, strings.ReplaceAll(text, tc.old, tc.new))
			wantError(t, err, tc.want)
		})
	}

	t.Run("the command is no longer local_only", func(t *testing.T) {
		m := readMap(t)
		c := m.Commands[race]
		c.LocalOnly = false
		m.Commands[race] = c
		wantError(t, checkHosted(m, race, h, text), "has to be local_only")
	})
	t.Run("an entry selects it for another path that starts nothing", func(t *testing.T) {
		m := readMap(t)
		m.Entries[0].Paths = append(m.Entries[0].Paths, "assets/**")
		wantError(t, checkHosted(m, race, h, text), "path filter doesn't list")
	})
}

func wantError(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("passed, want an error with %q", want)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("got %q, want an error with %q", err, want)
	}
	t.Log(err)
}
