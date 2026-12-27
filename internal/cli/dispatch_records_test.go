package cli

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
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
	if strings.Contains(err.Error(), "counts as a person's") {
		w.t.Errorf("the error says what the dispatch counts as:\n%v", err)
	}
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

// damagedFile is what the error says to do when a single record's file can't be
// read.
const damagedFile = "Run the dispatch again in a minute; if the file still can't be read, a person has to repair it"

// unreadCases are the ways the records can't be read. Each sets one up and
// returns what the error has to say, the path first. damaged is the record that is
// damaged in the last one.
func unreadCases(damaged string) map[string]func(w *recordsWorld) []string {
	return map[string]func(w *recordsWorld) []string{
		"the folder is gone": func(w *recordsWorld) []string {
			w.before = func() { w.takeAway() }
			return []string{workspace.SessionsDir(w.root)}
		},
		"a refresh stopped part way": func(w *recordsWorld) []string {
			w.before = newHeldRefresh(w.t, w.root, false).begin
			return []string{workspace.SessionsDir(w.root)}
		},
		"the record is damaged": func(w *recordsWorld) []string {
			w.damage(damaged)
			return []string{w.record(damaged), damagedFile}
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
			w.wantEnded(setUp(w)...)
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
			w.wantEnded(setUp(w)...)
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
	if w.reads != 0 {
		t.Errorf("%d reads of the session records, want none", w.reads)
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

// onlyTheVariable is what the error says when nothing but the session variable
// marks the caller.
var onlyTheVariable = []string{"comes from CLAUDE_CODE_SESSION_ID", "A session can't change this for itself; a person whose terminal still has the variable from an earlier session can run the dispatch from a new terminal"}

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
			w.wantEnded(append(setUp(w), onlyTheVariable...)...)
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

// TestDispatch_OnlyTheSessionVariableNoTerminal: with no terminal the error says
// the same when no agent is above the caller, and without the variable the
// dispatch is a person's. Below an agent the error doesn't mention it.
func TestDispatch_OnlyTheSessionVariableNoTerminal(t *testing.T) {
	start := func(t *testing.T, above callerplace.AncestryVerdict, sessionID string) *recordsWorld {
		w := newRecordsWorld(t)
		callerRow{above: above}.become(t)
		t.Setenv("CLAUDE_CODE_SESSION_ID", sessionID)
		chdir(t, w.made)
		w.damage(storeSession)
		return w
	}
	t.Run("no agent above", func(t *testing.T) {
		w := start(t, noAgentAbove, callerSessionID)
		w.wantEnded(append(onlyTheVariable, w.record(storeSession), damagedFile)...)
	})
	t.Run("no agent above, without the variable", func(t *testing.T) {
		w := start(t, noAgentAbove, "")
		w.wantOneWarning(w.record(storeSession))
	})
	for name, above := range map[string]callerplace.AncestryVerdict{"an agent above": agentAbove, "ancestors that can't be read": unreadAbove} {
		t.Run(name, func(t *testing.T) {
			w := start(t, above, callerSessionID)
			_, _, err := runDispatchCmd(t, "do a thing")
			if err == nil {
				t.Fatal("the dispatch went on; want it ended")
			}
			requireAll(t, err.Error(), w.record(storeSession), damagedFile)
			if strings.Contains(err.Error(), onlyTheVariable[1]) {
				t.Errorf("the error says what to do about the session variable:\n%v", err)
			}
		})
	}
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

// upperSession is the session whose dispatch made the calling session's.
const upperSession = "b7b7b7b7-4444-4444-8444-b7b7b7b7b7b7"

// underAnother records, by a link of source, that upperSession dispatched the
// calling session. Its own dispatch holds close-issue, not merge-pr.
func (w *recordsWorld) underAnother(source string) {
	w.t.Helper()
	upper := installedInstance(w.t, w.root, "test-ws-upper", "")
	writeShowRecord(w.t, upper, showRecord(otherDispatchID, authority.Supervised, authority.LayerWorkspace, authority.CloseIssue))
	checkMapping(w.t, w.root, upperSession, upper, workspace.MappingOriginDispatch, otherDispatchID)
	writeEntry(w.t, w.root, otherDispatchID, "test-ws-upper", noLink, noLink)
	writeEntry(w.t, w.root, parentDispatchID, "test-ws-caller", lineage.Link{ID: upperSession, Source: source}, noLink)
}

// refused runs a dispatch asking for grant, which has to be refused before
// anything is created.
func (w *recordsWorld) refused(grant string) {
	w.t.Helper()
	dispatchGrants = []string{grant}
	_, _, err := runDispatchCmd(w.t, "do a thing")
	if err == nil || w.f.provisionCalled != 0 {
		w.t.Fatalf("err %v, provisioned %d; want %s refused", err, w.f.provisionCalled, grant)
	}
	requireAll(w.t, err.Error(), grant)
}

// TestDispatch_LooksUpTheSessionAboveInTheSameRead: the record of the session
// that dispatched the calling one comes from the dispatch's one read too, also
// when .niwa goes away right after it.
func TestDispatch_LooksUpTheSessionAboveInTheSameRead(t *testing.T) {
	for _, source := range []string{lineage.SourceHanded, lineage.SourceKeyed} {
		for name, away := range map[string]bool{"the folder is there": false, "the folder goes away after the read": true} {
			t.Run(source+"/"+name, func(t *testing.T) {
				w := newRecordsWorld(t)
				w.asSession()
				w.underAnother(source)
				if away {
					w.after = func() { w.beforeProvision(w.takeAway()) }
				}
				w.refused("merge-pr")
				if w.reads != 1 {
					t.Errorf("%d reads of the session records, want 1", w.reads)
				}
			})
		}
	}
}

// TestDispatch_SessionAbovesRecordDamaged: a damaged record of the session that
// dispatched the calling one doesn't end the dispatch, which goes by the
// calling session's own record.
func TestDispatch_SessionAbovesRecordDamaged(t *testing.T) {
	start := func(t *testing.T) *recordsWorld {
		w := newRecordsWorld(t)
		w.asSession()
		w.underAnother(lineage.SourceKeyed)
		w.damage(upperSession)
		return w
	}
	t.Run("what the record gives", func(t *testing.T) {
		w := start(t)
		dispatchGrants = []string{"merge-pr"}
		if rec, stderr := w.wantStarted(); len(rec.Grant) != 1 || strings.Contains(stderr, goesOn) {
			t.Errorf("grant %v, want merge-pr\n%s", rec.Grant, stderr)
		}
	})
	t.Run("what it doesn't", func(t *testing.T) { start(t).refused("close-issue") })
}

// TestDispatch_PersonInADispatchedInstance: a person's dispatch that starts
// from a dispatched instance looks up the session above it, and goes on with
// one warning when the records can't be read.
func TestDispatch_PersonInADispatchedInstance(t *testing.T) {
	for name, enter := range map[string]func(t *testing.T, w *recordsWorld){
		"in the instance": func(t *testing.T, w *recordsWorld) { chdir(t, w.own) },
		"at the root, naming the instance": func(_ *testing.T, w *recordsWorld) {
			dispatchParentFrom, dispatchParentFromSet = w.own, true
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newRecordsWorld(t)
			w.asPerson()
			w.underAnother(lineage.SourceKeyed)
			enter(t, w)
			w.before = func() { w.beforeProvision(w.takeAway()) }
			dispatchGrants = []string{"merge-pr"}
			w.wantOneWarning(workspace.SessionsDir(w.root))
		})
	}
}

// TestDispatch_TextGoesByTheSameRead: the text the new session starts with names
// its dispatcher and lists its grants by the dispatch's one read.
func TestDispatch_TextGoesByTheSameRead(t *testing.T) {
	const dispatcher = "coordinator-1a2b3c4d"
	start := func(t *testing.T) (*recordsWorld, func() string) {
		w := newRecordsWorld(t)
		m, err := workspace.ReadSessionMapping(w.root, callerSessionID)
		if err != nil {
			t.Fatal(err)
		}
		m.SessionName = dispatcher
		if err := workspace.WriteSessionMapping(w.root, m); err != nil {
			t.Fatal(err)
		}
		var reqs []launchRequest
		captureLaunchRequest(w.f, &reqs)
		dispatchGrants = []string{"merge-pr"}
		return w, func() string { return reqs[0].Prefix }
	}
	// lists checks that text lists exactly the grants of rec.
	lists := func(t *testing.T, text string, rec authority.Record) {
		t.Helper()
		if len(rec.Grant) != 1 || strings.Count(text, "\nAuthority: ") != 1 {
			t.Errorf("grant %v, and the text is:\n%s", rec.Grant, text)
		}
		requireAll(t, text, "\nAuthority: merge-pr ")
	}
	t.Run("a session, its record gone after the read", func(t *testing.T) {
		w, text := start(t)
		w.asSession()
		w.after = func() {
			if err := os.Remove(w.record(callerSessionID)); err != nil {
				t.Error(err)
			}
		}
		rec, _ := w.wantStarted()
		lists(t, text(), rec)
		requireAll(t, text(), `Parent: "`+dispatcher+`" (session "`+callerSessionID+`"`)
	})
	t.Run("a person, the records not read", func(t *testing.T) {
		w, text := start(t)
		w.asPerson()
		w.underAnother(lineage.SourceKeyed)
		chdir(t, w.own)
		w.before = func() { w.beforeProvision(w.takeAway()) }
		rec, stderr := w.wantStarted()
		lists(t, text(), rec)
		if strings.Contains(text(), dispatcher) || strings.Count(stderr, goesOn) != 1 {
			t.Errorf("want no dispatcher's name and one warning; the text is:\n%s\nprinted:\n%s", text(), stderr)
		}
	})
}

// keyless makes the caller the dispatched session without its caller key,
// which Claude Code's own record still names.
func (w *recordsWorld) keyless() {
	w.asSession()
	w.t.Setenv("NIWA_CALLER_KEY", "")
}

// unnamed makes the caller an agent session whose key no record matches.
func (w *recordsWorld) unnamed() {
	w.asSession()
	w.t.Setenv("NIWA_CALLER_KEY", otherTestKey)
}

// TestDispatch_SessionNotFoundWithADamagedRecord: a session's dispatch ends
// when its own record is damaged, and when no record matches its key and one
// is damaged. Asking for the pass-on right gives the same error.
func TestDispatch_SessionNotFoundWithADamagedRecord(t *testing.T) {
	for name, tc := range map[string]struct {
		become  func(w *recordsWorld)
		damaged string
	}{
		"no caller key":                 {(*recordsWorld).keyless, callerSessionID},
		"a caller key matching nothing": {(*recordsWorld).unnamed, storeSession},
	} {
		for ask, passOn := range map[string][]string{"": nil, ", asking for the pass-on right": {"merge-pr"}} {
			t.Run(name+ask, func(t *testing.T) {
				w := newRecordsWorld(t)
				tc.become(w)
				w.damage(tc.damaged)
				dispatchPassOn = passOn
				w.wantEnded(w.record(tc.damaged), damagedFile)
			})
		}
	}
}

// TestDispatch_PassOnRightAskedByASession: a session the records name is told
// that only a person gives the right, and one that no record names, with every
// record readable, that niwa can't match it.
func TestDispatch_PassOnRightAskedByASession(t *testing.T) {
	for name, tc := range map[string]struct {
		become func(w *recordsWorld)
		want   string
	}{
		"named":     {(*recordsWorld).asSession, clidoc.ReasonPersonOnly},
		"not named": {(*recordsWorld).unnamed, clidoc.ReasonCallerUnplaced},
	} {
		t.Run(name, func(t *testing.T) {
			w := newRecordsWorld(t)
			tc.become(w)
			if tc.want == clidoc.ReasonPersonOnly {
				w.damage(storeSession)
			}
			dispatchPassOn = []string{"merge-pr"}
			w.wantEnded(tc.want)
		})
	}
}

// TestDispatchedTrace_AnotherWorkspacesFolderAway: a missing .niwa is an error
// for the workspace whose instance the session runs in, and no records for any
// other registered one.
func TestDispatchedTrace_AnotherWorkspacesFolderAway(t *testing.T) {
	setUp := func(t *testing.T) (w, other *recordsWorld, records *dispatchRecords) {
		w = newRecordsWorld(t)
		other = &recordsWorld{t: t, root: setupDispatchWorkspace(t)}
		return w, other, &dispatchRecords{root: w.root, warn: io.Discard}
	}
	for name, tc := range map[string]struct {
		away bool
		want string
	}{
		"its instance, the folder there": {false, ""},
		"its instance, the folder away":  {true, "it runs in an instance niwa dispatch made"},
	} {
		t.Run(name, func(t *testing.T) {
			w, other, records := setUp(t)
			inst := installedInstance(t, other.root, "test-ws-made", "")
			prev := listInstanceRootMappings
			t.Cleanup(func() { listInstanceRootMappings = prev })
			listInstanceRootMappings = func(root string) ([]workspace.SessionMapping, error) {
				if tc.away {
					defer other.takeAway()()
				}
				return prev(root)
			}
			if got := dispatchedTrace(records, []string{w.root}, claudeRecord{SessionID: chatSession, Cwd: inst}); got != tc.want {
				t.Errorf("trace %q, want %q", got, tc.want)
			}
		})
	}
	t.Run("only registered, the folder away", func(t *testing.T) {
		w, other, records := setUp(t)
		other.takeAway()
		if got := dispatchedTrace(records, []string{w.root, other.root}, claudeRecord{SessionID: chatSession, Cwd: w.root}); got != "" {
			t.Errorf("trace %q, want none", got)
		}
	})
}

// TestDispatchRecords_Lookup: only a session without a record file reads as
// having none. A damaged file and a missing folder are other errors.
func TestDispatchRecords_Lookup(t *testing.T) {
	w := newRecordsWorld(t)
	w.damage(storeSession)
	records := &dispatchRecords{root: w.root, warn: io.Discard}
	if m, err := records.lookup(callerSessionID); err != nil || m.SessionID != callerSessionID {
		t.Errorf("a readable record: session %q, err %v", m.SessionID, err)
	}
	if _, err := records.lookup(upperSession); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("no record: err %v, want fs.ErrNotExist", err)
	}
	if _, err := records.lookup(storeSession); err == nil || errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), w.record(storeSession)) {
		t.Errorf("a damaged record: err %v, want another error naming the file", err)
	}
	if w.reads != 1 {
		t.Errorf("%d reads of the session records, want 1", w.reads)
	}

	w.takeAway()
	records = &dispatchRecords{root: w.root, warn: io.Discard}
	if _, err := records.lookup(callerSessionID); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("no folder: err %v, want an error other than fs.ErrNotExist", err)
	}
}
