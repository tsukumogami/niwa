package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionhold"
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
	makeSessionsDir(t, jobsDir)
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

// With a file in the place of the sessions folder, only the command that made
// the instance in the same run takes it back. Every other caller keeps it.
func TestCleanupRule_DamagedStore(t *testing.T) {
	for name, tc := range map[string]struct{ justCreated, locked bool }{
		"the caller made the instance":                   {justCreated: true},
		"the caller made the instance, the lock is held": {justCreated: true, locked: true},
		"another caller":                                 {},
	} {
		t.Run(name, func(t *testing.T) {
			f, justCreated := newRBFixture(t), tc.justCreated
			breakSessionStore(t, f.root)
			if tc.locked {
				// As a refresh holds it while it fetches, with the folder in place.
				holdSnapshotLock(t, f.root)
			}
			var out bytes.Buffer
			kept := keptByRule(&out, f.root, rollbackUnit{InstancePath: f.inst, Liveness: removal.LivenessGone, JustCreated: justCreated})
			if kept == justCreated {
				t.Errorf("kept = %v, want %v:\n%s", kept, !justCreated, out.String())
			}
			if !justCreated && !strings.Contains(out.String(), "its sessions' facts could not be read") {
				t.Errorf("the line doesn't say why:\n%s", out.String())
			}
		})
	}
}

// The command that made the instance in the same run still asks every other
// check with a store it can't read, and with a store it can read it asks for
// the sessions' facts as every caller does.
func TestCleanupRule_JustCreatedStillAsksTheOtherChecks(t *testing.T) {
	judge := func(f rbFixture) (bool, string) {
		var out bytes.Buffer
		kept := keptByRule(&out, f.root, rollbackUnit{InstancePath: f.inst, Liveness: removal.LivenessGone, JustCreated: true})
		return kept, out.String()
	}
	t.Run("a file in the instance, the store can't be read", func(t *testing.T) {
		f := newRBFixture(t)
		breakSessionStore(t, f.root)
		writeTestFile(t, filepath.Join(f.inst, "partial.txt"), "half an answer")
		if kept, out := judge(f); !kept || !strings.Contains(out, "partial.txt") {
			t.Errorf("kept = %v, want it kept for partial.txt:\n%s", kept, out)
		}
	})
	t.Run("a session's wait, the store can be read", func(t *testing.T) {
		f := newRBFixture(t)
		f.mapDispatched(t, rbSessionA)
		f.wait(t, rbSessionA, "needs a review")
		if kept, out := judge(f); !kept || !strings.Contains(out, waitLine(rbSessionA, "needs a review")) {
			t.Errorf("kept = %v, want it kept for the wait:\n%s", kept, out)
		}
	})
}

// holdSnapshotLock holds the snapshot lock of root's .niwa until the test ends.
func holdSnapshotLock(t *testing.T, root string) {
	t.Helper()
	release, err := config.AcquireSnapshotLock(filepath.Join(root, config.ConfigDir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
}

// A configuration folder that is missing or being replaced, and a link niwa
// doesn't follow, keep the instance for the command that made it too. Each
// begins after the rule has read the workspace's configuration.
func TestCleanupRule_StoreUnreadKeepsAJustCreatedInstance(t *testing.T) {
	for name, begin := range map[string]func(t *testing.T, f rbFixture) func(){
		"the folder is missing": func(t *testing.T, f rbFixture) func() {
			return func() {
				if err := os.Rename(filepath.Join(f.root, config.ConfigDir), filepath.Join(t.TempDir(), "away")); err != nil {
					t.Error(err)
				}
			}
		},
		"the folder is being replaced": func(t *testing.T, f rbFixture) func() {
			return newHeldRefresh(t, f.root, false).begin
		},
		"the folder is moved and the lock isn't free in time": func(t *testing.T, f rbFixture) func() {
			holdSnapshotLock(t, f.root)
			return func() {
				dir := filepath.Join(f.root, config.ConfigDir)
				if err := os.Rename(dir, dir+config.PrevSuffix); err != nil {
					t.Error(err)
				}
			}
		},
		"an unfinished folder is in place and the lock isn't free in time": func(t *testing.T, f rbFixture) func() {
			holdSnapshotLock(t, f.root)
			return func() {
				dir := filepath.Join(f.root, config.ConfigDir)
				if err := os.Rename(dir, dir+config.PrevSuffix); err != nil {
					t.Error(err)
				}
				// No configuration file, and a file where the sessions folder goes.
				if err := os.Mkdir(dir, 0o755); err != nil {
					t.Error(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "sessions"), nil, 0o600); err != nil {
					t.Error(err)
				}
			}
		},
		"a record is a link": func(t *testing.T, f rbFixture) func() {
			f.mapDispatched(t, rbSessionA)
			return func() { linkedRecord(t, f.root, rbSessionA) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRBFixture(t)
			change := begin(t, f)
			prev, begun := passHomeDir, false
			t.Cleanup(func() { passHomeDir = prev })
			passHomeDir = func() (string, error) {
				if !begun {
					begun = true
					change()
				}
				return prev()
			}
			var out bytes.Buffer
			kept := keptByRule(&out, f.root, rollbackUnit{InstancePath: f.inst, Liveness: removal.LivenessGone, JustCreated: true})
			if !begun {
				t.Fatal("the change never began")
			}
			if !kept || !strings.Contains(out.String(), "its sessions' facts could not be read") {
				t.Errorf("kept = %v, want it kept for its sessions:\n%s", kept, out.String())
			}
		})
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
	want := "niwa: kept test-ws-rb: " + waitLine(rbSessionA, "needs the release token") + "; look again "
	if !strings.Contains(out, want) {
		t.Errorf("output does not carry %q:\n%s", want, out)
	}
}

// mode records an interactive mode for sessionID, set by a person.
func (f rbFixture) mode(t *testing.T, sessionID string) {
	t.Helper()
	if _, err := workspace.UpdateSessionState(context.Background(), f.root, sessionID, "test", func(st *workspace.SessionState) error {
		st.Mode = &workspace.ModeFact{Value: "interactive", SetBy: workspace.ModeSetByPerson, Via: workspace.ModeViaOutside, SetAt: time.Now().UTC().Truncate(time.Second)}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// The cleanup reads the facts with the workspace root, the instance, the
// jobs root and one clock reading, and judges with that same reading as
// Policy.Now: a mode whose look-again time is a nanosecond after the reading
// is not due, which a later clock reading would make it.
func TestCleanupRule_ReadsTheFactsWithOneClock(t *testing.T) {
	f := newRBFixture(t)
	var gotRoot, gotInst, gotJobs string
	var gotNow time.Time
	prev := removalpass.UnitSessionFactsFunc
	removalpass.UnitSessionFactsFunc = func(_ context.Context, root, inst, jobs string, now time.Time, warn io.Writer) ([]removal.SessionFacts, bool) {
		gotRoot, gotInst, gotJobs, gotNow = root, inst, jobs, now
		return []removal.SessionFacts{{
			ID:   rbSessionA,
			Mode: removal.SessionMode{Value: "interactive", SetBy: "person", SetAt: now.Add(-removal.KeepReview).Add(time.Nanosecond)},
		}}, true
	}
	t.Cleanup(func() { removalpass.UnitSessionFactsFunc = prev })
	kept, out := f.judge(t)
	if !kept {
		t.Fatalf("let go a unit its session's mode holds:\n%s", out)
	}
	if gotRoot != f.root || gotInst != f.inst || gotJobs != f.jobsDir || gotNow.IsZero() {
		t.Errorf("facts read with root %q, instance %q, jobs %q, now %v; want %q, %q, %q and a clock reading", gotRoot, gotInst, gotJobs, gotNow, f.root, f.inst, f.jobsDir)
	}
	if strings.Contains(out, ", due") {
		t.Errorf("the keep reads due, so the rule judged with a later clock than the facts read:\n%s", out)
	}
}

// A unit's sessions are the dispatch mappings naming its instance, not the
// session its caller holds: a wait under the caller's session, which no
// mapping names, doesn't keep, and a mapped session's wait does.
func TestCleanupRule_IgnoresTheCallersSession(t *testing.T) {
	f := newRBFixture(t)
	writeJobEntry(t, f.jobsDir, rbSessionB)
	f.wait(t, rbSessionB, "the caller's session")
	judge := func() (bool, string) {
		var out bytes.Buffer
		kept := keptByRule(&out, f.root, rollbackUnit{InstancePath: f.inst, Liveness: removal.LivenessGone, SessionID: rbSessionB})
		return kept, out.String()
	}
	if kept, out := judge(); kept {
		t.Fatalf("kept for a wait under the caller's unmapped session:\n%s", out)
	}
	f.mapDispatched(t, rbSessionA)
	f.wait(t, rbSessionA, "the mapped session")
	kept, out := judge()
	if !kept || !strings.Contains(out, waitLine(rbSessionA, "the mapped session")) {
		t.Fatalf("want the mapped session's wait to keep:\n%s", out)
	}
	if strings.Contains(out, "the caller's session") {
		t.Errorf("the caller's unmapped session was reported:\n%s", out)
	}
}

// The cleanup judges a discard's job: path for the session its caller holds:
// one through a link there keeps the unit, and one confirmed for another
// session isn't looked for.
func TestCleanupRule_ReadsADiscardForTheCallersSession(t *testing.T) {
	for id, want := range map[string]bool{rbSessionB: true, rbSessionA: false} {
		f := newRBFixture(t)
		writeJobEntry(t, f.jobsDir, rbSessionB)
		if err := os.Symlink("elsewhere", filepath.Join(removalpass.JobDirFor(f.jobsDir, rbSessionB), "notes.md")); err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		err := removal.WriteDiscard(removal.NewLedgerStore(enginebase.HomeDir(), f.root), f.inst, removal.DiscardRecord{
			Paths: []removal.DiscardPath{{Path: "job:notes.md", Owner: "dana", WrittenAt: now.UTC(), SessionID: id}},
		}, now)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		kept := keptByRule(&out, f.root, rollbackUnit{InstancePath: f.inst, Liveness: removal.LivenessGone, SessionID: rbSessionB})
		if kept != want || strings.Contains(out.String(), "discard record") != want {
			t.Errorf("a discard confirmed for %s: kept %v, want %v for the discard record:\n%s", id, kept, want, out.String())
		}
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
	want := "niwa: kept " + filepath.Base(f.instancePath) + ": " + waitLine(rbSessionA, "needs a review") + "; look again "
	if !strings.Contains(out, want) {
		t.Errorf("the failed dispatch's output has no line %q:\n%s", want, out)
	}
	if strings.Contains(err.Error(), instanceRemovedClause) {
		t.Errorf("the error %q says the kept instance was removed", err)
	}
}

// A failed dispatch's error that says its instance was removed says it was
// kept once the rule keeps it; an error that says neither is left alone and
// still unwraps to the original.
func TestFailedDispatchRule_TheErrorSaysTheInstanceWasKept(t *testing.T) {
	base := errors.New("re-reading the policy failed; " + instanceRemovedClause)
	got := withKeptInstance(base)
	if want := "re-reading the policy failed; " + instanceKeptClause; got.Error() != want || !errors.Is(got, base) {
		t.Errorf("kept error %q (unwraps to the original: %v); want %q", got, errors.Is(got, base), want)
	}
	other := errors.New("launch boom")
	if got := withKeptInstance(other); got != other {
		t.Errorf("an error that names no removal became %q", got)
	}
}

func TestCleanupRule_EveryHoldGetsALineInIDOrder(t *testing.T) {
	f := newRBFixture(t)
	f.mapDispatched(t, rbSessionB)
	f.mapDispatched(t, rbSessionA)
	f.wait(t, rbSessionB, "second")
	f.mode(t, rbSessionA)
	kept, out := f.judge(t)
	if !kept {
		t.Fatal("let go an instance two sessions hold")
	}
	a := strings.Index(out, "hold check: held by session "+rbSessionA+": mode interactive, set by person")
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

// watchFactsEnv is the watch characterization workspace with the real
// destroy, a claude that lists no working session, and the jobs root under
// its HOME.
func watchFactsEnv(t *testing.T) (root, jobsDir string, fakes *watchCharFakes) {
	t.Helper()
	root, home := setupWatchCharEnv(t)
	fakes = installWatchCharFakes(t)
	destroyInstanceFunc = realDestroyInstance // installWatchCharFakes restores the original
	claudeListingOnPath(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	os.Unsetenv("CLAUDE_CONFIG_DIR")
	jobsDir = filepath.Join(home, ".claude", "jobs")
	if err := os.MkdirAll(jobsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	return root, jobsDir, fakes
}

// mapDispatchedWait maps sessionID to inst as niwa dispatch does, gives it a
// job entry, and records a wait for it.
func mapDispatchedWait(t *testing.T, root, jobsDir, inst, sessionID, reason string) {
	t.Helper()
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
		SessionID: sessionID, InstanceName: filepath.Base(inst), InstancePath: inst,
		Ephemeral: true, Origin: workspace.MappingOriginDispatch,
	}); err != nil {
		t.Fatal(err)
	}
	writeJobEntry(t, jobsDir, sessionID)
	if _, err := workspace.WriteHold(root, sessionID, reason); err != nil {
		t.Fatal(err)
	}
}

// A watch discard judges its review instance with the session facts: a wait
// under the review session's own id doesn't keep the instance, which the
// discard removes; a dispatch mapping naming the instance whose session
// waits keeps it, with the hold line.
func TestWatchDiscardRule_KeepsForADispatchedSessionsWait(t *testing.T) {
	root, jobsDir, _ := watchFactsEnv(t)
	staged := func(name string) watch.StagedRecord {
		inst := makeReapInstance(t, root, name)
		rec := watch.StagedRecord{
			Handle: "watch-acme-widget-7", Owner: watchCharPR.Owner, Repo: watchCharPR.Repo, Number: watchCharPR.Number,
			URL: watchCharPR.URL, InstancePath: inst, SessionID: rbSessionB,
			DraftPath: filepath.Join(inst, watch.DefaultDraftRelPath), DispatchedSHA: watchCharHeadSHA,
		}
		if err := watch.SaveStagedRecord(root, rec); err != nil {
			t.Fatal(err)
		}
		return rec
	}
	if _, err := workspace.WriteHold(root, rbSessionB, "the review session's wait"); err != nil {
		t.Fatal(err)
	}

	rec := staged("test-ws+watch-acme-widget-7-0a1b2c3d")
	var out bytes.Buffer
	if !discardStagedRecord(&out, root, rec.Handle, rec, "stale", removalpass.NewRemovalGate(root, removeStepWatchDiscard, &out)) {
		t.Fatalf("kept for the review session's own wait:\n%s", out.String())
	}
	assertInstanceGone(t, rec.InstancePath)

	rec = staged("test-ws+watch-acme-widget-7-0a1b2c3e")
	mapDispatchedWait(t, root, jobsDir, rec.InstancePath, rbSessionA, "the dispatched session's wait")
	out.Reset()
	if discardStagedRecord(&out, root, rec.Handle, rec, "stale", removalpass.NewRemovalGate(root, removeStepWatchDiscard, &out)) {
		t.Fatalf("discarded an instance a dispatched session waits in:\n%s", out.String())
	}
	assertInstanceListed(t, root, rec.InstancePath)
	if !strings.Contains(out.String(), waitLine(rbSessionA, "the dispatched session's wait")) {
		t.Errorf("the discard printed no hold line:\n%s", out.String())
	}
}

// A failed stage's rollback judges the instance with the session facts: a
// dispatch mapping naming it whose session waits keeps it, with the hold
// line, where a fetch that fails before writing anything leaves nothing.
func TestWatchRollbackRule_KeepsForADispatchedSessionsWait(t *testing.T) {
	root, jobsDir, fakes := watchFactsEnv(t)
	fetchPRHeadFunc = func(context.Context, string, string, string, string) error {
		mapDispatchedWait(t, root, jobsDir, fakes.provisioned.path, rbSessionA, "needs a review")
		return errors.New("boom")
	}
	client := newPullHeadServer(t)
	cmd, stdout, stderr := newWatchCharCmd()
	if err := stageReview(cmd, root, root, "", client, watchCharPR, reviewPlan{}); err == nil {
		t.Fatal("stageReview succeeded, want the fetch error")
	}
	assertInstanceListed(t, root, fakes.provisioned.path)
	out := stdout.String() + stderr.String()
	for _, want := range []string{waitLine(rbSessionA, "needs a review"), "kept the failed stage's instance"} {
		if !strings.Contains(out, want) {
			t.Errorf("the rollback's output does not say %q:\n%s", want, out)
		}
	}
}

// A failed stage's rollback keeps the instance when the session store can't be
// read.
func TestWatchRollbackRule_KeepsWithADamagedStore(t *testing.T) {
	root, _, fakes := watchFactsEnv(t)
	fetchPRHeadFunc = func(context.Context, string, string, string, string) error {
		breakSessionStore(t, root)
		return errors.New("boom")
	}
	client := newPullHeadServer(t)
	cmd, stdout, stderr := newWatchCharCmd()
	if err := stageReview(cmd, root, root, "", client, watchCharPR, reviewPlan{}); err == nil {
		t.Fatal("stageReview succeeded, want the fetch error")
	}
	assertInstanceListed(t, root, fakes.provisioned.path)
	if out := stdout.String() + stderr.String(); !strings.Contains(out, "its sessions' facts could not be read") {
		t.Errorf("the rollback's output doesn't say why it kept the instance:\n%s", out)
	}
}

func TestCleanupRule_AFactsReadCutShortKeeps(t *testing.T) {
	f := newRBFixture(t)
	f.mapDispatched(t, rbSessionA)
	prev := removalpass.UnitSessionFactsFunc
	removalpass.UnitSessionFactsFunc = func(context.Context, string, string, string, time.Time, io.Writer) ([]removal.SessionFacts, bool) {
		return nil, false
	}
	t.Cleanup(func() { removalpass.UnitSessionFactsFunc = prev })
	kept, out := f.judge(t)
	if !kept || !strings.Contains(out, "niwa: kept test-ws-rb: its sessions' facts could not be read") {
		t.Fatalf("want the unit kept for its unread facts:\n%s", out)
	}
}

// With no session named, a jobs root that can't be resolved doesn't stop
// the facts read: it reads no session as deleted, so the wait still keeps.
// Without the wait the unit stays too, since whether its recorded session is
// open can't be told with no jobs root.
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

	if _, err := workspace.RemoveHold(f.root, rbSessionA); err != nil {
		t.Fatal(err)
	}
	if kept, out := f.judge(t); !kept || !strings.Contains(out, "hold check: "+sessionhold.ReasonOpenElsewhereUnknown+": ") {
		t.Fatalf("kept %v with the jobs root unresolved and no wait, want it kept since its session may be open:\n%s", kept, out)
	}

	// A cleanup that names a session still refuses as before: the unit
	// stays with the jobs root's reason.
	var named bytes.Buffer
	kept = keptByRule(&named, f.root, rollbackUnit{InstancePath: f.inst, Liveness: removal.LivenessGone, SessionID: rbSessionA})
	want := "niwa: kept test-ws-rb: the jobs root can't be resolved: "
	if !kept || !strings.Contains(named.String(), want) {
		t.Fatalf("a cleanup naming a session with the jobs root unresolved: kept %v, want %q:\n%s", kept, want, named.String())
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

	res, err := runPass(context.Background(), f.root, removalpass.PassVerdictOnly, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now(), Instance: filepath.Base(f.inst)})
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
	prev := removalpass.UnitSessionFactsFunc
	removalpass.UnitSessionFactsFunc = func(context.Context, string, string, string, time.Time, io.Writer) ([]removal.SessionFacts, bool) {
		return nil, false
	}
	t.Cleanup(func() { removalpass.UnitSessionFactsFunc = prev })
	res, err := runPass(context.Background(), f.root, removalpass.PassVerdictOnly, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now(), Instance: filepath.Base(f.inst)})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Verdicts) != 1 || res.Verdicts[0].Reached {
		t.Fatalf("verdicts %+v; want the unit unreached", res.Verdicts)
	}
}

// The backstop's actor carries the pass's clock, and the rule it judges
// with has that reading as Policy.Now, as the mapped units' rule does.
func TestPassAct_BackstopJudgesWithThePassesClock(t *testing.T) {
	f := newPassFixture(t)
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	a := newBackstopActor(context.Background(), f.root, f.jobsDir, now, nil, nil)
	defer a.Close()
	a.Setup(context.Background(), nil)
	if !a.Policy.Now.Equal(now) {
		t.Fatalf("the backstop's Policy.Now is %v; want the pass's clock %v", a.Policy.Now, now)
	}
}

// The backstop judges unmapped instances, which have no sessions: a wait
// record for a session no mapping names doesn't change its verdict.
func TestPassAct_BackstopVerdictIgnoresAnotherSessionsWait(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	const unmapped = "0c000000-0000-4000-8000-00000000000c"
	if _, err := workspace.WriteHold(f.root, unmapped, "needs a review"); err != nil {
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
