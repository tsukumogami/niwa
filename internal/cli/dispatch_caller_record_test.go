package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// callerCapFor runs callerCap from dir for caller, with a ceiling holding every
// authority, as capFor does for dispatcherCap. It passes caller on as given,
// where resolveDispatchAuthority settles it with asPerson or asAgent first.
func callerCapFor(t *testing.T, root, dir string, caller callerSession) *authority.DispatcherCap {
	t.Helper()
	parent, _, cwdInstance, cwdInInstance, err := dispatchParent(dir, root)
	if err != nil {
		t.Fatal(err)
	}
	all := authority.Authorities()
	grants := authcheck.GrantResolver{Root: root, Policy: authority.Policy{BaseCeiling: &all}}
	records := &dispatchRecords{root: root}
	anchored, err := instanceCap(grants, records, parent, cwdInstance, cwdInInstance)
	if err != nil {
		t.Fatal(err)
	}
	cap, err := callerCap(grants, records, caller, anchored, cwdInstance, cwdInInstance)
	if err != nil {
		t.Fatal(err)
	}
	return cap
}

// TestCallerCap: a stripped caller holds none wherever it dispatches from,
// and outside every instance the record's session and the variable's each
// cap the child, so the child gets only what both dispatchers hold.
func TestCallerCap(t *testing.T) {
	resetParentFrom(t)
	w := newShowWorkspace(t, "")
	narrow := w.instance(t, "ws-narrow")
	writeShowRecord(t, narrow, showRecord(showDispatchA, authority.Autonomous, authority.LayerWorkspace, authority.MergePR))
	checkMapping(t, w.root, showSessionA, narrow, workspace.MappingOriginDispatch, showDispatchA)
	wide := w.instance(t, "ws-wide")
	writeShowRecord(t, wide, showRecord(showDispatchB, authority.Autonomous, authority.LayerWorkspace, authority.MergePR, authority.CloseIssue))
	checkMapping(t, w.root, showSessionB, wide, workspace.MappingOriginDispatch, showDispatchB)
	const unmapped = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	// Each dispatched session carries the caller key its mapping records.
	keyA, keyB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	for _, m := range []workspace.SessionMapping{
		{SessionID: showSessionA, InstancePath: narrow, Origin: workspace.MappingOriginDispatch, DispatchID: showDispatchA, Ephemeral: true, CallerKeySHA256: callerKeyHash(keyA)},
		{SessionID: showSessionB, InstancePath: wide, Origin: workspace.MappingOriginDispatch, DispatchID: showDispatchB, Ephemeral: true, CallerKeySHA256: callerKeyHash(keyB)},
	} {
		if err := workspace.WriteSessionMapping(w.root, m); err != nil {
			t.Fatal(err)
		}
	}

	stripped := callerSession{Marker: "CLAUDECODE", varName: "CLAUDE_CODE_SESSION_ID"}
	mergeOnly := []authority.Authority{authority.MergePR}
	both := []authority.Authority{authority.MergePR, authority.CloseIssue}
	// agent is a caller in an agent session whose record under the agent's
	// record root names record, with the variable set to v.
	agent := func(v, record string) callerSession {
		return callerSession{Var: v, RecordID: record, Marker: "CLAUDE_JOB_DIR", varName: "CLAUDE_CODE_SESSION_ID", recordName: "CLAUDE_JOB_DIR"}
	}
	keyed := func(c callerSession, key string) callerSession {
		c.Key = key
		return c
	}
	for _, tc := range []struct {
		name, dir, anchor string
		caller            callerSession
		wantStripped      bool
		wantHeld          []authority.Authority // nil with wantNil for no cap
		wantNil           bool
		wantID            string // the dispatch the cap names
	}{
		{"stripped, inside a granted instance", wide, "", stripped, true, nil, false, ""},
		{"stripped, at the root with --parent-from a granted instance", w.root, wide, stripped, true, nil, false, ""},
		{"stripped, at the root", w.root, "", stripped, true, nil, false, ""},
		{"key verified, variable unset", w.root, "", keyed(agent("", showSessionB), keyB), false, both, false, showDispatchB},
		{"key verified, variable agrees", w.root, "", keyed(agent(showSessionA, showSessionA), keyA), false, mergeOnly, false, showDispatchA},
		{"key verified, with --parent-from a narrower instance", w.root, narrow, keyed(agent("", showSessionB), keyB), false, mergeOnly, false, showDispatchB},
		// The key decides, not the variables or the record the caller set.
		{"key names another session than the record", w.root, "", keyed(agent(showSessionB, showSessionB), keyA), false, mergeOnly, false, showDispatchA},
		{"record verified, no key", w.root, "", agent("", showSessionB), true, nil, false, ""},
		{"key unmatched", w.root, "", keyed(agent("", showSessionB), strings.Repeat("c", 64)), true, nil, false, ""},
		{"key alone, no agent variable", w.root, "", callerSession{Key: keyB}, false, both, false, showDispatchB},
		// Every other agent-session caller at the root holds none.
		{"variable and record disagree", w.root, "", agent(showSessionB, showSessionA), true, nil, false, ""},
		{"variable unmapped, record mapped", w.root, "", agent(unmapped, showSessionA), true, nil, false, ""},
		{"record valid but unmapped", w.root, "", agent("", unmapped), true, nil, false, ""},
		{"variable alone names a mapped session", w.root, "", callerSession{Var: showSessionB, Marker: "CLAUDECODE"}, true, nil, false, ""},
		{"record outside the record root", w.root, "", callerSession{Marker: "CLAUDE_JOB_DIR", RecordDir: "/tmp/forged", RecordElsewhere: true, RecordsRoot: "/home/u/.claude/jobs"}, true, nil, false, ""},
		{"record root unknown", w.root, "", callerSession{Marker: "CLAUDE_JOB_DIR", RecordDir: "/tmp/forged", RecordElsewhere: true}, true, nil, false, ""},
		// Inside an instance, an agent session with no key that no session
		// record verifies as dispatched into it holds none: the instance's
		// record caps only a pre-key session dispatched there.
		{"unverified variable inside a granted instance", wide, "", callerSession{Var: unmapped, Marker: "CLAUDECODE"}, true, nil, false, ""},
		// A plain terminal is the operator's own, as before.
		{"plain terminal, variable mapped", w.root, "", callerSession{Var: showSessionA}, false, mergeOnly, false, showDispatchA},
		{"plain terminal, variable unmapped", w.root, "", callerSession{Var: unmapped}, false, nil, true, ""},
		{"plain terminal, nothing set", w.root, "", callerSession{}, false, nil, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.anchor != "" {
				dispatchParentFrom, dispatchParentFromSet = tc.anchor, true
				t.Cleanup(func() { dispatchParentFrom, dispatchParentFromSet = "", false })
			}
			got := callerCapFor(t, w.root, tc.dir, tc.caller)
			if tc.wantNil {
				if got != nil {
					t.Errorf("cap = %+v, want none", got)
				}
				return
			}
			if got == nil {
				t.Fatalf("cap = nil, want one holding %v", tc.wantHeld)
			}
			if got.DispatchID != tc.wantID {
				t.Errorf("cap names dispatch %q, want %q", got.DispatchID, tc.wantID)
			}
			if (got.Stripped != "") != tc.wantStripped || len(got.Held) != len(tc.wantHeld) ||
				(len(tc.wantHeld) > 0 && !reflect.DeepEqual(got.Held, tc.wantHeld)) {
				t.Errorf("cap = %+v, want held %v stripped %v", got, tc.wantHeld, tc.wantStripped)
			}
		})
	}
}

// TestDispatchCallerSession_StrippedRefusalSaysWhy: the refusal for a
// stripped caller names the variable that marked the agent session, not
// only the never-wider rule.
func TestDispatchCallerSession_StrippedRefusalSaysWhy(t *testing.T) {
	resetParentFrom(t)
	authorityWorkspace(t, r8aExample, "")
	agentSessionEnv(t, "")
	dispatchRoles = []string{"coordinator"}
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err == nil {
		t.Fatalf("a stripped caller dispatched --role coordinator\n%s", stderr)
	}
	if !strings.Contains(err.Error(), "CLAUDECODE is set") || !strings.Contains(err.Error(), "no calling session resolves") {
		t.Errorf("refusal = %v, want it to say the agent session marker is set and no session resolves", err)
	}
}

// TestDispatchCallerSession_StrippedRecordNamesNoSession: a stripped
// caller's record names no parent session.
func TestDispatchCallerSession_StrippedRecordNamesNoSession(t *testing.T) {
	resetParentFrom(t)
	_, f := authorityWorkspace(t, r8aExample, "")
	agentSessionEnv(t, "")
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	if rec := readRecord(t, f); rec.ParentSessionID != "" || rec.ParentSessionSource != "stripped" {
		t.Errorf("parent session = %q (%s), want none recorded as stripped", rec.ParentSessionID, rec.ParentSessionSource)
	}
}

// envOf is a getenv reading only the given values.
func envOf(vals map[string]string) func(string) string {
	return func(name string) string { return vals[name] }
}

func TestReadCallerSession(t *testing.T) {
	spec := claudeLaunchSpec()
	l := spec.Lineage
	recordDir := callerRecordDir(t, callerSessionID, "/somewhere")
	forged := forgedRecordDir(t, callerSessionID, "/somewhere")
	const varID = "a2a2a2a2-2222-4222-8222-a2a2a2a2a2a2"
	cases := []struct {
		name         string
		env          map[string]string
		wantID       string
		wantStripped bool
	}{
		{"plain terminal", map[string]string{}, "", false},
		{"variable set, no markers", map[string]string{l.ParentSessionEnv: varID}, varID, false},
		{"variable set with markers", map[string]string{l.ParentSessionEnv: varID, l.SessionMarkerEnv[0]: "1"}, varID, false},
		{"variable unset, record names the session", map[string]string{l.SessionRecordEnv: recordDir, l.SessionMarkerEnv[0]: "1"}, callerSessionID, false},
		{"variable wins over the record", map[string]string{l.ParentSessionEnv: varID, l.SessionRecordEnv: recordDir}, varID, false},
		{"record outside the record root isn't read", map[string]string{l.SessionRecordEnv: forged, l.SessionMarkerEnv[0]: "1"}, "", true},
		{"marker only", map[string]string{l.SessionMarkerEnv[1]: "cli"}, "", true},
		{"record directory with no record", map[string]string{l.SessionRecordEnv: t.TempDir()}, "", true},
		{"malformed variable, marker set", map[string]string{l.ParentSessionEnv: "not a session", l.SessionMarkerEnv[0]: "1"}, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := readCallerSession(spec, envOf(tc.env))
			if c.ID() != tc.wantID || c.Stripped() != tc.wantStripped {
				t.Errorf("caller = %+v: ID %q stripped %v, want ID %q stripped %v", c, c.ID(), c.Stripped(), tc.wantID, tc.wantStripped)
			}
		})
	}
}

func TestReadCallerSession_StrippedReasonNamesTheVariables(t *testing.T) {
	spec := claudeLaunchSpec()
	c := readCallerSession(spec, envOf(map[string]string{spec.Lineage.SessionMarkerEnv[0]: "1"}))
	reason := c.strippedReason()
	if !strings.Contains(reason, spec.Lineage.SessionMarkerEnv[0]) || !strings.Contains(reason, spec.Lineage.ParentSessionEnv) {
		t.Errorf("reason = %q, want it to name the marker and the session variable", reason)
	}
}

// TestDispatchCallerSession_UnmappedVariableHoldsNone: replacing the
// session variable with an id no mapping names, beside the session's own
// record, makes the caller one niwa can't identify, so it holds none.
func TestDispatchCallerSession_UnmappedVariableHoldsNone(t *testing.T) {
	resetParentFrom(t)
	root, _ := authorityWorkspace(t, r8aExample, "")
	inst := grantlessDispatchedInstance(t, root)
	agentSessionEnv(t, callerRecordDir(t, callerSessionID, inst))
	t.Setenv("CLAUDE_CODE_SESSION_ID", "b3b3b3b3-3333-4333-8333-b3b3b3b3b3b3")
	dispatchRoles = []string{"coordinator"}
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err == nil {
		t.Fatalf("a grantless session with an unmapped variable dispatched --role coordinator; want the never-wider refusal\n%s", stderr)
	}
	if !strings.Contains(err.Error(), "the dispatcher holds none") || !strings.Contains(err.Error(), "can't tell which session is calling") {
		t.Errorf("refusal = %v, want the dispatcher held to none because the variable and the record disagree", err)
	}
}

// TestReadCallerRecordID_OnlyASafeRecordIsRead: the record directory comes
// from the environment, so a record reached any unsafe way names no session.
func TestReadCallerRecordID_OnlyASafeRecordIsRead(t *testing.T) {
	r := claudeLaunchSpec().Records
	good := callerRecordDir(t, callerSessionID, "/somewhere")
	if got := readCallerRecordID(good, r); got != callerSessionID {
		t.Fatalf("a plain record read %q, want %q", got, callerSessionID)
	}

	t.Run("relative directory", func(t *testing.T) {
		t.Chdir(filepath.Dir(good))
		if got := readCallerRecordID(filepath.Base(good), r); got != "" {
			t.Errorf("read %q through a relative directory", got)
		}
	})
	t.Run("directory is a symlink", func(t *testing.T) {
		link := filepath.Join(t.TempDir(), "job")
		if err := os.Symlink(good, link); err != nil {
			t.Fatal(err)
		}
		if got := readCallerRecordID(link, r); got != "" {
			t.Errorf("read %q through a symlinked directory", got)
		}
	})
	t.Run("record is a symlink", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Symlink(filepath.Join(good, r.FileName), filepath.Join(dir, r.FileName)); err != nil {
			t.Fatal(err)
		}
		if got := readCallerRecordID(dir, r); got != "" {
			t.Errorf("read %q through a symlinked record", got)
		}
	})
	t.Run("record is a directory", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, r.FileName), 0o700); err != nil {
			t.Fatal(err)
		}
		if got := readCallerRecordID(dir, r); got != "" {
			t.Errorf("read %q from a directory", got)
		}
	})
	t.Run("record too large", func(t *testing.T) {
		dir := t.TempDir()
		big := `{"pad":"` + strings.Repeat("x", removalpass.MaxCallerRecordBytes) + `"}`
		if err := os.WriteFile(filepath.Join(dir, r.FileName), []byte(big), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := readCallerRecordID(dir, r); got != "" {
			t.Errorf("read %q from an oversized record", got)
		}
	})
	t.Run("record owned by someone else", func(t *testing.T) {
		prev := removalpass.CallerRecordOwnerUID
		removalpass.CallerRecordOwnerUID = func() int { return os.Getuid() + 1 }
		t.Cleanup(func() { removalpass.CallerRecordOwnerUID = prev })
		if got := readCallerRecordID(good, r); got != "" {
			t.Errorf("read %q from a record another user owns", got)
		}
	})
	t.Run("record not JSON", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, r.FileName), []byte("not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := readCallerRecordID(dir, r); got != "" {
			t.Errorf("read %q from a malformed record", got)
		}
	})
}
