package cli

import (
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// These tests have a dispatch's one read of the session records fail, or take
// the workspace's .niwa away right after it.

const goesOn = "the dispatch goes on without it"

// recordsWorld is a workspace with one dispatched session, which holds
// merge-pr and which callerTestKey identifies, and an instance no dispatch
// made. before and after run right before and after a read of the records.
type recordsWorld struct {
	t             *testing.T
	root          string
	f             *dispatchFakes
	own, made     string // the session's instance, and the other one
	reads         int
	before, after func()
}

func newRecordsWorld(t *testing.T) *recordsWorld {
	t.Helper()
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, "")
	w := &recordsWorld{t: t, root: root, f: f, before: func() {}, after: func() {}}
	w.own = installedInstance(t, root, "test-ws-caller", "")
	writeShowRecord(t, w.own, showRecord(parentDispatchID, authority.Supervised, authority.LayerWorkspace, authority.MergePR))
	keyedMapping(t, root, callerSessionID, w.own, callerTestKey)
	w.made = installedInstance(t, root, "test-ws-made", "")
	w.watchReads()
	return w
}

// watchReads counts the reads of the records and runs before and after around
// each.
func (w *recordsWorld) watchReads() {
	prev := readDispatchRecords
	readDispatchRecords = func(root string) ([]workspace.StoredSession, error) {
		w.reads++
		w.before()
		defer w.after()
		return prev(root)
	}
	w.t.Cleanup(func() { readDispatchRecords = prev })
}

func (w *recordsWorld) asSession() {
	w.t.Helper()
	agentSessionEnv(w.t, callerRecordDir(w.t, callerSessionID, w.own))
	w.t.Setenv("CLAUDE_CODE_SESSION_ID", callerSessionID)
	w.t.Setenv("NIWA_CALLER_KEY", callerTestKey)
}

func (w *recordsWorld) asPerson() {
	w.t.Helper()
	callerRow{above: noAgentAbove, terminal: true}.become(w.t)
}

// record is the path of a session's record.
func (w *recordsWorld) record(sessionID string) string {
	return filepath.Join(workspace.SessionsDir(w.root), sessionID+".json")
}

func (w *recordsWorld) damage(sessionID string) {
	w.t.Helper()
	if err := os.WriteFile(w.record(sessionID), []byte("{"), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

// takeAway moves the workspace's .niwa out of the workspace and returns the
// function that puts it back.
func (w *recordsWorld) takeAway() (putBack func()) {
	dir, away := filepath.Join(w.root, config.ConfigDir), filepath.Join(w.t.TempDir(), "away")
	if err := os.Rename(dir, away); err != nil {
		w.t.Error(err)
	}
	return func() {
		if err := os.Rename(away, dir); err != nil {
			w.t.Error(err)
		}
	}
}

// beforeProvision runs do when the dispatch begins to make the instance.
func (w *recordsWorld) beforeProvision(do func()) {
	provision := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, root, a, b, c string, n int) (provisionResult, error) {
		do()
		return provision(ctx, root, a, b, c, n)
	}
}

// files is every path in the workspace outside its .niwa and what a refresh
// of it leaves beside it.
func (w *recordsWorld) files() []string {
	w.t.Helper()
	var files []string
	err := filepath.WalkDir(w.root, func(path string, d fs.DirEntry, err error) error {
		name, _ := filepath.Rel(w.root, path)
		if name == config.ConfigDir || strings.HasPrefix(name, config.ConfigDir+".") {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		files = append(files, name)
		return err
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return files
}

// wantEnded runs a dispatch that has to end with an error holding each of
// wants, and to leave no instance, session record or launch record.
func (w *recordsWorld) wantEnded(wants ...string) {
	w.t.Helper()
	before := w.files()
	_, stderr, err := runDispatchCmd(w.t, "do a thing")
	if err == nil {
		w.t.Fatalf("the dispatch went on; want it ended\n%s", stderr)
	}
	requireAll(w.t, err.Error(), append(wants, "nothing was created or launched")...)
	if w.f.provisionCalled != 0 || w.f.launchCalled != 0 {
		w.t.Errorf("provisioned %d, launched %d; want neither", w.f.provisionCalled, w.f.launchCalled)
	}
	if after := w.files(); !slices.Equal(before, after) {
		w.t.Errorf("the dispatch left files: %v, was %v", after, before)
	}
	if fileExists(w.record(dispatchTestSessionID)) {
		w.t.Error("the dispatch left a session record")
	}
	if w.reads != 1 {
		w.t.Errorf("%d reads of the session records, want 1", w.reads)
	}
}

// wantStarted runs a dispatch that has to start its session, and returns its
// record and what it printed.
func (w *recordsWorld) wantStarted() (authority.Record, string) {
	w.t.Helper()
	_, stderr, err := runDispatchCmd(w.t, "do a thing")
	if err != nil {
		w.t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	if w.f.launchCalled != 1 {
		w.t.Errorf("launched %d, want 1", w.f.launchCalled)
	}
	if w.reads > 1 {
		w.t.Errorf("%d reads of the session records, want at most 1", w.reads)
	}
	return readRecord(w.t, w.f), stderr
}

// unreadCases are the ways the records can't be read. Each sets one up and
// returns the path the message has to name. damaged is the record that is
// damaged in the last one.
func unreadCases(damaged string) map[string]func(w *recordsWorld) string {
	return map[string]func(w *recordsWorld) string{
		"the folder is gone": func(w *recordsWorld) string {
			w.before = func() { w.takeAway() }
			return workspace.SessionsDir(w.root)
		},
		"a refresh stopped part way": func(w *recordsWorld) string {
			w.before = newHeldRefresh(w.t, w.root, false).begin
			return workspace.SessionsDir(w.root)
		},
		"the record is damaged": func(w *recordsWorld) string {
			w.damage(damaged)
			return w.record(damaged)
		},
	}
}

// TestDispatch_RecordUnreadAtTheRoot: a session's dispatch at the workspace
// root ends when its record can't be read.
func TestDispatch_RecordUnreadAtTheRoot(t *testing.T) {
	for name, setUp := range unreadCases(callerSessionID) {
		t.Run(name, func(t *testing.T) {
			w := newRecordsWorld(t)
			w.asSession()
			w.wantEnded(setUp(w))
		})
	}
}

// TestDispatch_RecordsUnreadInAnInstance: a session's dispatch in an instance
// with no record of its own looks for the instance in the session records, and
// ends when one that may name it can't be read.
func TestDispatch_RecordsUnreadInAnInstance(t *testing.T) {
	for name, setUp := range unreadCases(storeSession) {
		t.Run(name, func(t *testing.T) {
			w := newRecordsWorld(t)
			w.asSession()
			chdir(t, w.made)
			w.wantEnded(setUp(w))
		})
	}
}

// TestDispatch_PersonGoesOnWithoutTheRecords: a person's dispatch that looks
// for an instance in the session records goes on when they can't be read, with
// one warning that names the file.
func TestDispatch_PersonGoesOnWithoutTheRecords(t *testing.T) {
	for place, enter := range map[string]func(t *testing.T, w *recordsWorld){
		"in an instance": func(t *testing.T, w *recordsWorld) { chdir(t, w.made) },
		"at the root, naming an instance": func(_ *testing.T, w *recordsWorld) {
			dispatchParentFrom, dispatchParentFromSet = w.made, true
		},
	} {
		t.Run(place+"/the folder is away", func(t *testing.T) {
			w := newRecordsWorld(t)
			w.asPerson()
			enter(t, w)
			w.before = func() { w.beforeProvision(w.takeAway()) }
			w.wantOneWarning(workspace.SessionsDir(w.root))
		})
		t.Run(place+"/a record is damaged", func(t *testing.T) {
			w := newRecordsWorld(t)
			w.asPerson()
			enter(t, w)
			w.damage(storeSession)
			w.wantOneWarning(w.record(storeSession))
		})
	}
}

func (w *recordsWorld) wantOneWarning(path string) {
	w.t.Helper()
	_, stderr := w.wantStarted()
	if n := strings.Count(stderr, goesOn); n != 1 {
		w.t.Errorf("%d warnings, want 1:\n%s", n, stderr)
	}
	requireAll(w.t, stderr, path)
	if w.reads != 1 {
		w.t.Errorf("%d reads of the session records, want 1", w.reads)
	}
}

// TestDispatch_PersonAtTheRoot: a person's dispatch at the workspace root has
// no dispatcher, so it needs no session record, readable or not.
func TestDispatch_PersonAtTheRoot(t *testing.T) {
	w := newRecordsWorld(t)
	w.asPerson()
	w.damage(callerSessionID)
	if rec, stderr := w.wantStarted(); strings.Contains(stderr, goesOn) || rec.ParentSessionSource != lineage.SourceNone {
		t.Errorf("parent session source %q, printed:\n%s", rec.ParentSessionSource, stderr)
	}
}

// TestDispatch_NoSessionRecords: a dispatch from a plain terminal at the
// workspace root works with no session records at all.
func TestDispatch_NoSessionRecords(t *testing.T) {
	resetParentFrom(t)
	_, f := authorityWorkspace(t, r8aExample, "")
	callerRow{above: noAgentAbove, terminal: true}.become(t)
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil || strings.Contains(stderr, goesOn) {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	if rec := readRecord(t, f); rec.ParentSessionSource != lineage.SourceNone {
		t.Errorf("parent session source %q, want none", rec.ParentSessionSource)
	}
}

// TestDispatch_AnotherSessionsDamagedRecord: a damaged record of another
// session doesn't matter once the calling session's own is found.
func TestDispatch_AnotherSessionsDamagedRecord(t *testing.T) {
	for name, inOwn := range map[string]bool{"at the workspace root": false, "in the session's instance": true} {
		t.Run(name, func(t *testing.T) {
			w := newRecordsWorld(t)
			w.asSession()
			if inOwn {
				chdir(t, w.own)
			}
			w.damage(storeSession)
			dispatchGrants = []string{"merge-pr"}
			rec, stderr := w.wantStarted()
			if rec.ParentSessionID != callerSessionID || len(rec.Grant) != 1 || strings.Contains(stderr, goesOn) {
				t.Errorf("parent session %q, grant %v\n%s", rec.ParentSessionID, rec.Grant, stderr)
			}
		})
	}
}

// TestDispatch_OnlyTheSessionVariable: with only CLAUDE_CODE_SESSION_ID set at
// a terminal, the session it names is the dispatcher.
func TestDispatch_OnlyTheSessionVariable(t *testing.T) {
	start := func(t *testing.T, sessionID string) *recordsWorld {
		w := newRecordsWorld(t)
		w.asPerson()
		t.Setenv("CLAUDE_CODE_SESSION_ID", sessionID)
		return w
	}
	for name, setUp := range unreadCases(callerSessionID) {
		t.Run(name, func(t *testing.T) {
			w := start(t, callerSessionID)
			w.wantEnded(setUp(w), "comes from CLAUDE_CODE_SESSION_ID", "without that variable the dispatch counts as a person's")
		})
	}
	t.Run("another session's record is damaged", func(t *testing.T) {
		w := start(t, callerSessionID)
		w.damage(storeSession)
		dispatchGrants = []string{"close-issue"}
		if _, _, err := runDispatchCmd(t, "do a thing"); err == nil || w.f.provisionCalled != 0 {
			t.Fatalf("err %v, provisioned %d; want past the session's grant refused", err, w.f.provisionCalled)
		}
		w.reads, dispatchGrants = 0, []string{"merge-pr"}
		if rec, _ := w.wantStarted(); len(rec.Grant) != 1 {
			t.Errorf("grant %v, want merge-pr", rec.Grant)
		}
	})
	t.Run("no record of that name", func(t *testing.T) {
		w := start(t, forgedTargetSessionID)
		w.damage(storeSession)
		dispatchGrants = []string{"close-issue"}
		if rec, stderr := w.wantStarted(); len(rec.Grant) != 1 || strings.Contains(stderr, goesOn) {
			t.Errorf("grant %v, want close-issue\n%s", rec.Grant, stderr)
		}
	})
}

// TestDispatch_StartsWithWhatItsDispatchersRecordGives: the new session starts
// with what the dispatch's one read of the records gave, also when .niwa goes
// away right after it.
func TestDispatch_StartsWithWhatItsDispatchersRecordGives(t *testing.T) {
	for name, enter := range map[string]func(t *testing.T, w *recordsWorld){
		"at the workspace root":     func(*testing.T, *recordsWorld) {},
		"in the session's instance": func(t *testing.T, w *recordsWorld) { chdir(t, w.own) },
	} {
		for grant, given := range map[string]bool{"merge-pr": true, "close-issue": false} {
			t.Run(name+"/"+grant, func(t *testing.T) {
				w := newRecordsWorld(t)
				w.asSession()
				enter(t, w)
				w.after = func() { w.beforeProvision(w.takeAway()) }
				dispatchGrants = []string{grant}
				if !given {
					_, _, err := runDispatchCmd(t, "do a thing")
					if err == nil || w.f.provisionCalled != 0 {
						t.Fatalf("err %v, provisioned %d; want a grant the dispatcher's record doesn't give refused", err, w.f.provisionCalled)
					}
					requireAll(t, err.Error(), grant)
					return
				}
				rec, _ := w.wantStarted()
				if len(rec.Grant) != 1 || rec.ParentSessionID != callerSessionID {
					t.Errorf("grant %v, parent session %q", rec.Grant, rec.ParentSessionID)
				}
				if w.reads != 1 {
					t.Errorf("%d reads of the session records, want 1", w.reads)
				}
			})
		}
	}
}

// TestDispatch_RefreshDuringTheRead: a refresh that ends while the dispatch
// reads the records is waited for.
func TestDispatch_RefreshDuringTheRead(t *testing.T) {
	w := newRecordsWorld(t)
	w.asSession()
	w.before = newHeldRefresh(t, w.root, true).begin
	dispatchGrants = []string{"merge-pr"}
	if rec, _ := w.wantStarted(); len(rec.Grant) != 1 || rec.ParentSessionID != callerSessionID {
		t.Errorf("grant %v, parent session %q", rec.Grant, rec.ParentSessionID)
	}
}

// TestDispatch_InstanceFoundWithTheFolderAway: a dispatch finds the instance it
// runs in from the workspace whose configuration it loaded, also while .niwa is
// away, and that instance's own record limits a person's dispatch too.
func TestDispatch_InstanceFoundWithTheFolderAway(t *testing.T) {
	for name, person := range map[string]bool{"a session": false, "a person": true} {
		for grant, given := range map[string]bool{"merge-pr": true, "close-issue": false} {
			t.Run(name+"/"+grant, func(t *testing.T) {
				w := newRecordsWorld(t)
				if person {
					w.asPerson()
				} else {
					w.asSession()
				}
				chdir(t, w.own)
				prev := dispatchCaller
				dispatchCaller = func(root string) callerplace.Found {
					found := prev(root)
					if person {
						w.beforeProvision(w.takeAway())
					} else {
						// The session's own record is needed too.
						w.after = func() { w.beforeProvision(w.takeAway()) }
					}
					return found
				}
				t.Cleanup(func() { dispatchCaller = prev })
				dispatchGrants = []string{grant}
				if !given {
					if _, _, err := runDispatchCmd(t, "do a thing"); err == nil || w.f.provisionCalled != 0 {
						t.Fatalf("err %v, provisioned %d; want a grant the instance's record doesn't give refused", err, w.f.provisionCalled)
					}
					return
				}
				rec, _ := w.wantStarted()
				if len(rec.Grant) != 1 || rec.ParentDispatchID != parentDispatchID || rec.ParentDispatchSource != authority.ParentSourceCwd {
					t.Errorf("grant %v, parent dispatch %q by %q", rec.Grant, rec.ParentDispatchID, rec.ParentDispatchSource)
				}
			})
		}
	}
}

// TestDispatch_CodexChatAtTheRoot: a Codex chat's dispatch at the workspace
// root reads the records to look for the chat, and ends when the folder can't
// be read.
func TestDispatch_CodexChatAtTheRoot(t *testing.T) {
	for name, away := range map[string]bool{"the folder is away": true, "the folder is there": false} {
		t.Run(name, func(t *testing.T) {
			chat := newChatWorld(t)
			chat.codex(chat.root)
			w := &recordsWorld{t: t, root: chat.root, f: chat.fakes, before: func() {}, after: func() {}}
			w.watchReads()
			if away {
				w.before = func() { w.takeAway() }
				w.wantEnded(workspace.SessionsDir(w.root))
				return
			}
			if w.wantStarted(); w.reads != 1 {
				t.Errorf("%d reads of the session records, want 1", w.reads)
			}
		})
	}
}

// TestDispatchedTrace_RecordsUnread: with this workspace's records unread, a
// chat may be one they name.
func TestDispatchedTrace_RecordsUnread(t *testing.T) {
	w := newRecordsWorld(t)
	w.before = func() { w.takeAway() }
	records := &dispatchRecords{root: w.root, warn: io.Discard}
	got := dispatchedTrace(records, []string{w.root}, claudeRecord{SessionID: chatSession, Cwd: w.root})
	requireAll(t, got, workspace.SessionsDir(w.root), "can't be read")
}
