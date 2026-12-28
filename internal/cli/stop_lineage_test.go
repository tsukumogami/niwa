package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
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
	"github.com/tsukumogami/niwa/internal/removalpass"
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

// lineageClaudePID is the pid of the claude process the tests put above a
// keyless caller.
const lineageClaudePID = 4211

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

// asKeylessClaude places this test process as niwa sees a command an agent
// ran in a Claude Code session with no caller key: CLAUDECODE set in its own
// environment, under a claude process whose session record names session.
// An empty session writes no record.
func asKeylessClaude(t *testing.T, session string) {
	t.Helper()
	withoutAgentVariables(t)
	t.Setenv("CLAUDECODE", "1")
	t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict {
		return callerplace.AncestryVerdict{Verdict: callerplace.AncestryAgent, Detail: fmt.Sprintf("process %d is claude", lineageClaudePID)}
	}))
	dir := filepath.Join(t.TempDir(), "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if session != "" {
		body := fmt.Sprintf(`{"pid":%d,"sessionId":%q,"cwd":"/somewhere","kind":"bg","procStart":%q}`, lineageClaudePID, session, callerplace.StubRecordProcStart())
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.json", lineageClaudePID)), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(callerplace.StubSessionRecord(lineageClaudePID, dir))
}

// asKeylessManager makes the retire fixture's worker a session a manager
// dispatched before caller keys existed: the manager's mapping and launch
// record carry no key hash, the lineage entry links them by an observed
// parent, and the caller runs under a claude process whose session record
// names recordSession.
func (f retireFixture) asKeylessManager(t *testing.T, recordSession string) {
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
	asKeylessClaude(t, recordSession)
	retirePlace = func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }
}

// A manager dispatched before caller keys retires its own stopped worker:
// niwa places it from the records its dispatch already wrote rather than
// refusing it as a session it can't identify.
func TestRetire_AManagerDispatchedBeforeCallerKeysRetiresItsWorker(t *testing.T) {
	f := newRetireFixture(t, true)
	f.asKeylessManager(t, retireCoordSession)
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
	if want := fmt.Sprintf("%s%d", callerplace.EvidenceSessionRecordPrefix, lineageClaudePID); doc.Attribution.Evidence != want {
		t.Errorf("evidence %q, want %q", doc.Attribution.Evidence, want)
	}
}

// Another keyless manager is placed as itself, and its worker's sibling
// isn't its to retire.
func TestRetire_AKeylessManagerCantRetireAnotherManagersWorker(t *testing.T) {
	f := newRetireFixture(t, true)
	f.asKeylessManager(t, lineageManagerB)
	seedLineageManager(t, f.root, lineageManagerB, lineageManagerBDispatch, "")
	doc, _ := f.refusal(t, "test-ws-pass")
	if doc.Reason != clidoc.ReasonSessionContext || !strings.Contains(doc.Detail, lineageManagerB) {
		t.Fatalf("refusal %+v; want session-context naming manager %s", doc, lineageManagerB)
	}
	f.unmarked(t)
}

// stopLineageFixture is the stop fixture with tgtAlpha a live, busy worker
// manager A dispatched before caller keys, and the caller placed for real.
func stopLineageFixture(t *testing.T) *stopFixture {
	t.Helper()
	f := newStopFixture(t)
	tgtSeed(t, f.root, tgtAlpha)
	f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobBusy))
	f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
	f.after = []removalpass.ClaudeSessionRow{stopDoneRow(tgtAlpha)}
	seedLineageManager(t, f.root, lineageManagerA, lineageManagerADispatch, "")
	seedLineageWorker(t, f.root, tgtAlpha, lineageManagerA, lineageManagerADispatch, linksource.Observed)
	stopPlace = func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }
	return f
}

// A manager's caller key places it, and niwa stop refuses a worker another
// manager dispatched, with nothing stopped.
func TestStopRefusesASiblingManagersWorker(t *testing.T) {
	f := stopLineageFixture(t)
	seedLineageManager(t, f.root, lineageManagerB, lineageManagerBDispatch, callerplace.KeyHash(lineageManagerBKey))
	withoutAgentVariables(t)
	t.Setenv(config.CallerKeyEnv, lineageManagerBKey)

	out, err := f.run(t, "--json", tgtAlpha.sessionID)
	if err == nil {
		t.Fatalf("manager B stopped manager A's worker; want a refusal (output %s)", out)
	}
	wr := assertStopRefused(t, f, out, err, tgtAlpha.sessionID, clidoc.ReasonSessionContext)
	if !strings.Contains(wr.Detail, lineageManagerB) || !strings.Contains(wr.Detail, "niwa stop "+tgtAlpha.sessionID) {
		t.Errorf("refusal %q doesn't name the calling session %s and the stop a person runs", wr.Detail, lineageManagerB)
	}
}

// A manager dispatched before caller keys stops its own worker, placed by
// its Claude Code session record against its old-format mapping and launch
// record.
func TestStopAKeylessManagerStopsItsOwnWorker(t *testing.T) {
	f := stopLineageFixture(t)
	asKeylessClaude(t, lineageManagerA)
	out, err := f.run(t, "--json", tgtAlpha.sessionID)
	if err != nil {
		t.Fatalf("manager A couldn't stop its own worker: %v\n%s", err, out)
	}
	if len(f.stops) != 1 {
		t.Fatalf("claude stop ran %v; want one stop", f.stops)
	}
}

// A running worker its manager stops is left as a coordinator reads a
// finished job: Claude Code's stop marks its job state stopped and the
// listing shows no process. Its instance and session record stay, since a
// stop isn't a cleanup.
func TestStopAKeylessManagersWorkerIsLeftFinished(t *testing.T) {
	f := stopLineageFixture(t)
	makeCleanupInstance(t, filepath.Join(f.root, tgtAlpha.instanceName))
	if js, err := readJobStateChecked(f.jobs, tgtAlpha.sessionID); err != nil || js.State != "working" {
		t.Fatalf("job state before the stop = %+v, %v; want a running job", js, err)
	}
	// The stub stands in for claude stop, which marks the job stopped.
	inner := stopSessionFunc
	t.Cleanup(func() { stopSessionFunc = inner })
	stopSessionFunc = func(ctx context.Context, short string) error {
		if err := inner(ctx, short); err != nil {
			return err
		}
		f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobStopped))
		return nil
	}
	asKeylessClaude(t, lineageManagerA)
	if out, err := f.run(t, "--json", tgtAlpha.sessionID); err != nil {
		t.Fatalf("manager A couldn't stop its own worker: %v\n%s", err, out)
	}
	if len(f.stops) != 1 {
		t.Fatalf("claude stop ran %v; want one stop", f.stops)
	}
	js, err := readJobStateChecked(f.jobs, tgtAlpha.sessionID)
	if err != nil || js.State != "stopped" {
		t.Fatalf("job state after the stop = %+v, %v; want stopped", js, err)
	}
	rows, _ := removalpass.ListClaudeSessionsFunc(context.Background())
	for _, r := range rows {
		if r.SessionID == tgtAlpha.sessionID && r.Running() {
			t.Fatalf("listing row %+v still shows a process", r)
		}
	}
	if _, err := os.Stat(filepath.Join(f.root, tgtAlpha.instanceName)); err != nil {
		t.Errorf("the worker's instance is gone after a stop: %v", err)
	}
	if _, err := workspace.ReadSessionMapping(f.root, tgtAlpha.sessionID); err != nil {
		t.Errorf("the worker's session record is gone after a stop: %v", err)
	}
}

// A keyless manager whose record names it is placed as itself, so a worker
// another manager dispatched is refused.
func TestStopAKeylessManagerIsRefusedAnotherManagersWorker(t *testing.T) {
	f := stopLineageFixture(t)
	seedLineageManager(t, f.root, lineageManagerB, lineageManagerBDispatch, "")
	asKeylessClaude(t, lineageManagerB)
	out, err := f.run(t, "--json", tgtAlpha.sessionID)
	wr := assertStopRefused(t, f, out, err, tgtAlpha.sessionID, clidoc.ReasonSessionContext)
	if !strings.Contains(wr.Detail, lineageManagerB) {
		t.Errorf("refusal %q doesn't name manager %s", wr.Detail, lineageManagerB)
	}
}

// A record can't claim a session that carries a caller key: the caller stays
// an agent niwa can't identify, and the refusal names the stop a person
// runs.
func TestStopARecordNamingAKeyedSessionPlacesNobody(t *testing.T) {
	f := stopLineageFixture(t)
	seedLineageManager(t, f.root, lineageManagerB, lineageManagerBDispatch, callerplace.KeyHash(lineageManagerBKey))
	seedLineageWorker(t, f.root, tgtBeta, lineageManagerB, lineageManagerBDispatch, linksource.Keyed)
	asKeylessClaude(t, lineageManagerB)
	out, err := f.run(t, "--json", tgtAlpha.sessionID)
	wr := assertStopRefused(t, f, out, err, tgtAlpha.sessionID, clidoc.ReasonUnboundSession)
	if !strings.Contains(wr.Detail, "a person runs niwa stop "+tgtAlpha.sessionID) {
		t.Errorf("refusal %q doesn't name the stop a person runs", wr.Detail)
	}
	assertUnplacedAgentRefusalExplains(t, wr.Detail)
}

// Each caller niwa can't place as a person or as a session with a subtree is
// refused before any stop, and the refusal names the stop a person runs.
func TestStopRefusesCallersThatMayNotStop(t *testing.T) {
	for _, tc := range []struct {
		name  string
		place attribution.Attribution
		want  string
	}{
		{"unknown", attribution.Attribution{Kind: attribution.Unknown, Evidence: callerplace.EvidenceNoTerminal}, clidoc.ReasonCallerUnplaced},
		{"unidentified agent", attribution.Attribution{Kind: attribution.Agent, Evidence: "CLAUDECODE is set"}, clidoc.ReasonUnboundSession},
		{"unmatched key", attribution.Attribution{Kind: attribution.Agent, Evidence: callerplace.EvidenceUnmatchedKey}, clidoc.ReasonUnboundSession},
		{"identified agent with no subtree", attribution.Attribution{Kind: attribution.Agent, Session: lineageManagerB, Evidence: callerplace.EvidenceCallerKey}, clidoc.ReasonSessionContext},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := stopLineageFixture(t)
			stopPlace = func(string) attribution.Attribution { return tc.place }
			out, err := f.run(t, "--json", tgtAlpha.sessionID)
			wr := assertStopRefused(t, f, out, err, tgtAlpha.sessionID, tc.want)
			if !strings.Contains(wr.Detail, "agent session, runs niwa stop") && !strings.Contains(wr.Detail, "a person runs niwa stop") {
				t.Errorf("refusal %q names no stop a person runs", wr.Detail)
			}
			if strings.Contains(wr.Detail, "claude ") {
				t.Errorf("refusal %q names a claude command", wr.Detail)
			}
		})
	}
}

// An identified manager stops a worker it dispatched.
func TestStopAKeyedManagerStopsItsSubtree(t *testing.T) {
	f := stopLineageFixture(t)
	seedLineageManager(t, f.root, lineageManagerB, lineageManagerBDispatch, callerplace.KeyHash(lineageManagerBKey))
	tgtSeed(t, f.root, tgtBeta)
	seedLineageWorker(t, f.root, tgtBeta, lineageManagerB, lineageManagerBDispatch, linksource.Keyed)
	f.job(t, tgtBeta.sessionID, stopJob(tgtBeta.sessionID, stopJobBusy))
	f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtBeta)}
	f.after = []removalpass.ClaudeSessionRow{stopDoneRow(tgtBeta)}
	withoutAgentVariables(t)
	t.Setenv(config.CallerKeyEnv, lineageManagerBKey)
	out, err := f.run(t, "--json", tgtBeta.sessionID)
	if err != nil {
		t.Fatalf("manager B couldn't stop its own worker: %v\n%s", err, out)
	}
	if len(f.stops) != 1 {
		t.Fatalf("claude stop ran %v; want one stop", f.stops)
	}
}

// seedUnlinkedWorker gives s, already seeded, the lineage entry niwa dispatch
// writes when a manager with no caller key dispatches it from the workspace
// root: no key identified the manager, so neither parent link has an id.
func seedUnlinkedWorker(t *testing.T, root string, s tgtSession) {
	t.Helper()
	if err := workspace.CreateLineageEntry(root, lineage.Entry{
		DispatchID:     s.dispatchID,
		Instance:       s.instanceName,
		Agent:          "claude",
		Origin:         lineage.OriginDispatch,
		WrittenAt:      "2026-12-16T12:00:00Z",
		SessionID:      s.sessionID,
		ParentSession:  lineage.Link{Source: linksource.None},
		ParentDispatch: lineage.Link{Source: linksource.None},
		Principal:      lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustNone},
	}); err != nil {
		t.Fatal(err)
	}
}

// unlinkedLineageFixture is stopLineageFixture with tgtAlpha's lineage entry
// written as a keyless manager's dispatch from the workspace root writes it.
func unlinkedLineageFixture(t *testing.T) *stopFixture {
	t.Helper()
	f := newStopFixture(t)
	tgtSeed(t, f.root, tgtAlpha)
	f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobBusy))
	f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
	f.after = []removalpass.ClaudeSessionRow{stopDoneRow(tgtAlpha)}
	seedLineageManager(t, f.root, lineageManagerA, lineageManagerADispatch, "")
	seedUnlinkedWorker(t, f.root, tgtAlpha)
	stopPlace = func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }
	return f
}

// A worker whose records don't say which session dispatched it is in no
// session's subtree. The manager that ran the dispatch is refused, and the
// refusal must not send it to "the session that dispatched it", which may be
// the session refused: only a person can stop it.
func TestStopAWorkerWithNoRecordedDispatcherGoesToAPerson(t *testing.T) {
	f := unlinkedLineageFixture(t)
	asKeylessClaude(t, lineageManagerA)
	out, err := f.run(t, "--json", tgtAlpha.sessionID)
	wr := assertStopRefused(t, f, out, err, tgtAlpha.sessionID, clidoc.ReasonSessionContext)
	if strings.Contains(wr.Detail, "the session that dispatched it") {
		t.Errorf("refusal names the session that dispatched it, which may be the caller: %s", wr.Detail)
	}
	if !strings.Contains(wr.Detail, "a person runs niwa stop "+tgtAlpha.sessionID) {
		t.Errorf("refusal %q doesn't send the stop to a person", wr.Detail)
	}
}

// seedRecordLinkedWorker is seedUnlinkedWorker plus the launch record niwa
// dispatch writes when it placed that keyless manager by its Claude Code
// session record: one that names the manager's dispatch. An empty
// recordParent writes the launch record a dispatch before that link did.
func seedRecordLinkedWorker(t *testing.T, root string, s tgtSession, recordParent string) {
	t.Helper()
	seedUnlinkedWorker(t, root, s)
	rec := workspace.LaunchRecord{
		DispatchID:   s.dispatchID,
		SessionID:    s.sessionID,
		Agent:        string(agent.AgentClaude),
		InstanceName: s.instanceName,
		Attribution:  &attribution.Attribution{Kind: attribution.Agent, Evidence: "process 4211 is claude"},
		WrittenAt:    time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC),
	}
	if recordParent != "" {
		rec.Attribution = &attribution.Attribution{Kind: attribution.Agent, Session: lineageManagerA, Evidence: callerplace.EvidenceSessionRecordPrefix + "4211"}
		rec.RecordParentDispatch = recordParent
	}
	if err := workspace.WriteLaunchRecord(root, rec); err != nil {
		t.Fatal(err)
	}
}

// recordLineageFixture is stopLineageFixture with tgtAlpha's lineage entry
// written as a keyless manager's dispatch from the workspace root writes it,
// and its launch record naming recordParent.
func recordLineageFixture(t *testing.T, recordParent string) *stopFixture {
	t.Helper()
	f := newStopFixture(t)
	tgtSeed(t, f.root, tgtAlpha)
	f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobBusy))
	f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
	f.after = []removalpass.ClaudeSessionRow{stopDoneRow(tgtAlpha)}
	seedLineageManager(t, f.root, lineageManagerA, lineageManagerADispatch, "")
	seedRecordLinkedWorker(t, f.root, tgtAlpha, recordParent)
	stopPlace = func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }
	return f
}

// A manager with no caller key that dispatched a worker from the workspace
// root stops it: the worker's lineage entry names no parent, and its launch
// record names the manager's dispatch.
func TestStopAKeylessManagerStopsAWorkerItDispatchedFromTheRoot(t *testing.T) {
	f := recordLineageFixture(t, lineageManagerADispatch)
	asKeylessClaude(t, lineageManagerA)
	if out, err := f.run(t, "--json", tgtAlpha.sessionID); err != nil {
		t.Fatalf("manager A couldn't stop the worker it dispatched: %v\n%s", err, out)
	}
	if len(f.stops) != 1 {
		t.Fatalf("claude stop ran %v; want one stop", f.stops)
	}
}

// Another manager with no caller key is still refused that worker, and the
// refusal sends it to the session that dispatched it, which niwa knows.
func TestStopAKeylessManagerIsRefusedAWorkerAnotherDispatchedFromTheRoot(t *testing.T) {
	f := recordLineageFixture(t, lineageManagerADispatch)
	seedLineageManager(t, f.root, lineageManagerB, lineageManagerBDispatch, "")
	asKeylessClaude(t, lineageManagerB)
	out, err := f.run(t, "--json", tgtAlpha.sessionID)
	wr := assertStopRefused(t, f, out, err, tgtAlpha.sessionID, clidoc.ReasonSessionContext)
	if !strings.Contains(wr.Detail, lineageManagerB) || !strings.Contains(wr.Detail, "a session above it in its dispatch lineage, or a person from a terminal outside any agent session, runs niwa stop "+tgtAlpha.sessionID) {
		t.Errorf("refusal %q doesn't name manager %s and who runs the stop", wr.Detail, lineageManagerB)
	}
}

// A keyed manager is refused it too: a record links only to the keyless
// manager it names.
func TestStopAKeyedManagerIsRefusedAKeylessManagersRootWorker(t *testing.T) {
	f := recordLineageFixture(t, lineageManagerADispatch)
	seedLineageManager(t, f.root, lineageManagerB, lineageManagerBDispatch, callerplace.KeyHash(lineageManagerBKey))
	withoutAgentVariables(t)
	t.Setenv(config.CallerKeyEnv, lineageManagerBKey)
	out, err := f.run(t, "--json", tgtAlpha.sessionID)
	assertStopRefused(t, f, out, err, tgtAlpha.sessionID, clidoc.ReasonSessionContext)
}

// A worker dispatched before niwa kept the link has a launch record that
// names no dispatcher, and is refused to its manager as the red test's
// worker with no launch record is.
func TestStopAWorkerWhoseLaunchRecordNamesNoDispatcherGoesToAPerson(t *testing.T) {
	f := recordLineageFixture(t, "")
	asKeylessClaude(t, lineageManagerA)
	out, err := f.run(t, "--json", tgtAlpha.sessionID)
	wr := assertStopRefused(t, f, out, err, tgtAlpha.sessionID, clidoc.ReasonSessionContext)
	if !strings.Contains(wr.Detail, outsideSubtreeNoDispatcher+"a person runs niwa stop "+tgtAlpha.sessionID) {
		t.Errorf("refusal %q doesn't send the stop to a person", wr.Detail)
	}
}

// A worker dispatched before niwa kept record_parent_dispatch goes to a
// person even when its launch record places the dispatch on the manager's
// Claude Code session record and that record's process id is the manager's
// live one: a process id can be reused, so a match on it proves nothing.
func TestStopAPreFixWorkerIsNotAcceptedOnAProcessIDMatch(t *testing.T) {
	f := newStopFixture(t)
	tgtSeed(t, f.root, tgtAlpha)
	f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobBusy))
	f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
	f.after = []removalpass.ClaudeSessionRow{stopDoneRow(tgtAlpha)}
	seedLineageManager(t, f.root, lineageManagerA, lineageManagerADispatch, "")
	seedUnlinkedWorker(t, f.root, tgtAlpha)
	if err := workspace.WriteLaunchRecord(f.root, workspace.LaunchRecord{
		DispatchID:   tgtAlpha.dispatchID,
		SessionID:    tgtAlpha.sessionID,
		Agent:        string(agent.AgentClaude),
		InstanceName: tgtAlpha.instanceName,
		Attribution:  &attribution.Attribution{Kind: attribution.Agent, Session: lineageManagerA, Evidence: callerplace.EvidenceSessionRecordPrefix + "4211"},
		WrittenAt:    time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatal(err)
	}
	stopPlace = func(root string) attribution.Attribution {
		return attribution.Attribution{Kind: attribution.Agent, Session: lineageManagerA, Evidence: callerplace.EvidenceSessionRecordPrefix + "4211"}
	}
	out, err := f.run(t, "--json", tgtAlpha.sessionID)
	wr := assertStopRefused(t, f, out, err, tgtAlpha.sessionID, clidoc.ReasonSessionContext)
	if !strings.Contains(wr.Detail, outsideSubtreeNoDispatcher+"a person runs niwa stop "+tgtAlpha.sessionID) {
		t.Errorf("refusal %q doesn't send the stop to a person", wr.Detail)
	}
	if !strings.Contains(wr.Detail, "never matches a dispatcher by process id") {
		t.Errorf("refusal %q doesn't say a process id match isn't trusted", wr.Detail)
	}
	if strings.Contains(wr.Detail, "the session that dispatched it") {
		t.Errorf("refusal %q names the refused session as its dispatcher", wr.Detail)
	}
}

// Dispatch keeps the dispatching manager's dispatch in the launch record
// when it placed a keyless manager by its Claude Code session record, and
// keeps nothing for any other caller.
func TestLaunchRecordParentDispatch(t *testing.T) {
	root := t.TempDir()
	seedLineageManager(t, root, lineageManagerA, lineageManagerADispatch, "")
	seedLineageManager(t, root, lineageManagerB, lineageManagerBDispatch, callerplace.KeyHash(lineageManagerBKey))
	const self = "a9a9a9a9-a9a9-4a9a-8a9a-a9a9a9a9a9a9"
	byRecord := callerplace.EvidenceSessionRecordPrefix + "4211"
	for _, tc := range []struct {
		name string
		self string
		a    *attribution.Attribution
		want string
	}{
		{"keyless manager placed by its record", self, &attribution.Attribution{Kind: attribution.Agent, Session: lineageManagerA, Evidence: byRecord}, lineageManagerADispatch},
		{"keyed manager", self, &attribution.Attribution{Kind: attribution.Agent, Session: lineageManagerB, Evidence: byRecord}, ""},
		{"placed by caller key", self, &attribution.Attribution{Kind: attribution.Agent, Session: lineageManagerA, Evidence: callerplace.EvidenceCallerKey}, ""},
		{"session with no mapping", self, &attribution.Attribution{Kind: attribution.Agent, Session: "a0a0a0a0-a0a0-4a0a-8a0a-a0a0a0a0a0a0", Evidence: byRecord}, ""},
		{"the worker's own dispatch", lineageManagerADispatch, &attribution.Attribution{Kind: attribution.Agent, Session: lineageManagerA, Evidence: byRecord}, ""},
		{"a person", self, &attribution.Attribution{Kind: attribution.Person, Evidence: callerplace.EvidenceTerminalNoAgent}, ""},
		{"no attribution", self, nil, ""},
	} {
		if got := launchRecordParentDispatch(&dispatchRecords{root: root}, tc.self, tc.a); got != tc.want {
			t.Errorf("%s: parent dispatch = %q; want %q", tc.name, got, tc.want)
		}
	}

	// End to end through the placement dispatch makes: a keyless manager's
	// Claude Code session record places it.
	asKeylessClaude(t, lineageManagerA)
	records := &dispatchRecords{root: root}
	a := launchRecordAttribution(placedAct(records, callerplace.WhoseAct(dispatchCaller(root)), ""))
	if a == nil || a.Session != lineageManagerA {
		t.Fatalf("attribution = %+v; want manager A placed by its session record", a)
	}
	if got := launchRecordParentDispatch(records, self, a); got != lineageManagerADispatch {
		t.Errorf("parent dispatch = %q; want manager A's %q", got, lineageManagerADispatch)
	}
}
