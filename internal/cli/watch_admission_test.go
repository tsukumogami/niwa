package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
)

// The launch floor over whole `niwa watch --once` passes. A pass runs against a
// fake GitHub server (NIWA_GITHUB_API_URL) with diskspace.Free stubbed; only
// provisioning, the head fetch and the stage's launch are fakes. The tests
// mutate package globals and the working directory, so none runs in parallel.

type watchAdmissionEnv struct {
	root       string
	provisions int
	saved      *[]watch.StagedRecord
}

// newWatchAdmissionEnv builds a workspace watching the acme org with one
// stageable PR (acme/widget#7) and a machine config holding globalBody after
// watch_sandbox = "required".
func newWatchAdmissionEnv(t *testing.T, globalBody string) *watchAdmissionEnv {
	t.Helper()
	e := &watchAdmissionEnv{}
	root, _ := setupWatchCharEnv(t)
	e.root = root
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	installWatchCharFakes(t)
	claudeListingOnPath(t)

	appendWorkspaceConfig(t, root, "\n[[sources]]\norg = \"acme\"\n")
	e.setMachineConfig(t, globalBody)
	gh := newKeptRestageGitHub(t, watchCharHeadSHA)
	t.Setenv("NIWA_GITHUB_API_URL", gh.url)
	t.Setenv("GITHUB_TOKEN", "test-token")

	prevProvision := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, r, cwd, namePrefix, sep string, n int) (provisionResult, error) {
		e.provisions++
		return prevProvision(ctx, r, cwd, namePrefix, sep, n)
	}
	t.Cleanup(func() { provisionInstanceFunc = prevProvision })
	fetchPRHeadFunc = func(_ context.Context, _, _, checkoutDir, _ string) error {
		fakePRClone(t, checkoutDir)
		return nil
	}
	dispatchLaunch = func(_ context.Context, req launchRequest) error {
		writeTestFile(t, filepath.Join(req.InstanceDir, watch.DefaultDraftRelPath), keptRestageDraft)
		return nil
	}
	e.saved = recordSaves(t, 0)
	chdir(t, root)
	return e
}

func (e *watchAdmissionEnv) setMachineConfig(t *testing.T, body string) {
	t.Helper()
	writeTestFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "niwa", "config.toml"),
		"[global]\nwatch_sandbox = \"required\"\n"+body)
}

func (e *watchAdmissionEnv) pass() (string, string, error) {
	cmd, out, errOut := newWatchCharCmd()
	err := runWatchOnce(cmd, nil)
	return out.String(), errOut.String(), err
}

const watchAdmissionDeferLine = "niwa watch: deferred PR #7: disk 10.0 GiB available, floor 1000000 GiB"

// assertReviewStaged requires stdout to hold one staged line for
// acme/widget#number, in a sandboxed pass's words, and returns the review's
// name: its short form and number, then its own random digits.
func assertReviewStaged(t *testing.T, stdout string, number int) string {
	t.Helper()
	line := regexp.MustCompile(fmt.Sprintf(`(?m)^niwa watch: staged review for acme/widget#%[1]d \(handle (watch_acme_widget_%[1]d-[0-9a-f]{8})\) -- out-of-instance writes are hard-denied$`, number))
	found := line.FindAllStringSubmatch(stdout, -1)
	if len(found) != 1 {
		t.Fatalf("%d staged lines for acme/widget#%d, want 1; stdout:\n%s", len(found), number, stdout)
	}
	return found[0][1]
}

// assertNoReviewRecord requires the workspace to hold no staged record.
func assertNoReviewRecord(t *testing.T, root string) {
	t.Helper()
	if handles, err := watch.ListStagedHandles(root); err != nil || len(handles) != 0 {
		t.Errorf("staged records %v (%v), want none", handles, err)
	}
}

// assertUnrecorded requires the PR to be in neither the handled set nor the
// staged records.
func (e *watchAdmissionEnv) assertUnrecorded(t *testing.T) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.root, ".niwa", "watch-handled"))
	if err == nil && strings.Contains(string(b), "acme/widget#7") {
		t.Errorf("the handled set records the deferred PR:\n%s", b)
	}
	assertNoReviewRecord(t, e.root)
	if len(*e.saved) != 0 {
		t.Errorf("%d staged record write(s) for a deferred PR", len(*e.saved))
	}
}

func assertNoAdmissionOutput(t *testing.T, stdout, stderr string) {
	t.Helper()
	for _, s := range []string{stdout, stderr} {
		for _, bad := range []string{"deferred", "admission", "launch anyway", "refused"} {
			if strings.Contains(s, bad) {
				t.Errorf("output carries %q, want no admission output:\n%s", bad, s)
			}
		}
	}
}

// assertDeferred checks a pass that deferred the one PR: the defer line, none
// of the refusal text, no stage, nothing recorded.
func (e *watchAdmissionEnv) assertDeferred(t *testing.T, stdout, stderr string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("a deferring pass must exit 0: %v\nstderr:\n%s", err, stderr)
	}
	assertStdoutLine(t, stdout, watchAdmissionDeferLine)
	if strings.Count(stdout, "deferred PR") != 1 {
		t.Errorf("want exactly one defer line:\n%s", stdout)
	}
	if strings.Contains(stdout, "nothing to stage") {
		t.Errorf("a pass that deferred printed \"nothing to stage\":\n%s", stdout)
	}
	for _, s := range []string{stdout, stderr} {
		for _, bad := range []string{"refused", "launch anyway", "turn the check off", "resource:", "--skip-admission"} {
			if strings.Contains(s, bad) {
				t.Errorf("output carries %q; watch prints the short verdict only:\n%s", bad, s)
			}
		}
	}
	if e.provisions != 0 {
		t.Errorf("provisioned %d instance(s) for a deferred PR", e.provisions)
	}
	e.assertUnrecorded(t)
}

func TestRunWatchOnce_UnderTheFloorDefersThenStagesOnceFreeSpaceReturns(t *testing.T) {
	e := newWatchAdmissionEnv(t, "[global.admission]\ndisk_floor_gib = 1000000\n")
	stubFree(t, 10<<30, nil)

	stdout, stderr, err := e.pass()
	e.assertDeferred(t, stdout, stderr, err)

	// A second pass still under the floor defers again, the same way.
	stdout, stderr, err = e.pass()
	e.assertDeferred(t, stdout, stderr, err)

	// The floor drops below free space: the PR deferred before stages at the
	// same head.
	e.setMachineConfig(t, "[global.admission]\ndisk_floor_gib = 5\n")
	stdout, stderr, err = e.pass()
	if err != nil {
		t.Fatalf("pass after the floor was lowered: %v\nstderr:\n%s", err, stderr)
	}
	name := assertReviewStaged(t, stdout, 7)
	assertNoAdmissionOutput(t, stdout, stderr)
	if e.provisions != 1 {
		t.Errorf("provisioned %d instances, want 1", e.provisions)
	}
	if got := readHandledFile(t, e.root); !strings.Contains(got, "acme/widget#7@"+watchCharHeadSHA+"\n") {
		t.Errorf("handled set after the stage:\n%s\nwant acme/widget#7 at %s", got, watchCharHeadSHA)
	}
	if _, err := watch.LoadStagedRecord(e.root, name); err != nil {
		t.Errorf("no staged record after the stage: %v", err)
	}
}

func TestRunWatchOnce_AWorkspaceFloorDefersWhenTheMachineSetsNone(t *testing.T) {
	e := newWatchAdmissionEnv(t, "")
	appendWorkspaceConfig(t, e.root, "\n[session.admission]\ndisk_floor_gib = 1000000\n")
	stubFree(t, 10<<30, nil)

	stdout, stderr, err := e.pass()
	e.assertDeferred(t, stdout, stderr, err)
}

func TestRunWatchOnce_TheOffSwitchStagesUnderTheFloorWithNoAdmissionOutput(t *testing.T) {
	e := newWatchAdmissionEnv(t, "[global.admission]\nenabled = false\ndisk_floor_gib = 1000000\n")
	stubFree(t, 10<<30, nil)

	stdout, stderr, err := e.pass()
	if err != nil {
		t.Fatalf("pass: %v\nstderr:\n%s", err, stderr)
	}
	assertReviewStaged(t, stdout, 7)
	assertNoAdmissionOutput(t, stdout, stderr)
	if e.provisions != 1 {
		t.Errorf("provisioned %d instances, want 1", e.provisions)
	}
}

func TestRunWatchOnce_OverTheFloorStagesAsBefore(t *testing.T) {
	e := newWatchAdmissionEnv(t, "[global.admission]\ndisk_floor_gib = 5\n")
	stubFree(t, 10<<30, nil)

	stdout, stderr, err := e.pass()
	if err != nil {
		t.Fatalf("pass: %v\nstderr:\n%s", err, stderr)
	}
	assertReviewStaged(t, stdout, 7)
	assertNoAdmissionOutput(t, stdout, stderr)
}

func TestRunWatchOnce_AFailedReadingPrintsTheSkipLineAndStages(t *testing.T) {
	e := newWatchAdmissionEnv(t, "[global.admission]\ndisk_floor_gib = 1000000\n")
	stubFree(t, 0, errors.New("statfs failed"))

	stdout, stderr, err := e.pass()
	if err != nil {
		t.Fatalf("pass: %v\nstderr:\n%s", err, stderr)
	}
	assertReviewStaged(t, stdout, 7)
	if got := strings.Count(stderr, "niwa: admission check skipped: could not read free disk on "); got != 1 {
		t.Errorf("stderr carries %d skip lines, want 1:\n%s", got, stderr)
	}
	if strings.Contains(stdout, "deferred") {
		t.Errorf("a failed reading deferred the PR:\n%s", stdout)
	}
	if e.provisions != 1 {
		t.Errorf("provisioned %d instances, want 1", e.provisions)
	}
}

func TestRunWatchOnce_ANegativeMachineFloorFailsThePassBeforeStaging(t *testing.T) {
	e := newWatchAdmissionEnv(t, "[global.admission]\ndisk_floor_gib = -1\n")
	stubFree(t, 10<<30, nil)

	stdout, stderr, err := e.pass()
	if err == nil {
		t.Fatalf("a negative machine floor must fail the pass\nstdout:\n%s", stdout)
	}
	cfgPath := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "niwa", "config.toml")
	if !strings.Contains(err.Error(), "disk_floor_gib") || !strings.Contains(err.Error(), cfgPath) {
		t.Errorf("error %q must name the key and %s", err, cfgPath)
	}
	if e.provisions != 0 {
		t.Errorf("provisioned %d instance(s) after a load error", e.provisions)
	}
	assertNoAdmissionOutput(t, stdout, stderr)
	e.assertUnrecorded(t)
}

// A review watch is already continuing is never checked: under a floor the
// reading is far below, the wake still goes out and no defer line prints.
func TestRunWatchOnce_AContinuingReviewIsNeverChecked(t *testing.T) {
	p := newWatchPassFixture(t, nil)
	writeTestFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "niwa", "config.toml"),
		"[global]\nwatch_sandbox = \"required\"\n\n[global.admission]\ndisk_floor_gib = 1000000\n")
	stubFree(t, 10<<30, nil)
	recordSaves(t, 0)

	out, err := p.pass(t)
	p.assertDelivered(t, out, err, 1, watchCharHeadSHA)
	if strings.Contains(out, "deferred") {
		t.Errorf("a continuing review was deferred:\n%s", out)
	}
	if p.provisions != 0 {
		t.Errorf("a continuation provisioned %d instance(s)", p.provisions)
	}
}
