package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	holdTestDispatch = "0e000000-0000-4000-8000-00000000000e"
	// holdTestProgram is the program each hold's record names.
	holdTestProgram = "a.program"
)

// holderRecord writes text as the holder record of name, a session id in every
// real one, and returns its path.
func holderRecord(t *testing.T, root, name, text string) string {
	t.Helper()
	if err := workspace.PrepareStoreDirs(root, launchreg.HolderDirName); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(workspace.LaunchDir(root), launchreg.HolderDirName, name+".json")
	if err := workspace.WriteStoreFile(path, []byte(text)); err != nil {
		t.Fatal(err)
	}
	return path
}

// holdSession makes a program hold the session in instance.
func holdSession(t *testing.T, root, instance, sessionID string) {
	t.Helper()
	holdDispatch(t, root, instance, sessionID, holdTestDispatch)
}

// holdDispatch is holdSession for a record that names the dispatch id.
func holdDispatch(t *testing.T, root, instance, sessionID, dispatchID string) {
	t.Helper()
	at := time.Now().Add(-time.Minute)
	data, err := json.Marshal(launchreg.HolderRecord{
		Schema: launchreg.HolderSchema, Program: holdTestProgram, CopyID: "copy-1", SessionID: sessionID,
		DispatchID: dispatchID, Instance: instance, PreparedAt: at, RegisteredAt: &at,
	})
	if err != nil {
		t.Fatal(err)
	}
	holderRecord(t, root, sessionID, string(data))
	if h, err := launchreg.ReadHolder(root, sessionID); err != nil || !h.Holds() {
		t.Fatalf("the fixture's hold reads %+v, %v", h, err)
	}
}

func dropHold(t *testing.T, root, sessionID string) {
	t.Helper()
	if err := launchreg.RemoveHolder(root, sessionID); err != nil {
		t.Fatal(err)
	}
}

// assertHoldRefusal checks that err is the refusal a hold gives: its reason
// word, its answer, what ends the hold, and the program the holder record names.
// A record that can't be read names no program, so the refusal for one has to
// name the folder the record is in.
func assertHoldRefusal(t *testing.T, err error, answer string) {
	t.Helper()
	if err == nil {
		t.Fatal("the command went ahead; want it refused for the hold")
	}
	if reason, _ := refusalReasonAndDetail(err); reason != clidoc.ReasonHeldByProgram {
		t.Errorf("the reason is %q, want %q: %v", reason, clidoc.ReasonHeldByProgram, err)
	}
	if got := removalpass.RefusalAnswerOf(err); got != answer {
		t.Errorf("the answer is %q, want %q: %v", got, answer, err)
	}
	if !strings.Contains(err.Error(), "niwa hold end") {
		t.Errorf("the refusal doesn't say how the hold ends: %v", err)
	}
	if answer == clidoc.AnswerCouldNotCheck {
		if !strings.Contains(err.Error(), holdersFolder) {
			t.Errorf("the refusal doesn't name the folder of the record it can't read: %v", err)
		}
	} else if !strings.Contains(err.Error(), holdTestProgram) {
		t.Errorf("the refusal doesn't name the program %q: %v", holdTestProgram, err)
	}
}

// holdersFolder is how every line that names the folder of the holder records
// ends its path.
var holdersFolder = filepath.Join(".niwa-launch", launchreg.HolderDirName)

// spoilHolders puts a link where the workspace's holder records are, a folder
// niwa doesn't read. The function it returns takes the link away again.
func spoilHolders(t *testing.T, root string) func() {
	t.Helper()
	if err := workspace.PrepareStoreDirs(root, launchreg.HolderDirName); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(workspace.LaunchDir(root), launchreg.HolderDirName)
	if !strings.HasSuffix(dir, holdersFolder) {
		t.Fatalf("the holder records are in %s", dir)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), dir); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := os.Remove(dir); err != nil {
			t.Fatal(err)
		}
	}
}

// assertHoldersFolderRefusal checks that err is the refusal a folder of holder
// records that can't be used gives, and that it names the folder.
func assertHoldersFolderRefusal(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("the command went ahead; want it refused for the folder of the holder records")
	}
	if reason, _ := refusalReasonAndDetail(err); reason != clidoc.ReasonHeldByProgram {
		t.Errorf("the reason is %q, want %q: %v", reason, clidoc.ReasonHeldByProgram, err)
	}
	if got := removalpass.RefusalAnswerOf(err); got != clidoc.AnswerCouldNotCheck {
		t.Errorf("the answer is %q, want %q: %v", got, clidoc.AnswerCouldNotCheck, err)
	}
	if !strings.Contains(err.Error(), holdersFolder) || strings.Contains(err.Error(), "niwa hold end") {
		t.Errorf("the refusal has to name the folder and not niwa hold end, which can't use it either: %v", err)
	}
}

// The three commands that take one instance refuse a held one, and one whose
// hold can't be read, change nothing, and go ahead once the hold is gone.
func TestProgramHold_KeepsAnInstanceFromEachCommand(t *testing.T) {
	for _, c := range askedCommands {
		t.Run(c.name, func(t *testing.T) {
			f := newAskedRemoval(t)
			for _, hold := range []struct {
				answer string
				write  func()
			}{
				{clidoc.AnswerHeld, func() { holdSession(t, f.root, f.inst, passSessionID) }},
				{clidoc.AnswerCouldNotCheck, func() { holderRecord(t, f.root, passSessionID, "{") }},
			} {
				hold.write()
				_, err := c.run(t, f, "test-ws-pass")
				assertHoldRefusal(t, err, hold.answer)
				if f.removedFromDisk(t) {
					t.Fatal("the instance is gone")
				}
				if len(f.fake.removed) != 0 {
					t.Errorf("claude rm ran: %q", f.fake.removed)
				}
				if ran := endedRuns(t, f.seen); len(ran) != 0 {
					t.Errorf("the pre-removal command was asked: %q", ran)
				}
				if _, err := workspace.ReadSessionMapping(f.root, passSessionID); err != nil {
					t.Errorf("the session's record: %v", err)
				}
			}
			dropHold(t, f.root, passSessionID)
			repair := spoilHolders(t, f.root)
			_, err := c.run(t, f, "test-ws-pass")
			assertHoldersFolderRefusal(t, err)
			if f.removedFromDisk(t) || len(f.fake.removed) != 0 {
				t.Fatalf("with a folder it can't use it went on: claude rm %q", f.fake.removed)
			}
			repair()
			if out, err := c.run(t, f, "test-ws-pass"); err != nil || !f.removedFromDisk(t) {
				t.Errorf("with no hold it kept the instance (%v):\n%s", err, out)
			}
		})
	}
}

// No flag waives a hold.
func TestProgramHold_ForceDoesNotWaiveIt(t *testing.T) {
	f := newAskedRemoval(t)
	holdSession(t, f.root, f.inst, passSessionID)
	chdirTo(t, f.root)
	quietDestroyCmd()
	setDestroyFlags(t, true, false, "")
	assertHoldRefusal(t, runDestroy(destroyCmd, []string{"test-ws-pass"}), clidoc.AnswerHeld)
	if f.removedFromDisk(t) {
		t.Error("the instance is gone")
	}
}

// A hold anywhere in the workspace keeps the whole of it, one of an instance
// that isn't there included, since its folder may come back.
func TestProgramHold_KeepsTheWorkspace(t *testing.T) {
	f := newAskedRemoval(t)
	chdirTo(t, f.root)
	quietDestroyCmd()
	setDestroyFlags(t, false, true, "test-ws")
	const away = "eeeeeeee-0000-4000-8000-00000000000e"
	holdSession(t, f.root, filepath.Join(f.root, "test-ws-away"), away)
	assertHoldRefusal(t, runDestroy(destroyCmd, nil), clidoc.AnswerHeld)
	holderRecord(t, f.root, away, "{")
	assertHoldRefusal(t, runDestroy(destroyCmd, nil), clidoc.AnswerCouldNotCheck)
	dropHold(t, f.root, away)
	repair := spoilHolders(t, f.root)
	assertHoldersFolderRefusal(t, runDestroy(destroyCmd, nil))
	if f.removedFromDisk(t) {
		t.Fatal("the instance is gone")
	}
	repair()
	if err := runDestroy(destroyCmd, nil); err != nil || !f.removedFromDisk(t) {
		t.Errorf("with no hold the workspace is kept: %v", err)
	}
}

// niwa destroy at a root with no instance left removes the workspace, and keeps
// it for a hold as --workspace does.
func TestProgramHold_KeepsAnEmptyWorkspace(t *testing.T) {
	root := destroyTestSetup(t, nil)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	stubNoSchedule(t)
	installFakeClaudeSessions(t, &fakeClaudeSessions{})
	chdirTo(t, root)
	quietDestroyCmd()
	setDestroyFlags(t, false, false, "")
	const away = "eeeeeeee-0000-4000-8000-00000000000e"
	holdSession(t, root, filepath.Join(root, "test-ws-away"), away)
	assertHoldRefusal(t, runDestroy(destroyCmd, nil), clidoc.AnswerHeld)
	if h, err := launchreg.ReadHolder(root, away); err != nil || !h.Holds() {
		t.Fatalf("the hold reads %+v, %v", h, err)
	}
	dropHold(t, root, away)
	err := runDestroy(destroyCmd, nil)
	if _, gone := os.Lstat(root); err != nil || !errors.Is(gone, os.ErrNotExist) {
		t.Errorf("with no hold the workspace is kept: %v, %v", err, gone)
	}
}

// A reset, forced or not, neither stops the held session nor deletes anything.
func TestProgramHold_KeepsAnInstanceFromReset(t *testing.T) {
	f := newResetStop(t)
	held := filepath.Join(f.root, "held")
	holdSession(t, f.root, held, ownerSID)
	for _, force := range []bool{false, true} {
		resetForce = force
		err, _ := runResetCheckNamed(t, "held")
		assertHoldRefusal(t, err, clidoc.AnswerHeld)
		if !strings.Contains(err.Error(), "nothing was reset") {
			t.Errorf("force %v: %v", force, err)
		}
	}
	dropHold(t, f.root, ownerSID)
	repair := spoilHolders(t, f.root)
	err, _ := runResetCheckNamed(t, "held")
	assertHoldersFolderRefusal(t, err)
	if len(f.log) != 0 {
		t.Errorf("the reset went on to %q", f.log)
	}
	if _, err := os.Stat(filepath.Join(held, "app", "README")); err != nil {
		t.Errorf("the instance changed: %v", err)
	}
	repair()
	assertResetDeletes(t, f.root, "held")
}

func TestProgramHold_KeepsASessionFromStop(t *testing.T) {
	f := newStopFixture(t)
	tgtSeed(t, f.root, tgtAlpha)
	f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobIdle))
	f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
	f.after = []removalpass.ClaudeSessionRow{stopDoneRow(tgtAlpha)}

	// The instance's folder isn't there: the session alone says it.
	holdSession(t, f.root, filepath.Join(f.root, tgtAlpha.instanceName), tgtAlpha.sessionID)
	out, err := f.run(t, "--json", tgtAlpha.sessionName)
	assertHoldRefusal(t, err, clidoc.AnswerHeld)
	var doc clidoc.Refusal
	if jerr := json.Unmarshal([]byte(out), &doc); jerr != nil || doc.Reason != clidoc.ReasonHeldByProgram {
		t.Errorf("the document %q: %v", out, jerr)
	}
	holderRecord(t, f.root, tgtAlpha.sessionID, "{")
	_, err = f.run(t, tgtAlpha.sessionName)
	assertHoldRefusal(t, err, clidoc.AnswerCouldNotCheck)
	dropHold(t, f.root, tgtAlpha.sessionID)
	repair := spoilHolders(t, f.root)
	_, err = f.run(t, tgtAlpha.sessionName)
	assertHoldersFolderRefusal(t, err)
	if len(f.stops) != 0 {
		t.Fatalf("claude stop ran: %q", f.stops)
	}

	repair()
	if _, err := f.run(t, tgtAlpha.sessionName); err != nil || len(f.stops) != 1 {
		t.Errorf("with no hold: %v, stops %q", err, f.stops)
	}
}

// niwa watch discard keeps a held review and says so in its document.
func TestProgramHold_KeepsAReviewFromDiscard(t *testing.T) {
	d := newDiscardEnv(t, threeStagedPRs())
	d.destroyForReal()
	rec := d.recordFor(t, 2)
	holdSession(t, d.root, rec.InstancePath, rec.SessionID)
	res, _, code := d.discardJSON(t, rec.Handle)
	if code == 0 || res.Outcome != clidoc.WatchKept || res.Answer != clidoc.AnswerHeld || !strings.Contains(res.Reason, rec.SessionID) {
		t.Errorf("exit %d, %+v; want the review kept for its hold", code, res)
	}
	dropHold(t, d.root, rec.SessionID)
	repair := spoilHolders(t, d.root)
	res, _, code = d.discardJSON(t, rec.Handle)
	if code == 0 || res.Outcome != clidoc.WatchKept || res.Answer != clidoc.AnswerCouldNotCheck || !strings.Contains(res.Reason, holdersFolder) {
		t.Errorf("exit %d, %+v; want the review kept for the folder of the holder records", code, res)
	}
	if len(d.claude.stops)+len(d.claude.rms)+len(*d.destroyed) != 0 {
		t.Errorf("stops %v, rms %v, destroyed %v", d.claude.stops, d.claude.rms, *d.destroyed)
	}
	repair()
	if res, errOut, code := d.discardJSON(t, rec.Handle); code != 0 || res.Outcome != clidoc.WatchDiscarded {
		t.Errorf("with no hold: exit %d, %+v\n%s", code, res, errOut)
	}
}

// A watch pass leaves a held review whose session is gone from Claude Code's
// list alone, record and instance, and discards it once the hold is gone.
func TestProgramHold_KeepsAReviewFromThePass(t *testing.T) {
	d := newDiscardEnv(t, threeStagedPRs())
	rec := d.recordFor(t, 2)
	if err := os.RemoveAll(filepath.Join(d.jobsDir, rec.ShortID)); err != nil {
		t.Fatal(err)
	}
	prune := func() string {
		var out bytes.Buffer
		pruneStagedRecord(t.Context(), &out, d.root, rec.Handle, rec, nil, nil, nil, d.jobsDir,
			removalpass.NewOnReapStep(d.root, &out), removalpass.NewRemovalGate(d.root, removeStepWatchDiscard, &out), nil)
		return out.String()
	}
	holdSession(t, d.root, rec.InstancePath, rec.SessionID)
	if out := prune(); !strings.Contains(out, "niwa watch: kept ") || !strings.Contains(out, rec.SessionID) {
		t.Errorf("the pass said %q", out)
	}
	// A draft that was decided is kept the same way.
	decided := rec
	decided.Decided = &watch.DocumentDecision{}
	var said bytes.Buffer
	pruneStagedDocument(t.Context(), &said, d.root, rec.Handle, decided, d.jobsDir,
		removalpass.NewOnReapStep(d.root, &said), removalpass.NewRemovalGate(d.root, removeStepWatchDiscard, &said))
	if !strings.Contains(said.String(), "niwa watch: kept ") || !strings.Contains(said.String(), rec.SessionID) {
		t.Errorf("of a decided draft the pass said %q", &said)
	}
	dropHold(t, d.root, rec.SessionID)
	repair := spoilHolders(t, d.root)
	if out := prune(); !strings.Contains(out, "niwa watch: kept ") || !strings.Contains(out, holdersFolder) {
		t.Errorf("with a folder it can't use the pass said %q", out)
	}
	if got := d.stagedNumbers(t); !slices.Contains(got, 2) || len(*d.destroyed) != 0 {
		t.Errorf("staged %v, destroyed %v", got, *d.destroyed)
	}
	repair()
	out := prune()
	if _, err := watch.LoadStagedRecord(d.root, rec.Handle); err == nil {
		t.Errorf("with no hold the record is kept:\n%s", out)
	}
}

// The sweep of unchanged worktrees leaves every worktree of a held instance.
func TestProgramHold_KeepsWorktreesFromTheSweep(t *testing.T) {
	f, sts, jobs := newSweepLimitFixture(t, 2)
	newFakeGitHub(t, rateLimited)
	holdSession(t, f.root, f.root, heldSessionID)
	n, out := sweep(t, f, jobs)
	if n != 0 || !strings.Contains(out, "niwa: kept the worktrees of ") {
		t.Errorf("the sweep removed %d:\n%s", n, out)
	}
	dropHold(t, f.root, heldSessionID)
	repair := spoilHolders(t, f.root)
	if n, out := sweep(t, f, jobs); n != 0 || !strings.Contains(out, holdersFolder) {
		t.Errorf("with a folder it can't use the sweep removed %d:\n%s", n, out)
	}
	for _, st := range sts {
		if _, err := os.Stat(st.WorktreePath); err != nil {
			t.Errorf("a worktree is gone: %v", err)
		}
	}
	repair()
	if n, out := sweep(t, f, jobs); n != len(sts) {
		t.Errorf("with no hold the sweep removed %d of %d:\n%s", n, len(sts), out)
	}
}

// With no holder record in the workspace, a lock another command has makes the
// sweep leave that instance's worktrees and go on to the next instance, whose
// unchanged worktrees go as they always did.
func TestProgramHold_TheSweepPassesALockedInstance(t *testing.T) {
	f, sts, jobs := newSweepLimitFixture(t, 2)
	newFakeGitHub(t, rateLimited)
	locked := filepath.Join(t.TempDir(), "locked")
	if err := os.CopyFS(filepathJoinSessions(locked), os.DirFS(filepathJoinSessions(f.root))); err != nil {
		t.Fatal(err)
	}
	holdRealInstanceLock(t, os.Getenv("HOME"), locked, "a test")
	var said bytes.Buffer
	n := sweepHookWorktreesIn(f.root, []string{locked, f.root}, jobs, time.Now(), &said)
	if n != len(sts) || strings.Count(said.String(), "niwa: kept the worktrees of locked: could not check: ") != 1 ||
		!strings.Contains(said.String(), "; the next reap tries again\n") {
		t.Errorf("the sweep removed %d of %d:\n%s", n, len(sts), &said)
	}
	left, err := os.ReadDir(filepathJoinSessions(locked))
	if err != nil || len(left) == 0 {
		t.Errorf("the locked instance's records are %v, %v", left, err)
	}
}

// A lock another command has spares the instance's worktrees too.
func TestProgramHold_TheSweepNeedsTheInstanceLock(t *testing.T) {
	f, sts, jobs := newSweepLimitFixture(t, 1)
	newFakeGitHub(t, rateLimited)
	holdRealInstanceLock(t, os.Getenv("HOME"), f.root, "a test")
	n, out := sweep(t, f, jobs)
	if _, err := os.Stat(sts[0].WorktreePath); n != 0 || errors.Is(err, os.ErrNotExist) {
		t.Errorf("the sweep removed %d with the lock taken (%v):\n%s", n, err, out)
	}
}

// niwa resume leaves a composed session alone for as long as the program holds
// it: it starts nothing and writes nothing. Once the hold has ended, it starts
// the session, and not another one the program had registered in the instance
// before and never launched.
func TestProgramHold_KeepsAComposedSessionFromResume(t *testing.T) {
	f := newResumeFixture(t, "")
	f.presentInstance(t)
	f.writeTranscript(t, resumeTestSessionID)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(launchreg.WritePending(f.instancePath()))
	key, err := launchreg.NewCallerKey()
	must(err)
	register := func(id string) {
		t.Helper()
		must(launchreg.Register(t.Context(), launchreg.Registering{
			Root: f.root, Instance: f.instancePath(), SessionID: id, DispatchID: resumeTestDispatchID,
			CallerKey: key, Agent: "claude", Program: holdTestProgram, CopyID: "copy-1",
		}))
	}
	list := launchreg.ListProcesses
	t.Cleanup(func() { launchreg.ListProcesses = list })
	launchreg.ListProcesses = func(context.Context, string) *removal.Listing { return &removal.Listing{} }
	endHold := func(id string) {
		t.Helper()
		must(launchreg.EndHold(t.Context(), launchreg.Ending{
			Root: f.root, Instance: f.instancePath(), SessionID: id,
			Program: holdTestProgram, CopyID: "copy-1", ClaudeDir: filepath.Join(f.home, ".claude"),
		}))
	}
	register(lifecycleNewID)
	endHold(lifecycleNewID)
	register(resumeTestSessionID)
	// The settings and variables a composed launch records.
	spec, ok := enginebase.DispatchLaunchSpec(agent.AgentClaude)
	if !ok {
		t.Fatal("no launch description for Claude Code")
	}
	shape := launchplan.EnvShape{
		KotoDispatcher: true, ReapKey: resumeTestDispatchID, DispatchID: resumeTestDispatchID,
		Mode: config.DispatchModeAuto, SessionStateDir: workspace.SessionStateDir(f.root), CallerKey: key,
	}
	settings := map[string]any{launchplan.HooksKey: map[string]any{
		launchplan.ResumedHookEvent: launchplan.NamedResumedHook(workspace.HookNiwaLink(f.root, resumeTestInstance)),
	}}
	launchplan.ApplyEnv(spec, settings, nil, shape)
	text, _ := launchplan.RenderSettings(settings)
	must(launchreg.Compose(t.Context(), launchreg.Composing{
		Root: f.root, Instance: f.instancePath(), SessionID: resumeTestSessionID, DispatchID: resumeTestDispatchID,
		Launch: workspace.LaunchRecord{
			Agent: "claude", PermissionMode: "default", SessionName: resumeTestName, DispatchMode: config.DispatchModeAuto,
			Settings: text, Env: launchplan.EnvValues(nil, shape),
		},
	}))
	files := func() map[string]string {
		found := map[string]string{}
		for _, dir := range []string{f.home, f.root} {
			must(filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
				if err != nil || !d.Type().IsRegular() {
					return err
				}
				text, err := os.ReadFile(path)
				found[path] = string(text)
				return err
			}))
		}
		return found
	}

	before := files()
	stdout, _, err := runResumeJSON(t, resumeTestSessionID)
	if err == nil || decodeRefusal(t, []byte(stdout)).Reason != clidoc.ReasonHeldByProgram {
		t.Errorf("resuming the held session gives %v: %s", err, stdout)
	}
	if calls := f.calls(t); len(calls) > 0 {
		t.Errorf("resuming the held session starts something: %q", calls)
	}
	for path, text := range files() {
		if was, ok := before[path]; !ok || was != text {
			t.Errorf("resuming the held session writes %s", path)
		}
		delete(before, path)
	}
	if len(before) > 0 {
		t.Errorf("resuming the held session removes %d files", len(before))
	}

	endHold(resumeTestSessionID)
	if _, stderr, err := runResumeJSON(t, resumeTestInstance); err != nil {
		t.Errorf("once the hold ended, a resume fails: %v\n%s", err, stderr)
	}
	if calls := fmt.Sprint(f.calls(t)); !strings.Contains(calls, resumeTestSessionID) || strings.Contains(calls, lifecycleNewID) {
		t.Errorf("once the hold ended, a resume starts %q", calls)
	}
}
