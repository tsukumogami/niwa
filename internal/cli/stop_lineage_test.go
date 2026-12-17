package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/linksource"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Two managers the stop tests put above the workers: A dispatched the
// fixture's worker, B dispatched none of them.
const (
	lineageManagerA         = "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1"
	lineageManagerADispatch = "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1"
	lineageManagerB         = "e2e2e2e2-e2e2-4e2e-8e2e-e2e2e2e2e2e2"
	lineageManagerBDispatch = "f2f2f2f2-f2f2-4f2f-8f2f-f2f2f2f2f2f2"
)

// lineageManagerBKey is manager B's caller key, as dispatch would mint it.
var lineageManagerBKey = strings.Repeat("cd", 32)

// seedLineageManager writes a manager's mapping and launch record. With no
// keyHash they have the shape niwa dispatch wrote before caller keys: origin
// dispatch and a dispatch id, with no caller key hash and no attribution.
func seedLineageManager(t *testing.T, root, session, dispatch, keyHash string) {
	t.Helper()
	inst := filepath.Join(root, "mgr-"+session[:8])
	makeCleanupInstance(t, inst)
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
		SessionID:       session,
		InstanceName:    filepath.Base(inst),
		InstancePath:    inst,
		Agent:           string(agent.AgentClaude),
		Ephemeral:       true,
		Origin:          workspace.MappingOriginDispatch,
		DispatchID:      dispatch,
		CallerKeySHA256: keyHash,
	}); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteLaunchRecord(root, workspace.LaunchRecord{
		DispatchID:   dispatch,
		SessionID:    session,
		Agent:        string(agent.AgentClaude),
		InstanceName: filepath.Base(inst),
		WrittenAt:    time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatal(err)
	}
}

// seedLineageWorker links s, already seeded, to the manager whose dispatch
// is parentDispatch, by a lineage entry with source.
func seedLineageWorker(t *testing.T, root string, s tgtSession, parentSession, parentDispatch, source string) {
	t.Helper()
	if err := workspace.CreateLineageEntry(root, lineage.Entry{
		DispatchID:     s.dispatchID,
		Instance:       s.instanceName,
		Agent:          "claude",
		Origin:         lineage.OriginDispatch,
		WrittenAt:      "2026-11-20T12:00:00Z",
		SessionID:      s.sessionID,
		ParentSession:  lineage.Link{ID: parentSession, Source: source},
		ParentDispatch: lineage.Link{ID: parentDispatch, Source: source},
		Principal:      lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustObserved},
	}); err != nil {
		t.Fatal(err)
	}
}

// asKeylessManager makes the retire fixture's worker a session a manager
// dispatched before caller keys existed: the manager's mapping and launch
// record carry no key hash, the lineage entry links them by an observed
// parent, and the caller runs under the manager's claude process with
// CLAUDECODE set and no caller key.
func (f retireFixture) asKeylessManager(t *testing.T) {
	t.Helper()
	seedLineageManager(t, f.root, retireCoordSession, retireCoordDispatch, "")
	if err := workspace.CreateLineageEntry(f.root, lineage.Entry{
		DispatchID:     markedDispatchID,
		Instance:       filepath.Base(f.inst),
		Agent:          "claude",
		Origin:         lineage.OriginDispatch,
		WrittenAt:      "2026-11-20T12:00:00Z",
		SessionID:      passSessionID,
		ParentSession:  lineage.Link{ID: retireCoordSession, Source: linksource.Observed},
		ParentDispatch: lineage.Link{ID: retireCoordDispatch, Source: linksource.Observed},
		Principal:      lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustObserved},
	}); err != nil {
		t.Fatal(err)
	}
	withoutAgentVariables(t)
	t.Setenv("CLAUDECODE", "1")
	t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict {
		return callerplace.AncestryVerdict{Verdict: callerplace.AncestryAgent, Detail: "ancestor 4211 is claude"}
	}))
	retirePlace = func(root string) attribution.Attribution { return callerplace.Place(root) }
}

// A manager dispatched before caller keys retires its own stopped worker:
// niwa places it from the records its dispatch already wrote rather than
// refusing it as a session it can't identify.
func TestRetire_AManagerDispatchedBeforeCallerKeysRetiresItsWorker(t *testing.T) {
	f := newRetireFixture(t, true)
	f.asKeylessManager(t)
	out, _, err := f.run(t, "--json", "test-ws-pass")
	if err != nil {
		t.Fatalf("a manager dispatched before caller keys couldn't retire its own worker: %v\n%s", err, out)
	}
	var doc retireDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	if !doc.Removed || doc.Attribution == nil || doc.Attribution.Session != retireCoordSession {
		t.Fatalf("document %+v; want the worker removed and the manager %s as the caller", doc, retireCoordSession)
	}
}

// A manager's caller key places it, and niwa stop refuses a worker another
// manager dispatched, with nothing stopped.
func TestStopRefusesASiblingManagersWorker(t *testing.T) {
	f := newStopFixture(t)
	tgtSeed(t, f.root, tgtAlpha)
	f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobBusy))
	f.before = []claudeSessionRow{stopLiveRow(tgtAlpha)}
	seedLineageManager(t, f.root, lineageManagerA, lineageManagerADispatch, "")
	seedLineageManager(t, f.root, lineageManagerB, lineageManagerBDispatch, callerplace.KeyHash(lineageManagerBKey))
	seedLineageWorker(t, f.root, tgtAlpha, lineageManagerA, lineageManagerADispatch, linksource.Keyed)
	withoutAgentVariables(t)
	t.Setenv(config.CallerKeyEnv, lineageManagerBKey)

	out, err := f.run(t, "--json", tgtAlpha.sessionID)
	if err == nil {
		t.Fatalf("manager B stopped manager A's worker; want a refusal (output %s)", out)
	}
	wr := assertStopRefused(t, f, out, err, tgtAlpha.sessionID, clidoc.ReasonSessionContext)
	if !strings.Contains(wr.Detail, lineageManagerB) {
		t.Errorf("refusal %q doesn't name the calling session %s", wr.Detail, lineageManagerB)
	}
}
