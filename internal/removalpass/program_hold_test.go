package removalpass

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// ended is h with its hold ended.
func ended(h launchreg.HolderRecord) launchreg.HolderRecord {
	at := time.Now()
	h.ReleasedAt = &at
	return h
}

// unfinished is h as it is while its registration goes on, begun ago ago.
func unfinished(h launchreg.HolderRecord, ago time.Duration) launchreg.HolderRecord {
	h.PreparedAt, h.RegisteredAt = time.Now().Add(-ago), nil
	return h
}

// The two questions the commands ask: of one instance or session, and of the
// whole workspace.
func TestProgramHold(t *testing.T) {
	for name, tc := range map[string]struct {
		write func(t *testing.T, f *heldFixture)
		// instance, session and workspace are the answers asked by the instance
		// alone, by the session alone and of the workspace, "" for no hold.
		instance, session, workspace string
	}{
		"no record": {write: func(*testing.T, *heldFixture) {}},
		"a hold": {write: func(t *testing.T, f *heldFixture) { f.write(t, f.hold()) },
			instance: clidoc.AnswerHeld, session: clidoc.AnswerHeld, workspace: clidoc.AnswerHeld},
		"a hold elsewhere": {write: func(t *testing.T, f *heldFixture) {
			h := f.hold()
			h.Instance, h.DispatchID = f.addInstance(t, "ws+b-bbbbbbbb", otherDispatch), otherDispatch
			f.write(t, h)
		}, session: clidoc.AnswerHeld, workspace: clidoc.AnswerHeld},
		"a registration begun a moment ago": {write: func(t *testing.T, f *heldFixture) { f.write(t, unfinished(f.hold(), time.Minute)) },
			instance: clidoc.AnswerHeld, session: clidoc.AnswerHeld, workspace: clidoc.AnswerHeld},
		"a registration whose wait is over": {write: func(t *testing.T, f *heldFixture) {
			f.write(t, unfinished(f.hold(), DispatchBackstopTTL+time.Minute))
		}},
		"an ended hold": {write: func(t *testing.T, f *heldFixture) { f.write(t, ended(f.hold())) }},
		"an unread record": {write: func(t *testing.T, f *heldFixture) { f.writeText(t, heldSession, "{") },
			instance: clidoc.AnswerCouldNotCheck, session: clidoc.AnswerCouldNotCheck, workspace: clidoc.AnswerCouldNotCheck},
		"a file that names no session": {write: func(t *testing.T, f *heldFixture) { f.writeText(t, "notes", "x") },
			instance: clidoc.AnswerCouldNotCheck, workspace: clidoc.AnswerCouldNotCheck},
	} {
		t.Run(name, func(t *testing.T) {
			f := newHeldFixture(t)
			tc.write(t, f)
			now := time.Now()
			for _, q := range []struct {
				of, want string
				why      KeepWhy
			}{
				{"the instance", tc.instance, ProgramHold(f.root, f.instance, "", now)},
				{"the session", tc.session, ProgramHold(f.root, "", heldSession, now)},
				{"the workspace", tc.workspace, AnyProgramHold(f.root, now)},
			} {
				if q.why.Answer != q.want || (q.why.Reason == "") != (q.want == "") {
					t.Errorf("asked of %s: %+v, want answer %q", q.of, q.why, q.want)
				}
			}
			if why := ProgramHold(f.root, "", otherSession, now); why.Reason != "" {
				t.Errorf("another session is held: %+v", why)
			}
			if why := ProgramHold(f.root, "", "", now); why.Reason != "" {
				t.Errorf("nothing was asked about, and it is held: %+v", why)
			}
		})
	}
}

// An instance made anew at the path of a hold nobody ended is kept by it when it
// has no id of its own, until the hold is ended.
func TestHeldByProgram_NewInstanceAtTheOldPath(t *testing.T) {
	f := newHeldFixture(t)
	h := f.hold()
	f.write(t, h)
	must(t, os.RemoveAll(f.instance))
	must(t, workspace.MarkProvisioning(f.instance, time.Now(), false))
	must(t, workspace.RestoreLifecycle(f.instance, workspace.LifecycleReady))
	if why := HeldByProgram(f.root, f.instance, f.pastTheWait()); !strings.Contains(why.Reason, "holds session "+heldSession) {
		t.Errorf("the new instance is kept for %q", why.Reason)
	}
	f.write(t, ended(h))
	if why := HeldByProgram(f.root, f.instance, f.pastTheWait()); why.Reason != "" {
		t.Errorf("with the hold ended the instance is kept for %q", why.Reason)
	}
}

// Of a folder that isn't there only the session can say whether it is held.
func TestProgramHold_InstanceAway(t *testing.T) {
	f := newHeldFixture(t)
	f.write(t, f.hold())
	must(t, os.Rename(f.instance, filepath.Join(filepath.Dir(f.root), "away")))
	if why := ProgramHold(f.root, f.instance, heldSession, time.Now()); why.Answer != clidoc.AnswerHeld {
		t.Errorf("asked with its session: %+v", why)
	}
	if why := AnyProgramHold(f.root, time.Now()); why.Answer != clidoc.AnswerHeld {
		t.Errorf("asked of the workspace: %+v", why)
	}
}

// The record of a held session whose folder isn't there stays, for the folder
// may come back. One whose hold ended is settled as before.
func TestSettleStoredMapping_KeepsAHeldSessionsRecord(t *testing.T) {
	f := newHeldFixture(t)
	f.mapSession(t, f.instance, heldSession, heldDispatch)
	f.write(t, f.hold())
	must(t, os.Rename(f.instance, filepath.Join(filepath.Dir(f.root), "away")))

	settle := func() string {
		m, err := workspace.ReadSessionMapping(f.root, heldSession)
		must(t, err)
		var out bytes.Buffer
		must(t, SettleStoredMapping(f.root, filepath.Join(f.claude, "jobs"), m, NewOnReapStep(f.root, &out), &out, &sessionlist.GraceWarning{Out: &out}))
		return out.String()
	}
	if out := settle(); !strings.HasPrefix(out, "niwa: kept the session record of ws+a-aaaaaaaa: ") || !strings.Contains(out, heldSession) {
		t.Errorf("it said %q", out)
	}
	if _, err := workspace.ReadSessionMapping(f.root, heldSession); err != nil {
		t.Fatalf("the held session's record: %v", err)
	}
	f.write(t, ended(f.hold()))
	out := settle()
	if _, err := workspace.ReadSessionMapping(f.root, heldSession); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the record after the hold ended: %v\n%s", err, out)
	}
}

// A folder can be missing because its disk isn't mounted. A hold ended
// meanwhile stays ended once it is back, and the pass that finds it then goes
// by its ordinary rules. A hold nobody ended still keeps it.
func TestHold_FolderAwayAndBack(t *testing.T) {
	for _, end := range []bool{true, false} {
		f := newHeldFixture(t)
		f.mapSession(t, f.instance, heldSession, heldDispatch)
		f.write(t, f.hold())
		away := filepath.Join(filepath.Dir(f.root), "away")
		must(t, os.Rename(f.instance, away))

		if end {
			prev := launchreg.ListProcesses
			t.Cleanup(func() { launchreg.ListProcesses = prev })
			launchreg.ListProcesses = func(context.Context, string) *removal.Listing { return &removal.Listing{} }
			must(t, launchreg.EndHold(t.Context(), launchreg.Ending{
				Root: f.root, Instance: f.instance, SessionID: heldSession, Program: "a.program", CopyID: "copy-1", ClaudeDir: f.claude,
			}))
		}
		must(t, os.Rename(away, f.instance))
		h, err := launchreg.ReadHolder(f.root, heldSession)
		must(t, err)
		if h.Holds() == end {
			t.Errorf("ended %v: the record holds: %v", end, h.Holds())
		}
		_, out := f.pass(t, PassActAll, f.pastTheWait())
		if f.there(t, f.instance) == end {
			t.Errorf("ended %v: the pass kept the instance: %v\n%s", end, end, out)
		}
	}
}

// A pass that chose a session's old instance settles nothing once the session is
// registered in another one: its record is the new instance's.
func TestSettle_LeavesASessionThatMoved(t *testing.T) {
	f := newHeldFixture(t)
	other := f.addInstance(t, "ws+b-bbbbbbbb", otherDispatch)
	f.mapSession(t, f.instance, heldSession, heldDispatch)
	chosen, err := workspace.ReadSessionMapping(f.root, heldSession)
	must(t, err)

	f.mapSession(t, other, heldSession, otherDispatch)
	var out bytes.Buffer
	NewOnReapStep(f.root, &out).Settle(chosen)
	if m, err := workspace.ReadSessionMapping(f.root, heldSession); err != nil || m.InstancePath != other {
		t.Errorf("the session's record is %+v, %v\n%s", m, err, &out)
	}

	f.mapSession(t, f.instance, heldSession, heldDispatch)
	NewOnReapStep(f.root, &out).Settle(chosen)
	if _, err := workspace.ReadSessionMapping(f.root, heldSession); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("one that didn't move stayed: %v\n%s", err, &out)
	}
}
