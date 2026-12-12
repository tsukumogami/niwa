package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The cleanups after a failed dispatch and a failed or discarded watch stage
// judge their instance with the session facts the pass reads, and print one
// line for each hold after the check that kept the unit first.

const (
	rbSessionA = "0a000000-0000-4000-8000-00000000000a"
	rbSessionB = "0b000000-0000-4000-8000-00000000000b"
)

// rbFixture is a workspace with one instance holding nothing a check keeps,
// a claude on PATH that lists no working session, and HOME pointed at a
// fresh directory whose jobs root holds an entry for each session the test
// maps, so no mapped session reads as deleted.
type rbFixture struct {
	root, inst, jobsDir string
}

func newRBFixture(t *testing.T) rbFixture {
	t.Helper()
	root := canonicalTempDir(t)
	writeTestFile(t, filepath.Join(root, config.ConfigDir, config.ConfigFile), "[workspace]\nname = \"test-ws\"\n")
	inst := makeReapInstance(t, root, "test-ws-rb")
	claudeListingOnPath(t)
	home := lockTestHome(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	os.Unsetenv("CLAUDE_CONFIG_DIR")
	jobsDir := filepath.Join(home, ".claude", "jobs")
	if err := os.MkdirAll(jobsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	return rbFixture{root: root, inst: inst, jobsDir: jobsDir}
}

// mapDispatched maps sessionID to the instance as niwa dispatch does and
// gives it a job entry.
func (f rbFixture) mapDispatched(t *testing.T, sessionID string) {
	t.Helper()
	if err := workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
		SessionID:    sessionID,
		InstanceName: filepath.Base(f.inst),
		InstancePath: f.inst,
		Ephemeral:    true,
		Origin:       workspace.MappingOriginDispatch,
	}); err != nil {
		t.Fatal(err)
	}
	writeJobEntry(t, f.jobsDir, sessionID)
}

func (f rbFixture) wait(t *testing.T, sessionID, reason string) {
	t.Helper()
	if _, err := workspace.WriteHold(f.root, sessionID, reason); err != nil {
		t.Fatal(err)
	}
}

func (f rbFixture) judge(t *testing.T) (bool, string) {
	t.Helper()
	var out bytes.Buffer
	kept := keptByRule(&out, f.root, rollbackUnit{InstancePath: f.inst, Liveness: removal.LivenessGone, LivenessReason: "the launch failed"})
	return kept, out.String()
}

func waitLine(sessionID, reason string) string {
	return "hold check: held by session " + sessionID + ": waiting on a person: \"" + reason + "\""
}

func TestCleanupRule_NothingHeldLetsTheUnitGo(t *testing.T) {
	f := newRBFixture(t)
	f.mapDispatched(t, rbSessionA)
	if kept, out := f.judge(t); kept {
		t.Fatalf("kept with no session fact:\n%s", out)
	}
}

func TestCleanupRule_KeepsForADispatchedSessionsWaitRecord(t *testing.T) {
	f := newRBFixture(t)
	f.mapDispatched(t, rbSessionA)
	f.wait(t, rbSessionA, "needs the release token")
	kept, out := f.judge(t)
	if !kept {
		t.Fatal("let go an instance whose session waits on a person")
	}
	want := "niwa: kept test-ws-rb: " + waitLine(rbSessionA, "needs the release token")
	if !strings.Contains(out, want) {
		t.Errorf("output does not carry %q:\n%s", want, out)
	}
	if !strings.Contains(out, "look again") {
		t.Errorf("the wait keep carries no look-again date:\n%s", out)
	}
}

// A failed dispatch's cleanup runs the same rule: a wait record a session
// mapped to the instance holds keeps the instance and the error says so.
func TestFailedDispatchRule_KeepsForAWaitRecord(t *testing.T) {
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	f := installDispatchFakes(t, root)
	destroyInstanceFunc = realDestroyInstance // installDispatchFakes restores the original
	claudeListingOnPath(t)
	home := lockTestHome(t)
	jobsDir := filepath.Join(home, ".claude", "jobs")
	inner := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, r, cwd, namePrefix, sep string, n int) (provisionResult, error) {
		res, err := inner(ctx, r, cwd, namePrefix, sep, n)
		if err == nil {
			if werr := workspace.WriteSessionMapping(r, workspace.SessionMapping{
				SessionID: rbSessionA, InstanceName: filepath.Base(res.Path), InstancePath: res.Path,
				Ephemeral: true, Origin: workspace.MappingOriginDispatch,
			}); werr != nil {
				t.Fatal(werr)
			}
			writeJobEntry(t, jobsDir, rbSessionA)
			if _, werr := workspace.WriteHold(r, rbSessionA, "needs a review"); werr != nil {
				t.Fatal(werr)
			}
		}
		return res, err
	}
	dispatchLaunch = func(context.Context, launchRequest) error { return errors.New("launch boom") }

	stdout, stderr, err := runDispatchCmd(t, "do a thing")
	if err == nil {
		t.Fatal("dispatch succeeded, want the launch error")
	}
	if _, serr := os.Stat(f.instancePath); serr != nil {
		t.Fatalf("the instance is gone: %v", serr)
	}
	out := stdout + stderr
	if !strings.Contains(out, waitLine(rbSessionA, "needs a review")) {
		t.Errorf("the failed dispatch's output has no hold line:\n%s", out)
	}
	if strings.Contains(err.Error(), instanceRemovedClause) {
		t.Errorf("the error %q says the kept instance was removed", err)
	}
}

func TestCleanupRule_EveryHoldGetsALineInIDOrder(t *testing.T) {
	f := newRBFixture(t)
	f.mapDispatched(t, rbSessionB)
	f.mapDispatched(t, rbSessionA)
	f.wait(t, rbSessionB, "second")
	f.wait(t, rbSessionA, "first")
	kept, out := f.judge(t)
	if !kept {
		t.Fatal("let go an instance two sessions hold")
	}
	a := strings.Index(out, waitLine(rbSessionA, "first"))
	b := strings.Index(out, waitLine(rbSessionB, "second"))
	if a < 0 || b < 0 || a > b {
		t.Fatalf("want one line per hold, %s before %s:\n%s", rbSessionA, rbSessionB, out)
	}
	if n := strings.Count(out, "niwa: kept test-ws-rb:"); n != 2 {
		t.Errorf("%d kept lines, want 2:\n%s", n, out)
	}
}

// The check that kept the unit first is printed first, then each session
// hold: here the dispatch's retain marker, then the session's wait.
func TestCleanupRule_TheFirstKeepingCheckThenEachSessionHold(t *testing.T) {
	f := newRBFixture(t)
	f.mapDispatched(t, rbSessionA)
	f.wait(t, rbSessionA, "needs a review")
	const reason = "a codex turn finished here but no session record was found"
	if err := writeDispatchRetainMarker(f.inst, reason); err != nil {
		t.Fatal(err)
	}
	kept, out := f.judge(t)
	if !kept {
		t.Fatal("let go an instance holding a retain marker and a wait")
	}
	marker := strings.Index(out, "niwa: kept test-ws-rb: hold check: held by .niwa/dispatch-retain: "+reason)
	hold := strings.Index(out, waitLine(rbSessionA, "needs a review"))
	if marker < 0 || hold < 0 || marker > hold {
		t.Fatalf("want the retain marker's line first, then the session's hold:\n%s", out)
	}
}

// A watch review session records no facts: a wait record under its session
// id doesn't keep the instance, while a dispatch mapping's does.
func TestCleanupRule_SkipsTheReviewSessionButNotADispatchedOne(t *testing.T) {
	f := newRBFixture(t)
	f.mapDispatched(t, rbSessionA)
	if err := watch.SaveStagedRecord(f.root, watch.StagedRecord{
		Handle: "watch-acme-widget-7", Owner: "acme", Repo: "widget", Number: 7,
		URL: "https://github.com/acme/widget/pull/7", InstancePath: f.inst, SessionID: rbSessionA,
		DraftPath: filepath.Join(f.inst, watch.DefaultDraftRelPath),
	}); err != nil {
		t.Fatal(err)
	}
	f.wait(t, rbSessionA, "a review session's wait")
	if kept, out := f.judge(t); kept {
		t.Fatalf("kept for the review session's wait:\n%s", out)
	}

	f.mapDispatched(t, rbSessionB)
	f.wait(t, rbSessionB, "the dispatched session's wait")
	kept, out := f.judge(t)
	if !kept || !strings.Contains(out, waitLine(rbSessionB, "the dispatched session's wait")) {
		t.Fatalf("want the dispatched session's wait to keep:\n%s", out)
	}
	if strings.Contains(out, rbSessionA) {
		t.Errorf("the review session's wait was reported:\n%s", out)
	}
}

func TestCleanupRule_AFactsReadCutShortKeeps(t *testing.T) {
	f := newRBFixture(t)
	f.mapDispatched(t, rbSessionA)
	prev := unitSessionFactsFunc
	unitSessionFactsFunc = func(context.Context, string, string, string, time.Time) ([]removal.SessionFacts, bool) {
		return nil, false
	}
	t.Cleanup(func() { unitSessionFactsFunc = prev })
	kept, out := f.judge(t)
	if !kept || !strings.Contains(out, "niwa: kept test-ws-rb: its sessions' facts could not be read") {
		t.Fatalf("want the unit kept for its unread facts:\n%s", out)
	}
}

// With no session named, a jobs root that can't be resolved doesn't stop
// the facts read: it reads no session as deleted, so the wait still keeps.
func TestCleanupRule_AnUnresolvedJobsRootStillReadsTheFacts(t *testing.T) {
	f := newRBFixture(t)
	f.mapDispatched(t, rbSessionA)
	f.wait(t, rbSessionA, "needs a review")
	if err := os.RemoveAll(f.jobsDir); err != nil {
		t.Fatal(err)
	}
	prev := passHomeDir
	passHomeDir = func() (string, error) { return "", errors.New("no home") }
	t.Cleanup(func() { passHomeDir = prev })
	kept, out := f.judge(t)
	if !kept || !strings.Contains(out, waitLine(rbSessionA, "needs a review")) {
		t.Fatalf("want the wait to keep with the jobs root unresolved:\n%s", out)
	}

	// With no fact to keep it, the unit goes as before.
	if _, err := workspace.RemoveHold(f.root, rbSessionA); err != nil {
		t.Fatal(err)
	}
	if kept, out := f.judge(t); kept {
		t.Fatalf("kept with the jobs root unresolved and no fact:\n%s", out)
	}
}

// The cleanup and the pass judge one unit with the same facts: every hold
// check the pass's verdict lists is a line the cleanup prints.
func TestCleanupRule_GivesThePassesHoldChecks(t *testing.T) {
	f := newRBFixture(t)
	f.mapDispatched(t, rbSessionA)
	f.mapDispatched(t, rbSessionB)
	f.wait(t, rbSessionA, "first")
	f.wait(t, rbSessionB, "second")
	_, out := f.judge(t)

	res, err := runPass(context.Background(), f.root, passVerdictOnly, passScope{JobsDir: f.jobsDir, Now: time.Now(), Instance: filepath.Base(f.inst)})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Verdicts) != 1 || !res.Verdicts[0].Reached {
		t.Fatalf("verdicts %+v; want one reached", res.Verdicts)
	}
	holds := 0
	for _, c := range res.Verdicts[0].Verdict.Checks {
		if c.Name != removal.CheckHold {
			continue
		}
		holds++
		if !strings.Contains(out, "hold check: "+c.Evidence) {
			t.Errorf("the pass's hold %q is not a line of the cleanup's:\n%s", c.Evidence, out)
		}
	}
	if holds != 2 {
		t.Errorf("the pass listed %d holds, want 2", holds)
	}
}

// A pass whose facts read is cut short leaves the unit unreached.
func TestPass_AFactsReadCutShortLeavesTheUnitUnreached(t *testing.T) {
	f := newRBFixture(t)
	f.mapDispatched(t, rbSessionA)
	prev := unitSessionFactsFunc
	unitSessionFactsFunc = func(context.Context, string, string, string, time.Time) ([]removal.SessionFacts, bool) {
		return nil, false
	}
	t.Cleanup(func() { unitSessionFactsFunc = prev })
	res, err := runPass(context.Background(), f.root, passVerdictOnly, passScope{JobsDir: f.jobsDir, Now: time.Now(), Instance: filepath.Base(f.inst)})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Verdicts) != 1 || res.Verdicts[0].Reached {
		t.Fatalf("verdicts %+v; want the unit unreached", res.Verdicts)
	}
}

// The backstop judges unmapped instances, which have no sessions: a wait
// record elsewhere in the workspace doesn't change its verdict.
func TestPassAct_BackstopVerdictIgnoresAnotherSessionsWait(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	if _, err := workspace.WriteHold(f.root, passSessionID, "needs a review"); err != nil {
		t.Fatal(err)
	}
	clean, _ := backstopUnit(t, f, "test-ws+-0000bb03")
	removed := realRemoval(t)
	n, err := reapBackstop(f.root, f.jobsDir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || len(*removed) != 1 || (*removed)[0] != clean {
		t.Fatalf("reaped %d, removed %v; want the clean unmapped candidate removed\nstderr:\n%s", n, *removed, f.stderr.String())
	}
}
