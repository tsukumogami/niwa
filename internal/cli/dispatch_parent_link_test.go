package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Inside an instance, a caller key that identifies a session decides which
// session the parent link names, whatever the session id variable says.

const (
	otherParentDispatchID = "9c8b7a6d-5e4f-4a3b-8c2d-1e0f9a8b7c6d"
	callerSessionName     = "own_coordinator-1a2b3c4d"
	otherSessionName      = "other_coordinator-5e6f7a8b"
)

// namedKeyMapping writes the mapping a dispatch leaves for sessionID, with the
// session's own dispatch and the name it answers to.
func namedKeyMapping(t *testing.T, root, sessionID, inst, key, dispatchID, name string) {
	t.Helper()
	sum := sha256.Sum256([]byte(key))
	b, err := json.Marshal(map[string]any{
		"session_id": sessionID, "instance_path": inst, "origin": workspace.MappingOriginDispatch,
		"dispatch_id": dispatchID, "ephemeral": true, "session_name": name,
		"caller_key_sha256": hex.EncodeToString(sum[:]),
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, ".niwa", "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, sessionID+".json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// twoNamedSessions installs the caller's session and another one, each in
// its own instance with its own dispatch and name.
func twoNamedSessions(t *testing.T, root string) (own, other string) {
	t.Helper()
	own = installedInstance(t, root, "test-ws-caller", parentRecord(t))
	namedKeyMapping(t, root, callerSessionID, own, callerTestKey, parentDispatchID, callerSessionName)
	other = installedInstance(t, root, "test-ws-other", strings.ReplaceAll(parentRecord(t), parentDispatchID, otherParentDispatchID))
	namedKeyMapping(t, root, forgedTargetSessionID, other, otherTestKey, otherParentDispatchID, otherSessionName)
	return own, other
}

// wantCallerParent checks that the child's entry and record name the
// caller's session as want, and that its block names neither the other
// session's id nor its address.
func wantCallerParent(t *testing.T, root string, f *dispatchFakes, block string, want lineage.Link) {
	t.Helper()
	e := dispatchedEntry(t, root, f).Parsed.Entry
	if e.ParentSession != want {
		t.Errorf("parent session = %+v, want %+v", e.ParentSession, want)
	}
	if rec := readRecord(t, f); rec.ParentSessionID != want.ID || rec.ParentSessionSource != want.Source {
		t.Errorf("record parent session = %q (%q), want %q (%q)", rec.ParentSessionID, rec.ParentSessionSource, want.ID, want.Source)
	}
	if !strings.Contains(blockLine(block, "Parent: "), callerSessionID) {
		t.Errorf("the Parent line doesn't name the caller's session:\n%s", block)
	}
	for _, not := range []string{forgedTargetSessionID, otherSessionName} {
		if strings.Contains(block, not) {
			t.Errorf("the block names the other session (%s):\n%s", not, block)
		}
	}
}

// dispatchFrom runs one dispatch from dir as an agent session holding the
// caller's key, with sessionVar in the session id variable, and returns the
// child's block and what the dispatch printed on stderr.
func dispatchFrom(t *testing.T, f *dispatchFakes, dir, sessionVar string) (block, stderr string) {
	t.Helper()
	var reqs []launchRequest
	captureLaunchRequest(f, &reqs)
	agentSessionEnv(t, "")
	t.Setenv("CLAUDE_CODE_SESSION_ID", sessionVar)
	t.Setenv("NIWA_CALLER_KEY", callerTestKey)
	chdir(t, dir)
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	if len(reqs) != 1 {
		t.Fatalf("launches = %d, want 1", len(reqs))
	}
	return launchBlock(t, reqs[0]), stderr
}

// TestDispatchParentLink_OwnInstance: from the caller's own instance, the
// parent link names the key's session when the variable names another one.
func TestDispatchParentLink_OwnInstance(t *testing.T) {
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, keyedPrincipalHost)
	own, _ := twoNamedSessions(t, root)
	block, _ := dispatchFrom(t, f, own, forgedTargetSessionID)
	wantCallerParent(t, root, f, block, lineage.Link{ID: callerSessionID, Source: lineage.SourceObserved})
	if got, want := blockLine(block, "Escalation target: "), `Escalation target: "`+callerSessionName+`"`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// TestDispatchParentLink_AnotherSessionsInstance: from another session's
// instance, with that session's id in the variable, the parent link still
// names the key's session.
func TestDispatchParentLink_AnotherSessionsInstance(t *testing.T) {
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, keyedPrincipalHost)
	_, other := twoNamedSessions(t, root)
	block, _ := dispatchFrom(t, f, other, forgedTargetSessionID)
	wantCallerParent(t, root, f, block, lineage.Link{ID: callerSessionID, Source: lineage.SourceKeyed, MappedSessionID: forgedTargetSessionID})
	if got, want := blockLine(block, "Escalation target: "), `Escalation target: session "`+callerSessionID+`"`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// TestDispatchParentLink_InAnInstanceWithAKey: the links and the principal
// of every other in-instance dispatch whose caller key identifies a session.
// The parent dispatch link is never the key's to change here.
func TestDispatchParentLink_InAnInstanceWithAKey(t *testing.T) {
	loose := func(t *testing.T, root, _, _ string) string { return installedInstance(t, root, "test-ws-loose", "") }
	inOwn := func(_ *testing.T, _, own, _ string) string { return own }
	inOther := func(_ *testing.T, _, _, other string) string { return other }
	observed := lineage.Link{ID: callerSessionID, Source: lineage.SourceObserved}
	keyed := lineage.Link{ID: callerSessionID, Source: lineage.SourceKeyed, MappedSessionID: forgedTargetSessionID}
	handed := lineage.Link{ID: callerSessionID, Source: lineage.SourceHanded}
	ownDispatch := lineage.Link{ID: parentDispatchID, Source: lineage.SourceObserved}
	otherDispatch := lineage.Link{ID: otherParentDispatchID, Source: lineage.SourceObserved}
	for _, tc := range []struct {
		name         string
		dir          func(t *testing.T, root, own, other string) string
		sessionVar   string
		anchorOwn    bool
		wantSession  lineage.Link
		wantDispatch lineage.Link
		wantTrust    string // the trust of the principal the own dispatch's entry passes down, "" when it isn't the parent
	}{
		{"own instance, the variable names the key's session", inOwn, callerSessionID, false, observed, ownDispatch, lineage.TrustObserved},
		{"own instance, the variable names another session", inOwn, forgedTargetSessionID, false, observed, ownDispatch, lineage.TrustObserved},
		{"own instance, the variable names a resumed id", inOwn, resumedSessionID, false, observed, ownDispatch, lineage.TrustObserved},
		{"own instance, the variable is unset", inOwn, "", false, observed, ownDispatch, lineage.TrustObserved},
		{"another session's instance, the variable names the key's session", inOther, callerSessionID, false, keyed, otherDispatch, ""},
		{"another session's instance, the variable is unset", inOther, "", false, keyed, otherDispatch, ""},
		{"an instance with no mapping", loose, forgedTargetSessionID, false, handed, lineage.Link{Source: lineage.SourceNone}, ""},
		// An anchor naming the key's own dispatch stays handed here: only
		// at the workspace root does the key verify that link.
		{"--parent-from naming the key's own instance", inOwn, forgedTargetSessionID, true, handed, lineage.Link{ID: parentDispatchID, Source: lineage.SourceHanded}, lineage.TrustHanded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetParentFrom(t)
			root, f := authorityWorkspace(t, r8aExample, keyedPrincipalHost)
			own, other := twoNamedSessions(t, root)
			parentEntryObserved(t, root)
			if tc.anchorOwn {
				dispatchParentFrom, dispatchParentFromSet = own, true
			}
			dispatchFrom(t, f, tc.dir(t, root, own, other), tc.sessionVar)
			e := dispatchedEntry(t, root, f).Parsed.Entry
			if e.ParentSession != tc.wantSession {
				t.Errorf("parent session = %+v, want %+v", e.ParentSession, tc.wantSession)
			}
			if e.ParentDispatch != tc.wantDispatch {
				t.Errorf("parent dispatch = %+v, want %+v", e.ParentDispatch, tc.wantDispatch)
			}
			if want := (lineage.Principal{Name: "dana", Source: lineage.PrincipalInherited, Trust: tc.wantTrust}); tc.wantTrust != "" && e.Principal != want {
				t.Errorf("principal = %+v, want %+v", e.Principal, want)
			}
		})
	}
}

// TestDispatchParentLink_UnsetVariableHoldsNone: the link names the key's
// session when the variable is unset, the child still holds nothing, and the
// warning says both.
func TestDispatchParentLink_UnsetVariableHoldsNone(t *testing.T) {
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, "")
	own, _ := twoNamedSessions(t, root)
	writeShowRecord(t, own, showRecord(parentDispatchID, authority.Supervised, authority.LayerWorkspace, authority.MergePR))
	_, stderr := dispatchFrom(t, f, own, "")
	want := "holds no named authority, and its parent session is recorded as the one the caller key identifies"
	if !strings.Contains(stderr, want) || strings.Contains(stderr, "recorded as stripped") {
		t.Errorf("stderr doesn't say %q alone:\n%s", want, stderr)
	}
	rec := readRecord(t, f)
	if rec.ParentSessionID != callerSessionID {
		t.Errorf("record parent session = %q, want %q", rec.ParentSessionID, callerSessionID)
	}
	if len(rec.Grant) != 0 {
		t.Errorf("grant = %v, want none", rec.Grant)
	}
}

// TestDispatchParentLink_KeyWithNoMappingOfItsOwn: a key whose mapping is
// filed under another session's id identifies no dispatch, so the link is
// stripped inside an instance, as it is at the workspace root.
func TestDispatchParentLink_KeyWithNoMappingOfItsOwn(t *testing.T) {
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, "")
	inst := installedInstance(t, root, "test-ws-caller", parentRecord(t))
	keyedMapping(t, root, callerSessionID, inst, callerTestKey)
	renameMappingSession(t, root, callerSessionID, forgedTargetSessionID)
	dispatchFrom(t, f, inst, callerSessionID)
	wantHeldToNone(t, f, "a key with no mapping of its own")
}

// TestDispatchParentLink_AProgramWithNoTerminal: a program with no terminal,
// no key and no agent above it links as a plain terminal does, at the root and
// inside an instance, and its worker's block names no session.
func TestDispatchParentLink_AProgramWithNoTerminal(t *testing.T) {
	none := lineage.Link{Source: lineage.SourceNone}
	person, unrecorded := "the person who ran the dispatch", "an unrecorded session"
	for _, tc := range []struct {
		name         string
		dir          func(t *testing.T, root string) string
		wantDispatch lineage.Link
		wantBlock    string // what the Parent and Escalation target lines name
	}{
		{"the workspace root", func(_ *testing.T, root string) string { return root }, none, person},
		{"a session's instance", func(t *testing.T, root string) string { own, _ := twoNamedSessions(t, root); return own },
			lineage.Link{ID: parentDispatchID, Source: lineage.SourceObserved}, unrecorded},
		{"an instance with no mapping", func(t *testing.T, root string) string { return installedInstance(t, root, "test-ws-loose", "") }, none, person},
	} {
		for from, terminal := range map[string]bool{"a terminal": true, "no terminal": false} {
			t.Run(tc.name+", "+from, func(t *testing.T) {
				resetParentFrom(t)
				root, f := authorityWorkspace(t, r8aExample, "")
				unattendedMachine(t, "")
				chdir(t, tc.dir(t, root))
				callerRow{above: noAgentAbove, terminal: terminal}.become(t)
				var reqs []launchRequest
				captureLaunchRequest(f, &reqs)
				_, stderr, err := runDispatchCmd(t, "do a thing")
				if err != nil || len(reqs) != 1 {
					t.Fatalf("dispatch: %v, %d launches\n%s", err, len(reqs), stderr)
				}
				if strings.Contains(stderr, "its parent session is recorded") || strings.Contains(stderr, "the parent session is recorded") {
					t.Errorf("a caller with no session gets a warning about its parent session:\n%s", stderr)
				}
				e := dispatchedEntry(t, root, f).Parsed.Entry
				if e.ParentSession != none || e.ParentDispatch != tc.wantDispatch {
					t.Errorf("links = %+v, %+v; want %+v, %+v", e.ParentSession, e.ParentDispatch, none, tc.wantDispatch)
				}
				block := launchBlock(t, reqs[0])
				for _, label := range []string{"Parent: ", "Escalation target: "} {
					if got := blockLine(block, label); got != label+tc.wantBlock {
						t.Errorf("got %q, want %q", got, label+tc.wantBlock)
					}
				}
			})
		}
	}
}

// TestDispatchParentLink_AKeyAndNoTerminal: a caller key still names the
// parent session of a dispatch with no terminal, and one that holds no
// authority says so in the warning that names the key's session.
func TestDispatchParentLink_AKeyAndNoTerminal(t *testing.T) {
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, "")
	own, _ := twoNamedSessions(t, root)
	writeShowRecord(t, own, showRecord(parentDispatchID, authority.Supervised, authority.LayerWorkspace, authority.MergePR))
	unattendedMachine(t, "")
	noTerminal(t)
	_, stderr := dispatchFrom(t, f, own, "")
	requireAll(t, stderr, "holds no named authority, and its parent session is recorded as the one the caller key identifies")
	if strings.Contains(stderr, "recorded as stripped") {
		t.Errorf("stderr also says the parent is stripped:\n%s", stderr)
	}
	rec := readRecord(t, f)
	if rec.ParentSessionID != callerSessionID || rec.ParentSessionSource != lineage.SourceObserved || len(rec.Grant) != 0 {
		t.Errorf("record = parent session %q (%q), grant %v; want %s observed and no grant", rec.ParentSessionID, rec.ParentSessionSource, rec.Grant, callerSessionID)
	}
}
