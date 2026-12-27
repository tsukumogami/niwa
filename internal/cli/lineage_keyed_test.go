package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A root caller bound by its caller key links to its session and that
// session's dispatch as keyed. These tests pin that only an actual key match
// does it: the session variable, a stripped cap, a plain terminal and a
// caller inside an instance never produce keyed.

// keyedPrincipalHost declares a principal, so the tests can tell an
// inherited principal from a declared one.
const keyedPrincipalHost = "[global]\nprincipal = \"local-person\"\n"

// parentEntryObserved writes the lineage entry of parentDispatchID with a
// principal niwa observed, so a child that inherits it shows the trust its
// own links allow.
func parentEntryObserved(t *testing.T, root string) {
	t.Helper()
	if err := workspace.CreateLineageEntry(root, lineage.Entry{
		DispatchID: parentDispatchID, Instance: "test-ws-caller", Agent: "claude", Origin: "dispatch",
		WrittenAt:      time.Now().UTC().Format(time.RFC3339),
		ParentSession:  lineage.Link{Source: lineage.SourceNone},
		ParentDispatch: lineage.Link{Source: lineage.SourceNone},
		Principal:      lineage.Principal{Name: "dana", Source: lineage.PrincipalDeclared, Trust: lineage.TrustObserved},
	}); err != nil {
		t.Fatal(err)
	}
}

// TestDispatchLineage_KeyBoundRootCallerIsKeyed: a session dispatch started,
// dispatching from the workspace root with its own caller key, links to
// itself and its dispatch as keyed, whatever the session variable names. The
// principal it inherits is handed: a key match is not observation.
func TestDispatchLineage_KeyBoundRootCallerIsKeyed(t *testing.T) {
	for _, tc := range []struct{ name, sessionVar string }{
		{"variable names the keyed session", callerSessionID},
		{"variable names another session", forgedTargetSessionID},
		{"variable unset", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetParentFrom(t)
			root, f := authorityWorkspace(t, r8aExample, keyedPrincipalHost)
			twoDispatchedSessions(t, root)
			parentEntryObserved(t, root)
			agentSessionEnv(t, callerRecordDir(t, callerSessionID, filepath.Join(root, "test-ws-caller")))
			t.Setenv("CLAUDE_CODE_SESSION_ID", tc.sessionVar)
			t.Setenv("NIWA_CALLER_KEY", callerTestKey)
			if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
				t.Fatalf("dispatch: %v\n%s", err, stderr)
			}
			e := dispatchedEntry(t, root, f).Parsed.Entry
			if want := (lineage.Link{ID: callerSessionID, Source: lineage.SourceKeyed}); e.ParentSession != want {
				t.Errorf("parent session = %+v, want %+v", e.ParentSession, want)
			}
			if want := (lineage.Link{ID: parentDispatchID, Source: lineage.SourceKeyed}); e.ParentDispatch != want {
				t.Errorf("parent dispatch = %+v, want %+v", e.ParentDispatch, want)
			}
			if want := (lineage.Principal{Name: "dana", Source: lineage.PrincipalInherited, Trust: lineage.TrustHanded}); e.Principal != want {
				t.Errorf("principal = %+v, want %+v (a keyed link never carries trust observed)", e.Principal, want)
			}
			rec := readRecord(t, f)
			if rec.ParentSessionID != callerSessionID || rec.ParentSessionSource != lineage.SourceKeyed {
				t.Errorf("record parent session = %q (%q), want %q (keyed)", rec.ParentSessionID, rec.ParentSessionSource, callerSessionID)
			}
			// The record links the same parent dispatch the lineage entry
			// does, found the same way: through the caller key's mapping.
			if rec.ParentDispatchID != e.ParentDispatch.ID || rec.ParentDispatchSource != "keyed" {
				t.Errorf("record parent dispatch = %q (%q), lineage parent dispatch = %q (%q): the authority record and the lineage entry name different parents for the same link",
					rec.ParentDispatchID, rec.ParentDispatchSource, e.ParentDispatch.ID, e.ParentDispatch.Source)
			}
			if lineage.IsObserved(e.ParentSession.Source) || lineage.IsObserved(e.ParentDispatch.Source) {
				t.Errorf("a keyed link reads as observed")
			}
			// The grant resolver finds the same dispatcher dispatch capped
			// the child by: the keyed session's own dispatch, read from the
			// real record and entry, so the child's current grant is still
			// capped by it rather than falling back to its recorded grant.
			resolver := authcheck.GrantResolver{Root: root}
			if ids, ok := resolver.DispatchersOf(e, &rec); !ok || !reflect.DeepEqual(ids, []string{parentDispatchID}) {
				t.Errorf("DispatchersOf = %v, %v; want [%s], true", ids, ok, parentDispatchID)
			}
			// A record written before the record linked a keyed parent has
			// an empty parent dispatch, and finds the same dispatchers.
			older := rec
			older.ParentDispatchID, older.ParentDispatchSource = "", authority.ParentSourceNone
			if ids, ok := resolver.DispatchersOf(e, &older); !ok || !reflect.DeepEqual(ids, []string{parentDispatchID}) {
				t.Errorf("DispatchersOf with an older record = %v, %v; want [%s], true", ids, ok, parentDispatchID)
			}
		})
	}
}

// TestDispatchLineage_NeverKeyedWithoutAKeyMatch: every root or in-instance
// caller that no key bound keeps the links it had before keyed existed.
func TestDispatchLineage_NeverKeyedWithoutAKeyMatch(t *testing.T) {
	cases := []struct {
		name        string
		setup       func(t *testing.T, root string)
		wantSession lineage.Link
		wantParent  lineage.Link
	}{
		{"unbound root agent caller, key matches nothing", func(t *testing.T, root string) {
			twoDispatchedSessions(t, root)
			agentSessionEnv(t, callerRecordDir(t, callerSessionID, filepath.Join(root, "test-ws-caller")))
			t.Setenv("CLAUDE_CODE_SESSION_ID", callerSessionID)
			t.Setenv("NIWA_CALLER_KEY", strings.Repeat("c", 64))
		}, lineage.Link{Source: lineage.SourceStripped}, lineage.Link{Source: lineage.SourceNone}},
		{"unbound root agent caller, no key", func(t *testing.T, root string) {
			twoDispatchedSessions(t, root)
			agentSessionEnv(t, callerRecordDir(t, callerSessionID, filepath.Join(root, "test-ws-caller")))
			t.Setenv("CLAUDE_CODE_SESSION_ID", callerSessionID)
			t.Setenv("NIWA_CALLER_KEY", "")
		}, lineage.Link{Source: lineage.SourceStripped}, lineage.Link{Source: lineage.SourceNone}},
		// The key matches a mapping, but the mapping is filed under another
		// session's name, so no dispatch caps the caller: its cap is
		// stripped, and so is the link, never keyed.
		{"key match whose cap is stripped", func(t *testing.T, root string) {
			inst := installedInstance(t, root, "test-ws-caller", parentRecord(t))
			keyedMapping(t, root, callerSessionID, inst, callerTestKey)
			renameMappingSession(t, root, callerSessionID, forgedTargetSessionID)
			agentSessionEnv(t, callerRecordDir(t, callerSessionID, inst))
			t.Setenv("CLAUDE_CODE_SESSION_ID", callerSessionID)
			t.Setenv("NIWA_CALLER_KEY", callerTestKey)
		}, lineage.Link{Source: lineage.SourceStripped}, lineage.Link{Source: lineage.SourceNone}},
		{"plain terminal naming no session", func(t *testing.T, root string) {
			twoDispatchedSessions(t, root)
			plainTerminalEnv(t)
			t.Setenv("NIWA_CALLER_KEY", "")
		}, lineage.Link{Source: lineage.SourceNone}, lineage.Link{Source: lineage.SourceNone}},
		{"plain terminal naming a dispatched session", func(t *testing.T, root string) {
			twoDispatchedSessions(t, root)
			plainTerminalEnv(t)
			t.Setenv("NIWA_CALLER_KEY", "")
			t.Setenv("CLAUDE_CODE_SESSION_ID", callerSessionID)
		}, lineage.Link{ID: callerSessionID, Source: lineage.SourceHanded}, lineage.Link{ID: parentDispatchID, Source: lineage.SourceMapped}},
		// Inside its own instance the key's session is the one the instance
		// maps to, so the link is observed.
		{"in-instance caller with its matching key", func(t *testing.T, root string) {
			inst := installedInstance(t, root, "test-ws-caller", parentRecord(t))
			keyedMapping(t, root, callerSessionID, inst, callerTestKey)
			agentSessionEnv(t, "")
			t.Setenv("CLAUDE_CODE_SESSION_ID", callerSessionID)
			t.Setenv("NIWA_CALLER_KEY", callerTestKey)
			chdir(t, inst)
		}, lineage.Link{ID: callerSessionID, Source: lineage.SourceObserved}, lineage.Link{ID: parentDispatchID, Source: lineage.SourceObserved}},
		{"in-instance caller with no key", func(t *testing.T, root string) {
			inst := installedInstance(t, root, "test-ws-caller", parentRecord(t))
			keyedMapping(t, root, callerSessionID, inst, callerTestKey)
			agentSessionEnv(t, "")
			t.Setenv("CLAUDE_CODE_SESSION_ID", callerSessionID)
			t.Setenv("NIWA_CALLER_KEY", "")
			chdir(t, inst)
			// A keyed worker that drops its key isn't verified: it holds
			// none and its parent session is recorded as stripped.
		}, lineage.Link{Source: lineage.SourceStripped}, lineage.Link{ID: parentDispatchID, Source: lineage.SourceObserved}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetParentFrom(t)
			root, f := authorityWorkspace(t, r8aExample, keyedPrincipalHost)
			tc.setup(t, root)
			if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
				t.Fatalf("dispatch: %v\n%s", err, stderr)
			}
			e := dispatchedEntry(t, root, f).Parsed.Entry
			if e.ParentSession != tc.wantSession {
				t.Errorf("parent session = %+v, want %+v", e.ParentSession, tc.wantSession)
			}
			if e.ParentDispatch != tc.wantParent {
				t.Errorf("parent dispatch = %+v, want %+v", e.ParentDispatch, tc.wantParent)
			}
			if e.ParentSession.Source == lineage.SourceKeyed || e.ParentDispatch.Source == lineage.SourceKeyed {
				t.Errorf("keyed without a key match: %+v / %+v", e.ParentSession, e.ParentDispatch)
			}
			// The record links a parent only as it did before keyed: from
			// the instance's record, never from a mapping no key bound.
			rec := readRecord(t, f)
			wantID, wantSrc := "", authority.ParentSourceNone
			if e.ParentDispatch.Source == lineage.SourceObserved {
				wantID, wantSrc = parentDispatchID, authority.ParentSourceCwd
			}
			if rec.ParentDispatchID != wantID || rec.ParentDispatchSource != wantSrc {
				t.Errorf("record parent dispatch = %q (%q), want %q (%q)", rec.ParentDispatchID, rec.ParentDispatchSource, wantID, wantSrc)
			}
		})
	}
}

// renameMappingSession rewrites the session id inside from's mapping file
// to to, leaving the file under from's name.
func renameMappingSession(t *testing.T, root, from, to string) {
	t.Helper()
	path := filepath.Join(root, ".niwa", "sessions", from+".json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(b), from, to, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestDispatchersOf_KeyedCapsLikeHandedAndMapped: the grant resolver finds
// the same dispatchers for a keyed link as for the handed or mapped link the
// same dispatch recorded before keyed existed, so keyed changes nothing a
// gate or grant reads.
func TestDispatchersOf_KeyedCapsLikeHandedAndMapped(t *testing.T) {
	const (
		sess        = "c0c0c0c0-1111-4111-8111-c0c0c0c0c0c0"
		otherSess   = "d0d0d0d0-2222-4222-8222-d0d0d0d0d0d0"
		mappedID    = "0f5c2a1e-9b7d-4e3f-8a6b-1c2d3e4f5a6b"
		otherMapped = "1a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d"
		anchorID    = "2b3c4d5e-6f7a-4b8c-9d0e-1f2a3b4c5d6e"
	)
	link := func(id, src string) lineage.Link { return lineage.Link{ID: id, Source: src} }
	cases := []struct {
		name             string
		mappingDispatch  string // the dispatch sess's own mapping names, "" for no mapping
		recorded         *string
		keyedS, keyedD   lineage.Link
		beforeS, beforeD lineage.Link
		wantOK           bool
		wantIDs          []string
	}{
		{"root dispatch, the key's own mapping", mappedID, ptr(""),
			link(sess, lineage.SourceKeyed), link(mappedID, lineage.SourceKeyed),
			link(sess, lineage.SourceHanded), link(mappedID, lineage.SourceMapped), true, []string{mappedID}},
		// The record a key-bound root dispatch writes now links the keyed
		// parent itself, and finds the same dispatchers as the empty link
		// an older record holds.
		{"root dispatch, the record links the keyed parent", mappedID, ptr(mappedID),
			link(sess, lineage.SourceKeyed), link(mappedID, lineage.SourceKeyed),
			link(sess, lineage.SourceHanded), link(mappedID, lineage.SourceMapped), true, []string{mappedID}},
		{"root dispatch, instance gone", mappedID, nil,
			link(sess, lineage.SourceKeyed), link(mappedID, lineage.SourceKeyed),
			link(sess, lineage.SourceHanded), link(mappedID, lineage.SourceMapped), true, []string{mappedID}},
		{"root dispatch, the session's mapping now names another dispatch", otherMapped, ptr(""),
			link(sess, lineage.SourceKeyed), link(mappedID, lineage.SourceKeyed),
			link(sess, lineage.SourceHanded), link(mappedID, lineage.SourceMapped), true, []string{mappedID, otherMapped}},
		{"--parent-from with a keyed session", mappedID, ptr(anchorID),
			link(sess, lineage.SourceKeyed), link(anchorID, lineage.SourceHanded),
			link(sess, lineage.SourceHanded), link(anchorID, lineage.SourceHanded), true, []string{anchorID, mappedID}},
		{"keyed session, no parent dispatch, no mapping", "", ptr(""),
			link(sess, lineage.SourceKeyed), link("", lineage.SourceNone),
			link(sess, lineage.SourceHanded), link("", lineage.SourceNone), true, nil},
		// An instance with no mapping gives the key's session a handed link,
		// capped by that session's own dispatch as the launch was.
		{"an instance with no mapping, the key's session has its own dispatch", mappedID, ptr(""),
			link(sess, lineage.SourceHanded), link("", lineage.SourceNone),
			link(sess, lineage.SourceHanded), link("", lineage.SourceNone), true, []string{mappedID}},
		// Inside another session's instance a keyed session link carries the
		// session that instance's mapping names, and caps as the unverified
		// link it replaces did.
		{"another session's instance, the key's session has its own dispatch", mappedID, ptr(anchorID),
			lineage.Link{ID: sess, Source: lineage.SourceKeyed, MappedSessionID: otherSess}, link(anchorID, lineage.SourceObserved),
			lineage.Link{ID: sess, Source: lineage.SourceUnverified, MappedSessionID: otherSess}, link(anchorID, lineage.SourceObserved), true, []string{anchorID}},
		{"another session's instance with no record", mappedID, ptr(""),
			lineage.Link{ID: sess, Source: lineage.SourceKeyed, MappedSessionID: otherSess}, link("", lineage.SourceNone),
			lineage.Link{ID: sess, Source: lineage.SourceUnverified, MappedSessionID: otherSess}, link("", lineage.SourceNone), false, nil},
		{"record and keyed link disagree", mappedID, ptr(anchorID),
			link(sess, lineage.SourceKeyed), link(mappedID, lineage.SourceKeyed),
			link(sess, lineage.SourceHanded), link(mappedID, lineage.SourceMapped), false, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.mappingDispatch != "" {
				if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
					SessionID: sess, InstanceName: "test-ws-1", InstancePath: filepath.Join(root, "test-ws-1"),
					DispatchID: tc.mappingDispatch, Created: time.Now().UTC(), Origin: workspace.MappingOriginDispatch,
				}); err != nil {
					t.Fatal(err)
				}
			}
			var rec *authority.Record
			if tc.recorded != nil {
				rec = &authority.Record{ParentDispatchID: *tc.recorded}
			}
			keyedIDs, keyedOK := authcheck.GrantResolver{Root: root}.DispatchersOf(lineage.Entry{ParentSession: tc.keyedS, ParentDispatch: tc.keyedD}, rec)
			beforeIDs, beforeOK := authcheck.GrantResolver{Root: root}.DispatchersOf(lineage.Entry{ParentSession: tc.beforeS, ParentDispatch: tc.beforeD}, rec)
			if keyedOK != beforeOK || !reflect.DeepEqual(keyedIDs, beforeIDs) {
				t.Errorf("keyed: %v %v; handed/mapped: %v %v; want the same", keyedIDs, keyedOK, beforeIDs, beforeOK)
			}
			if keyedOK != tc.wantOK || !reflect.DeepEqual(keyedIDs, tc.wantIDs) {
				t.Errorf("keyed: %v %v, want %v %v", keyedIDs, keyedOK, tc.wantIDs, tc.wantOK)
			}
		})
	}
}

func ptr(s string) *string { return &s }

// grandchildOutcome is what a grandchild dispatch got: its level and grant,
// or the refusal that stopped it.
type grandchildOutcome struct {
	Level   authority.Level
	Source  authority.Layer
	Grant   []authority.GrantEntry
	Refusal string
}

// TestDispatchLineage_KeyedParentLeavesTheGrandchildUnchanged: a key-bound
// root caller holding merge-pr dispatches a child, and the child dispatches
// a grandchild from inside its own instance. The child's record linking the
// keyed parent (after) or not (before, as an older niwa wrote it) changes
// neither what the child holds nor the grandchild's level, grant or refusal.
//
// With the coordinator's grant narrowed after the child was dispatched, the
// child holds only what the coordinator holds now, which the grant resolver
// finds by walking the child's dispatchers. A walk that failed would fall
// back to the child's recorded merge-pr, so that case shows the walk still
// reaches the coordinator through either record.
func TestDispatchLineage_KeyedParentLeavesTheGrandchildUnchanged(t *testing.T) {
	run := func(t *testing.T, older, narrowed bool, grandchildGrant string) (childHeld []authority.GrantEntry, out grandchildOutcome) {
		t.Helper()
		resetParentFrom(t)
		root, f := authorityWorkspace(t, r8aExample, "")
		// The coordinator's instance holds merge-pr. Its mapping isn't
		// ephemeral, so the sweep each dispatch runs keeps the instance,
		// as it would keep a coordinator still running.
		inst := installedInstance(t, root, "test-ws-coordinator", "")
		writeShowRecord(t, inst, showRecord(victimDispatchID, authority.Supervised, authority.LayerWorkspace, authority.MergePR))
		if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{SessionID: victimSessionID, InstancePath: inst, Origin: workspace.MappingOriginDispatch, DispatchID: victimDispatchID, CallerKeySHA256: callerKeyHash(victimCallerKey)}); err != nil {
			t.Fatal(err)
		}
		// Its lineage entry is how the grant resolver finds its instance.
		if err := workspace.CreateLineageEntry(root, lineage.Entry{
			DispatchID: victimDispatchID, Instance: "test-ws-coordinator", Agent: "claude", Origin: "dispatch",
			WrittenAt:      time.Now().UTC().Format(time.RFC3339),
			ParentSession:  lineage.Link{Source: lineage.SourceNone},
			ParentDispatch: lineage.Link{Source: lineage.SourceNone},
			Principal:      lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustNone},
		}); err != nil {
			t.Fatal(err)
		}
		coordinatorLive := func(when string) {
			t.Helper()
			if _, found, err := workspace.ReadAuthorityRecord(inst); err != nil || !found {
				t.Fatalf("%s: the coordinator's record is gone (found %v, err %v)", when, found, err)
			}
		}
		agentSessionEnv(t, callerRecordDir(t, victimSessionID, inst))
		t.Setenv("CLAUDE_CODE_SESSION_ID", victimSessionID)
		t.Setenv("NIWA_CALLER_KEY", victimCallerKey)
		dispatchGrants = []string{"merge-pr"}
		if _, stderr, err := runDispatchCmd(t, "child"); err != nil {
			t.Fatalf("child dispatch: %v\n%s", err, stderr)
		}
		child := f.instancePath
		rec := readRecord(t, f)
		if older {
			rec.ParentDispatchID, rec.ParentDispatchSource = "", authority.ParentSourceNone
			writeShowRecord(t, child, rec)
		} else if rec.ParentDispatchID != victimDispatchID || rec.ParentDispatchSource != authority.ParentSourceKeyed {
			t.Fatalf("child record parent dispatch = %q (%q), want %q (keyed)", rec.ParentDispatchID, rec.ParentDispatchSource, victimDispatchID)
		}
		coordinatorLive("after the child dispatch")
		if narrowed {
			writeShowRecord(t, inst, showRecord(victimDispatchID, authority.Supervised, authority.LayerWorkspace))
		}
		all := authority.Authorities()
		childHeld = authcheck.GrantResolver{Root: root, Policy: authority.Policy{BaseCeiling: &all}}.Grant(rec)

		// The child dispatches the grandchild as the session its caller key
		// identifies: an agent session nothing identifies holds none.
		chdir(t, child)
		if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{SessionID: dispatchTestSessionID, InstancePath: child, Origin: workspace.MappingOriginDispatch, DispatchID: rec.DispatchID, CallerKeySHA256: callerKeyHash(callerTestKey)}); err != nil {
			t.Fatal(err)
		}
		agentSessionEnv(t, callerRecordDir(t, dispatchTestSessionID, child))
		t.Setenv("CLAUDE_CODE_SESSION_ID", dispatchTestSessionID)
		t.Setenv("NIWA_CALLER_KEY", callerTestKey)
		dispatchGrants = []string{grandchildGrant}
		_, _, err := runDispatchCmd(t, "grandchild")
		coordinatorLive("after the grandchild dispatch")
		if err != nil {
			// The refusal names the child's dispatch, a fresh id each run.
			return childHeld, grandchildOutcome{Refusal: strings.ReplaceAll(err.Error(), rec.DispatchID, "<child>")}
		}
		if f.instancePath == child {
			t.Fatal("the grandchild dispatch provisioned no instance of its own")
		}
		g := readRecord(t, f)
		return childHeld, grandchildOutcome{Level: g.Level, Source: g.LevelSource, Grant: g.Grant}
	}
	for _, tc := range []struct {
		name      string
		grant     string
		narrowed  bool
		wantHeld  int  // how many authorities the child holds now
		wantGrant bool // the grandchild launches holding merge-pr; otherwise it is refused as wider
	}{
		{"grandchild asks for what the child holds", "merge-pr", false, 1, true},
		{"grandchild asks for more than the child holds", "close-issue", false, 1, false},
		{"coordinator narrowed after the child was dispatched", "merge-pr", true, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var beforeHeld, afterHeld []authority.GrantEntry
			var before, after grandchildOutcome
			t.Run("before", func(t *testing.T) { beforeHeld, before = run(t, true, tc.narrowed, tc.grant) })
			t.Run("after", func(t *testing.T) { afterHeld, after = run(t, false, tc.narrowed, tc.grant) })
			if !reflect.DeepEqual(beforeHeld, afterHeld) {
				t.Errorf("the child holds %+v after and %+v before", afterHeld, beforeHeld)
			}
			if len(afterHeld) != tc.wantHeld {
				t.Errorf("the child holds %+v, want %d authorities", afterHeld, tc.wantHeld)
			}
			if !reflect.DeepEqual(before, after) {
				t.Errorf("grandchild after = %+v, before = %+v; want the same", after, before)
			}
			if tc.wantGrant {
				if after.Refusal != "" || len(after.Grant) != 1 || after.Grant[0].Authority != authority.MergePR {
					t.Errorf("grandchild got %+v, want it to hold merge-pr", after)
				}
			} else if !strings.Contains(after.Refusal, "wider than the dispatcher's grant") {
				t.Errorf("grandchild got %+v, want the never-wider refusal", after)
			}
		})
	}
}
