package removalpass

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/instancelock"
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

// An instance whose folder is gone is asked about by its dispatch id and by its
// path, and the records that can't be read by the sessions' own records.
func TestGoneInstanceHold(t *testing.T) {
	loop := func(t *testing.T) string {
		at := filepath.Join(t.TempDir(), "loop")
		must(t, os.Symlink(at, at))
		return at
	}
	for name, tc := range map[string]struct {
		write func(t *testing.T, f *heldFixture)
		want  string
	}{
		"no record":        {write: func(*testing.T, *heldFixture) {}},
		"its id and path":  {func(t *testing.T, f *heldFixture) { f.write(t, f.hold()) }, clidoc.AnswerHeld},
		"an ended hold":    {write: func(t *testing.T, f *heldFixture) { f.write(t, ended(f.hold())) }},
		"a registration":   {func(t *testing.T, f *heldFixture) { f.write(t, unfinished(f.hold(), time.Minute)) }, clidoc.AnswerHeld},
		"its wait is over": {write: func(t *testing.T, f *heldFixture) { f.write(t, unfinished(f.hold(), DispatchBackstopTTL+time.Minute)) }},
		"its id, elsewhere": {func(t *testing.T, f *heldFixture) {
			h := f.hold()
			h.Instance = filepath.Join(f.root, "elsewhere")
			f.write(t, h)
		}, clidoc.AnswerHeld},
		"its path, another id": {func(t *testing.T, f *heldFixture) {
			h := f.hold()
			h.DispatchID, h.Instance = otherDispatch, filepath.Join(f.root, strings.ToUpper(filepath.Base(f.instance)))
			f.write(t, h)
		}, clidoc.AnswerHeld},
		"its name in another folder": {write: func(t *testing.T, f *heldFixture) {
			h := f.hold()
			h.DispatchID, h.Instance = otherDispatch, filepath.Join(t.TempDir(), filepath.Base(f.instance))
			f.write(t, h)
		}},
		"its name in a folder that can't be looked at": {func(t *testing.T, f *heldFixture) {
			h := f.hold()
			h.DispatchID, h.Instance = otherDispatch, filepath.Join(loop(t), filepath.Base(f.instance))
			f.write(t, h)
		}, clidoc.AnswerCouldNotCheck},
		"unread":               {func(t *testing.T, f *heldFixture) { f.writeText(t, heldSession, "{") }, clidoc.AnswerCouldNotCheck},
		"unread, no session's": {func(t *testing.T, f *heldFixture) { f.writeText(t, "notes", "x") }, clidoc.AnswerCouldNotCheck},
		"unread, mapped to it": {func(t *testing.T, f *heldFixture) {
			f.mapSession(t, f.instance, heldSession, heldDispatch)
			f.writeText(t, heldSession, "{")
		}, clidoc.AnswerCouldNotCheck},
		"unread, mapped elsewhere": {write: func(t *testing.T, f *heldFixture) {
			f.mapSession(t, f.addInstance(t, "ws+b-bbbbbbbb", otherDispatch), heldSession, otherDispatch)
			f.writeText(t, heldSession, "{")
		}},
		"unread, and the instance is another session's": {write: func(t *testing.T, f *heldFixture) {
			f.mapSession(t, f.instance, otherSession, heldDispatch)
			f.writeText(t, heldSession, "{")
		}},
		"a folder that can't be used": {spoil, clidoc.AnswerCouldNotCheck},
	} {
		t.Run(name, func(t *testing.T) {
			f := newHeldFixture(t)
			tc.write(t, f)
			if why := GoneInstanceHold(f.root, f.instance, heldDispatch, time.Now()); why.Reason != "" {
				t.Errorf("the folder is there, and the answer is %+v", why)
			}
			must(t, os.RemoveAll(f.instance))
			why := GoneInstanceHold(f.root, f.instance, heldDispatch, time.Now())
			if why.Answer != tc.want || (why.Reason == "") != (tc.want == "") {
				t.Errorf("%+v, want answer %q", why, tc.want)
			}
		})
	}
}

// Holder records that couldn't be listed once keep the instance and the
// workspace, and the answer names their folder, though every later read works
// and finds no hold.
func TestHold_OneFailedListingKeeps(t *testing.T) {
	f := newHeldFixture(t)
	prev := listHolders
	t.Cleanup(func() { listHolders = prev })
	for of, ask := range map[string]func() KeepWhy{
		"the workspace": func() KeepWhy { return AnyProgramHold(f.root, time.Now()) },
		"the instance":  func() KeepWhy { return ProgramHold(f.root, f.instance, heldSession, time.Now()) },
	} {
		failed := false
		listHolders = func(root string) ([]launchreg.HolderRecord, []launchreg.UnreadHolder, error) {
			if !failed {
				failed = true
				return nil, nil, errors.New("too many open files")
			}
			return prev(root)
		}
		why := ask()
		if why.Answer != clidoc.AnswerCouldNotCheck || !strings.Contains(why.Reason, holdersOf(f)) {
			t.Errorf("asked of %s: %+v; want the folder of the holder records named", of, why)
		}
		if why := ask(); why.Reason != "" {
			t.Errorf("asked of %s with a read that works: %+v", of, why)
		}
	}
}

func holdersOf(f *heldFixture) string {
	return filepath.Join(workspace.LaunchDir(f.root), launchreg.HolderDirName)
}

// An answer names niwa hold end where a person can end the hold with it, and
// otherwise the path of what has to be repaired.
func TestHold_NamesAWayOutThatWorks(t *testing.T) {
	const command = "niwa hold end"
	for name, tc := range map[string]struct {
		set func(t *testing.T, f *heldFixture)
		// session asks by the session alone, as of an instance that isn't there.
		session bool
		ends    bool
		// path is what the answer names, under the folder of the holder records.
		path string
	}{
		"a record that can't be read": {ends: true, path: heldSession + ".json",
			set: func(t *testing.T, f *heldFixture) { f.writeText(t, heldSession, "{") }},
		"the same, by the session": {session: true, ends: true, path: heldSession + ".json",
			set: func(t *testing.T, f *heldFixture) { f.writeText(t, heldSession, "{") }},
		"a hold whose folder can't be looked at": {ends: true, path: heldSession + ".json",
			set: func(t *testing.T, f *heldFixture) {
				// Without an id of its own the instance goes by its folder.
				must(t, os.RemoveAll(f.instance))
				must(t, workspace.MarkProvisioning(f.instance, time.Now(), false))
				must(t, workspace.RestoreLifecycle(f.instance, workspace.LifecycleReady))
				h := f.hold()
				h.Instance = filepath.Join(f.root, "loop")
				must(t, os.Symlink(h.Instance, h.Instance))
				f.write(t, h)
			}},
		"a file that names no session": {path: "notes.json",
			set: func(t *testing.T, f *heldFixture) { f.writeText(t, "notes", "x") }},
		"a folder that is a link": {
			set: func(t *testing.T, f *heldFixture) { spoil(t, f) }},
		"the same, by the session's folder": {session: true,
			set: func(t *testing.T, f *heldFixture) { spoil(t, f) }},
		"a folder whose files can't be reached":            {set: closeOff},
		"by the session, one whose files can't be reached": {session: true, set: closeOff},
	} {
		if strings.HasSuffix(name, "can't be reached") && os.Geteuid() == 0 {
			continue // root reaches every file
		}
		t.Run(name, func(t *testing.T) {
			f := newHeldFixture(t)
			tc.set(t, f)
			why := ProgramHold(f.root, f.instance, "", time.Now())
			if tc.session {
				why = ProgramHold(f.root, "", heldSession, time.Now())
			}
			if why.Answer != clidoc.AnswerCouldNotCheck {
				t.Fatalf("the answer is %+v", why)
			}
			if got := strings.Contains(why.Reason, command); got != tc.ends {
				t.Errorf("it names %s: %v, want %v: %s", command, got, tc.ends, why.Reason)
			}
			if path := filepath.Join(holdersOf(f), tc.path); !strings.Contains(why.Reason, path) {
				t.Errorf("it doesn't name %s: %s", path, why.Reason)
			}
			if tc.session || name == "a hold whose folder can't be looked at" {
				return
			}
			if why := AnyProgramHold(f.root, time.Now()); why.Answer != clidoc.AnswerCouldNotCheck || strings.Contains(why.Reason, command) != tc.ends {
				t.Errorf("asked of the workspace: %+v", why)
			}
		})
	}
}

// closeOff leaves the holder records so that their names can be listed and none
// can be read.
func closeOff(t *testing.T, f *heldFixture) {
	t.Helper()
	// A hold of another instance, so only the folder keeps this one.
	h := f.hold()
	h.SessionID, h.DispatchID, h.Instance = otherSession, otherDispatch, filepath.Join(f.root, "elsewhere")
	f.mapSession(t, h.Instance, otherSession, otherDispatch)
	f.write(t, h)
	must(t, os.Chmod(holdersOf(f), 0o400))
	t.Cleanup(func() { must(t, os.Chmod(holdersOf(f), 0o700)) })
}

// spoil puts a link where the holder records are.
func spoil(t *testing.T, f *heldFixture) {
	t.Helper()
	must(t, workspace.PrepareStoreDirs(f.root, launchreg.HolderDirName))
	must(t, os.RemoveAll(holdersOf(f)))
	must(t, os.Symlink(t.TempDir(), holdersOf(f)))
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
		must(t, SettleStoredMapping(f.root, filepath.Join(f.claude, "jobs"), m, NewOnReapStep(f.root, &out), nil, &out, &sessionlist.GraceWarning{Out: &out}))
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

// The mode a held session was last seen in stays with the session's record, and
// goes with it once the hold ended. The gate hook's write doesn't wait for the
// instance's lock, and the removal doesn't wait for the hook's.
func TestHold_KeepsTheRunningMode(t *testing.T) {
	f := newHeldFixture(t)
	f.mapSession(t, f.instance, heldSession, heldDispatch)
	f.write(t, f.hold())

	release, err := instancelock.Take(f.instance, "register")
	must(t, err)
	err = workspace.RecordRunningMode(f.root, heldSession, "plan", time.Now())
	release()
	if err != nil {
		t.Fatalf("recording the mode while another command has the instance: %v", err)
	}
	must(t, os.Rename(f.instance, filepath.Join(filepath.Dir(f.root), "away")))

	settle := func() {
		m, err := workspace.ReadSessionMapping(f.root, heldSession)
		must(t, err)
		must(t, SettleStoredMapping(f.root, filepath.Join(f.claude, "jobs"), m, NewOnReapStep(f.root, io.Discard), nil, io.Discard, &sessionlist.GraceWarning{Out: io.Discard}))
	}
	settle()
	if rec, err := workspace.ReadRunningMode(f.root, heldSession); err != nil || rec.Mode != "plan" {
		t.Errorf("the held session's mode: %+v, %v", rec, err)
	}

	f.write(t, ended(f.hold()))
	writing, err := filelock.WaitFileLock(t.Context(), filepath.Join(workspace.RunningModeDir(f.root), ".lock"), "niwa gate hook", time.Second)
	must(t, err)
	defer writing()
	settle()
	if _, err := workspace.ReadRunningMode(f.root, heldSession); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the mode after the hold ended, with the hook's lock taken: %v", err)
	}
}

// A session a program registered has no launch record. The sweep leaves its old
// mode while the hold may stand, and takes it once the hold ended.
func TestHold_SweepKeepsTheRunningMode(t *testing.T) {
	for _, c := range []struct {
		name  string
		set   func(*testing.T, *heldFixture)
		stays bool
	}{
		{"a hold", func(t *testing.T, f *heldFixture) { f.write(t, f.hold()) }, true},
		{"a registration that goes on", func(t *testing.T, f *heldFixture) { f.write(t, unfinished(f.hold(), time.Minute)) }, true},
		{"its record can't be read", func(t *testing.T, f *heldFixture) { f.writeText(t, heldSession, "{") }, true},
		{"a record that names no session can't be read", func(t *testing.T, f *heldFixture) { f.writeText(t, "damaged", "{") }, true},
		{"the folder can't be listed", func(t *testing.T, f *heldFixture) {
			must(t, os.Symlink(t.TempDir(), filepath.Join(workspace.LaunchDir(f.root), launchreg.HolderDirName)))
		}, true},
		{"an ended hold", func(t *testing.T, f *heldFixture) { f.write(t, ended(f.hold())) }, false},
		{"a hold of another session", func(t *testing.T, f *heldFixture) {
			h := f.hold()
			h.SessionID = otherSession
			f.write(t, h)
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newHeldFixture(t)
			must(t, workspace.RecordRunningMode(f.root, heldSession, "plan", time.Now()))
			old := time.Now().Add(-2 * workspace.RunningModeKeep)
			must(t, os.Chtimes(filepath.Join(workspace.RunningModeDir(f.root), heldSession+".json"), old, old))
			c.set(t, f)
			SweepLaunchRecords(f.root, filepath.Dir(f.claude), io.Discard, time.Now())
			if _, err := workspace.ReadRunningMode(f.root, heldSession); (err == nil) != c.stays {
				t.Errorf("the mode after the sweep: %v, want it kept: %v", err, c.stays)
			}
		})
	}
}

// A launch record niwa can't read, or that names no valid session, may be the
// session's own, and so may a file under a name that is no dispatch's. The
// sweep leaves every old mode while there is one.
func TestSweep_KeepsRunningModesBesideAnUnreadableLaunchRecord(t *testing.T) {
	record := func(session string) string {
		return fmt.Sprintf(`{"schema": %q, "dispatch_id": %q, "session_id": %q}`, workspace.LaunchRecordSchema, heldDispatch, session)
	}
	for _, c := range []struct {
		name  string
		file  string
		text  string
		stays bool
	}{
		{"none", "", "", false},
		{"a damaged one", heldDispatch + ".json", "{", true},
		{"one that names no session", heldDispatch + ".json", record(""), true},
		{"one whose session id isn't valid", heldDispatch + ".json", record("../x"), true},
		{"one that names another session", heldDispatch + ".json", record("99999999-9999-4999-8999-999999999999"), false},
		{"a copy under another name", heldDispatch + ".json.bak", "{}", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newHeldFixture(t)
			must(t, workspace.RecordRunningMode(f.root, heldSession, "plan", time.Now()))
			old := time.Now().Add(-2 * workspace.RunningModeKeep)
			must(t, os.Chtimes(filepath.Join(workspace.RunningModeDir(f.root), heldSession+".json"), old, old))
			if c.file != "" {
				must(t, os.WriteFile(filepath.Join(workspace.LaunchDir(f.root), c.file), []byte(c.text), 0o600))
			}
			SweepLaunchRecords(f.root, filepath.Dir(f.claude), io.Discard, time.Now())
			if _, err := workspace.ReadRunningMode(f.root, heldSession); (err == nil) != c.stays {
				t.Errorf("the mode after the sweep: %v, want it kept: %v", err, c.stays)
			}
		})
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

// Once the hold of a launched session has ended, a pass takes its instance, and
// leaves it while work in it isn't saved.
func TestHold_ALaunchedSessionsInstance(t *testing.T) {
	for _, unsaved := range []bool{false, true} {
		f := newHeldFixture(t)
		must(t, os.Remove(workspace.AuthorityRecordPath(f.instance)))
		key, err := launchreg.NewCallerKey()
		must(t, err)
		must(t, launchreg.Register(t.Context(), launchreg.Registering{
			Root: f.root, Instance: f.instance, SessionID: heldSession, DispatchID: heldDispatch, CallerKey: key,
			Agent: "claude", Program: "a.program", CopyID: "copy-1",
		}))
		must(t, launchreg.Compose(t.Context(), launchreg.Composing{
			Root: f.root, Instance: f.instance, SessionID: heldSession, DispatchID: heldDispatch,
			Launch: workspace.LaunchRecord{Agent: "claude"},
		}))
		if unsaved {
			repo := filepath.Join(f.instance, "tools", "repo")
			must(t, os.MkdirAll(repo, 0o755))
			must(t, exec.Command("git", "-C", repo, "init", "-q").Run())
			must(t, os.WriteFile(filepath.Join(repo, "work.txt"), []byte("work"), 0o644))
		}
		if _, out := f.pass(t, PassActAll, f.pastTheWait()); !f.there(t, f.instance) {
			t.Fatalf("a pass took the instance during the hold:\n%s", out)
		}
		prev := launchreg.ListProcesses
		t.Cleanup(func() { launchreg.ListProcesses = prev })
		launchreg.ListProcesses = func(context.Context, string) *removal.Listing { return &removal.Listing{} }
		must(t, launchreg.EndHold(t.Context(), launchreg.Ending{
			Root: f.root, Instance: f.instance, SessionID: heldSession, Program: "a.program", CopyID: "copy-1", ClaudeDir: f.claude,
		}))
		if _, out := f.pass(t, PassActAll, f.pastTheWait()); f.there(t, f.instance) != unsaved {
			t.Errorf("after the hold, with unsaved work %v, the instance is there: %v\n%s", unsaved, !unsaved, out)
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
