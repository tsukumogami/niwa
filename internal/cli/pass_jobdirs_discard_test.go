package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// sortsFirstSessionID is a second session whose mapping sorts before the
// fixture's own, so the pass takes the unit for the fixture's.
const sortsFirstSessionID = "11111111-1111-4111-8111-111111111111"

// A person discards job:notes.md of one session. The keep record can move the
// unit to another session's job directory, whose notes.md is another file: the
// discard must not let it go.
func TestPassJobDirs_ADiscardStaysWithItsSessionWhenTheKeepRecordNamesAnother(t *testing.T) {
	const content = "results\n"
	for _, tc := range []struct {
		name    string
		another bool
	}{
		{"the discarded session's directory", false},
		{"another session's directory", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDiscardCmdFixture(t)
			deletingClaudeRm(t, f.jobsDir)
			f.appendConfig(t, "\n[session.removal]\njob_scratch = \"unique\"\n")
			own := filepath.Join(f.jobsDir, passSessionID[:8])
			writeTestFile(t, filepath.Join(own, "notes.md"), "discarded\n")
			withTerminal("abcd2345\n")
			if out, err := f.discard(t, "test-ws-pass", "bench", "job:notes.md"); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			other := f.addSession(t, sortsFirstSessionID)
			dir := own
			if tc.another {
				dir = other
				// Gone, so the discarded file can't be what keeps the unit.
				if err := os.Remove(filepath.Join(own, "notes.md")); err != nil {
					t.Fatal(err)
				}
				writeTestFile(t, filepath.Join(other, "notes.md"), "never discarded\n")
			}
			writeTestFile(t, filepath.Join(dir, "results.txt"), content)
			f.keepJobFile(t, "job:results.txt", content)

			res := f.markedPass.run(t)
			if !tc.another {
				if res.Reaped != 1 {
					t.Fatalf("reaped %d; want the unit reaped\n%s", res.Reaped, f.stderr.String())
				}
				if _, files := f.keptParts(t); !slices.Contains(files, "discarded/job:/notes.md") {
					t.Fatalf("the kept set holds %q; want the discarded notes.md", files)
				}
				return
			}
			if res.Reaped != 0 {
				_, files := f.keptParts(t)
				t.Fatalf("the other session's notes.md went with a discard that never named it; kept set: %s", strings.Join(files, " "))
			}
			f.kept(t, res, "session "+sortsFirstSessionID[:8]+"'s job directory ")
			f.kept(t, res, "job:notes.md")
			if !exists(filepath.Join(other, "notes.md")) {
				t.Fatal("the other session's notes.md is gone")
			}
		})
	}
}

// takenFor records the unit the rule judged.
func takenFor(t *testing.T) *removal.Unit {
	t.Helper()
	got := &removal.Unit{}
	prev := removalpass.EvaluateFunc
	removalpass.EvaluateFunc = func(ctx context.Context, u removal.Unit, p removal.Policy) removal.Verdict {
		*got = u
		return prev(ctx, u, p)
	}
	t.Cleanup(func() { removalpass.EvaluateFunc = prev })
	return got
}

// assertJobFileKept asserts the unit was kept, its first line naming session
// id's copy of job:notes.md, and that the file is still there.
func (f discardCmdFixture) assertJobFileKept(t *testing.T, res removalpass.PassResult, id string) {
	t.Helper()
	dir := filepath.Join(f.jobsDir, id[:8])
	f.kept(t, res, "niwa: kept test-ws-pass: held: outside check: session "+id[:8]+"'s job directory ")
	f.kept(t, res, shownDir(dir)+": job scratch counted as unique: job:notes.md")
	if !exists(filepath.Join(dir, "notes.md")) {
		t.Fatalf("%s's notes.md is gone", id[:8])
	}
}

// Both sessions have a notes.md and a person discards the fixture session's.
// The pass takes the unit for the session that sorts last, so the discarded
// one is the other when it sorts first and the unit's own when it sorts last.
func TestPassJobDirs_TheFileThatWasntDiscardedKeepsTheUnit(t *testing.T) {
	for _, tc := range []struct{ name, other, taken string }{
		{"the discarded session sorts first", secondSessionID, secondSessionID},
		{"the discarded session sorts last", sortsFirstSessionID, passSessionID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDiscardCmdFixture(t)
			deletingClaudeRm(t, f.jobsDir)
			f.appendConfig(t, "\n[session.removal]\njob_scratch = \"unique\"\n")
			own := filepath.Join(f.jobsDir, passSessionID[:8])
			writeTestFile(t, filepath.Join(own, "notes.md"), "discarded\n")
			withTerminal("abcd2345\n")
			if out, err := f.discard(t, "test-ws-pass", "bench", "job:notes.md"); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			writeTestFile(t, filepath.Join(f.addSession(t, tc.other), "notes.md"), "never discarded\n")

			judged := takenFor(t)
			res := f.markedPass.run(t)
			if judged.SessionID != tc.taken {
				t.Fatalf("the unit was taken for %s; want %s", judged.SessionID, tc.taken)
			}
			f.assertJobFileKept(t, res, tc.other)
			if !exists(filepath.Join(own, "notes.md")) {
				t.Fatal("the discarded file went though the unit was kept")
			}
		})
	}
}

// Nothing in a job directory is discarded, and the only file is in the
// directory of the session the pass didn't take the unit for.
func TestPassJobDirs_AFileInTheOtherSessionsDirectoryKeepsTheUnit(t *testing.T) {
	f := newDiscardCmdFixture(t)
	deletingClaudeRm(t, f.jobsDir)
	f.appendConfig(t, "\n[session.removal]\njob_scratch = \"unique\"\n")
	withTerminal("abcd2345\n")
	if out, err := f.discard(t, "test-ws-pass", "bench"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	writeTestFile(t, filepath.Join(f.addSession(t, sortsFirstSessionID), "notes.md"), "work\n")

	judged := takenFor(t)
	res := f.markedPass.run(t)
	if judged.SessionID != passSessionID {
		t.Fatalf("the unit was taken for %s; want %s", judged.SessionID, passSessionID)
	}
	f.assertJobFileKept(t, res, sortsFirstSessionID)
}

// The last read before the removal judges the unit's directory without its
// discard record. The discarded file was there before, so it keeps nothing
// then; a file that turned up beside it does.
func TestPassJobDirs_TheLastReadWithADiscardThatCounts(t *testing.T) {
	for _, added := range []bool{false, true} {
		t.Run(fmt.Sprintf("added=%v", added), func(t *testing.T) {
			f := newDiscardCmdFixture(t)
			deletingClaudeRm(t, f.jobsDir)
			f.appendConfig(t, "\n[session.removal]\njob_scratch = \"unique\"\n")
			own := filepath.Join(f.jobsDir, passSessionID[:8])
			writeTestFile(t, filepath.Join(own, "notes.md"), "discarded\n")
			withTerminal("abcd2345\n")
			if out, err := f.discard(t, "test-ws-pass", "bench", "job:notes.md"); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			f.addSession(t, sortsFirstSessionID)
			late := filepath.Join(own, "late.md")
			if added {
				staged := filepath.Join(t.TempDir(), "late.md")
				writeTestFile(t, staged, "late\n")
				f.moveInTheGate(t, staged, late)
			}

			res := f.markedPass.run(t)
			if !added {
				if res.Reaped != 1 {
					t.Fatalf("reaped %d; want the unit reaped\n%s", res.Reaped, f.stderr.String())
				}
				if _, files := f.keptParts(t); !slices.Contains(files, "discarded/job:/notes.md") {
					t.Fatalf("the kept set holds %q; want the discarded notes.md", files)
				}
				return
			}
			f.kept(t, res, "changed during the pass: session "+passSessionID[:8]+"'s job directory ")
			f.kept(t, res, "late.md")
			if !exists(late) || !exists(filepath.Join(own, "notes.md")) {
				t.Fatal("a file in the job directory is gone though the unit was kept")
			}
		})
	}
}

// The rule reads a discard's job: paths against the unit's JobDir, JobDirGone
// and SessionID together, so the three have to be about one directory.
func TestPlaceJobDirs_TheSessionAndGoneFollowTheDirectory(t *testing.T) {
	const content = "results\n"
	type fields struct {
		session, dir string
		gone         bool
	}
	for _, tc := range []struct {
		name   string
		marked bool
		setup  func(t *testing.T, f markedPass)
		want   fields
	}{
		{"moved to another session's", true, func(t *testing.T, f markedPass) {
			writeTestFile(t, filepath.Join(f.addSecondSession(t), "results.txt"), content)
			f.keepJobFile(t, "job:results.txt", content)
		}, fields{secondSessionID, secondSessionID[:8], false}},
		{"the unit's own, back since it was read", true, func(*testing.T, markedPass) {},
			fields{passSessionID, passSessionID[:8], false}},
		{"unmarked, back since it was read", false, func(*testing.T, markedPass) {},
			fields{passSessionID, passSessionID[:8], false}},
		{"the unit's own is gone", true, func(t *testing.T, f markedPass) {
			f.addSecondSession(t)
			if err := os.RemoveAll(filepath.Join(f.jobsDir, passSessionID[:8])); err != nil {
				t.Fatal(err)
			}
		}, fields{passSessionID, "", true}},
		{"the jobs root can't be listed", true, func(t *testing.T, _ markedPass) {
			failJobsRoot(t, 1, errors.New("input/output error"))
		}, fields{passSessionID, "", false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMarkedPass(t, 0, true)
			tc.setup(t, f)
			a := &removalpass.PassActor{Root: f.root, JobsDir: f.jobsDir}
			// The earlier read of the jobs root found no directory.
			unit := removal.Unit{InstancePath: f.inst, Marked: tc.marked, SessionID: passSessionID, JobDirGone: true}
			a.PlaceJobDirs(removalpass.PassUnit{ReapTarget: removalpass.ReapTarget{SessionID: passSessionID, InstancePath: f.inst}}, &unit)
			want := tc.want
			if want.dir != "" {
				want.dir = filepath.Join(f.jobsDir, want.dir)
			}
			if got := (fields{unit.SessionID, unit.JobDir, unit.JobDirGone}); got != want {
				t.Fatalf("session, directory and gone are %+v; want %+v", got, want)
			}
		})
	}
}
