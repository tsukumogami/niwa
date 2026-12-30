package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// markedDispatchID is the dispatch id the marked pass fixture's mapping and
// launch record carry.
const markedDispatchID = "6a6a6a6a-6a6a-4a6a-8a6a-6a6a6a6a6a6a"

// markedPass is the pass fixture with its session stopped rather than
// deleted: the session has a job entry whose state is done, Claude Code
// lists it stopped, and its mapping is a dispatch's, naming
// markedDispatchID. The workspace configures [session.over] with a command
// that logs each run and exits with the status in a file.
type markedPass struct {
	passFixture
	home, overLog, overStatus string
	fake                      *fakeClaudeSessions
	removed                   *[]string
}

func newMarkedPass(t *testing.T, overExit int, withRecord bool) markedPass {
	t.Helper()
	f := markedPass{passFixture: newPassFixture(t)}
	f.home = lockTestHome(t)
	prevHome := enginebase.HomeDir
	enginebase.HomeDir = func() string { return f.home }
	t.Cleanup(func() { enginebase.HomeDir = prevHome })

	// A mark records the instance's creation time.
	st, err := workspace.LoadState(f.inst)
	if err != nil {
		t.Fatal(err)
	}
	st.Created = time.Now().Add(-2 * time.Hour).UTC()
	if err := workspace.SaveState(f.inst, st); err != nil {
		t.Fatal(err)
	}

	m, err := workspace.ReadSessionMapping(f.root, passSessionID)
	if err != nil {
		t.Fatal(err)
	}
	m.Origin = workspace.MappingOriginDispatch
	m.DispatchID = markedDispatchID
	if err := workspace.WriteSessionMapping(f.root, m); err != nil {
		t.Fatal(err)
	}
	if withRecord {
		f.writeLaunchRecord(t)
	}

	// The session's job entry, stopped, written an hour ago so its time
	// doesn't void a mark made during the test.
	dir := passJobDir(t, f.passFixture)
	state := filepath.Join(dir, "state.json")
	writeTestFile(t, state, fmt.Sprintf(`{"sessionId":%q,"template":"bg","state":"done","tempo":"idle"}`, passSessionID))
	if err := os.Chmod(state, 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(state, old, old); err != nil {
		t.Fatal(err)
	}
	// Claude Code's own record of the session, rooted in the instance, in
	// the record store under the home: the session's own record doesn't
	// count as another worker there.
	writeTestFile(t, filepath.Join(f.home, ".claude", "jobs", passSessionID[:8], "state.json"),
		fmt.Sprintf(`{"sessionId":%q,"template":"bg","state":"done","cwd":%q}`, passSessionID, f.inst))
	makeSessionsDir(t, filepath.Join(f.home, ".claude", "jobs"))

	logDir := t.TempDir()
	f.overLog = filepath.Join(logDir, "over.log")
	f.overStatus = filepath.Join(logDir, "status")
	f.setOver(t, overExit)
	f.appendConfig(t, fmt.Sprintf("\n[session.over]\ncommand = %q\n",
		fmt.Sprintf(`echo "$NIWA_REMOVE_PATH" >> '%s'; echo checked; exit "$(cat '%s')"`, f.overLog, f.overStatus)))

	f.fake = &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{passRow()}}
	installFakeClaudeSessions(t, f.fake)
	f.removed = realRemoval(t)
	return f
}

func (f markedPass) writeLaunchRecord(t *testing.T) {
	t.Helper()
	if err := workspace.WriteLaunchRecord(f.root, workspace.LaunchRecord{
		DispatchID:   markedDispatchID,
		SessionID:    passSessionID,
		Agent:        "claude",
		InstanceName: filepath.Base(f.inst),
	}); err != nil {
		t.Fatal(err)
	}
}

func (f markedPass) setOver(t *testing.T, code int) {
	t.Helper()
	writeTestFile(t, f.overStatus, strconv.Itoa(code))
}

// overAsked is how many times the over command ran.
func (f markedPass) overAsked() int {
	b, err := os.ReadFile(f.overLog)
	if err != nil {
		return 0
	}
	return strings.Count(string(b), "\n")
}

func (f markedPass) ledger() removal.LedgerStore {
	return removal.NewLedgerStore(f.home, f.root)
}

func (f markedPass) mark() removal.MarkState {
	return removal.ReadMark(f.ledger(), f.inst, time.Now().Add(time.Minute), nil)
}

func (f markedPass) run(t *testing.T) removalpass.PassResult {
	t.Helper()
	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// outcome is the pass's outcome for the fixture's instance.
func (f markedPass) outcome(t *testing.T, res removalpass.PassResult) removalpass.UnitOutcome {
	t.Helper()
	for _, o := range res.Outcomes {
		if o.InstancePath == f.inst {
			return o
		}
	}
	t.Fatalf("no outcome for %s in %+v", f.inst, res.Outcomes)
	return removalpass.UnitOutcome{}
}

// kept asserts the unit stayed at its own path with its mapping, nothing
// removed, and a kept line holding want.
func (f markedPass) kept(t *testing.T, res removalpass.PassResult, want string) {
	t.Helper()
	if res.Reaped != 0 || len(*f.removed) != 0 || len(f.fake.removed) != 0 {
		t.Fatalf("reaped %d, removed %v, claude rm %v; want the unit kept\nstderr:\n%s", res.Reaped, *f.removed, f.fake.removed, f.stderr.String())
	}
	if !strings.Contains(f.stderr.String(), "niwa: kept test-ws-pass: ") || !strings.Contains(f.stderr.String(), want) {
		t.Fatalf("no kept line holding %q:\n%s", want, f.stderr.String())
	}
	if _, err := os.Stat(filepath.Join(f.inst, ".niwa", "instance.json")); err != nil {
		t.Fatalf("the instance isn't at its own path: %v", err)
	}
	assertNoTombstone(t, f.root)
	if _, err := workspace.ReadSessionMapping(f.root, passSessionID); err != nil {
		t.Fatalf("the kept unit's mapping is gone: %v", err)
	}
	if o := f.outcome(t, res); o.Kind != removalpass.OutcomeKept {
		t.Fatalf("outcome %+v; want kept", o)
	}
}

func TestPassMarked_MarksAndReapsAStoppedUnitInOnePass(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	res := f.run(t)
	if f.overAsked() != 1 {
		t.Fatalf("the over command ran %d times; want once", f.overAsked())
	}
	if res.Reaped != 1 || len(*f.removed) != 1 || (*f.removed)[0] != f.inst {
		t.Fatalf("reaped %d, removed %v; want %s reaped\nover %+v\nstderr:\n%s", res.Reaped, *f.removed, f.inst, res.Over, f.stderr.String())
	}
	if len(f.fake.removed) != 1 || f.fake.removed[0] != passSessionID[:8] {
		t.Fatalf("claude rm calls %q; want one for %s", f.fake.removed, passSessionID[:8])
	}
	if _, err := os.Lstat(f.inst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the instance is still there: %v", err)
	}
	if _, err := workspace.ReadSessionMapping(f.root, passSessionID); err == nil {
		t.Error("the mapping survived the reap")
	}
	if _, err := workspace.ReadLaunchRecordStrict(f.root, markedDispatchID); err != nil {
		t.Errorf("the launch record didn't survive the reap: %v", err)
	}
	o := f.outcome(t, res)
	if o.Kind != removalpass.OutcomeReapedOnMark || o.Over == nil || o.Over.Answer != "over" {
		t.Errorf("outcome %+v; want reaped on its mark with the over answer merged", o)
	}
}

// The session goes through the real claude rm: listed again, its job
// directory vetted, then one call with the session's id and no other
// argument.
func TestPassMarked_RunsOneClaudeRmWithNoForceFlag(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	removalpass.RemoveClaudeSessionFunc = removalpass.RealRemoveClaudeSession
	dir := t.TempDir()
	log := filepath.Join(dir, "claude.log")
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(bin, "claude"), fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" >> '%s'\n/bin/rm -r '%s'\n", log, filepath.Join(f.jobsDir, passSessionID[:8])))
	if err := os.Chmod(filepath.Join(bin, "claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	res := f.run(t)
	if res.Reaped != 1 {
		t.Fatalf("reaped %d; want the unit reaped\nstderr:\n%s", res.Reaped, f.stderr.String())
	}
	calls := claudeLog(t, log)
	if len(calls) != 1 || calls[0] != "rm "+passSessionID[:8] {
		t.Fatalf("claude calls %q; want exactly [rm %s]", calls, passSessionID[:8])
	}
}

// Another session's record rooted in the instance means a worker may still
// be there: the marked unit isn't read as stopped, and is left alone.
func TestPassMarked_AnotherSessionsRecordInTheInstanceKeepsIt(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	const other = "bbbbbbbb-2222-4222-8222-222222222222"
	writeTestFile(t, filepath.Join(f.home, ".claude", "jobs", other[:8], "state.json"),
		fmt.Sprintf(`{"sessionId":%q,"template":"bg","state":"done","cwd":%q}`, other, filepath.Join(f.inst, "tools")))
	res := f.run(t)
	if res.Reaped != 0 || len(*f.removed) != 0 || len(f.fake.removed) != 0 {
		t.Fatalf("reaped %d, removed %v, claude rm %v; want the unit left\nstderr:\n%s", res.Reaped, *f.removed, f.fake.removed, f.stderr.String())
	}
	if _, err := os.Stat(filepath.Join(f.inst, ".niwa", "instance.json")); err != nil {
		t.Fatalf("the instance isn't at its own path: %v", err)
	}
}

func TestPassMarked_AUnitWithNoLaunchRecordIsKept(t *testing.T) {
	f := newMarkedPass(t, 0, false)
	res := f.run(t)
	f.kept(t, res, removal.EvidenceNoLaunchRecord)
	if st := f.mark(); st.Kind != removal.MarkValid {
		t.Errorf("mark = %s %q; want it valid", st.Kind, st.Reason)
	}
}

func TestPassMarked_AnUnreadableLaunchRecordKeepsAndIsNamed(t *testing.T) {
	f := newMarkedPass(t, 0, false)
	path, err := workspace.LaunchRecordPath(f.root, markedDispatchID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	res := f.run(t)
	f.kept(t, res, "launch record")
	var line string
	for _, l := range strings.Split(f.stderr.String(), "\n") {
		if strings.HasPrefix(l, "niwa: kept test-ws-pass: ") {
			line = l
		}
	}
	if !names(line, path) {
		t.Fatalf("the kept line %q doesn't name %s:\n%s", line, path, f.stderr.String())
	}
	if len(res.Kept) != 1 || strings.Join(res.Kept[0].Check.Paths, ",") != path {
		t.Fatalf("kept %+v; want the record's path on the check", res.Kept)
	}
}

func TestPassMarked_AnUnpushedCommitKeepsAMarkedUnit(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	f.commitUnpushed(t, "never-pushed")
	res := f.run(t)
	f.kept(t, res, "branch never-pushed")
	if len(res.Kept) == 0 || res.Kept[0].Check.Name != removal.CheckRepository {
		t.Fatalf("kept %+v; want the repository check first", res.Kept)
	}
}

// A refusal by the gate keeps the marked unit and is recorded against its
// mark, which stays valid. The next pass doesn't ask the over question
// again: it asks the gate again, and reaps once the gate allows.
func TestPassMarked_AGateRefusalHoldsThenTheNextPassReaps(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	gateDir := t.TempDir()
	gateLog := filepath.Join(gateDir, "gate.log")
	gateStatus := filepath.Join(gateDir, "status")
	writeTestFile(t, gateStatus, "1")
	f.appendConfig(t, fmt.Sprintf("\n[session.before_remove]\ncommand = %q\n",
		fmt.Sprintf(`echo run >> '%s'; exit "$(cat '%s')"`, gateLog, gateStatus)))

	res := f.run(t)
	f.kept(t, res, "before_remove refused the reap on its mark")
	st := f.mark()
	if st.Kind != removal.MarkValid {
		t.Fatalf("mark = %s %q; want it still valid", st.Kind, st.Reason)
	}
	d := st.Disagreement()
	if d == nil || d.Step != removalpass.MarkStepGate {
		t.Fatalf("disagreement %+v; want one recorded for %s", d, removalpass.MarkStepGate)
	}
	if o := f.outcome(t, res); o.Disagreement == nil || o.Disagreement.Step != removalpass.MarkStepGate {
		t.Errorf("outcome %+v; want the disagreement on it", o)
	}

	writeTestFile(t, gateStatus, "0")
	f.stderr.Reset()
	res = f.run(t)
	if f.overAsked() != 1 {
		t.Errorf("the over command ran %d times; want only the first pass's", f.overAsked())
	}
	if b, _ := os.ReadFile(gateLog); strings.Count(string(b), "\n") != 2 {
		t.Errorf("the gate ran %d times; want once per pass", strings.Count(string(b), "\n"))
	}
	if res.Reaped != 1 || len(f.fake.removed) != 1 {
		t.Fatalf("reaped %d, claude rm %v; want the unit reaped once the gate allows\nstderr:\n%s", res.Reaped, f.fake.removed, f.stderr.String())
	}
	if l, err := f.ledger().Load(f.inst); err == nil && len(l.Records) != 0 {
		t.Errorf("the ledger survived the reap: %+v", l.Records)
	}
}

func TestPassMarked_AFailingVetIsADisagreement(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	dir := filepath.Join(f.jobsDir, passSessionID[:8])
	openChainAbove(t, dir)
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	res := f.run(t)
	f.kept(t, res, "vet refused the reap on its mark")
	st := f.mark()
	if st.Kind != removal.MarkValid {
		t.Fatalf("mark = %s %q; want it still valid", st.Kind, st.Reason)
	}
	if d := st.Disagreement(); d == nil || d.Step != removalpass.MarkStepVet {
		t.Fatalf("disagreement %+v; want one recorded for %s", d, removalpass.MarkStepVet)
	}
}

func TestPassMarked_AFailingClaudeRmIsADisagreement(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	f.fake.rmErr = errors.New("claude rm: exit status 1")
	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reaped != 0 || len(*f.removed) != 0 {
		t.Fatalf("reaped %d, removed %v; want the unit kept\nstderr:\n%s", res.Reaped, *f.removed, f.stderr.String())
	}
	if len(f.fake.removed) != 1 {
		t.Fatalf("claude rm calls %q; want the one that failed", f.fake.removed)
	}
	if !strings.Contains(f.stderr.String(), "claude rm refused the reap on its mark: claude rm: exit status 1") {
		t.Fatalf("no kept line naming the step:\n%s", f.stderr.String())
	}
	if _, err := os.Stat(filepath.Join(f.inst, ".niwa", "instance.json")); err != nil {
		t.Fatalf("the instance isn't back at its own path: %v", err)
	}
	assertNoTombstone(t, f.root)
	st := f.mark()
	if st.Kind != removal.MarkValid {
		t.Fatalf("mark = %s %q; want it still valid", st.Kind, st.Reason)
	}
	if d := st.Disagreement(); d == nil || d.Step != removalpass.MarkStepClaudeRm {
		t.Fatalf("disagreement %+v; want one recorded for %s", d, removalpass.MarkStepClaudeRm)
	}
}

// A unit whose session is deleted is reaped as before, with no mark and no
// launch record.
func TestPassMarked_ADeletedSessionsUnitNeedsNoMarkOrLaunchRecord(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	removed := realRemoval(t)
	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reaped != 1 || len(*removed) != 1 {
		t.Fatalf("reaped %d, removed %v; want the unit reaped\nstderr:\n%s", res.Reaped, *removed, f.stderr.String())
	}
	if len(res.Outcomes) != 1 || res.Outcomes[0].Kind != removalpass.OutcomeReapedOnDeletedSession {
		t.Fatalf("outcomes %+v; want one reaped on its deleted session", res.Outcomes)
	}
}

func TestPassMarked_AnOverAnswerOtherThanOverLeavesTheUnitUnmarked(t *testing.T) {
	for _, code := range []int{1, 3} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			f := newMarkedPass(t, code, true)
			res := f.run(t)
			if f.overAsked() != 1 {
				t.Fatalf("the over command ran %d times; want once", f.overAsked())
			}
			if res.Reaped != 0 || len(*f.removed) != 0 || len(f.fake.removed) != 0 {
				t.Fatalf("reaped %d, removed %v, claude rm %v; want the unit kept", res.Reaped, *f.removed, f.fake.removed)
			}
			if st := f.mark(); st.Kind == removal.MarkValid {
				t.Fatalf("the unit carries a valid mark after exit %d", code)
			}
			if _, err := os.Lstat(filepath.Join(f.inst, ".niwa", removal.MarkName)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a mark file exists: %v", err)
			}
			if o := f.outcome(t, res); o.Kind != removalpass.OutcomeKept || o.Over == nil {
				t.Errorf("outcome %+v; want kept with the over answer", o)
			}
		})
	}
}

// A session keep is independent of the over question: the held unit is
// still asked and marked, then the rule's hold check keeps it, one kept line
// per hold.
func TestPassMarked_ASessionKeepHoldsAMarkedUnit(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	if _, err := workspace.UpdateSessionState(context.Background(), f.root, passSessionID, "test", func(st *workspace.SessionState) error {
		st.Mode = &workspace.ModeFact{Value: "interactive", SetBy: workspace.ModeSetByPerson, Via: workspace.ModeViaOutside, SetAt: time.Now().UTC().Truncate(time.Second)}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := workspace.WriteHold(f.root, passSessionID, "needs the release token"); err != nil {
		t.Fatal(err)
	}

	res := f.run(t)
	if f.overAsked() != 1 {
		t.Fatalf("the over command ran %d times; want the held unit asked once", f.overAsked())
	}
	if st := f.mark(); st.Kind != removal.MarkValid {
		t.Fatalf("mark = %s %q; want the over answer to mark it", st.Kind, st.Reason)
	}
	f.kept(t, res, "hold check: held by session "+passSessionID+": mode interactive, set by person")
	out := f.stderr.String()
	if n := strings.Count(out, "niwa: kept test-ws-pass: held: hold check: held by session "); n != 2 {
		t.Fatalf("%d hold lines; want one per hold, two:\n%s", n, out)
	}
	if !strings.Contains(out, "hold check: held by session "+passSessionID+": waiting on a person: \"needs the release token\"") {
		t.Fatalf("no line for the wait record:\n%s", out)
	}
	if len(res.Kept) != 2 {
		t.Fatalf("kept %+v; want one entry per hold", res.Kept)
	}
}

// withSessionMode makes every read of the unit's facts carry mode for the
// fixture's session, on top of what the real reader read. The facts are fed
// at the reader's seam, not through the mode record on disk, so these tests
// hold whatever source the mode is read from.
func withSessionMode(t *testing.T, mode removal.SessionMode) {
	t.Helper()
	prev := removalpass.UnitSessionFactsFunc
	removalpass.UnitSessionFactsFunc = func(ctx context.Context, root, inst, jobsDir string, now time.Time, warn io.Writer) ([]removal.SessionFacts, bool) {
		facts, ok := prev(ctx, root, inst, jobsDir, now, warn)
		for i := range facts {
			if facts[i].ID == passSessionID {
				facts[i].Mode = mode
			}
		}
		return facts, ok
	}
	t.Cleanup(func() { removalpass.UnitSessionFactsFunc = prev })
}

// assertModeKeep runs a marked, stopped, clean unit with a launch record
// through an acting pass whose over answer marks it, then through the
// verdict-only preview, and asserts the hold check keeps it in both: a mark
// only lets a unit pass liveness, and the session keeps still run and win.
func assertModeKeep(t *testing.T, f markedPass, want string) {
	t.Helper()
	res := f.run(t)
	if f.overAsked() != 1 {
		t.Fatalf("the over command ran %d times; want once", f.overAsked())
	}
	if st := f.mark(); st.Kind != removal.MarkValid {
		t.Fatalf("mark = %s %q; want the over answer to mark it", st.Kind, st.Reason)
	}
	f.kept(t, res, "hold check: "+want)
	if len(res.Kept) != 1 || res.Kept[0].Check.Name != removal.CheckHold {
		t.Fatalf("kept %+v; want the hold check alone", res.Kept)
	}

	res, err := runPass(context.Background(), f.root, removalpass.PassVerdictOnly, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Verdicts) != 1 {
		t.Fatalf("verdicts %+v; want one", res.Verdicts)
	}
	v := res.Verdicts[0]
	if !v.Reached || v.Verdict.Kind != removal.Keep {
		t.Fatalf("verdict %+v; want the preview to keep the unit", v)
	}
	var held bool
	for _, c := range v.Verdict.Checks {
		if c.Name == removal.CheckHold && strings.Contains(c.Evidence, want) {
			held = true
		}
		// The preview must read the mark as the pass does: a marked stopped
		// unit passes the liveness check, so only the hold keeps it.
		if c.Name == removal.CheckLiveness {
			t.Fatalf("the preview kept the unit by liveness (%q); want the mark read and the hold check alone", c.Evidence)
		}
	}
	if !held {
		t.Fatalf("the preview's checks %+v carry no hold keep holding %q", v.Verdict.Checks, want)
	}
	if len(*f.removed) != 0 || len(f.fake.removed) != 0 {
		t.Fatalf("removed %v, claude rm %v; want nothing removed", *f.removed, f.fake.removed)
	}
	if _, err := os.Stat(filepath.Join(f.inst, ".niwa", "instance.json")); err != nil {
		t.Fatalf("the instance isn't at its own path: %v", err)
	}
}

// A session whose mode is set keeps its marked unit.
func TestMarkedUnitKeptByModeSet(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	withSessionMode(t, removal.SessionMode{Value: "interactive", SetBy: "person", SetAt: time.Now().UTC().Truncate(time.Second)})
	assertModeKeep(t, f, "held by session "+passSessionID+": mode interactive, set by person")
}

// A session whose mode can't be read keeps its marked unit.
func TestMarkedUnitKeptByModeUnreadable(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	withSessionMode(t, removal.SessionMode{Unreadable: true})
	assertModeKeep(t, f, "session "+passSessionID+": its mode record can't be read")
}

// A session hold on a marked unit reads the same in `niwa reap --verdict-only
// --json` as in the unit's kept_by in `niwa list --json` after an acting
// pass: the same check, evidence, review date and due.
func TestMarkedUnitKeptByHoldMatchesInPreviewAndList(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	setAt := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	withSessionMode(t, removal.SessionMode{Value: "interactive", SetBy: "person", SetAt: setAt})
	review := setAt.Add(removal.KeepReview).Format(time.RFC3339)

	res := f.run(t)
	f.kept(t, res, "hold check: held by session "+passSessionID+": mode interactive, set by person")

	raw, errOut, err := runReapCommand(t, f.root, "--verdict-only", "--json", filepath.Base(f.inst))
	if err != nil {
		t.Fatalf("verdict-only --json: %v\n%s", err, errOut)
	}
	doc := decodeVerdictsStrictly(t, strings.NewReader(raw))
	if len(doc.Units) != 1 || doc.Units[0].Verdict != removal.Keep.String() || !doc.Units[0].Reached {
		t.Fatalf("preview %+v; want the unit kept", doc.Units)
	}
	preview := doc.Units[0].Checks
	if len(preview) != 1 || preview[0].Check != string(removal.CheckHold) || preview[0].Review != review || preview[0].Due ||
		!strings.Contains(preview[0].Evidence, "mode interactive, set by person, unverified; look again "+review) {
		t.Fatalf("preview checks %+v; want one hold, review %s, not due", preview, review)
	}

	unit, ok := overFixture{root: f.root, inst: f.inst}.listedUnit(t)
	if !ok {
		t.Fatal("niwa list --json carries no unit object")
	}
	kb, _ := unit["kept_by"].([]any)
	if len(kb) != len(preview) {
		t.Fatalf("kept_by %v; want %d entries, as the preview", unit["kept_by"], len(preview))
	}
	for i, c := range preview {
		k, _ := kb[i].(map[string]any)
		if k["check"] != c.Check || k["evidence"] != c.Evidence || k["review"] != c.Review || k["due"] != c.Due {
			t.Errorf("kept_by[%d] = %v; want the preview's check %q, evidence %q, review %q, due %v",
				i, k, c.Check, c.Evidence, c.Review, c.Due)
		}
	}
}

// The verdict-only mode judges a stopped, marked unit as the pass would and
// writes nothing.
func TestPassMarked_VerdictOnlyJudgesAMarkedUnitAndWritesNothing(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	// A first acting pass with a refusing gate leaves the unit marked.
	f.appendConfig(t, "\n[session.before_remove]\ncommand = \"exit 1\"\n")
	f.run(t)
	if st := f.mark(); st.Kind != removal.MarkValid {
		t.Fatalf("mark = %s %q", st.Kind, st.Reason)
	}
	before, err := os.ReadFile(filepath.Join(f.inst, ".niwa", removal.MarkName))
	if err != nil {
		t.Fatal(err)
	}
	asked := f.overAsked()

	res, err := runPass(context.Background(), f.root, removalpass.PassVerdictOnly, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Verdicts) != 1 {
		t.Fatalf("verdicts %+v; want one", res.Verdicts)
	}
	v := res.Verdicts[0]
	// The rule lets the marked unit go; the only keep is the before_remove
	// command's refusal, which the question asks as destroy does.
	if !v.Reached || v.Verdict.Kind != removal.Keep || len(v.Verdict.Checks) != 1 || v.Verdict.Checks[0].Name != removal.CheckGate {
		t.Fatalf("verdict %+v; want the marked unit kept by the gate alone", v)
	}
	if f.overAsked() != asked || len(f.fake.removed) != 0 || len(*f.removed) != 0 {
		t.Fatalf("the verdict-only pass acted: over runs %d->%d, claude rm %v, removed %v", asked, f.overAsked(), f.fake.removed, *f.removed)
	}
	after, err := os.ReadFile(filepath.Join(f.inst, ".niwa", removal.MarkName))
	if err != nil || string(after) != string(before) {
		t.Fatalf("the mark changed: %v\n%s\n->\n%s", err, before, after)
	}
}
