package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Issue 1034: niwa's plugin pre-warm writes .claude/settings.local.json at
// the root of every instance it provisions for a watch session. The removal
// rule counted that file as work outside every repository, so every
// discarded review kept its instance. These tests stand in for the pre-warm
// with a provisioning step that writes the file as `claude plugin install
// --scope local` does, and use the staged-pass and document-staging
// harnesses: a GitHub fake, a faked fetch and launch, and no Claude daemon.
// They mutate package globals and the working directory, so none of them
// runs in parallel.

// prewarmedLocalSettingsRel is where the pre-warm writes the plugins'
// enablement, relative to the instance.
const prewarmedLocalSettingsRel = ".claude/settings.local.json"

// provisionWithPrewarm makes every provisioning after it write
// .claude/settings.local.json at the instance root (prewarmLocalSettings),
// as the plugin pre-warm does inside provisioning, before the stage writes
// anything of its own.
func provisionWithPrewarm(t *testing.T) {
	t.Helper()
	prev := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, root, cwd, namePrefix, sep string, workers int) (provisionResult, error) {
		res, err := prev(ctx, root, cwd, namePrefix, sep, workers)
		if err != nil {
			return res, err
		}
		writePrewarmLocalSettings(t, res.Path)
		// The stand-in writes after the real provisioner returned, so it
		// records what it wrote as Create's own record does for the real
		// pre-warm.
		if err := workspace.RecordProvisionedFiles(res.Path); err != nil {
			t.Fatal(err)
		}
		return res, nil
	}
	t.Cleanup(func() { provisionInstanceFunc = prev })
}

// newPrewarmDiscardEnv is newDiscardEnv with the pre-warm stand-in in place
// for the pass that stages the reviews.
func newPrewarmDiscardEnv(t *testing.T, prs []stagedPassPR) *discardEnv {
	t.Helper()
	e, g := newStagedPassEnv(t, prs)
	provisionWithPrewarm(t)
	fetchPRHeadFunc = func(_ context.Context, _, _, checkoutDir, _ string) error {
		passGit(t, filepath.Dir(checkoutDir), "init", "-q", checkoutDir)
		return nil
	}
	d := &discardEnv{capPassEnv: e, g: g, claude: &discardClaude{jobsDir: e.jobsDir}}
	d.destroyed = stubDestroyAll(t)
	d.claude.install(t)
	e.pass(t)
	d.captureSessions(t)
	prevTTY := IsStdinTTY
	IsStdinTTY = func() bool { return false }
	t.Cleanup(func() { IsStdinTTY = prevTTY })
	return d
}

// prewarmedReview stages one review with the pre-warm stand-in and returns
// the harness and its record, after checking the pre-warmed file is there.
func prewarmedReview(t *testing.T) (*discardEnv, watch.StagedRecord) {
	t.Helper()
	d := newPrewarmDiscardEnv(t, []stagedPassPR{{number: 1, createdAt: passT0}})
	rec := d.recordFor(t, 1)
	got, err := os.ReadFile(filepath.Join(rec.InstancePath, filepath.FromSlash(prewarmedLocalSettingsRel)))
	if err != nil || string(got) != prewarmLocalSettings {
		t.Fatalf("the staged instance doesn't hold the pre-warmed %s (%v)", prewarmedLocalSettingsRel, err)
	}
	return d, rec
}

// assertDiscardKept runs discard and checks the whole review was kept, its
// session and record included, with the kept line naming want.
func assertDiscardKept(t *testing.T, d *discardEnv, rec watch.StagedRecord, want string) string {
	t.Helper()
	out, err := runDiscard(t, "github", true, "")
	if err == nil {
		t.Fatalf("discard exited 0 with a kept review:\n%s", out)
	}
	if !strings.Contains(out, "discarded 0 of 1 staged reviews from github") {
		t.Fatalf("the rule didn't keep the review:\n%s", out)
	}
	if len(d.claude.stops) != 0 || len(d.claude.rms) != 0 {
		t.Errorf("the kept review's session was touched: stops %v, rms %v", d.claude.stops, d.claude.rms)
	}
	if got := d.stagedNumbers(t); !slices.Equal(got, []int{rec.Number}) {
		t.Errorf("staged records %v, want [%d]", got, rec.Number)
	}
	if slices.Contains(*d.destroyed, rec.InstancePath) {
		t.Fatalf("the kept instance was destroyed:\n%s", out)
	}
	if !strings.Contains(out, want) {
		t.Errorf("the kept line doesn't name %q:\n%s", want, out)
	}
	return out
}

// TestWatchDiscard1034_AnInstanceHoldingOnlyNiwasFilesIsRemoved: the
// instance holds the pre-warmed settings file and nothing a session or a
// person wrote, so discard removes it and names no kept instance.
func TestWatchDiscard1034_AnInstanceHoldingOnlyNiwasFilesIsRemoved(t *testing.T) {
	d, rec := prewarmedReview(t)

	out, err := runDiscard(t, "github", true, "")
	if err != nil {
		t.Fatalf("discard: %v\n%s", err, out)
	}
	if strings.Contains(out, "the removal rule kept its instance") || strings.Contains(out, prewarmedLocalSettingsRel) {
		t.Fatalf("the rule kept the instance on niwa's own file:\n%s", out)
	}
	if !slices.Contains(*d.destroyed, rec.InstancePath) {
		t.Fatalf("instance wasn't destroyed: %v\n%s", *d.destroyed, out)
	}
	if !strings.Contains(out, "discarded 1 of 1") {
		t.Errorf("discard doesn't report the review discarded:\n%s", out)
	}
}

// TestWatchDiscard1034_AChangedNiwaFileGoesWithTheInstance: the settings file
// niwa wrote is in the digest taken at staging, so once it is changed discard
// names it and deletes it with the instance. Every other removal still keeps
// the instance on it.
func TestWatchDiscard1034_AChangedNiwaFileGoesWithTheInstance(t *testing.T) {
	d, rec := prewarmedReview(t)
	writeTestFile(t, filepath.Join(rec.InstancePath, filepath.FromSlash(prewarmedLocalSettingsRel)),
		"{\n  \"enabledPlugins\": {\n    \"tool@market\": true\n  },\n  \"permissions\": {\n    \"allow\": [\"Bash(make:*)\"]\n  }\n}\n")

	if !keptByRule(io.Discard, d.root, rollbackUnit{InstancePath: rec.InstancePath, Liveness: removal.LivenessGone}) {
		t.Error("a removal that isn't discard doesn't keep the instance on the changed file")
	}
	assertDiscardNamedEdit(t, d, rec, prewarmedLocalSettingsRel)
}

// assertDiscardNamedEdit runs discard and checks that it named the edited
// file rel before the removal and after it, and destroyed the instance.
func assertDiscardNamedEdit(t *testing.T, d *discardEnv, rec watch.StagedRecord, rel string) {
	t.Helper()
	out, err := runDiscard(t, "github", true, "")
	if err != nil || !slices.Contains(*d.destroyed, rec.InstancePath) {
		t.Fatalf("instance wasn't destroyed: %v, %v\n%s", err, *d.destroyed, out)
	}
	for _, want := range []string{"go with it: " + rel, "removed edited settings files " + rel} {
		if !strings.Contains(out, want) {
			t.Errorf("discard's output lacks %q:\n%s", want, out)
		}
	}
}

// TestWatchDiscard1034_AReplacedNiwaFileKeepsTheInstance: a link put where
// niwa's file was isn't niwa's file, whatever it points at.
func TestWatchDiscard1034_AReplacedNiwaFileKeepsTheInstance(t *testing.T) {
	d, rec := prewarmedReview(t)
	path := filepath.Join(rec.InstancePath, filepath.FromSlash(prewarmedLocalSettingsRel))
	elsewhere := filepath.Join(t.TempDir(), "settings.local.json")
	writeTestFile(t, elsewhere, prewarmLocalSettings)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, path); err != nil {
		t.Fatal(err)
	}

	assertDiscardKept(t, d, rec, prewarmedLocalSettingsRel)
}

// TestWatchDiscard1034_ALinkAtTheDraftPathStillKeepsTheInstance: niwa's
// file no longer counts, and discard removes a regular draft with the
// instance (issue 1209), but a link at the draft's path is not the review's
// draft: it still keeps the instance, and the kept line names it alone.
func TestWatchDiscard1034_ALinkAtTheDraftPathStillKeepsTheInstance(t *testing.T) {
	d, rec := prewarmedReview(t)
	target := filepath.Join(t.TempDir(), "notes.md")
	writeTestFile(t, target, keptRestageDraft)
	if err := os.Symlink(target, filepath.Join(rec.InstancePath, watch.DefaultDraftRelPath)); err != nil {
		t.Fatal(err)
	}

	out := assertDiscardKept(t, d, rec, watch.DefaultDraftRelPath)
	if strings.Contains(out, prewarmedLocalSettingsRel) {
		t.Errorf("the kept line still names niwa's own file:\n%s", out)
	}
}

// TestWatchDiscard1034_AnExtraFileOutsideTheRepositoriesKeepsTheInstance:
// any other file outside every repository, under .claude beside niwa's
// file included, keeps the instance.
func TestWatchDiscard1034_AnExtraFileOutsideTheRepositoriesKeepsTheInstance(t *testing.T) {
	d, rec := prewarmedReview(t)
	writeTestFile(t, filepath.Join(rec.InstancePath, ".claude", "notes.md"), "a note\n")

	out := assertDiscardKept(t, d, rec, ".claude/notes.md")
	if strings.Contains(out, prewarmedLocalSettingsRel) {
		t.Errorf("the kept line still names niwa's own file:\n%s", out)
	}
}

// TestWatchDiscard1034_UnpushedWorkKeepsTheInstance: a repository holding a
// commit no remote holds keeps the instance.
func TestWatchDiscard1034_UnpushedWorkKeepsTheInstance(t *testing.T) {
	d, rec := prewarmedReview(t)
	fakePRClone(t, filepath.Join(rec.InstancePath, "scratch"))

	assertDiscardKept(t, d, rec, "scratch")
}

// TestWatchDiscard1034_AFlaggedCloneConfigKeepsTheInstance: discard leaves
// the PR clone's commits out, not its configuration. A pr-clone whose
// configuration the check flags keeps the instance.
func TestWatchDiscard1034_AFlaggedCloneConfigKeepsTheInstance(t *testing.T) {
	d, rec := prewarmedReview(t)
	if err := os.RemoveAll(filepath.Join(rec.InstancePath, watch.DefaultCloneRelDir)); err != nil {
		t.Fatal(err)
	}
	writePRClone(t, rec.InstancePath)
	passGit(t, filepath.Join(rec.InstancePath, watch.DefaultCloneRelDir), "config", "core.fsmonitor", "/bin/true")

	assertDiscardKept(t, d, rec, watch.DefaultCloneRelDir)
}

// TestDocumentStaging1034_ARefusedLaunchRemovesAnInstanceHoldingOnlyNiwasFiles:
// a document session is provisioned the same way, so its failed stage's
// rollback, which asks the same rule, removes an instance holding only the
// pre-warmed file, and the document stays pending.
func TestDocumentStaging1034_ARefusedLaunchRemovesAnInstanceHoldingOnlyNiwasFiles(t *testing.T) {
	inst, out, s, key := refusedPrewarmedDocument(t, nil)
	if strings.Contains(out, "kept the failed stage's instance") || strings.Contains(out, prewarmedLocalSettingsRel) {
		t.Fatalf("the rollback kept the instance on niwa's own file:\n%s", out)
	}
	if _, err := os.Stat(inst); !os.IsNotExist(err) {
		t.Errorf("the refused stage's instance %s is still there (stat err %v)\n%s", inst, err, out)
	}
	if e := s.state.Documents[key]; e.State != watch.DocPending {
		t.Errorf("entry state %s; want pending", e.State)
	}
}

// TestDocumentStaging1034_AChangedNiwaFileKeepsTheInstance: the same
// rollback keeps the instance once something other than niwa changed the
// pre-warmed file.
func TestDocumentStaging1034_AChangedNiwaFileKeepsTheInstance(t *testing.T) {
	inst, out, s, key := refusedPrewarmedDocument(t, func(inst string) {
		writeTestFile(t, filepath.Join(inst, filepath.FromSlash(prewarmedLocalSettingsRel)), "{}\n")
	})
	if !strings.Contains(out, "kept the failed stage's instance") || !strings.Contains(out, prewarmedLocalSettingsRel) {
		t.Fatalf("the rollback didn't keep the instance on the changed file:\n%s", out)
	}
	if _, err := os.Stat(inst); err != nil {
		t.Errorf("the kept instance is gone: %v", err)
	}
	if e := s.state.Documents[key]; e.State != watch.DocObserved {
		t.Errorf("entry state %s; want observed", e.State)
	}
}

// refusedPrewarmedDocument runs one document staging pass whose instance is
// provisioned with the pre-warmed file and whose launch is refused. atLaunch,
// when set, runs on the instance as the launch is attempted. It returns the
// instance, the pass's output, the source and the document's key.
func refusedPrewarmedDocument(t *testing.T, atLaunch func(inst string)) (string, string, *documentSource, string) {
	t.Helper()
	root, home := setupWatchCharEnv(t)
	installWatchCharFakes(t)
	stubWatchTrust(t, home, false)
	stubKotoVersion(t, "koto 0.49.0 (b37fa68 2026-12-13T19:20:57Z)")
	setReviewCallerEnv(t)
	provisionWithDocPlugin(t)
	provisionWithPrewarm(t)
	destroyInstanceFunc = realDestroyInstance // installWatchCharFakes restores the original
	var inst string
	dispatchLaunch = func(_ context.Context, req launchRequest) error { // installWatchCharFakes restores the original
		inst = req.InstanceDir
		if atLaunch != nil {
			atLaunch(inst)
		}
		return errors.New("dispatch: launching claude: exit status 1: Workspace not trusted")
	}
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	prevNow := timeNow
	timeNow = func() time.Time { return now }
	t.Cleanup(func() { timeNow = prevNow })

	s, key := newTestDocumentSource(t, root, true)
	var stderr bytes.Buffer
	s.cmd.SetErr(&stderr)
	out, _, _ := runDocPass(t, s)
	out += stderr.String()
	if inst == "" {
		t.Fatalf("the pass launched nothing\n%s", out)
	}
	return inst, out, s, key
}
