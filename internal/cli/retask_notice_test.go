package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// noticeRecordDoc is the worker's authority record as dispatch wrote it:
// merge-pr held, close-issue under the ceiling and not held.
const noticeRecordDoc = `{
  "schema": "niwa.authority.record/v1",
  "record": true,
  "dispatch_id": "` + resumeTestDispatchID + `",
  "parent_session_id": "",
  "parent_dispatch_id": "",
  "parent_dispatch_source": "none",
  "level": "autonomous",
  "level_source": "workspace",
  "level_ceiling": "autonomous",
  "level_ceiling_source": "workspace",
  "grant_ceiling": ["merge-pr", "close-issue"],
  "grant_ceiling_source": "workspace",
  "roles": [],
  "grant": [{"authority": "merge-pr", "sources": ["dispatch"]}],
  "unknown_grant": [],
  "dispatch": "allowed",
  "dispatch_source": "root-share",
  "mcp_servers": [],
  "mcp_servers_source": "root-share"
}`

// writeChangedRecord writes the worker's record to both copies with one
// change pending: close-issue added by a person.
func writeChangedRecord(t *testing.T, rf *retaskFixture) {
	t.Helper()
	// The notice names what the session holds now as the live resolver
	// reads it, so the workspace declares the ceiling the record was
	// dispatched under.
	cfg := filepath.Join(rf.root, ".niwa", "workspace.toml")
	f, err := os.OpenFile(cfg, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("\n[authority]\nlevel = \"autonomous\"\nceiling = [\"merge-pr\", \"close-issue\"]\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	rec, err := authority.ParseRecord([]byte(noticeRecordDoc))
	if err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteAuthorityRecord(rf.instancePath(), rec); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteAuthorityCopy(rf.root, rec); err != nil {
		t.Fatal(err)
	}
	err = workspace.RewriteAuthorityRecord(rf.root, rf.instancePath(), resumeTestDispatchID, func(r *authority.Record) error {
		_, err := authority.Apply(r, authority.ChangeRequest{Add: []authority.Authority{"close-issue"}},
			time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC), authority.Actor{Kind: authority.ActorPerson, Via: authority.ViaTerminal})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// noticed reads change.noticed from both copies, failing when they differ.
func noticed(t *testing.T, rf *retaskFixture) int {
	t.Helper()
	cp, found, err := workspace.ReadAuthorityCopy(rf.root, resumeTestDispatchID)
	if err != nil || !found {
		t.Fatalf("root copy: found %v, %v", found, err)
	}
	inst, _, err := workspace.ReadAuthorityRecord(rf.instancePath())
	if err != nil {
		t.Fatal(err)
	}
	if cp.Change == nil || inst.Change == nil {
		t.Fatal("a copy has no change member")
	}
	if cp.Change.Noticed != inst.Change.Noticed {
		t.Fatalf("noticed is %d in the root copy and %d in the instance's", cp.Change.Noticed, inst.Change.Noticed)
	}
	return cp.Change.Noticed
}

// A retask wake carries a pending notice ahead of its prompt, once.
func TestRetaskCarriesAPendingNoticeOnce(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	writeChangedRecord(t, rf)
	if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
		t.Fatalf("retask: %v\nstderr:\n%s", err, stderr)
	}
	wakes := wakeCalls(rf.stubCalls(t))
	if len(wakes) != 1 {
		t.Fatalf("%d wakes, want 1", len(wakes))
	}
	task := wakes[0][len(wakes[0])-1]
	if !strings.HasPrefix(task, "niwa changed the authority this session holds.") ||
		!strings.Contains(task, "Authorities held now: merge-pr, close-issue") ||
		!strings.HasSuffix(task, "\n\n"+retaskTestPrompt) {
		t.Errorf("the wake's task doesn't carry the notice ahead of the prompt:\n%s", task)
	}
	if n := noticed(t, rf); n != 1 {
		t.Errorf("noticed = %d after the wake, want 1", n)
	}

	// The next retask carries the prompt alone.
	rf.resetLog(t)
	if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
		t.Fatalf("second retask: %v\nstderr:\n%s", err, stderr)
	}
	wakes = wakeCalls(rf.stubCalls(t))
	if len(wakes) != 1 || wakes[0][len(wakes[0])-1] != retaskTestPrompt {
		t.Errorf("the second wake carried %q, want the prompt alone", wakes)
	}
}

// A wake that isn't confirmed leaves the notice pending.
func TestRetaskRollsBackTheNoticeOnAnUnconfirmedWake(t *testing.T) {
	var delivered int
	prev := retaskDelivererFor
	retaskDelivererFor = func(agentplan.LaunchSpec) deliverer {
		return testDeliverer{accepts: func(workerState, string) bool { return true }, delivered: &delivered}
	}
	t.Cleanup(func() { retaskDelivererFor = prev })
	shortenRetaskBounds(t, 5*time.Second, 200*time.Millisecond)

	rf := newRetaskFixture(t, nil)
	writeChangedRecord(t, rf)
	_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
	assertRefusal(t, err, resumeTestInstance, retaskWakeUnconfirmed)
	if delivered != 1 {
		t.Fatalf("delivered %d times, want 1", delivered)
	}
	if n := noticed(t, rf); n != 0 {
		t.Errorf("noticed = %d after an unconfirmed wake, want it rolled back to 0", n)
	}
}

// A record that can't be rewritten doesn't stop a retask: the prompt goes
// alone and the notice stays pending for a later wake.
func TestRetaskWithAnUnwritableRecordSendsThePromptAlone(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	writeChangedRecord(t, rf)
	prev := rewriteAuthorityRecordFunc
	rewriteAuthorityRecordFunc = func(string, string, string, func(*authority.Record) error) error {
		return workspace.ErrAuthorityRecordBusy
	}
	t.Cleanup(func() { rewriteAuthorityRecordFunc = prev })
	if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
		t.Fatalf("retask: %v\nstderr:\n%s", err, stderr)
	}
	wakes := wakeCalls(rf.stubCalls(t))
	if len(wakes) != 1 || wakes[0][len(wakes[0])-1] != retaskTestPrompt {
		t.Errorf("the wake carried %q, want the prompt alone", wakes)
	}
	if n := noticed(t, rf); n != 0 {
		t.Errorf("noticed = %d, want 0", n)
	}
}

func TestNoticeTask(t *testing.T) {
	for _, tc := range []struct{ kind, notice, prompt, want string }{
		{retaskCallerCLI, "", "P", "P"},
		{retaskCallerCLI, "N", "P", "N\n\nP"},
		{retaskCallerObserve, "N", "P", "N\n\nP"},
		{retaskCallerAuthorityChange, "N", "", "N"},
	} {
		if got := noticeTask(tc.kind, tc.notice, tc.prompt); got != tc.want {
			t.Errorf("noticeTask(%q, %q, %q) = %q, want %q", tc.kind, tc.notice, tc.prompt, got, tc.want)
		}
	}
	if errors.Is(errNothingPending, workspace.ErrAuthorityRecordBusy) {
		t.Error("errNothingPending must stay its own error")
	}
}

// A wake whose ledger entry can't be written isn't sent, and its notice stays
// pending.
func TestRetaskRollsBackTheNoticeWhenTheLedgerRefuses(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	writeChangedRecord(t, rf)
	holdStateLock(t, rf.root, resumeTestSessionID)
	_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
	assertRefusal(t, err, resumeTestInstance, retaskConcurrency)
	if n := noticed(t, rf); n != 0 {
		t.Errorf("noticed = %d after a refused ledger entry, want 0", n)
	}
}

// niwa authority change's wake carries the notice alone, and a second one
// with nothing pending stops nothing and wakes nothing.
func TestRetaskAuthorityChangeCallerCarriesTheNoticeAlone(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	writeChangedRecord(t, rf)
	wake := func() error {
		v, err := resolveRetaskTarget(rf.root, resumeTestSessionID)
		if err != nil {
			t.Fatal(err)
		}
		_, err = retaskCore(context.Background(), v, retaskCaller{Kind: retaskCallerAuthorityChange, Target: resumeTestSessionID})
		return err
	}
	if err := wake(); err != nil {
		t.Fatalf("wake: %v", err)
	}
	wakes := wakeCalls(rf.stubCalls(t))
	if len(wakes) != 1 {
		t.Fatalf("%d wakes, want 1", len(wakes))
	}
	task := wakes[0][len(wakes[0])-1]
	if !strings.HasPrefix(task, "niwa changed the authority this session holds.") || strings.Contains(task, "\n\n") {
		t.Errorf("the wake's task isn't the notice alone:\n%s", task)
	}
	if n := noticed(t, rf); n != 1 {
		t.Errorf("noticed = %d, want 1", n)
	}

	rf.resetLog(t)
	err := wake()
	var wr *workerRefusal
	if !errors.As(err, &wr) || wr.State != retaskNoticeDelivered {
		t.Fatalf("second wake: err = %v, want %s", err, retaskNoticeDelivered)
	}
	rf.assertNoAction(t)
}

// A live session whose turn has ended, though Claude Code left its job state
// at working, is idle to niwa authority change's wake too: it is told, not
// refused as busy (#1168).
func TestRetaskAuthorityChangeCallerTellsASessionWhoseTurnEnded(t *testing.T) {
	rf := newRetaskFixture(t, endedWorkingWorker)
	writeChangedRecord(t, rf)
	v, err := resolveRetaskTarget(rf.root, resumeTestSessionID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := retaskCore(context.Background(), v, retaskCaller{Kind: retaskCallerAuthorityChange, Target: resumeTestSessionID}); err != nil {
		t.Fatalf("wake: %v; want the session told", err)
	}
	if n := noticed(t, rf); n != 1 {
		t.Errorf("noticed = %d, want 1", n)
	}
}
