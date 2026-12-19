package cli

import (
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

	"github.com/tsukumogami/niwa/internal/removal"
)

const secondSessionID = "77777777-7777-4777-8777-777777777777"

// addSecondSession maps a second stopped session to the marked unit, listed
// by Claude Code and with a job directory, which it returns.
func (f markedPass) addSecondSession(t *testing.T) string {
	t.Helper()
	mapEphemeral(t, f.root, secondSessionID, f.inst, true)
	return f.addSecondJobDir(t)
}

// addSecondJobDir is addSecondSession without the mapping.
func (f markedPass) addSecondJobDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(f.jobsDir, secondSessionID[:8])
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(dir, "state.json")
	writeTestFile(t, state, fmt.Sprintf(`{"sessionId":%q,"template":"bg","state":"done","tempo":"idle"}`, secondSessionID))
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(state, old, old); err != nil {
		t.Fatal(err)
	}
	f.fake.rows = append(f.fake.rows, claudeSessionRow{ID: secondSessionID[:8], SessionID: secondSessionID})
	return dir
}

// moveInTheGate makes the workspace's before_remove command, which runs after
// the unit was judged, move from to to.
func (f markedPass) moveInTheGate(t *testing.T, from, to string) {
	t.Helper()
	f.appendConfig(t, fmt.Sprintf("\n[session.before_remove]\ncommand = %q\n", fmt.Sprintf(`[ ! -e '%s' ] || mv '%s' '%s'`, from, from, to)))
}

// keepJobFile writes a keep record naming path, with content's hash.
func (f markedPass) keepJobFile(t *testing.T, path, content string) {
	t.Helper()
	at := time.Now().Add(-time.Hour).UTC()
	rec, err := json.Marshal(map[string]any{
		"schema":     removal.KeepSchema,
		"instance":   filepath.Base(f.inst),
		"owner":      "dana",
		"reason":     "results",
		"written":    at.Format(time.DateOnly),
		"written_at": at.Format(time.RFC3339),
		"protects":   []string{removal.ProtectsFiles},
		"files":      []map[string]any{{"path": path, "sha256": keptSum(content), "bytes": len(content)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(f.inst, removal.KeepRecordPath), string(rec))
}

// failJobsRoot makes every listing of the jobs root from the nth on fail.
func failJobsRoot(t *testing.T, nth int, err error) {
	t.Helper()
	prev, calls := listJobsRoot, 0
	listJobsRoot = func(dir string) ([]os.DirEntry, error) {
		if calls++; calls >= nth {
			return nil, &fs.PathError{Op: "open", Path: dir, Err: err}
		}
		return prev(dir)
	}
	t.Cleanup(func() { listJobsRoot = prev })
}

func TestPassJobDirs_TwoCleanSessionsAreReaped(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	deletingClaudeRm(t, f.jobsDir)
	f.addSecondSession(t)
	res := f.run(t)
	if res.Reaped != 1 || len(*f.removed) != 1 {
		t.Fatalf("reaped %d, removed %v; want the unit reaped\n%s", res.Reaped, *f.removed, f.stderr.String())
	}
	want := []string{passSessionID[:8], secondSessionID[:8]}
	if got := slices.Sorted(slices.Values(f.fake.removed)); !slices.Equal(got, want) {
		t.Fatalf("claude rm ran for %v; want %v", got, want)
	}
}

func TestPassJobDirs_TheKeptLineNamesTheSessionAndDirectory(t *testing.T) {
	for _, id := range []string{passSessionID, secondSessionID} {
		t.Run(id[:8], func(t *testing.T) {
			f := newMarkedPass(t, 0, true)
			deletingClaudeRm(t, f.jobsDir)
			f.addSecondSession(t)
			dir := filepath.Join(f.jobsDir, id[:8])
			clone := f.jobDirClone(t, dir)

			preview := f.preview(t, "")
			res := f.run(t)
			assertJobDirWorkKept(t, clone, nil)
			want := fmt.Sprintf("session %s's job directory %s: ", id[:8], dir)
			f.kept(t, res, "session "+id[:8]+"'s job directory ")
			f.kept(t, res, shownDir(dir)+": job:app: ")

			// The verdict-only pass answers as the acting one does.
			if len(preview.Verdicts) != 1 || preview.Verdicts[0].Verdict.Kind != removal.Keep {
				t.Fatalf("verdict-only answered %+v; want the unit kept", preview.Verdicts)
			}
			var named bool
			for _, c := range preview.Verdicts[0].Verdict.Checks {
				named = named || strings.HasPrefix(c.Evidence, want) && strings.Contains(c.Evidence, "never-pushed")
			}
			if !named {
				t.Fatalf("verdict-only checks %+v; want one naming %q", preview.Verdicts[0].Verdict.Checks, want)
			}
		})
	}
}

// The unit is judged with one session's directory and the other's alone; which
// is which depends on the session the pass takes it for.
func TestPassJobDirs_WorkAddedWhileTheGateRunsKeepsTheUnit(t *testing.T) {
	for _, id := range []string{passSessionID, secondSessionID} {
		t.Run(id[:8], func(t *testing.T) {
			f := newMarkedPass(t, 0, true)
			deletingClaudeRm(t, f.jobsDir)
			f.addSecondSession(t)
			staged := f.jobDirClone(t, t.TempDir())
			clone := filepath.Join(f.jobsDir, id[:8], "app")
			f.moveInTheGate(t, staged, clone)

			res := f.run(t)
			assertJobDirWorkKept(t, clone, nil)
			f.kept(t, res, "changed during the pass: session "+id[:8]+"'s job directory ")
			assertMarkerReads(t, f.inst, "ready")
		})
	}
}

// A worktree in the unit's own directory belongs to a clone in the instance.
// Judged without the instance it keeps, before and after the gate alike, and
// the rule, which sees both, lets it go.
func TestPassJobDirs_AWorktreeOfTheInstancesCloneDoesntKeepTheUnit(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	deletingClaudeRm(t, f.jobsDir)
	passGit(t, f.clone, "worktree", "add", "-q", "--detach", filepath.Join(f.jobsDir, passSessionID[:8], "wt"), "origin/main")
	res := f.run(t)
	if res.Reaped != 1 {
		t.Fatalf("reaped %d; want the unit reaped\n%s", res.Reaped, f.stderr.String())
	}
}

// shownDir is the end of dir as a kept line shows it. A line redacts a path
// component as long as a test's temporary directory's name.
func shownDir(dir string) string {
	return filepath.Join(string(filepath.Separator), filepath.Base(filepath.Dir(dir)), filepath.Base(dir))
}

// The second session's mapping isn't there, or can't be read, when the unit is
// judged, and is there before the sessions to remove are chosen.
func TestPassJobDirs_ASessionMappedAfterTheJudgmentKeepsTheUnit(t *testing.T) {
	for _, before := range []string{"missing", "malformed"} {
		t.Run(before, func(t *testing.T) {
			f := newMarkedPass(t, 0, true)
			deletingClaudeRm(t, f.jobsDir)
			dir := f.addSecondSession(t)
			clone := f.jobDirClone(t, dir)
			mapping := filepath.Join(f.root, ".niwa", "sessions", secondSessionID+".json")
			staged := filepath.Join(t.TempDir(), "mapping.json")
			if err := os.Rename(mapping, staged); err != nil {
				t.Fatal(err)
			}
			if before == "malformed" {
				writeTestFile(t, mapping, "{")
			}
			f.moveInTheGate(t, staged, mapping)

			res := f.run(t)
			if exists(staged) {
				t.Fatalf("the gate never ran, so the mapping didn't change during the pass:\n%s", f.stderr.String())
			}
			assertJobDirWorkKept(t, clone, nil)
			f.kept(t, res, shownDir(dir)+": it wasn't judged with the instance")
		})
	}
}

func TestPassJobDirs_AJobsRootThatCantBeListed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		marked bool
		nth    int
		err    error
		kept   bool
	}{
		{"marked, unreadable", true, 1, fs.ErrPermission, true},
		{"marked, missing", true, 1, fs.ErrNotExist, true},
		{"marked, unreadable before the first removal", true, 2, fs.ErrPermission, true},
		{"marked, missing before the first removal", true, 2, fs.ErrNotExist, true},
		{"unmarked, unreadable", false, 1, fs.ErrPermission, true},
		{"unmarked, missing", false, 1, fs.ErrNotExist, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var f passFixture
			var claudeRm *[]string
			removed := new([]string)
			if tc.marked {
				m := newMarkedPass(t, 0, true)
				deletingClaudeRm(t, m.jobsDir)
				f, removed, claudeRm = m.passFixture, m.removed, &m.fake.removed
			} else {
				f = newPassFixture(t)
				lockTestHome(t)
				fake := &fakeClaudeSessions{}
				installFakeClaudeSessions(t, fake)
				removed, claudeRm = realRemoval(t), &fake.removed
			}
			failJobsRoot(t, tc.nth, tc.err)
			res, err := runPass(context.Background(), f.root, passActAll, passScope{JobsDir: f.jobsDir, Now: time.Now()})
			if err != nil {
				t.Fatal(err)
			}
			if kept := res.Reaped == 0 && len(*removed) == 0 && exists(f.inst); kept != tc.kept || len(*claudeRm) != 0 {
				t.Fatalf("reaped %d, removed %v, claude rm %v; want kept %v\n%s", res.Reaped, *removed, *claudeRm, tc.kept, f.stderr.String())
			}
			if line := "the jobs root can't be listed at " + f.jobsDir; strings.Contains(f.stderr.String(), line) != tc.kept {
				t.Fatalf("stderr holds %q: %v; want %v\n%s", line, !tc.kept, tc.kept, f.stderr.String())
			}
		})
	}
}

// The directory is the session's own and the jobs root lists it, but nothing
// in it can be read.
func TestPassJobDirs_AJobDirectoryThatCantBeReadKeepsTheUnit(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads a directory whatever its mode")
	}
	for _, id := range []string{passSessionID, secondSessionID} {
		t.Run(id[:8], func(t *testing.T) {
			f := newMarkedPass(t, 0, true)
			deletingClaudeRm(t, f.jobsDir)
			f.addSecondSession(t)
			shut := filepath.Join(f.jobsDir, id[:8], "shut")
			writeTestFile(t, filepath.Join(shut, "notes.txt"), "findings\n")
			if err := os.Chmod(shut, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(shut, 0o700) })

			res := f.run(t)
			f.kept(t, res, "session "+id[:8]+"'s job directory ")
			f.kept(t, res, "unreadable: job:shut")
			if !exists(shut) {
				t.Fatalf("%s is gone", shut)
			}
		})
	}
}

// A real missing root, with no listing failed by the test.
func TestPassJobDirs_AMissingJobsRootDoesntStrandAnUnmarkedUnit(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	installFakeClaudeSessions(t, &fakeClaudeSessions{})
	removed := realRemoval(t)
	res, err := runPass(context.Background(), f.root, passActAll, passScope{JobsDir: filepath.Join(f.jobsDir, "gone"), Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reaped != 1 || len(*removed) != 1 {
		t.Fatalf("reaped %d, removed %v; want the unit reaped\n%s", res.Reaped, *removed, f.stderr.String())
	}
}

func TestPassJobDirs_TwoDirectoriesForOneSessionKeepTheUnit(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	deletingClaudeRm(t, f.jobsDir)
	f.addSecondSession(t)
	if err := os.Mkdir(filepath.Join(f.jobsDir, secondSessionID), 0o700); err != nil {
		t.Fatal(err)
	}
	res := f.run(t)
	f.kept(t, res, "more than one job directory in ")
	f.kept(t, res, " matches session "+secondSessionID)
}

func TestPassJobDirs_TheKeepRecordsFileMovesFromTheSecondSessionsDirectory(t *testing.T) {
	const content = "second session's results\n"
	f := newMarkedPass(t, 0, true)
	deletingClaudeRm(t, f.jobsDir)
	dir := f.addSecondSession(t)
	writeTestFile(t, filepath.Join(dir, "results.txt"), content)
	f.keepJobFile(t, "job:results.txt", content)

	res := f.run(t)
	if copies := filesHolding(t, content, f.home, filepath.Dir(f.root)); len(copies) != 1 || !strings.Contains(copies[0], "kept-files") {
		t.Fatalf("copies of the named file: %v; want one, in the kept set\n%s", copies, f.stderr.String())
	}
	if res.Reaped != 1 || len(f.fake.removed) != 2 {
		t.Fatalf("reaped %d, claude rm %v; want the unit reaped\n%s", res.Reaped, f.fake.removed, f.stderr.String())
	}
}

func TestPassJobDirs_TheKeepRecordsFileInBothDirectoriesKeepsTheUnit(t *testing.T) {
	const content = "results\n"
	f := newMarkedPass(t, 0, true)
	deletingClaudeRm(t, f.jobsDir)
	second := filepath.Join(f.addSecondSession(t), "results.txt")
	first := filepath.Join(f.jobsDir, passSessionID[:8], "results.txt")
	writeTestFile(t, first, content)
	writeTestFile(t, second, "other results\n")
	f.keepJobFile(t, "job:results.txt", content)

	res := f.run(t)
	f.kept(t, res, "niwa can't tell which session's it means")
	if !exists(first) || !exists(second) {
		t.Fatalf("%s there: %v, %s there: %v; want both", first, exists(first), second, exists(second))
	}
}

// A person discards one session's file. The same path in another session's
// directory is another file, so it must not be let go with it.
func TestPlaceJobDirs_ADiscardedJobPathStaysWithItsSession(t *testing.T) {
	const content = "results\n"
	for _, tc := range []struct {
		name  string
		moved bool
		want  []string
	}{
		{"the unit's own directory", false, []string{"draft.md", "job:notes.txt"}},
		{"another session's directory", true, []string{"draft.md"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMarkedPass(t, 0, true)
			second := f.addSecondSession(t)
			own := filepath.Join(f.jobsDir, passSessionID[:8])
			dir := own
			if tc.moved {
				dir = second
			}
			writeTestFile(t, filepath.Join(dir, "results.txt"), content)
			f.keepJobFile(t, "job:results.txt", content)

			a := &passActor{root: f.root, jobsDir: f.jobsDir}
			unit := removal.Unit{InstancePath: f.inst, Marked: true, Discarded: []string{"draft.md", "job:notes.txt"}}
			dirs := a.placeJobDirs(passUnit{reapTarget: reapTarget{SessionID: passSessionID, InstancePath: f.inst}}, &unit)
			if unit.JobDir != dir || len(dirs.alone) != 1 || len(dirs.keeps) != 0 {
				t.Fatalf("job directory %s, alone %v, keeps %v; want %s and one alone", unit.JobDir, dirs.alone, dirs.keeps, dir)
			}
			if !slices.Equal(unit.Discarded, tc.want) {
				t.Fatalf("discarded %q; want %q", unit.Discarded, tc.want)
			}
		})
	}
}

// A directory judged alone gets nothing released by a discard.
func TestJudgeJobDir_IgnoresDiscardedPaths(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "notes.txt"), "n\n")
	v := judgeJobDir(context.Background(),
		removal.Unit{Name: "u", InstancePath: t.TempDir(), Discarded: []string{"notes.txt", "job:notes.txt"}},
		removal.Policy{JobScratchUnique: true},
		doomedJobDir{session: mappedSessionRow(secondSessionID), dir: dir})
	if !slices.ContainsFunc(v.Checks, func(c removal.Check) bool { return slices.Contains(c.Paths, "job:notes.txt") }) {
		t.Fatalf("checks %+v; want job:notes.txt kept", v.Checks)
	}
}

// The rejudging before the first removal reports a read that failed as a
// check that couldn't run.
func TestRecheckJobDirs_AFailedListingIsCouldNotCheck(t *testing.T) {
	failJobsRoot(t, 1, errors.New("input/output error"))
	a := &passActor{jobsDir: t.TempDir()}
	why := a.recheckJobDirs(removal.Unit{}, unitJobDirs{}, []claudeSessionRow{mappedSessionRow(passSessionID)}, nil)
	if want := failedWhy(why.Reason); why.Reason == "" || why != want {
		t.Fatalf("recheck = %+v; want a could-not-check keep", why)
	}
}
