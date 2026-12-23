package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The tests in this file cover a dispatched worker whose agent resumed it
// under a new id: Claude Code lists it, writes its transcript and runs it
// under retaskResumedSID, while its job state keeps resumeTestSessionID, the
// id niwa's launch record and session mapping name, and names the new id as
// its resume id.

const retaskResumedSID = "33333333-3333-4333-8333-333333333333"

// resumedRetaskSetup makes the fixture's worker one its agent resumed under
// retaskResumedSID, and points the agent record root removalpass.ResumedTie reads at the
// fixture's home, where the stub keeps its job entries.
func resumedRetaskSetup(t *testing.T) func(*retaskFixture, *retaskSetup) {
	return func(rf *retaskFixture, s *retaskSetup) {
		prev := removalpass.CallerRecordsHome
		removalpass.CallerRecordsHome = func() string { return rf.home }
		t.Cleanup(func() { removalpass.CallerRecordsHome = prev })
		s.Session.SessionID = retaskResumedSID
		s.Session.StartedAs = resumeTestSessionID
		rf.writeTranscript(t, retaskResumedSID)
	}
}

// jobStatePath is the worker's job state file, under the stub's home.
func (rf *retaskFixture) jobStatePath() string {
	return filepath.Join(rf.home, ".claude", "jobs", retaskTestShort, "state.json")
}

// editJobState rewrites the worker's job state with edit applied.
func (rf *retaskFixture) editJobState(t *testing.T, edit func(map[string]any)) {
	t.Helper()
	data, err := os.ReadFile(rf.jobStatePath())
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	edit(doc)
	if err := rf.stub.WriteJobState(retaskTestShort, doc); err != nil {
		t.Fatal(err)
	}
}

// ledgerKinds is the kinds of the ledger entries under sessionID, nil when
// it has no state file.
func ledgerKinds(t *testing.T, root, sessionID string) []string {
	t.Helper()
	st, err := workspace.ReadSessionState(root, sessionID)
	if err != nil {
		return nil
	}
	var kinds []string
	for _, e := range st.Ledger {
		kinds = append(kinds, e.Kind)
	}
	return kinds
}

// assertWokeAs checks the run stopped the worker by its short id once and
// woke it once under id, and that the wake's ledger entry is under id alone.
func (rf *retaskFixture) assertWokeAs(t *testing.T, id, other string) {
	t.Helper()
	calls := rf.stubCalls(t)
	if stops, rms, _ := actionCount(calls); stops != 1 || rms != 0 {
		t.Errorf("%d stops and %d removals, want one stop and none:\n%s", stops, rms, claudestub.Quote(calls))
	}
	for _, c := range calls {
		if claudestub.HasPrefix(c, "stop") && !slices.Equal(c, []string{"stop", retaskTestShort}) {
			t.Errorf("stop call %q, want the mapped short id %s", c, retaskTestShort)
		}
	}
	wakes := wakeCalls(calls)
	want := []string{"--bg", "--resume", id, "--", retaskTestPrompt}
	if len(wakes) != 1 || !slices.Equal(wakes[0], want) {
		t.Errorf("wakes %q, want one, %q", wakes, want)
	}
	if got := ledgerKinds(t, rf.root, id); !slices.Equal(got, []string{workspace.LedgerKindRetask}) {
		t.Errorf("ledger under %s holds %q, want one retask entry", id, got)
	}
	if got := ledgerKinds(t, rf.root, other); len(got) != 0 {
		t.Errorf("ledger under %s holds %q, want nothing", other, got)
	}
	if got := rf.transcriptPrompts(t, id); !slices.Contains(got, retaskTestPrompt) {
		t.Errorf("the transcript under %s holds %q, want the prompt", id, got)
	}
}

// TestRetaskResumedWorkerByShortID: retask by the short id, or by any
// identifier of the recorded session, classifies a resumed worker from the
// row Claude Code lists under the running id, and wakes and records it under
// that id.
func TestRetaskResumedWorkerByShortID(t *testing.T) {
	for _, target := range []string{retaskTestShort, resumeTestSessionID, resumeTestInstance} {
		t.Run(target, func(t *testing.T) {
			rf := newRetaskFixture(t, resumedRetaskSetup(t))
			if _, stderr, err := rf.run(t, target, retaskTestPrompt); err != nil {
				t.Fatalf("retask: %v\nstderr:\n%s", err, stderr)
			}
			rf.assertWokeAs(t, retaskResumedSID, resumeTestSessionID)
			rf.assertStoresUnchanged(t)
		})
	}
}

// TestRetaskResumedWorkerByRunningID: the running id, which no launch record
// or session mapping holds, resolves to the dispatched session through the
// agent's record.
func TestRetaskResumedWorkerByRunningID(t *testing.T) {
	rf := newRetaskFixture(t, resumedRetaskSetup(t))
	if _, stderr, err := rf.run(t, retaskResumedSID, retaskTestPrompt); err != nil {
		t.Fatalf("retask: %v\nstderr:\n%s", err, stderr)
	}
	rf.assertWokeAs(t, retaskResumedSID, resumeTestSessionID)
	rf.assertStoresUnchanged(t)
}

// TestRetaskBareIDStaysUnknown: an id no record names as a resume id is
// unknown-target, as it was.
func TestRetaskBareIDStaysUnknown(t *testing.T) {
	rf := newRetaskFixture(t, func(rf *retaskFixture, s *retaskSetup) {
		prev := removalpass.CallerRecordsHome
		removalpass.CallerRecordsHome = func() string { return rf.home }
		t.Cleanup(func() { removalpass.CallerRecordsHome = prev })
	})
	_, _, err := rf.run(t, retaskResumedSID, retaskTestPrompt)
	assertRefusal(t, err, retaskResumedSID, retaskUnknownTarget)
	rf.assertNoAction(t)
	rf.assertStoresUnchanged(t)
}

// TestRetaskResumedTieGuards: when any part of the tie fails, retask by the
// short id refuses as it did before it followed the tie (the listing shows the
// mapped short id under another session id), retask by the running id is
// unknown-target, and neither stops, removes or wakes anything or writes a
// ledger entry.
func TestRetaskResumedTieGuards(t *testing.T) {
	cases := []struct {
		name   string
		break_ func(t *testing.T, rf *retaskFixture)
	}{
		{"two records name the resume id", func(t *testing.T, rf *retaskFixture) {
			if err := rf.stub.WriteJobState("44444444", map[string]any{
				"sessionId":       "44444444-4444-4444-8444-444444444444",
				"resumeSessionId": retaskResumedSID,
				"cwd":             rf.instancePath(),
			}); err != nil {
				t.Fatal(err)
			}
		}},
		{"the record's working directory is outside the instance", func(t *testing.T, rf *retaskFixture) {
			rf.editJobState(t, func(doc map[string]any) { doc["cwd"] = rf.root })
		}},
		{"the original id has no dispatch-written mapping", func(t *testing.T, rf *retaskFixture) {
			m := rf.mapping
			m.Origin = ""
			writeRawMapping(t, rf.root, resumeTestSessionID, m)
		}},
		{"the record is a symlink", func(t *testing.T, rf *retaskFixture) {
			moved := filepath.Join(t.TempDir(), "state.json")
			if err := os.Rename(rf.jobStatePath(), moved); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(moved, rf.jobStatePath()); err != nil {
				t.Fatal(err)
			}
		}},
		{"the record's directory is a symlink", func(t *testing.T, rf *retaskFixture) {
			dir := filepath.Dir(rf.jobStatePath())
			moved := filepath.Join(t.TempDir(), retaskTestShort)
			if err := os.Rename(dir, moved); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(moved, dir); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, target := range []string{retaskTestShort, retaskResumedSID} {
				rf := newRetaskFixture(t, resumedRetaskSetup(t))
				c.break_(t, rf)
				rf.before = rf.storeBytes(t)
				_, _, err := rf.run(t, target, retaskTestPrompt)
				want := retaskStateUnknown
				if target == retaskResumedSID {
					want = retaskUnknownTarget
				}
				assertRefusal(t, err, target, want)
				rf.assertNoAction(t)
				rf.assertStoresUnchanged(t)
				for _, id := range []string{resumeTestSessionID, retaskResumedSID} {
					if got := ledgerKinds(t, rf.root, id); len(got) != 0 {
						t.Errorf("target %s: ledger under %s holds %q, want nothing", target, id, got)
					}
				}
			}
		})
	}
}

// TestRetaskResumeIDSameAsSessionID: a job state that names its own id as its
// resume id is a worker running under the id it started under, retasked as
// before.
func TestRetaskResumeIDSameAsSessionID(t *testing.T) {
	rf := newRetaskFixture(t, func(rf *retaskFixture, s *retaskSetup) {
		prev := removalpass.CallerRecordsHome
		removalpass.CallerRecordsHome = func() string { return rf.home }
		t.Cleanup(func() { removalpass.CallerRecordsHome = prev })
	})
	rf.editJobState(t, func(doc map[string]any) { doc["resumeSessionId"] = resumeTestSessionID })
	if _, stderr, err := rf.run(t, retaskTestShort, retaskTestPrompt); err != nil {
		t.Fatalf("retask: %v\nstderr:\n%s", err, stderr)
	}
	rf.assertWokeAs(t, resumeTestSessionID, retaskResumedSID)
}

// TestRetaskResumedWorkerHoldUnderRunningID: a hold the session set under the
// id it runs under keeps retask from waking it.
func TestRetaskResumedWorkerHoldUnderRunningID(t *testing.T) {
	rf := newRetaskFixture(t, resumedRetaskSetup(t))
	if _, err := workspace.WriteHold(rf.root, retaskResumedSID, "waiting on a person"); err != nil {
		t.Fatal(err)
	}
	_, _, err := rf.run(t, retaskTestShort, retaskTestPrompt)
	msg := assertRefusal(t, err, retaskTestShort, retaskHeldForPerson)
	if !strings.Contains(msg, "--session "+retaskResumedSID) {
		t.Errorf("refusal %q doesn't name the hold's session id %s", msg, retaskResumedSID)
	}
	rf.assertNoAction(t)
}

// TestResumeSeesAResumedWorkerRunning: niwa resume resolves the running id
// the same way, and finds the worker running under it, by either id, rather
// than launching a copy of a session that is still running.
func TestResumeSeesAResumedWorkerRunning(t *testing.T) {
	for _, target := range []string{retaskTestShort, retaskResumedSID} {
		t.Run(target, func(t *testing.T) {
			rf := newRetaskFixture(t, resumedRetaskSetup(t))
			_, _, err := runResumeCmd(t, target, retaskTestPrompt)
			if err == nil || !strings.Contains(err.Error(), "running") {
				t.Fatalf("resume %s: %v, want a refusal saying the session is running", target, err)
			}
			if w := wakeCalls(rf.stubCalls(t)); len(w) != 0 {
				t.Errorf("resume launched %q, want nothing", w)
			}
			rf.assertStoresUnchanged(t)
		})
	}
}

// TestRetaskResumedTieChangedUnderLock: an agent record that changes between
// the view and the re-read under the instance's lock refuses invalid-record,
// and nothing is stopped or woken.
func TestRetaskResumedTieChangedUnderLock(t *testing.T) {
	rf := newRetaskFixture(t, resumedRetaskSetup(t))
	prev := instancelock.TryFunc
	instancelock.TryFunc = func(inst, holder string) (func(), error) {
		rf.editJobState(t, func(doc map[string]any) { delete(doc, "resumeSessionId") })
		return prev(inst, holder)
	}
	t.Cleanup(func() { instancelock.TryFunc = prev })
	_, _, err := rf.run(t, retaskTestShort, retaskTestPrompt)
	msg := assertRefusal(t, err, retaskTestShort, retaskInvalidRecord)
	if !strings.Contains(msg, "changed while retask was reading it") {
		t.Errorf("refusal %q doesn't say the running id changed", msg)
	}
	rf.assertNoAction(t)
	for _, id := range []string{resumeTestSessionID, retaskResumedSID} {
		if got := ledgerKinds(t, rf.root, id); len(got) != 0 {
			t.Errorf("ledger under %s holds %q, want nothing", id, got)
		}
	}
}

// TestRetaskResumedWorkerCheckpointUnderRunningID: the activity checkpoint
// retask refreshes after the wake is saved under the running id, beside the
// wake's ledger entry, and nothing is written under the recorded id.
func TestRetaskResumedWorkerCheckpointUnderRunningID(t *testing.T) {
	rf := newRetaskFixture(t, resumedRetaskSetup(t))
	if _, stderr, err := rf.run(t, retaskTestShort, retaskTestPrompt); err != nil {
		t.Fatalf("retask: %v\nstderr:\n%s", err, stderr)
	}
	st, err := workspace.ReadSessionState(rf.root, retaskResumedSID)
	if err != nil {
		t.Fatalf("reading the state under the running id: %v", err)
	}
	if st.Checkpoint == nil {
		t.Errorf("the state under the running id holds no checkpoint")
	}
	if _, err := workspace.ReadSessionState(rf.root, resumeTestSessionID); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("reading the state under the recorded id: %v, want none there", err)
	}
}

// TestRetaskResumedWorkerHoldsUnderBothIDs: for a caller that admits a held
// prompt, a hold under the recorded id it admits doesn't stand in for the
// hold under the running id: one that can't be read there still refuses.
// Readable holds under both are admitted.
func TestRetaskResumedWorkerHoldsUnderBothIDs(t *testing.T) {
	setup := func(t *testing.T) *retaskFixture {
		resumed := resumedRetaskSetup(t)
		rf := newRetaskFixture(t, func(rf *retaskFixture, s *retaskSetup) {
			resumed(rf, s)
			permissionPrompt(rf, s)
		})
		p := sessionattach.TranscriptPath(rf.home, rf.instancePath(), retaskResumedSID)
		if err := os.WriteFile(p, []byte(strings.Join(promptLines(), "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		writeHoldRecord(t, rf.root, resumeTestSessionID, "waiting on the owner's answer", holdTestSetAt)
		return rf
	}
	admit := func() retaskCaller { c := observeCaller(); c.AdmitHeld = admitNoQuestion; return c }

	t.Run("an unreadable hold under the running id refuses", func(t *testing.T) {
		rf := setup(t)
		if err := os.WriteFile(filepath.Join(workspace.HoldDir(rf.root), retaskResumedSID+".json"), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := retaskCore(context.Background(), observeView(t, rf), admit())
		msg := assertRefusal(t, err, resumeTestSessionID, retaskHoldUnreadable)
		if !strings.Contains(msg, retaskResumedSID+".json") {
			t.Errorf("refusal %q doesn't name the running id's hold record", msg)
		}
		rf.assertNoAction(t)
	})

	t.Run("readable holds under both are admitted", func(t *testing.T) {
		rf := setup(t)
		writeHoldRecord(t, rf.root, retaskResumedSID, "waiting on the owner's answer", holdTestSetAt)
		res, err := retaskCore(context.Background(), observeView(t, rf), admit())
		if err != nil || res.Outcome != retaskDelivered {
			t.Fatalf("core = %+v, %v; want delivered", res, err)
		}
	})
}
