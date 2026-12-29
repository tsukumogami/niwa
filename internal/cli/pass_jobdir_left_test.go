package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// The pass leaves no job directory behind: not of a session Claude Code no
// longer lists, not one claude rm leaves on a mark, and not of a stored
// session record whose instance went earlier.

// newLeftPass is a pass over the fixture's unit with its session's agent
// entry gone and its job directory, with a file in it, still there. The
// instance's removal is the real one.
func newLeftPass(t *testing.T) (f markedPass, dir string) {
	t.Helper()
	f = markedPass{passFixture: newPassFixture(t)}
	f.home = lockTestHome(t)
	f.fake = &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{unrelatedRow()}}
	installFakeClaudeSessions(t, f.fake)
	f.removed = realRemoval(t)
	dir = passJobDir(t, f.passFixture)
	writeTestFile(t, filepath.Join(dir, "tmp", "scratch", "out.log"), "output\n")
	return f, dir
}

func (f markedPass) assertReaped(t *testing.T, res removalpass.PassResult, dir string) {
	t.Helper()
	if res.Reaped != 1 {
		t.Fatalf("reaped %d; want the unit removed\n%s", res.Reaped, f.stderr.String())
	}
	assertNothingAt(t, dir, "the pass reaped the unit")
	assertNothingAt(t, f.inst, "the pass reaped the unit")
}

// assertHalfKept fails unless the instance and the session's record, which
// lead to dir, are still there and the kept line names dir.
func (f markedPass) assertHalfKept(t *testing.T, res removalpass.PassResult, dir string) {
	t.Helper()
	if res.Reaped != 0 {
		t.Fatalf("reaped %d; want the unit kept", res.Reaped)
	}
	if out := f.stderr.String(); !strings.Contains(out, "niwa: kept test-ws-pass: ") || !names(out, dir) {
		t.Errorf("no kept line names %s:\n%s", dir, out)
	}
	assertInstancesExist(t, f.root, filepath.Base(f.inst))
	if !mappingExists(t, f.root, passSessionID) {
		t.Error("the session's mapping is gone")
	}
}

func TestPassRemovesALeftJobDirectory(t *testing.T) {
	f, dir := newLeftPass(t)
	f.assertReaped(t, f.run(t), dir)
	if len(f.fake.removed) != 0 {
		t.Errorf("claude rm ran for a session it doesn't list: %q", f.fake.removed)
	}
}

func TestPassKeepsWorkInALeftJobDirectory(t *testing.T) {
	f, dir := newLeftPass(t)
	clone := f.jobDirClone(t, dir)
	f.kept(t, f.run(t), "branch never-pushed")
	assertJobDirWorkKept(t, clone, nil)
}

// The rule judges the directory of the session the unit was taken for. That
// of another session mapped to the instance is judged too, before anything
// is removed.
func TestPassKeepsWorkInAnotherSessionsLeftJobDirectory(t *testing.T) {
	const second = "77777777-7777-4777-8777-777777777777"
	for _, withWork := range []bool{false, true} {
		t.Run(fmt.Sprintf("with work %v", withWork), func(t *testing.T) {
			f, dir := newLeftPass(t)
			mapEphemeral(t, f.root, second, f.inst, true)
			other := filepath.Join(f.jobsDir, second[:8])
			if err := os.Mkdir(other, 0o700); err != nil {
				t.Fatal(err)
			}
			if !withWork {
				f.assertReaped(t, f.run(t), dir)
				assertNothingAt(t, other, "the pass reaped the unit")
				return
			}
			clone := f.jobDirClone(t, other)
			f.kept(t, f.run(t), "never-pushed")
			assertJobDirWorkKept(t, clone, nil)
			if _, err := os.Stat(filepath.Join(dir, "tmp", "scratch", "out.log")); err != nil {
				t.Errorf("the other session's directory was touched: %v", err)
			}
		})
	}
}

func TestPassKeepsALeftJobDirectoryItMayNotTouch(t *testing.T) {
	f, dir := newLeftPass(t)
	writeTestFile(t, filepath.Join(dir, "scratch", "out"), "")
	_, marker := innerLink(t, dir)
	f.kept(t, f.run(t), "a symbolic link at ")
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("what the link points to changed: %v", err)
	}
}

// When the pass's time runs out during the removal, the unit is kept with
// what leads to the rest, and the next pass goes on.
func TestPassOutOfTimeInALeftJobDirectoryGoesOnNextTime(t *testing.T) {
	f, dir := newLeftPass(t)
	for i := range 20 {
		writeTestFile(t, filepath.Join(dir, "tmp", fmt.Sprintf("d%02d", i), "f"), "x\n")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	begun := false
	restore := removal.SetBeforeOpenHook(func(p string) {
		if _, err := os.Lstat(filepath.Join(dir, "tmp", "d00")); err != nil && !begun {
			begun = true
			cancel()
		}
	})
	res, err := runPass(ctx, f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	restore()
	if err != nil {
		t.Fatal(err)
	}
	if !begun {
		t.Fatal("the removal never began")
	}
	f.assertHalfKept(t, res, dir)
	if _, err := os.Lstat(dir); err != nil {
		t.Fatalf("the directory went although time ran out: %v", err)
	}
	f.assertReaped(t, f.run(t), dir)
}

// leaveOnRm makes the marked fixture's claude rm take the entry and leave the
// directory, after hook.
func (f markedPass) leaveOnRm(t *testing.T, dir string, hook func()) {
	t.Helper()
	removalpass.RemoveClaudeSessionFunc = func(_ context.Context, id string) (string, error) {
		f.fake.removed = append(f.fake.removed, id)
		f.fake.rows = nil
		if err := os.Remove(filepath.Join(dir, "state.json")); err != nil {
			t.Error(err)
		}
		// The fixture's second copy of the entry, under the home.
		if err := os.RemoveAll(filepath.Join(f.home, ".claude", "jobs", id)); err != nil {
			t.Error(err)
		}
		if hook != nil {
			hook()
		}
		return "removed", &removalpass.JobDirLeftError{ID: id, SessionID: passSessionID, Dir: dir, Root: f.jobsDir}
	}
}

func TestPassMarked_RemovesAJobDirectoryClaudeRmLeaves(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	dir := filepath.Join(f.jobsDir, passSessionID[:8])
	writeTestFile(t, filepath.Join(dir, "tmp", "scratch", "out.log"), "output\n")
	f.leaveOnRm(t, dir, nil)
	f.assertReaped(t, f.run(t), dir)
}

func TestPassMarked_AJobDirectoryThatCantGoIsFinishedByTheNextPass(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	dir := filepath.Join(f.jobsDir, passSessionID[:8])
	writeTestFile(t, filepath.Join(dir, "scratch", "out"), "")
	var link string
	f.leaveOnRm(t, dir, func() { link, _ = innerLink(t, dir) })
	res := f.run(t)
	f.assertHalfKept(t, res, dir)
	if o := f.outcome(t, res); o.Kind != removalpass.OutcomeKept || o.ReasonClass != clidoc.AnswerHeld {
		t.Errorf("outcome %+v; want kept as held", o)
	}

	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	f.assertReaped(t, f.run(t), dir)
}

// The agent's entry is gone even when the jobs root can't be read right after
// claude rm: the pass still names the directory it was told about, and the
// next one finishes.
func TestPassMarked_AJobsRootThatCantBeReadAfterClaudeRmKeepsTheDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a directory whatever its mode")
	}
	f := newMarkedPass(t, 0, true)
	dir := filepath.Join(f.jobsDir, passSessionID[:8])
	writeTestFile(t, filepath.Join(dir, "tmp", "scratch", "out.log"), "output\n")
	t.Cleanup(func() { _ = os.Chmod(f.jobsDir, 0o700) })
	f.leaveOnRm(t, dir, func() {
		if err := os.Chmod(f.jobsDir, 0o300); err != nil {
			t.Fatal(err)
		}
	})
	res := f.run(t)
	if err := os.Chmod(f.jobsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	f.assertHalfKept(t, res, dir)
	if o := f.outcome(t, res); o.Kind != removalpass.OutcomeKept || o.ReasonClass != clidoc.AnswerCouldNotCheck {
		t.Errorf("outcome %+v; want kept as could-not-check", o)
	}
	f.assertReaped(t, f.run(t), dir)
}

// storedLeft is a stored session record whose instance is gone and whose job
// directory isn't, with an on-reap command that writes ran.
func storedLeft(t *testing.T) (f markedPass, dir, ran string) {
	t.Helper()
	f, dir = newLeftPass(t)
	if err := os.RemoveAll(f.inst); err != nil {
		t.Fatal(err)
	}
	ran = filepath.Join(t.TempDir(), "ran")
	cfg := filepath.Join(f.root, config.ConfigDir, config.ConfigFile)
	b, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, cfg, string(b)+"\n[session.on_reap]\ncommand = \"touch "+ran+"\"\n")
	return f, dir, ran
}

func TestPassRemovesTheLeftJobDirectoryOfAStoredRecord(t *testing.T) {
	f, dir, ran := storedLeft(t)
	f.run(t)
	assertNothingAt(t, dir, "the pass settled the record")
	if mappingExists(t, f.root, passSessionID) {
		t.Errorf("the record is still there:\n%s", f.stderr.String())
	}
	if _, err := os.Stat(ran); err != nil {
		t.Errorf("the on-reap command didn't run: %v", err)
	}
}

func TestPassKeepsAStoredRecordThatLeadsToAJobDirectory(t *testing.T) {
	f, dir, ran := storedLeft(t)
	clone := f.jobDirClone(t, dir)
	f.run(t)
	assertJobDirWorkKept(t, clone, nil)
	if out := f.stderr.String(); !strings.Contains(out, "niwa: kept test-ws-pass: ") || !names(out, dir) {
		t.Errorf("no kept line names %s:\n%s", dir, out)
	}
	if !mappingExists(t, f.root, passSessionID) {
		t.Error("the record is gone, and it leads to the job directory")
	}
	if _, err := os.Stat(ran); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the on-reap command ran for a session that isn't removed: %v", err)
	}
}

// Nothing lists a commit the rule lets go of when only the record is left, so
// the pass keeps its directory and names it.
func TestPassKeepsAStoredRecordsDirectoryWithALeftoverCommit(t *testing.T) {
	f, dir, _ := storedLeft(t)
	clone := f.jobDirClone(t, dir)
	old := amendLeftover(t, clone)
	passGit(t, clone, "push", "-q", "origin", "HEAD:refs/heads/work")
	for range 2 {
		f.run(t)
		if out := f.stderr.String(); !names(out, dir) || !strings.Contains(out, "a commit was left behind in it") {
			t.Errorf("no kept line names %s and the commit:\n%s", dir, out)
		}
		f.stderr.Reset()
	}
	passGit(t, clone, "cat-file", "-e", old)
	if !mappingExists(t, f.root, passSessionID) {
		t.Error("the record is gone, and it leads to the job directory")
	}
}

// A record that leads to a directory waits behind those that lead to none,
// so one directory that takes the whole share doesn't hold the others up.
func TestSettleStoredMappingsTakesLeftJobDirectoriesLast(t *testing.T) {
	f, _, _ := storedLeft(t)
	const other = "88888888-8888-4888-8888-888888888888"
	mapEphemeral(t, f.root, other, filepath.Join(f.root, "test-ws-other"), true)
	stored, err := removalpass.SelectStoredMappingTargets(f.root, f.jobsDir, time.Now(), idleGraceWarning)
	if err != nil || len(stored) != 2 {
		t.Fatalf("selected %+v, %v; want two records", stored, err)
	}
	for i := range stored {
		stored[i].Created = time.Now()
		if stored[i].SessionID == passSessionID {
			stored[i].Created = time.Now().Add(-time.Hour)
		}
	}
	removalpass.SettleStoredMappings(context.Background(), f.root, f.jobsDir, stored, nil, reapStderr, idleGraceWarning)
	if stored[0].SessionID != other {
		t.Errorf("the record that leads to a job directory went first: %s", stored[0].SessionID)
	}
}

func TestRetireRemovesAJobDirectoryClaudeRmLeaves(t *testing.T) {
	f := newRetireFixture(t, true)
	dir := filepath.Join(f.jobsDir, passSessionID[:8])
	writeTestFile(t, filepath.Join(dir, "tmp", "scratch", "out.log"), "output\n")
	f.leaveOnRm(t, dir, nil)
	out, _, err := f.run(t, "test-ws-pass")
	if err != nil || !strings.Contains(out, "and removed it") {
		t.Fatalf("retire = %v, output %q; want the unit removed\n%s", err, out, f.stderr.String())
	}
	assertNothingAt(t, dir, "retire succeeded")
	assertNothingAt(t, f.inst, "retire succeeded")
}

func TestRetireNamesAJobDirectoryThatCantGo(t *testing.T) {
	f := newRetireFixture(t, true)
	dir := filepath.Join(f.jobsDir, passSessionID[:8])
	writeTestFile(t, filepath.Join(dir, "scratch", "out"), "")
	f.leaveOnRm(t, dir, func() { innerLink(t, dir) })
	out, _, _ := f.run(t, "test-ws-pass")
	if strings.Contains(out, "and removed it") || !names(out, dir) {
		t.Errorf("output %q; want the unit kept and %s named", out, dir)
	}
	assertInstancesExist(t, f.root, filepath.Base(f.inst))
	if !mappingExists(t, f.root, passSessionID) {
		t.Error("the session's mapping is gone")
	}
}
