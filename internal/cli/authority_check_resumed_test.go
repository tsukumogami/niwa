package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// checkAnswer is the part of a check document the resumed-session tests
// read.
type checkAnswer struct {
	State      string `json:"state"`
	Reason     string `json:"reason"`
	Binding    string `json:"binding"`
	DispatchID string `json:"dispatch_id"`
	Session    struct {
		SessionID string `json:"session_id"`
	} `json:"session"`
	Grant []struct {
		Authority string `json:"authority"`
	} `json:"grant"`
}

// checkResumed runs check for sessionID in inst and decodes the answer.
func checkResumed(t *testing.T, inst, sessionID string) checkAnswer {
	t.Helper()
	r := runAuthorityCmd(t, inst, "check", "--json", "--session", sessionID, "-C", inst).mustSucceed(t)
	var a checkAnswer
	if err := json.Unmarshal([]byte(r.stdout), &a); err != nil {
		t.Fatalf("decoding %s: %v", r.stdout, err)
	}
	return a
}

// wantNoMapping checks a's state is not-dispatched for no mapping.
func wantNoMapping(t *testing.T, a checkAnswer, what string) {
	t.Helper()
	if a.State != string(authority.StateNotDispatched) || a.Reason != authority.ReasonNoMapping || len(a.Grant) != 0 {
		t.Errorf("%s: state %q, reason %q, grant %v; want not-dispatched, no-mapping, no grant", what, a.State, a.Reason, a.Grant)
	}
}

// TestCheckBindsAResumedSession: a dispatched session the agent resumed
// under a new id is bound through its record, holding its dispatch's grant.
func TestCheckBindsAResumedSession(t *testing.T) {
	_, inst := boundWorkspace(t)
	resumedRecordDir(t, showSessionA, resumedSessionID, inst)
	a := checkResumed(t, inst, resumedSessionID)
	if a.State != string(authority.StateBound) || a.Binding != string(authority.BindingResumed) || a.DispatchID != showDispatchA {
		t.Fatalf("state %q, binding %q, dispatch %q; want bound, resumed, %s", a.State, a.Binding, a.DispatchID, showDispatchA)
	}
	if a.Session.SessionID != resumedSessionID {
		t.Errorf("session_id = %q, want the id asked about, %q", a.Session.SessionID, resumedSessionID)
	}
	if len(a.Grant) != 1 || a.Grant[0].Authority != string(authority.MergePR) {
		t.Errorf("grant = %v, want the dispatch's merge-pr", a.Grant)
	}
	// The dispatched id still binds through its own mapping.
	if a := checkResumed(t, inst, showSessionA); a.Binding != string(authority.BindingMapping) {
		t.Errorf("the dispatched id's binding = %q, want mapping", a.Binding)
	}
}

// TestCheckDoesNotBindABareResumedID: an id no record names as a resume id
// binds nothing, even with a dispatched session in the instance.
func TestCheckDoesNotBindABareResumedID(t *testing.T) {
	_, inst := boundWorkspace(t)
	// A record for the dispatched session that names no resume id, as a job
	// that was never resumed has.
	callerRecordDir(t, showSessionA, inst)
	wantNoMapping(t, checkResumed(t, inst, resumedSessionID), "a bare id")
}

// TestCheckResumedRecordGuards: a record naming the id as its resume id
// binds nothing unless every part of the tie holds.
func TestCheckResumedRecordGuards(t *testing.T) {
	t.Run("the original id has no mapping", func(t *testing.T) {
		_, inst := boundWorkspace(t)
		resumedRecordDir(t, showSessionB, resumedSessionID, inst)
		wantNoMapping(t, checkResumed(t, inst, resumedSessionID), "a record naming an unmapped session")
	})
	t.Run("the original id's mapping isn't dispatch-written", func(t *testing.T) {
		w, inst := boundWorkspace(t)
		checkMapping(t, w.root, showSessionB, inst, "", "")
		resumedRecordDir(t, showSessionB, resumedSessionID, inst)
		wantNoMapping(t, checkResumed(t, inst, resumedSessionID), "a record naming a hook-mapped session")
	})
	t.Run("the original id's mapping names another instance", func(t *testing.T) {
		w, inst := boundWorkspace(t)
		other := w.instance(t, "ws-2")
		checkMapping(t, w.root, showSessionB, other, "dispatch", showDispatchA)
		resumedRecordDir(t, showSessionB, resumedSessionID, inst)
		wantNoMapping(t, checkResumed(t, inst, resumedSessionID), "a record naming a session mapped elsewhere")
	})
	t.Run("the record's working directory is outside the instance", func(t *testing.T) {
		w, inst := boundWorkspace(t)
		resumedRecordDir(t, showSessionA, resumedSessionID, w.root)
		wantNoMapping(t, checkResumed(t, inst, resumedSessionID), "a record started outside the instance")
	})
	t.Run("two records name the resume id", func(t *testing.T) {
		_, inst := boundWorkspace(t)
		resumedRecordDir(t, showSessionA, resumedSessionID, inst)
		resumedRecordDir(t, showSessionA, resumedSessionID, inst)
		wantNoMapping(t, checkResumed(t, inst, resumedSessionID), "two records naming the resume id")
	})
	t.Run("the record names its own id as the resume id", func(t *testing.T) {
		_, inst := boundWorkspace(t)
		resumedRecordDir(t, resumedSessionID, resumedSessionID, inst)
		wantNoMapping(t, checkResumed(t, inst, resumedSessionID), "a record resumed under its own id")
	})
	t.Run("the record belongs to another user", func(t *testing.T) {
		_, inst := boundWorkspace(t)
		resumedRecordDir(t, showSessionA, resumedSessionID, inst)
		prev := removalpass.CallerRecordOwnerUID
		removalpass.CallerRecordOwnerUID = func() int { return os.Getuid() + 1 }
		t.Cleanup(func() { removalpass.CallerRecordOwnerUID = prev })
		wantNoMapping(t, checkResumed(t, inst, resumedSessionID), "a record another user owns")
	})
	t.Run("the record is a symlink", func(t *testing.T) {
		_, inst := boundWorkspace(t)
		real := resumedRecordDir(t, showSessionA, resumedSessionID, t.TempDir())
		target := filepath.Join(t.TempDir(), "state.json")
		file := filepath.Join(real, claudeLaunchSpec().Records.FileName)
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		// Rewrite the record with the instance as its directory, outside the
		// record root, and leave only a symlink to it inside.
		var doc map[string]any
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		setAtPath(doc, claudeLaunchSpec().Records.CwdPath, inst)
		if b, err = json.Marshal(doc); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, b, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, file); err != nil {
			t.Fatal(err)
		}
		wantNoMapping(t, checkResumed(t, inst, resumedSessionID), "a symlinked record")
	})
	t.Run("the record directory is a symlink", func(t *testing.T) {
		_, inst := boundWorkspace(t)
		elsewhere := t.TempDir()
		writeCallerRecord(t, elsewhere, showSessionA, inst)
		doc := map[string]any{}
		r := claudeLaunchSpec().Records
		setAtPath(doc, r.IDPath, showSessionA)
		setAtPath(doc, r.CwdPath, inst)
		setAtPath(doc, r.ResumeIDPath, resumedSessionID)
		b, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(elsewhere, r.FileName), b, 0o600); err != nil {
			t.Fatal(err)
		}
		root := testCallerRecordsRoot(t)
		if err := os.MkdirAll(root, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(elsewhere, filepath.Join(root, "job-link")); err != nil {
			t.Fatal(err)
		}
		wantNoMapping(t, checkResumed(t, inst, resumedSessionID), "a symlinked record directory")
	})
}
