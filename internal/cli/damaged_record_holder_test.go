package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// holderJob writes the job entry of a session that works in, or stopped in, the
// folder cwd. With no id the entry records none and is named for the session alone.
func holderJob(t *testing.T, jobs, dir, id, cwd string, working bool) {
	t.Helper()
	state := `"state":"done","tempo":"idle"`
	if working {
		state = `"state":"working","tempo":"active"`
	}
	writeTestFile(t, filepath.Join(jobs, dir, "state.json"), fmt.Sprintf(`{"sessionId":%q,"template":"bg","cwd":%q,%s}`, id, cwd, state))
}

// Retire names the session that holds the instance: its target only when that one
// works, and another whose job is in the instance, though no session record names
// it, only when Claude Code's list gives that one's full id. Otherwise it names
// nobody and says so. A session the list lacks may not be in the agent view
// either, so its job entry is named. Once the sessions are gone, or that
// entry is moved out, the instance goes.
func TestRetire_NamesTheSessionThatHoldsTheInstance(t *testing.T) {
	const gone = "00000000-0000-4000-8000-000000000001"
	const sameShort = "cccccccc-0000-4000-8000-0000000000ff"
	stopTarget := "niwa stop --workspace "
	listed := []removalpass.ClaudeSessionRow{{ID: besideID[:8], SessionID: besideID}}
	nobody := []string{"another session also uses this instance", "niwa can't tell for certain which one", "its folder is in the instance", "agent view"}
	unlisted := []string{"a session that Claude Code doesn't list also uses this instance (its folder is in the instance)", "clear its job entry ", "niwa owes it no wake", "held-sessions.md"}
	for _, tc := range []struct {
		name          string
		dir           string // the name of the other's job entry, when it isn't its short id
		target, other bool   // which of them works in the instance
		otherIdle     bool   // the other is there and stopped
		noID          bool   // the other's entry records no session id
		unlisted      bool   // Claude Code's list lacks the other
		rows          []removalpass.ClaudeSessionRow
		listErr       error
		goneFirst     bool // a gone session's record sorts before the target's
		reason        string
		want, never   []string
	}{
		{name: "the target alone", target: true, reason: cleanupSessionRunning,
			want: []string{"its session is working", stopTarget, passSessionID}, never: []string{besideID[:8]}},
		{name: "the target, beside a gone session's record", target: true, goneFirst: true, reason: cleanupSessionRunning,
			want: []string{"its session is working", stopTarget, passSessionID}, never: []string{gone}},
		{name: "the other alone", other: true, rows: listed, reason: cleanupInstanceShared,
			want: []string{"session " + besideID + " also uses this instance", "niwa owes it no wake", "agent view"}, never: []string{passSessionID, stopTarget}},
		{name: "the other alone, stopped", otherIdle: true, rows: listed, reason: cleanupInstanceShared,
			want: []string{"session " + besideID + " also uses this instance"}, never: []string{passSessionID, stopTarget}},
		{name: "the other alone, its entry without an id", other: true, noID: true, rows: listed, reason: cleanupInstanceShared,
			want: nobody, never: []string{besideID[:8], passSessionID, stopTarget}},
		{name: "the other alone, not listed", other: true, unlisted: true, reason: cleanupInstanceShared,
			want: unlisted, never: []string{besideID, "agent view", passSessionID, stopTarget}},
		{name: "the other alone, stopped and not listed", otherIdle: true, unlisted: true, reason: cleanupInstanceShared,
			want: unlisted, never: []string{besideID, "agent view", passSessionID, stopTarget}},
		{name: "the other alone, not listed, its entry without an id", other: true, noID: true, unlisted: true, reason: cleanupInstanceShared,
			want: unlisted, never: []string{"agent view", passSessionID, stopTarget}},
		{name: "the other alone, not listed, its entry's name can't be shown", dir: "odd\nname", other: true, unlisted: true, reason: cleanupInstanceShared,
			want: append([]string{`odd\nname" only once`}, unlisted...), never: []string{"odd\nname", "agent view", stopTarget}},
		{name: "the other alone, one listed in the instance under another id", other: true, rows: []removalpass.ClaudeSessionRow{{ID: gone[:8], SessionID: gone, Cwd: "app"}}, reason: cleanupInstanceShared,
			want: nobody, never: []string{besideID[:8], gone, passSessionID, stopTarget}},
		{name: "the other alone, listed by its short id", other: true, rows: []removalpass.ClaudeSessionRow{{ID: besideID[:8]}}, reason: cleanupInstanceShared,
			want: nobody, never: []string{besideID[:8], passSessionID, stopTarget}},
		{name: "the other alone, another listed with the same short id", other: true, rows: []removalpass.ClaudeSessionRow{{ID: besideID[:8], SessionID: sameShort}}, reason: cleanupInstanceShared,
			want: nobody, never: []string{besideID[:8], passSessionID, stopTarget}},
		{name: "the other alone, the list can't be read", other: true, listErr: errors.New("no list"), reason: cleanupInstanceShared,
			want: nobody, never: []string{besideID[:8], passSessionID, stopTarget}},
		{name: "both, the other not listed", target: true, other: true, unlisted: true, reason: cleanupInstanceShared,
			want: append([]string{"its own session is working too", stopTarget, passSessionID}, unlisted...), never: []string{besideID, "agent view"}},
		{name: "both", target: true, other: true, rows: listed, reason: cleanupInstanceShared,
			want: []string{"session " + besideID + " also uses this instance", "its own session is working too", stopTarget, passSessionID}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRetireFixture(t, true)
			rows, listErr := slices.Clone(tc.rows), tc.listErr
			for i := range rows {
				if rows[i].Cwd != "" {
					rows[i].Cwd = filepath.Join(f.inst, rows[i].Cwd)
				}
			}
			dir := cmp.Or(tc.dir, besideID[:8])
			installListingFake(t, &listingFake{}) // puts the listing back at the end
			removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) { return rows, listErr }
			if tc.goneFirst {
				mapNamedSession(t, f.root, gone, f.inst, "gone")
			}
			if tc.target {
				holderJob(t, f.jobsDir, passSessionID[:8], passSessionID, f.inst, true)
			}
			if tc.other || tc.otherIdle {
				id := besideID
				if tc.noID {
					id = ""
				}
				holderJob(t, f.jobsDir, dir, id, filepath.Join(f.inst, "app"), tc.other)
			}
			doc, err := f.refusal(t, passSessionID)
			if doc.Reason != tc.reason {
				t.Errorf("the reason is %q, want %q", doc.Reason, tc.reason)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("the refusal doesn't say %q: %v", w, err)
				}
			}
			for _, n := range tc.never {
				if strings.Contains(err.Error(), n) {
					t.Errorf("the refusal says %q: %v", n, err)
				}
			}
			if !strings.HasSuffix(err.Error(), "no mark was written; run niwa retire again after that") && tc.reason == cleanupInstanceShared {
				t.Errorf("the refusal doesn't end with running retire again: %v", err)
			}
			f.unmarked(t)

			rows, listErr = nil, nil
			entry := filepath.Join(f.jobsDir, dir)
			if tc.unlisted {
				if tc.dir == "" && !strings.Contains(err.Error(), "clear its job entry "+entry+" only once") {
					t.Errorf("the refusal doesn't name the entry %s: %v", entry, err)
				}
				if err := os.Rename(entry, filepath.Join(t.TempDir(), "moved-out")); err != nil {
					t.Fatal(err)
				}
			} else if err := os.RemoveAll(entry); err != nil {
				t.Fatal(err)
			}
			if tc.target {
				holderJob(t, f.jobsDir, passSessionID[:8], passSessionID, f.inst, false)
			}
			if _, errOut, err := f.run(t, passSessionID); err != nil {
				t.Errorf("retire still refuses once the named sessions are done: %v\n%s", err, errOut)
			}
		})
	}
}

// A forced reset refuses too while Claude Code lists a session of the instance that
// has no record, so an unforced one doesn't offer it. It does for work of its own.
func TestReset_OffersForceOnlyWhereItWorks(t *testing.T) {
	for _, c := range twoSessionCommands {
		if c.name != "reset" {
			continue
		}
		s := c.make(t)
		mapNamedSession(t, s.root, besideID, s.inst, "beside")
		launchedFor(t, s.root, besideID)
		if err := os.Remove(s.record()); err != nil {
			t.Fatal(err)
		}
		s.put(t, secondStopped)
		if said := s.stays(t, "session "+besideID+" was started for this instance", "stops and removes it in Claude Code's agent view"); strings.Contains(said, "--force") {
			t.Errorf("the refusal offers --force, which refuses as well:\n%s", said)
		}
		resetForce = true
		s.stays(t, "session "+besideID+" was started for this instance")
		resetForce = false
		s.put(t, secondGone)
		commitUnpushed(t, filepath.Join(s.inst, "app"))
		s.stays(t, "--force resets the instance anyway")
		resetForce = true
		s.goes(t)
	}
}

// No command starts what the workspace configured while a damaged record may hide
// one of the instance's sessions, beside a readable one too.
func TestDamagedRecord_StartsNoCommandOfTheWorkspace(t *testing.T) {
	eachTwoSessions(t, func(t *testing.T, _ string, s twoSessions) {
		log := filepath.Join(t.TempDir(), "gate.log")
		appendBeforeRemoveConfig(t, s.root, fmt.Sprintf("command = %q", fmt.Sprintf("echo asked >> '%s'", log)))
		mapNamedSession(t, s.root, besideID, s.inst, "beside")
		launchedFor(t, s.root, besideID)
		writeTestFile(t, s.record(), `{"session_id":`)
		s.put(t, secondGone)
		s.stays(t, besideID+".json is damaged")
		if got := gateRuns(t, log); len(got) != 0 {
			t.Errorf("[session.before_remove] was asked: %q", got)
		}
		if err := os.Remove(s.record()); err != nil {
			t.Fatal(err)
		}
		s.goes(t)
		if len(gateRuns(t, log)) == 0 {
			t.Error("[session.before_remove] wasn't asked before the removal either")
		}
	})
}

// Whatever folder Claude Code's entry for the second session names, or none, a
// damaged record and a missing one keep the instance.
func TestDamagedRecord_WhateverFolderTheListNames(t *testing.T) {
	for _, damaged := range []bool{true, false} {
		t.Run(fmt.Sprintf("damaged %v", damaged), func(t *testing.T) {
			eachTwoSessions(t, func(t *testing.T, _ string, s twoSessions) {
				mapNamedSession(t, s.root, besideID, s.inst, "beside")
				launchedFor(t, s.root, besideID)
				want := besideID + ".json is damaged"
				if damaged {
					writeTestFile(t, s.record(), `{"session_id":`)
				} else {
					want = "session " + besideID
					if err := os.Remove(s.record()); err != nil {
						t.Fatal(err)
					}
				}
				s.put(t, secondStopped)
				for _, cwd := range []string{"", "/", s.root, s.inst} {
					s.second(nil, removalpass.ClaudeSessionRow{ID: besideID[:8], SessionID: besideID, Cwd: cwd})
					s.stays(t, want)
				}
			})
		})
	}
}

// Where the instance's authority record names its dispatch, only the session of that
// dispatch was started for it: another launch record can have the name of an
// instance that is gone.
func TestUnrecordedSession_OfTheInstancesOwnDispatch(t *testing.T) {
	s := newMarkedPass(t, 0, true)
	mapNamedSession(t, s.root, besideID, s.inst, "beside")
	launchedFor(t, s.root, besideID)
	if err := os.Remove(filepath.Join(workspace.SessionsDir(s.root), besideID+".json")); err != nil {
		t.Fatal(err)
	}
	entries, err := workspace.ListLaunchRecords(s.root)
	if err != nil {
		t.Fatal(err)
	}
	own := ""
	for _, e := range entries {
		if e.Record.SessionID == besideID {
			own = e.Record.DispatchID
		}
	}
	for dispatch, kept := range map[string]bool{own: true, resumeTestDispatchID: false} {
		rec, err := authority.ParseRecord([]byte(strings.Replace(noticeRecordDoc, resumeTestDispatchID, dispatch, 1)))
		if err != nil {
			t.Fatal(err)
		}
		if err := workspace.WriteAuthorityRecord(s.inst, rec); err != nil {
			t.Fatal(err)
		}
		why := removalpass.UnrecordedSessionWhy(s.root, s.inst, func() ([]removalpass.ClaudeSessionRow, error) {
			return []removalpass.ClaudeSessionRow{{ID: besideID[:8], SessionID: besideID}}, nil
		})
		if strings.Contains(why, besideID) != kept {
			t.Errorf("with the authority record of dispatch %s: %q, want it kept: %v", dispatch, why, kept)
		}
	}
}

// A workspace destroy removes nothing while a session without a record may use one
// of the instances.
func TestUnrecordedSession_StopsAWorkspaceDestroy(t *testing.T) {
	vetHome(t, ownerSID[:8])
	root := destroyTestSetup(t, []string{"alpha", "beta"})
	mapNamedSession(t, root, ownerSID, filepath.Join(root, "alpha"), "one")
	mapNamedSession(t, root, otherMappedID, filepath.Join(root, "beta"), "two")
	mapNamedSession(t, root, besideID, filepath.Join(root, "alpha"), "beside")
	launchedFor(t, root, besideID)
	if err := os.Remove(filepath.Join(workspace.SessionsDir(root), besideID+".json")); err != nil {
		t.Fatal(err)
	}
	installListingFake(t, &listingFake{rows: []removalpass.ClaudeSessionRow{{ID: besideID[:8], SessionID: besideID}}})
	chdirTo(t, root)
	stderr := quietDestroyCmd()
	setDestroyFlags(t, false, true, "testws")
	err := runDestroy(destroyCmd, nil)
	if err == nil || removalpass.RefusalAnswerOf(err) != clidoc.AnswerCouldNotCheck {
		t.Errorf("destroy --workspace: %v (answer %q), want could-not-check", err, removalpass.RefusalAnswerOf(err))
	}
	assertInstancesExist(t, root, "alpha", "beta")
	if said := fmt.Sprint(stderr, err); !strings.Contains(said, "session "+besideID+" was started for this instance") {
		t.Errorf("the refusal doesn't name the session:\n%s", said)
	}
}

// A forced reset beside a readable record knows one session to end and not the
// other, so it ends none.
func TestDamagedRecord_ForcedResetBesideAReadableOne(t *testing.T) {
	f := newResetStop(t)
	mapNamedSession(t, f.root, otherMappedID, filepath.Join(f.root, "free"), "two")
	mapNamedSession(t, f.root, besideID, filepath.Join(f.root, "held"), "beside")
	launchedFor(t, f.root, besideID)
	writeTestFile(t, filepath.Join(workspace.SessionsDir(f.root), besideID+".json"), `{"session_id":`)
	f.assertForcedKeeps(t, besideID+".json is damaged")
	if len(f.log) != 0 {
		t.Errorf("the refused reset ran %q", f.log)
	}
}
