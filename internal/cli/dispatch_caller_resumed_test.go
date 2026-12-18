package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// resumedSessionID is the id a resumed session runs under, while its job
// record keeps callerSessionID, the id it was dispatched under.
const resumedSessionID = "a3a3a3a3-3333-4333-8333-a3a3a3a3a3a3"

// resumedRecordDir writes a job record under the agent's record root the way
// Claude Code keeps one for a resumed job: sessionID as the record's own id
// and resumeID as the id it now runs under. It returns the directory.
func resumedRecordDir(t *testing.T, sessionID, resumeID, cwd string) string {
	t.Helper()
	dir := callerRecordDir(t, sessionID, cwd)
	r := claudeLaunchSpec().Records
	if len(r.ResumeIDPath) == 0 {
		t.Fatal("the Claude Code launch spec declares no resume id path")
	}
	doc := map[string]any{}
	setAtPath(doc, r.IDPath, sessionID)
	setAtPath(doc, r.CwdPath, cwd)
	setAtPath(doc, r.ResumeIDPath, resumeID)
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, r.FileName), b, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// grantedParentRecord is parentRecord holding merge-pr and close-issue, as
// a session dispatched with --grant merge-pr,close-issue has.
func grantedParentRecord(t *testing.T) string {
	t.Helper()
	rec, err := authority.Resolve(authority.Policy{}, authority.Request{})
	if err != nil {
		t.Fatal(err)
	}
	rec.DispatchID = parentDispatchID
	rec.Grant = []authority.GrantEntry{
		{Authority: authority.MergePR, Sources: []authority.Source{authority.SourceDispatch}},
		{Authority: authority.CloseIssue, Sources: []authority.Source{authority.SourceDispatch}},
	}
	b, err := rec.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestReadCallerRecord_ResumeID: the caller's record yields both its own id
// and the id it was resumed under.
func TestReadCallerRecord_ResumeID(t *testing.T) {
	dir := resumedRecordDir(t, callerSessionID, resumedSessionID, t.TempDir())
	id, resume := readCallerRecord(dir, claudeLaunchSpec().Records)
	if id != callerSessionID || resume != resumedSessionID {
		t.Errorf("readCallerRecord = %q, %q; want %q, %q", id, resume, callerSessionID, resumedSessionID)
	}
}

// TestCallerBinding_ResumedKeyedSessionKeepsItsGrant: a session dispatch
// started with a caller key, resumed under a new id, is still identified by
// its key and capped by its own dispatch, so the grant its dispatch holds
// passes to the child.
func TestCallerBinding_ResumedKeyedSessionKeepsItsGrant(t *testing.T) {
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, "")
	inst := installedInstance(t, root, "test-ws-caller", grantedParentRecord(t))
	keyedMapping(t, root, callerSessionID, inst, callerTestKey)
	agentSessionEnv(t, resumedRecordDir(t, callerSessionID, resumedSessionID, inst))
	t.Setenv("CLAUDE_CODE_SESSION_ID", resumedSessionID)
	t.Setenv("NIWA_CALLER_KEY", callerTestKey)
	dispatchGrants = []string{"merge-pr", "close-issue"}
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("a resumed keyed session was refused grants its dispatch holds: %v\n%s", err, stderr)
	}
	if rec := readRecord(t, f); rec.ParentSessionID != callerSessionID {
		t.Errorf("parent_session_id = %q, want the keyed session %q", rec.ParentSessionID, callerSessionID)
	}
}

// TestCallerBinding_ResumedPreChangeSessionNamesItsCause: a session
// dispatched before the binding and resumed since still holds none at the
// root, but the variable naming its resume id isn't taken for another
// session: the reason is the missing key, with the way out a restart.
func TestCallerBinding_ResumedPreChangeSessionNamesItsCause(t *testing.T) {
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, "")
	inst := installedInstance(t, root, "test-ws-caller", parentRecord(t))
	keyedMapping(t, root, callerSessionID, inst, "")
	agentSessionEnv(t, resumedRecordDir(t, callerSessionID, resumedSessionID, inst))
	t.Setenv("CLAUDE_CODE_SESSION_ID", resumedSessionID)
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	wantHeldToNone(t, f, "a resumed session dispatched before the binding existed")
	if strings.Contains(stderr, "can't tell which session is calling") {
		t.Errorf("the warning takes the resumed id for another session:\n%s", stderr)
	}
	if !strings.Contains(stderr, "dispatched before the binding existed") || !strings.Contains(stderr, "dispatching it again") {
		t.Errorf("the warning doesn't name the missing key and the restart:\n%s", stderr)
	}
	if strings.Contains(stderr, "from inside its instance") {
		t.Errorf("the warning still points at the instance route, which holds none too:\n%s", stderr)
	}
}

// TestCallerBinding_ResumeIDOfAnotherSessionRefused: a variable naming a
// session other than the record's own id and its resume id still disagrees
// with the record, even when that session has a mapping of its own.
func TestCallerBinding_ResumeIDOfAnotherSessionRefused(t *testing.T) {
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, "")
	other := twoDispatchedSessions(t, root)
	keyedMapping(t, root, callerSessionID, filepath.Join(root, "test-ws-caller"), "")
	agentSessionEnv(t, resumedRecordDir(t, callerSessionID, resumedSessionID, other))
	t.Setenv("CLAUDE_CODE_SESSION_ID", forgedTargetSessionID)
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	wantHeldToNone(t, f, "a variable naming another session beside a resumed record")
	if !strings.Contains(stderr, "can't tell which session is calling") {
		t.Errorf("the warning doesn't report the disagreement:\n%s", stderr)
	}
}

// TestCallerBinding_ResumeIDGrantsNothingWithoutAKey: a record whose resume
// id names the variable's session, even one the caller made agree, gives a
// keyless caller no grant at the root.
func TestCallerBinding_ResumeIDGrantsNothingWithoutAKey(t *testing.T) {
	resetParentFrom(t)
	root, _ := authorityWorkspace(t, r8aExample, "")
	inst := installedInstance(t, root, "test-ws-caller", grantedParentRecord(t))
	keyedMapping(t, root, callerSessionID, inst, "")
	agentSessionEnv(t, resumedRecordDir(t, callerSessionID, resumedSessionID, inst))
	t.Setenv("CLAUDE_CODE_SESSION_ID", resumedSessionID)
	dispatchGrants = []string{"merge-pr"}
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err == nil {
		t.Fatalf("a keyless resumed session got --grant merge-pr from the root\n%s", stderr)
	}
	if !strings.Contains(err.Error(), "dispatched before the binding existed") {
		t.Errorf("refusal = %v, want the pre-binding reason", err)
	}
}
