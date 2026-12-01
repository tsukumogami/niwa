package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// tgtSession is one session the target-resolver tests seed: a session record
// when withMapping is set, a launch record when withLaunch is set.
type tgtSession struct {
	sessionID    string
	dispatchID   string
	instanceName string
	sessionName  string
	handle       string
	withMapping  bool
	withLaunch   bool
}

// The sessions the tests seed. alpha and beta have both records, gamma only a
// launch record, delta only a session record (a hook-written one, with no
// dispatch id).
var (
	tgtAlpha = tgtSession{
		sessionID:    "aaaaaaaa-0000-4000-8000-000000000001",
		dispatchID:   "0a000000-0000-4000-8000-00000000000a",
		instanceName: "st+alpha-1111aaaa",
		sessionName:  "alpha-1111aaaa",
		handle:       "aaaaaaaa",
		withMapping:  true,
		withLaunch:   true,
	}
	tgtBeta = tgtSession{
		sessionID:    "bbbbbbbb-0000-4000-8000-000000000002",
		dispatchID:   "0b000000-0000-4000-8000-00000000000b",
		instanceName: "st+beta-2222bbbb",
		sessionName:  "beta-2222bbbb",
		handle:       "bbbbbbbb",
		withMapping:  true,
		withLaunch:   true,
	}
	tgtGamma = tgtSession{
		sessionID:    "cccccccc-0000-4000-8000-000000000003",
		dispatchID:   "0c000000-0000-4000-8000-00000000000c",
		instanceName: "st+gamma-3333cccc",
		sessionName:  "gamma-3333cccc",
		withLaunch:   true,
	}
	tgtDelta = tgtSession{
		sessionID:    "dddddddd-0000-4000-8000-000000000004",
		instanceName: "st+delta",
		handle:       "dddddddd",
		withMapping:  true,
	}
)

// tgtSeed writes each session's records under root.
func tgtSeed(t *testing.T, root string, sessions ...tgtSession) {
	t.Helper()
	for _, s := range sessions {
		if s.withMapping {
			if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
				SessionID:    s.sessionID,
				InstanceName: s.instanceName,
				InstancePath: filepath.Join(root, s.instanceName),
				Agent:        string(agent.AgentClaude),
				Handle:       s.handle,
				SessionName:  s.sessionName,
				DispatchID:   s.dispatchID,
			}); err != nil {
				t.Fatal(err)
			}
		}
		if s.withLaunch {
			if err := workspace.WriteLaunchRecord(root, workspace.LaunchRecord{
				DispatchID:   s.dispatchID,
				SessionID:    s.sessionID,
				Agent:        string(agent.AgentClaude),
				InstanceName: s.instanceName,
				SessionName:  s.sessionName,
				WrittenAt:    time.Now().UTC(),
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// tgtRefusal returns err as a *workerRefusal, failing the test when it isn't
// one.
func tgtRefusal(t *testing.T, err error) *workerRefusal {
	t.Helper()
	var wr *workerRefusal
	if !errors.As(err, &wr) {
		t.Fatalf("error = %v (%T), want a *workerRefusal", err, err)
	}
	return wr
}

func TestResolveSessionTargetJoinsBothRecordKinds(t *testing.T) {
	root := canonicalTempDir(t)
	tgtSeed(t, root, tgtAlpha, tgtGamma, tgtDelta)

	// A session record with no launch record.
	c, err := resolveSessionTarget(root, "stop", tgtDelta.sessionID)
	if err != nil {
		t.Fatalf("session record only: %v", err)
	}
	if c.Mapping == nil || c.Launch != nil {
		t.Errorf("session record only: mapping %v, launch %v; want a mapping and no launch record", c.Mapping, c.Launch)
	}
	if c.ShortID != tgtDelta.handle || c.InstanceName != tgtDelta.instanceName {
		t.Errorf("session record only: short id %q, instance %q", c.ShortID, c.InstanceName)
	}

	// A launch record with no session record.
	c, err = resolveSessionTarget(root, "stop", tgtGamma.dispatchID)
	if err != nil {
		t.Fatalf("launch record only: %v", err)
	}
	if c.Mapping != nil || c.Launch == nil {
		t.Errorf("launch record only: mapping %v, launch %v; want a launch record and no mapping", c.Mapping, c.Launch)
	}
	if c.SessionID != tgtGamma.sessionID || c.ShortID != "" {
		t.Errorf("launch record only: session %q, short id %q", c.SessionID, c.ShortID)
	}

	// Both records, joined into one session.
	c, err = resolveSessionTarget(root, "stop", tgtAlpha.sessionID)
	if err != nil {
		t.Fatalf("both records: %v", err)
	}
	if c.Mapping == nil || c.Launch == nil {
		t.Fatalf("both records: mapping %v, launch %v; want both", c.Mapping, c.Launch)
	}
	if c.Launch.DispatchID != tgtAlpha.dispatchID || c.ShortID != tgtAlpha.handle {
		t.Errorf("both records: dispatch %q, short id %q", c.Launch.DispatchID, c.ShortID)
	}
	if c.WorkspaceRoot != root {
		t.Errorf("workspace root = %q, want %q", c.WorkspaceRoot, root)
	}
}

// A session record and a launch record that share only the dispatch id (the
// session id moved on) are one session, not two.
func TestResolveSessionTargetJoinsByDispatchID(t *testing.T) {
	root := canonicalTempDir(t)
	moved := tgtAlpha
	moved.withLaunch = false
	moved.sessionID = "aaaaaaaa-0000-4000-8000-0000000000ff"
	tgtSeed(t, root, moved)
	old := tgtAlpha
	old.withMapping = false
	tgtSeed(t, root, old)

	c, err := resolveSessionTarget(root, "stop", tgtAlpha.dispatchID)
	if err != nil {
		t.Fatalf("resolve by dispatch id: %v", err)
	}
	if c.Mapping == nil || c.Launch == nil {
		t.Fatalf("mapping %v, launch %v; want the two joined", c.Mapping, c.Launch)
	}
	if c.SessionID != moved.sessionID {
		t.Errorf("session id = %q, want the session record's %q", c.SessionID, moved.sessionID)
	}
}

func TestResolveSessionTargetMatchesEachIdentifier(t *testing.T) {
	root := canonicalTempDir(t)
	tgtSeed(t, root, tgtAlpha, tgtBeta, tgtGamma, tgtDelta)

	for _, tc := range []struct {
		name, arg, wantSession string
	}{
		{"instance name", tgtBeta.instanceName, tgtBeta.sessionID},
		{"full instance path", filepath.Join(root, tgtBeta.instanceName), tgtBeta.sessionID},
		{"session id", tgtBeta.sessionID, tgtBeta.sessionID},
		{"session name", tgtBeta.sessionName, tgtBeta.sessionID},
		{"short id", tgtBeta.handle, tgtBeta.sessionID},
		{"dispatch id", tgtBeta.dispatchID, tgtBeta.sessionID},
		{"instance name, launch record only", tgtGamma.instanceName, tgtGamma.sessionID},
		{"session name, launch record only", tgtGamma.sessionName, tgtGamma.sessionID},
		{"instance name, session record only", tgtDelta.instanceName, tgtDelta.sessionID},
		{"short id, session record only", tgtDelta.handle, tgtDelta.sessionID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := resolveSessionTarget(root, "stop", tc.arg)
			if err != nil {
				t.Fatalf("resolve %q: %v", tc.arg, err)
			}
			if c.SessionID != tc.wantSession {
				t.Errorf("resolve %q = session %q, want %q", tc.arg, c.SessionID, tc.wantSession)
			}
		})
	}
}

// The refusals carry the same state word, verb and target resolveLaunchRecord
// gives for the same input.
func TestResolveSessionTargetRefusalsMatchTheLaunchRecordResolver(t *testing.T) {
	root := canonicalTempDir(t)
	twin := tgtBeta
	twin.sessionID = "bbbbbbbb-0000-4000-8000-0000000000b2"
	twin.dispatchID = "0b000000-0000-4000-8000-0000000000b2"
	twin.instanceName = "st+beta-twin"
	twin.handle = "b2b2b2b2"
	tgtSeed(t, root, tgtAlpha, tgtBeta, twin)

	for _, tc := range []struct {
		name, arg, wantState string
	}{
		{"no match", "nothing-names-this", retaskUnknownTarget},
		{"two sessions in one class", tgtBeta.sessionName, retaskAmbiguousTarget},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := resolveSessionTarget(root, "stop", tc.arg)
			got := tgtRefusal(t, err)
			_, lerr := resolveLaunchRecord(root, "stop", tc.arg)
			want := tgtRefusal(t, lerr)
			if got.State != tc.wantState || want.State != tc.wantState {
				t.Errorf("state = %q, launch record resolver %q; want %q", got.State, want.State, tc.wantState)
			}
			if got.Verb != want.Verb || got.Target != want.Target {
				t.Errorf("verb/target = %q/%q, launch record resolver %q/%q", got.Verb, got.Target, want.Verb, want.Target)
			}
			if got.Verb != "stop" || got.Target != tc.arg {
				t.Errorf("verb/target = %q/%q, want stop/%q", got.Verb, got.Target, tc.arg)
			}
		})
	}
}

// A word that names one session by its name and another by its short id is
// ambiguous here, while resolveLaunchRecord takes the earlier class.
func TestResolveSessionTargetRefusesACrossClassCollision(t *testing.T) {
	root := canonicalTempDir(t)
	named := tgtAlpha
	named.sessionName = "c011151on"
	other := tgtBeta
	other.handle = "c011151on"
	tgtSeed(t, root, named, other)

	_, err := resolveSessionTarget(root, "cleanup", "c011151on")
	if wr := tgtRefusal(t, err); wr.State != retaskAmbiguousTarget {
		t.Errorf("state = %q, want %q", wr.State, retaskAmbiguousTarget)
	}

	rec, err := resolveLaunchRecord(root, verbRetask, "c011151on")
	if err != nil {
		t.Fatalf("launch record resolver: %v", err)
	}
	if rec.DispatchID != named.dispatchID {
		t.Errorf("launch record resolver picked %q, want the named session %q", rec.DispatchID, named.dispatchID)
	}

	// Each session is still reachable by an identifier only it has.
	for _, s := range []tgtSession{named, other} {
		c, err := resolveSessionTarget(root, "cleanup", s.dispatchID)
		if err != nil || c.SessionID != s.sessionID {
			t.Errorf("resolve %q = %q, %v; want %q", s.dispatchID, c.SessionID, err, s.sessionID)
		}
	}
}

// For every session that has a launch record, both resolvers pick the same
// session for every identifier.
func TestResolveSessionTargetAgreesWithTheLaunchRecordResolver(t *testing.T) {
	root := canonicalTempDir(t)
	tgtSeed(t, root, tgtAlpha, tgtBeta, tgtGamma, tgtDelta)

	var cases []struct{ arg, want string }
	for _, s := range []tgtSession{tgtAlpha, tgtBeta, tgtGamma} {
		args := []string{
			s.instanceName,
			filepath.Join(root, s.instanceName),
			s.sessionID,
			s.sessionName,
			s.dispatchID,
		}
		if s.handle != "" {
			args = append(args, s.handle)
		}
		for _, a := range args {
			cases = append(cases, struct{ arg, want string }{a, s.dispatchID})
		}
	}
	for _, tc := range cases {
		rec, err := resolveLaunchRecord(root, verbResume, tc.arg)
		if err != nil {
			t.Errorf("launch record resolver %q: %v", tc.arg, err)
			continue
		}
		c, err := resolveSessionTarget(root, "stop", tc.arg)
		if err != nil {
			t.Errorf("session target resolver %q: %v", tc.arg, err)
			continue
		}
		if c.Launch == nil {
			t.Errorf("session target resolver %q: no launch record", tc.arg)
			continue
		}
		if rec.DispatchID != c.Launch.DispatchID || rec.DispatchID != tc.want {
			t.Errorf("%q: launch record resolver %q, session target resolver %q, want %q",
				tc.arg, rec.DispatchID, c.Launch.DispatchID, tc.want)
		}
	}
}

// An argument starting with '-' (or an empty one) is a usage error, refused
// before either store is read: with an unreadable session store a plain word
// refuses for the store, while these refuse as usage.
func TestResolveSessionTargetRefusesAFlagShapedTargetAsUsage(t *testing.T) {
	root := canonicalTempDir(t)
	stateDir := filepath.Join(root, workspace.StateDir)
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// The session store's path is a file, so reading the store fails.
	if err := os.WriteFile(filepath.Join(stateDir, "sessions"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := resolveSessionTarget(root, "stop", "plain-word")
	if wr := tgtRefusal(t, err); wr.State != retaskInvalidRecord {
		t.Fatalf("plain word with an unreadable store: state %q, want %q (the store is read)", wr.State, retaskInvalidRecord)
	}

	for _, arg := range []string{"-x", "--json", "-", ""} {
		_, err := resolveSessionTarget(root, "stop", arg)
		var ur *usageRefusal
		if !errors.As(err, &ur) {
			t.Errorf("%q: error = %v (%T), want a usage refusal", arg, err, err)
			continue
		}
		var wr *workerRefusal
		if errors.As(err, &wr) {
			t.Errorf("%q: refused as %q, want a usage error and no target word", arg, wr.State)
		}
		var xe *exitCodeError
		if !errors.As(err, &xe) || xe.code != 2 {
			t.Errorf("%q: exit code error %v, want code 2", arg, xe)
		}

		var out bytes.Buffer
		got := emitRefusalIfJSON(true, &out, "stop", map[string]string{"target": arg}, err)
		if got != err {
			t.Errorf("%q: emitRefusalIfJSON returned %v, want the same error value", arg, got)
		}
		if doc := decodeRefusal(t, out.Bytes()); doc.Reason != clidoc.ReasonUsage {
			t.Errorf("%q: reason = %q, want %q", arg, doc.Reason, clidoc.ReasonUsage)
		}
	}
}

// The instance path is the canonical root joined with the instance name,
// whatever path a record stores, and a name that isn't one path element
// names nothing.
func TestResolveSessionTargetDerivesTheInstancePath(t *testing.T) {
	root := canonicalTempDir(t)
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
		SessionID:    tgtAlpha.sessionID,
		InstanceName: tgtAlpha.instanceName,
		InstancePath: filepath.Join(t.TempDir(), "elsewhere", tgtAlpha.instanceName),
		Handle:       tgtAlpha.handle,
	}); err != nil {
		t.Fatal(err)
	}
	const nested = "nested/st+inner"
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
		SessionID:    tgtBeta.sessionID,
		InstanceName: nested,
		InstancePath: filepath.Join(root, nested),
		Handle:       tgtBeta.handle,
	}); err != nil {
		t.Fatal(err)
	}

	c, err := resolveSessionTarget(root, "cleanup", tgtAlpha.handle)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(root, tgtAlpha.instanceName); c.InstancePath != want {
		t.Errorf("instance path = %q, want the derived %q", c.InstancePath, want)
	}

	_, err = resolveSessionTarget(root, "cleanup", nested)
	if wr := tgtRefusal(t, err); wr.State != retaskUnknownTarget {
		t.Errorf("multi-element instance name: state %q, want %q", wr.State, retaskUnknownTarget)
	}
	_, err = resolveSessionTarget(root, "cleanup", filepath.Join(root, nested))
	if wr := tgtRefusal(t, err); wr.State != retaskUnknownTarget {
		t.Errorf("path to a multi-element instance name: state %q, want %q", wr.State, retaskUnknownTarget)
	}
	c, err = resolveSessionTarget(root, "cleanup", tgtBeta.sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if c.InstancePath != "" {
		t.Errorf("instance path for %q = %q, want none", nested, c.InstancePath)
	}
}

// The refusal for a target names the verb it was asked for, and its human
// line has the resume shape (no state word) for a verb that isn't retask.
func TestResolveSessionTargetRefusalLine(t *testing.T) {
	root := canonicalTempDir(t)
	_, err := resolveSessionTarget(root, "stop", "absent")
	if err == nil || !strings.HasPrefix(err.Error(), `niwa: error: cannot stop "absent": no session`) {
		t.Errorf("refusal = %v", err)
	}
}
