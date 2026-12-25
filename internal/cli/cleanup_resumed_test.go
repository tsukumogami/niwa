package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The tests in this file cover niwa cleanup on a session Claude Code
// continued under a new id: Claude Code lists it under cleanupRunningSID,
// while its job record keeps tgtAlpha's id, the one niwa's launch record and
// session mapping name, and names the new id as its resume id.

const cleanupRunningSID = "99999999-8888-4777-8666-555555555555"

// continuedCleanup is a cleanup fixture whose tgtAlpha was continued under
// cleanupRunningSID and is stopped. Claude Code's removal is niwa's guarded
// one, over a stand-in claude that logs its calls to callLog and, unless
// leaveJobDir is set, deletes the job directory it is asked to remove. From
// the first claude rm on the listing is rowsAfter. beforeRm runs right before
// the guarded removal, after every check cleanup makes itself.
type continuedCleanup struct {
	*cleanupFixture
	callLog   string
	keepFlag  string
	rowsAfter []removalpass.ClaudeSessionRow
	beforeRm  func()
}

func newContinuedCleanup(t *testing.T) *continuedCleanup {
	t.Helper()
	f := &continuedCleanup{cleanupFixture: newCleanupFixture(t)}
	home := enginebase.HomeDir()
	savedHome, savedWait, savedEnv := removalpass.CallerRecordsHome, removalpass.JobDirLeftWait, removalpass.NewClaudeEnvFunc
	t.Cleanup(func() {
		removalpass.CallerRecordsHome, removalpass.JobDirLeftWait, removalpass.NewClaudeEnvFunc = savedHome, savedWait, savedEnv
	})
	removalpass.CallerRecordsHome = func() string { return home }
	removalpass.JobDirLeftWait = time.Millisecond

	f.seed(t, tgtAlpha)
	f.dispatched(t, tgtAlpha)
	f.job(t, tgtAlpha.sessionID, f.continuedJob(tgtAlpha, cleanupRunningSID, stopJobStopped))
	f.rows = []removalpass.ClaudeSessionRow{f.row(0)}

	bin := canonicalTempDir(t)
	f.callLog = filepath.Join(canonicalTempDir(t), "claude-calls.log")
	f.keepFlag = filepath.Join(canonicalTempDir(t), "leave-the-job-directory")
	script := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" >> '%s'
if [ "$1" = rm ] && [ ! -e '%s' ]; then /bin/rm -rf "%s/$2"; fi
exit 0
`, f.callLog, f.keepFlag, f.jobs)
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	removalpass.NewClaudeEnvFunc = func(root, home, _ string) *removal.Env {
		return removal.NewClaudeEnv(root, home, bin)
	}
	removalpass.RemoveClaudeSessionFunc = func(ctx context.Context, id string) (string, error) {
		if f.beforeRm != nil {
			f.beforeRm()
		}
		return removalpass.RealRemoveClaudeSession(ctx, id)
	}
	list := removalpass.ListClaudeSessionsFunc
	removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		if len(f.claudeRms(t)) > 0 {
			return f.rowsAfter, nil
		}
		return list(ctx)
	}
	return f
}

// dispatched marks s's session mapping as one niwa dispatch wrote.
func (f *continuedCleanup) dispatched(t *testing.T, s tgtSession) {
	t.Helper()
	m, err := workspace.ReadSessionMapping(f.root, s.sessionID)
	if err != nil {
		t.Fatal(err)
	}
	m.Origin = workspace.MappingOriginDispatch
	if err := workspace.WriteSessionMapping(f.root, m); err != nil {
		t.Fatal(err)
	}
}

// continuedJob is s's job record naming running as its resume id.
func (f *continuedCleanup) continuedJob(s tgtSession, running, fields string) string {
	return stopJob(s.sessionID, `,"resumeSessionId":"`+running+`","cwd":"`+filepath.Join(f.root, s.instanceName)+`"`+fields)
}

// row is the continued session's listing row: tgtAlpha's short id, the
// running id, the instance as its directory, and pid.
func (f *continuedCleanup) row(pid int) removalpass.ClaudeSessionRow {
	return removalpass.ClaudeSessionRow{ID: tgtAlpha.handle, SessionID: cleanupRunningSID, Cwd: f.inst, PID: pid}
}

// claudeRms is the claude rm calls the stand-in logged.
func (f *continuedCleanup) claudeRms(t *testing.T) []string {
	t.Helper()
	var rms []string
	for _, c := range readClaudeCallLog(t, f.callLog) {
		if strings.HasPrefix(c, "rm ") {
			rms = append(rms, c)
		}
	}
	return rms
}

// leaveJobDir makes the stand-in claude say it removed a session and leave
// its job directory.
func (f *continuedCleanup) leaveJobDir(t *testing.T) {
	t.Helper()
	writeTestFile(t, f.keepFlag, "")
}

func (f *continuedCleanup) jobDir() string {
	return filepath.Join(f.jobs, tgtAlpha.sessionID[:8])
}

// assertKept fails unless the instance, the session record and the job
// record are there and claude rm never ran.
func (f *continuedCleanup) assertKept(t *testing.T) {
	t.Helper()
	assertUnitKept(t, f.cleanupFixture, tgtAlpha)
	if _, err := os.Lstat(filepath.Join(f.jobDir(), "state.json")); err != nil {
		t.Errorf("the job record is gone: %v", err)
	}
	if rms := f.claudeRms(t); len(rms) != 0 {
		t.Errorf("claude rm ran: %q", rms)
	}
}

// assertGone fails unless the instance, the session record and the job
// directory are gone after exactly one claude rm, by the short id.
func (f *continuedCleanup) assertGone(t *testing.T) {
	t.Helper()
	assertNothingAt(t, f.inst, "cleanup succeeded")
	assertNothingAt(t, f.jobDir(), "cleanup succeeded")
	if _, err := workspace.ReadSessionMapping(f.root, tgtAlpha.sessionID); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the session record is still there: %v", err)
	}
	if rms := f.claudeRms(t); !slices.Equal(rms, []string{"rm " + tgtAlpha.handle}) {
		t.Errorf("claude rm ran as %q, want once by the short id %s", rms, tgtAlpha.handle)
	}
}

// A stopped continued session is removed as any other is, by any identifier
// niwa records for it, and the document names the recorded id.
func TestCleanupContinuedSession(t *testing.T) {
	for _, target := range []string{tgtAlpha.handle, tgtAlpha.sessionID, tgtAlpha.instanceName} {
		t.Run(target, func(t *testing.T) {
			f := newContinuedCleanup(t)
			out, _, err := f.run(t, "--json", target)
			if err != nil {
				t.Fatalf("cleanup: %v", err)
			}
			f.assertGone(t)
			doc := decodeCleanupDoc(t, out)
			if got := doc.Session["session_id"]; got != tgtAlpha.sessionID {
				t.Errorf("the document names session %q, want the recorded id %s", got, tgtAlpha.sessionID)
			}
			got := cleanupOutcomes(doc.Records)
			for _, name := range []string{cleanupRecordAgentEntry, cleanupRecordInstance, cleanupRecordSession} {
				if got[name] != cleanupRemoved {
					t.Errorf("record %s = %q, want removed", name, got[name])
				}
			}
		})
	}
}

// The checks of any other cleanup hold for a continued session too: unsaved
// work, in a clone or the job directory, and a process in the instance keep it.
func TestCleanupContinuedSessionKeepsWhatIsInUse(t *testing.T) {
	for name, tc := range map[string]struct {
		plant func(t *testing.T, f *continuedCleanup)
		word  string
	}{
		"unsaved work in the instance": {func(t *testing.T, f *continuedCleanup) {
			writeTestFile(t, filepath.Join(cleanupCloneInto(t, f.inst), "notes.txt"), "not committed\n")
		}, "unpushed-work"},
		"unsaved work in the job directory": {func(t *testing.T, f *continuedCleanup) {
			jobDirUnpushed(t, f.root, f.jobDir())
		}, "unpushed-work"},
		"a process in the instance": {func(_ *testing.T, f *continuedCleanup) {
			f.procs = procsIn(f.inst, 4242)
		}, cleanupInstanceInUse},
	} {
		t.Run(name, func(t *testing.T) {
			f := newContinuedCleanup(t)
			tc.plant(t, f)
			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			assertCleanupRefused(t, out, err, tgtAlpha.sessionID, tc.word)
			f.assertKept(t)
		})
	}
}

// A continued session that still runs is refused as running, not as sharing
// its short id or its instance with another session.
func TestCleanupContinuedSessionStillRunning(t *testing.T) {
	f := newContinuedCleanup(t)
	f.rows = []removalpass.ClaudeSessionRow{f.row(42)}

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupSessionRunning)
	if strings.Contains(doc.Detail, "another session") {
		t.Errorf("the refusal calls the session another one: %s", doc.Detail)
	}
	f.assertKept(t)
}

// A row niwa can't tie to the recorded session with certainty is another
// session's: cleanup refuses as it always did and removes nothing.
func TestCleanupContinuedSessionNotTied(t *testing.T) {
	const shared = "Claude Code lists short id aaaaaaaa for another session too, so Claude Code's removal by that short id could remove that one"
	const other = "77777777-0000-4000-8000-000000000007"
	cases := []struct {
		name       string
		setup      func(t *testing.T, f *continuedCleanup)
		word, want string
	}{
		{"the record names no other id", func(t *testing.T, f *continuedCleanup) {
			f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobStopped))
		}, stopShortIDShared, shared},
		{"the record names an id that isn't the listed one", func(t *testing.T, f *continuedCleanup) {
			f.job(t, tgtAlpha.sessionID, f.continuedJob(tgtAlpha, other, stopJobStopped))
		}, stopShortIDShared, shared},
		{"two records name the running id", func(t *testing.T, f *continuedCleanup) {
			f.job(t, other, stopJob(other, `,"resumeSessionId":"`+cleanupRunningSID+`","cwd":"`+f.inst+`"`))
		}, stopShortIDShared, shared},
		{"the record ran outside the instance", func(t *testing.T, f *continuedCleanup) {
			f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, `,"resumeSessionId":"`+cleanupRunningSID+`","cwd":"/elsewhere"`+stopJobStopped))
		}, stopShortIDShared, shared},
		{"the mapping isn't one dispatch wrote", func(t *testing.T, f *continuedCleanup) {
			tgtSeed(t, f.root, tgtAlpha)
		}, stopShortIDShared, shared},
		{"another session shares the short id", func(_ *testing.T, f *continuedCleanup) {
			f.rows = append(f.rows, removalpass.ClaudeSessionRow{ID: tgtAlpha.handle, SessionID: other})
		}, stopShortIDShared, shared},
		{"the recorded id is listed beside the running one", func(_ *testing.T, f *continuedCleanup) {
			f.rows = append(f.rows, stopDoneRow(tgtAlpha))
		}, stopShortIDShared, shared},
		{"the record can't be read", func(t *testing.T, f *continuedCleanup) {
			f.job(t, tgtAlpha.sessionID, "{not json")
		}, retaskStateUnknown, "job record can't be read"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newContinuedCleanup(t)
			// No directory: a session listed in the instance is refused as
			// using it before its short id is looked at.
			f.rows[0].Cwd = ""
			tc.setup(t, f)

			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, tc.word)
			if !strings.Contains(doc.Detail, tc.want) {
				t.Errorf("refused with %q, want %q", doc.Detail, tc.want)
			}
			f.assertKept(t)
		})
	}
}

// What Claude Code lists under the short id right before claude rm decides:
// a row that turned running, or that names a third id, stops the removal
// before claude is asked.
func TestCleanupContinuedSessionChangesBeforeClaudeRm(t *testing.T) {
	const third = "77777777-0000-4000-8000-000000000007"
	cases := []struct {
		name string
		now  func(f *continuedCleanup) []removalpass.ClaudeSessionRow
	}{
		{"it runs again", func(f *continuedCleanup) []removalpass.ClaudeSessionRow {
			return []removalpass.ClaudeSessionRow{f.row(42)}
		}},
		{"a third id", func(f *continuedCleanup) []removalpass.ClaudeSessionRow {
			r := f.row(0)
			r.SessionID = third
			return []removalpass.ClaudeSessionRow{r}
		}},
		{"a second row", func(f *continuedCleanup) []removalpass.ClaudeSessionRow {
			return []removalpass.ClaudeSessionRow{f.row(0), {ID: tgtAlpha.handle, SessionID: third}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newContinuedCleanup(t)
			reached := false
			f.beforeRm = func() {
				reached = true
				f.rows = tc.now(f)
			}
			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupIncomplete)
			if !reached {
				t.Error("cleanup refused before it came to the removal")
			}
			f.assertKept(t)
		})
	}
}

// The pre-removal command hears both ids of the session, the recorded one
// first, then those of other sessions that used the instance and are gone.
func TestCleanupContinuedSessionGivesTheGateBothIDs(t *testing.T) {
	f := newContinuedCleanup(t)
	beta := tgtBeta
	beta.instanceName = tgtAlpha.instanceName
	tgtSeed(t, f.root, beta)
	gateLog := cleanupGate(t, f.root, "")

	if _, _, err := f.run(t, "--json", tgtAlpha.sessionID); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	want := fmt.Sprintf("%s %s %s %s %s\n", removalpass.RemoveStepDestroy, f.inst, tgtAlpha.sessionID, cleanupRunningSID, beta.sessionID)
	if got := readCleanupLog(t, gateLog); got != want {
		t.Errorf("gate log = %q, want %q", got, want)
	}
}

// A pre-removal command that knows the session by its running id alone keeps
// the instance.
func TestCleanupContinuedSessionGateKeepsOnTheRunningID(t *testing.T) {
	f := newContinuedCleanup(t)
	command := fmt.Sprintf(`case "$NIWA_SESSION_IDS" in *%s*) echo 'held by the running id'; exit 3;; esac`, cleanupRunningSID)
	appendBeforeRemoveConfig(t, f.root, fmt.Sprintf("command = %q", command))

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupRemovalGate)
	if !strings.Contains(doc.Detail, "held by the running id") {
		t.Errorf("the refusal doesn't carry the command's reason: %s", doc.Detail)
	}
	f.assertKept(t)
}

// The pre-removal command is told the sessions have ended by what the job
// record under the recorded id says, whatever the listing shows.
func TestCleanupContinuedSessionTellsTheGateItEnded(t *testing.T) {
	for _, tc := range []struct{ name, fields, want string }{
		{"stopped", stopJobStopped, "[1]\n"},
		{"working", stopJobBusy, "[]\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newContinuedCleanup(t)
			f.job(t, tgtAlpha.sessionID, f.continuedJob(tgtAlpha, cleanupRunningSID, tc.fields))
			seen := filepath.Join(t.TempDir(), "ended.log")
			command := fmt.Sprintf(`printf '[%%s]\n' "$NIWA_REMOVE_SESSIONS_ENDED" >> '%s'; echo 'held for the test'; exit 3`, seen)
			appendBeforeRemoveConfig(t, f.root, fmt.Sprintf("command = %q", command))

			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupRemovalGate)
			if got := readCleanupLog(t, seen); got != tc.want {
				t.Errorf("the command was told %q, want %q", got, tc.want)
			}
			f.assertKept(t)
		})
	}
}

// Claude Code says it removed the session and leaves the job directory,
// which has the recorded id's name: the same run finds and removes it.
func TestCleanupContinuedSessionFinishesTheLeftJobDirectory(t *testing.T) {
	f := newContinuedCleanup(t)
	f.leaveJobDir(t)

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	f.assertGone(t)
	if got := cleanupOutcomes(decodeCleanupDoc(t, out).Records)[cleanupRecordJobDir]; got != cleanupRemoved {
		t.Errorf("record %s = %q, want removed", cleanupRecordJobDir, got)
	}
}

// A left job directory niwa may not remove is named, and keeps the instance
// and the session record that lead to it: one a process works in, and one
// whose session Claude Code still lists, under either id. The row has another
// short id, so only its full id says whose it is.
func TestCleanupContinuedSessionKeepsALeftJobDirectoryInUse(t *testing.T) {
	cases := []struct {
		name  string
		setup func(f *continuedCleanup)
	}{
		{"a process works in it", func(f *continuedCleanup) {
			f.beforeRm = func() { f.procs = procsIn(f.jobDir(), 4242) }
		}},
		{"listed under the running id", func(f *continuedCleanup) {
			f.rowsAfter = []removalpass.ClaudeSessionRow{{ID: "12121212", SessionID: cleanupRunningSID}}
		}},
		{"listed under the recorded id", func(f *continuedCleanup) {
			f.rowsAfter = []removalpass.ClaudeSessionRow{{ID: "12121212", SessionID: tgtAlpha.sessionID}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newContinuedCleanup(t)
			f.leaveJobDir(t)
			tc.setup(f)

			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupIncomplete)
			if !names(doc.Detail, f.jobDir()) {
				t.Errorf("the refusal doesn't name %s: %s", f.jobDir(), doc.Detail)
			}
			if _, err := os.Lstat(f.jobDir()); err != nil {
				t.Errorf("the job directory is gone: %v", err)
			}
			assertUnitKept(t, f.cleanupFixture, tgtAlpha)
		})
	}
}

// A session Claude Code lists under its running id and another short id is
// still there, though nothing is listed under the recorded id: its job
// directory isn't a leftover, and nothing is removed.
func TestCleanupContinuedSessionListedUnderAnotherShortID(t *testing.T) {
	f := newContinuedCleanup(t)
	f.rows = []removalpass.ClaudeSessionRow{{ID: "12121212", SessionID: cleanupRunningSID}}

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, retaskStateUnknown)
	if want := cleanupRunningSID + " under another short id than " + tgtAlpha.handle; !strings.Contains(doc.Detail, want) {
		t.Errorf("refused with %q, want it to name the listed session: %q", doc.Detail, want)
	}
	f.assertKept(t)
}

// Another session recorded on the same instance that was itself continued
// isn't listed under its recorded id. Its job record still keeps the
// instance.
func TestCleanupKeepsAnInstanceAContinuedSessionShares(t *testing.T) {
	f := newContinuedCleanup(t)
	f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobStopped))
	beta := tgtBeta
	beta.instanceName = tgtAlpha.instanceName
	tgtSeed(t, f.root, beta)
	f.dispatched(t, beta)
	f.job(t, beta.sessionID, f.continuedJob(beta, cleanupRunningSID, stopJobIdle))
	f.rows = []removalpass.ClaudeSessionRow{
		stopDoneRow(tgtAlpha),
		{ID: beta.handle, SessionID: cleanupRunningSID},
	}

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupInstanceShared)
	f.assertKept(t)
}

// A removal of the job directory that stops part way has deleted the job
// record, which alone names the running id. The next cleanup goes by the
// recorded id: with nothing listed under it or the short id it keeps what the
// first one stopped at, and finishes once that is let go. A row under the
// short id could be the session's own, under an id niwa can't know any more,
// and is a refusal whatever is let go.
func TestCleanupContinuedSessionAgainAfterAStoppedRemoval(t *testing.T) {
	const third = "77777777-0000-4000-8000-000000000007"
	cases := []struct {
		name string
		// letGo runs the second cleanup with --discard-unpushed.
		letGo bool
		rows  []removalpass.ClaudeSessionRow
		// word is the refusal's state and want what its text says, both empty
		// for a cleanup that finishes.
		word, want string
	}{
		{name: "nothing listed", letGo: true},
		{name: "nothing listed and the new file still there", word: "unpushed-work", want: "an earlier removal stopped"},
		{name: "the short id under the running id", letGo: true,
			rows: []removalpass.ClaudeSessionRow{{ID: tgtAlpha.handle, SessionID: cleanupRunningSID}},
			word: stopShortIDShared, want: "for another session too"},
		{name: "the short id under a third id", letGo: true,
			rows: []removalpass.ClaudeSessionRow{{ID: tgtAlpha.handle, SessionID: third}},
			word: stopShortIDShared, want: "for another session too"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newContinuedCleanup(t)
			f.leaveJobDir(t)
			scratch := filepath.Join(f.jobDir(), "tmp", "notes")
			writeTestFile(t, filepath.Join(scratch, "a"), "a\n")
			late, state := filepath.Join(scratch, "zz-late"), filepath.Join(f.jobDir(), "state.json")

			restore := removal.SetBeforeOpenHook(func(p string) {
				if _, err := os.Lstat(state); err != nil && p == scratch {
					writeTestFile(t, late, "late\n")
				}
			})
			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			restore()
			assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupIncomplete)
			assertUnitKept(t, f.cleanupFixture, tgtAlpha)
			if _, err := os.Lstat(state); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("the first cleanup didn't stop after the job record went: %v", err)
			}
			if _, err := os.Lstat(late); err != nil {
				t.Fatalf("the first cleanup didn't stop at the new file: %v", err)
			}

			f.rowsAfter = tc.rows
			args := []string{"--json", tgtAlpha.sessionID}
			if tc.letGo {
				args = append(args, "--discard-unpushed")
			}
			out, _, err = f.run(t, args...)
			if tc.word == "" {
				if err != nil {
					t.Fatalf("the second cleanup: %v", err)
				}
				f.assertGone(t)
				return
			}
			assertCleanupRefused(t, out, err, tgtAlpha.sessionID, tc.word)
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("refused with %q, want %q", err, tc.want)
			}
			assertUnitKept(t, f.cleanupFixture, tgtAlpha)
			if _, err := os.Lstat(late); err != nil {
				t.Errorf("the rest of the job directory is gone: %v", err)
			}
			if rms := f.claudeRms(t); len(rms) != 1 {
				t.Errorf("claude rm ran again: %q", rms)
			}
		})
	}
}
