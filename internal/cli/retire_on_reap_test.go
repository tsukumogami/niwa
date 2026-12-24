package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// keptByOutside writes a file outside the instance's repositories, the way a
// worker leaves a helper script behind, so the outside check keeps the unit.
func (f retireFixture) keptByOutside(t *testing.T) {
	t.Helper()
	writeTestFile(t, filepath.Join(f.inst, "workflow-tool"), "#!/bin/sh\n")
}

// onReapLogged declares an on-reap command that appends the reap key and
// session id it was given to a log and exits status, and returns the log.
func (f retireFixture) onReapLogged(t *testing.T, status int) string {
	t.Helper()
	log := filepath.Join(t.TempDir(), "on-reap.log")
	f.appendConfig(t, fmt.Sprintf("\n[session.on_reap]\ncommand = %q\n",
		fmt.Sprintf(`echo "$NIWA_REAP_KEY $NIWA_SESSION_ID" >> '%s'; echo anchor gone >&2; exit %d`, log, status)))
	return log
}

func readLog(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

// A stopped session retired while a file outside its repositories keeps its
// instance is over all the same: retire runs the on-reap command for it, which
// is what closes the session's anchor, and keeps its record for the reap that
// later removes the instance.
func TestRetire_AKeptUnitStillRunsTheOnReapCommand(t *testing.T) {
	f := newRetireFixture(t, true)
	f.keptByOutside(t)
	log := f.onReapLogged(t, 0)

	out, _, err := f.run(t, "test-ws-pass")
	if err != nil {
		t.Fatalf("retire: %v\nstderr:\n%s", err, f.stderr.String())
	}
	if !strings.HasPrefix(out, "niwa: retired test-ws-pass (marked by a person); kept by outside: ") || !strings.Contains(out, "workflow-tool") {
		t.Fatalf("output %q; want the unit kept by the outside check", out)
	}
	if want := markedDispatchID + " " + passSessionID + "\n"; readLog(t, log) != want {
		t.Fatalf("on-reap log %q; want one run given %q", readLog(t, log), want)
	}
	if want := "niwa: ran the on-reap command for session " + passSessionID + ": its session is over, though its instance is kept\n"; !strings.HasSuffix(out, want) {
		t.Errorf("output %q; want it to end with %q", out, want)
	}
	if _, err := workspace.ReadSessionMapping(f.root, passSessionID); err != nil {
		t.Errorf("the mapping is gone: %v; want it kept for the reap that removes the instance", err)
	}
	if st := f.mark(); st.Kind != removal.MarkValid {
		t.Errorf("mark = %s %q; want it valid for the next pass", st.Kind, st.Reason)
	}
	if len(*f.removed) != 0 || len(f.fake.removed) != 0 {
		t.Errorf("removed %v, claude rm %v; want the unit kept", *f.removed, f.fake.removed)
	}
}

// A run that fails is never reported as success: retire warns, naming the
// session and the command's reason, and keeps the mapping with no failure
// counted, since the reap that removes the instance runs the command again.
func TestRetire_AFailedOnReapRunOnAKeptUnitWarns(t *testing.T) {
	f := newRetireFixture(t, true)
	f.keptByOutside(t)
	f.onReapLogged(t, 3)

	out, _, err := f.run(t, "test-ws-pass")
	if err != nil {
		t.Fatalf("retire: %v", err)
	}
	want := "niwa: warning: the on-reap command didn't succeed for session " + passSessionID + " (exited with status 3: anchor gone), so what it closes for the session is still open"
	if !strings.Contains(out, want) {
		t.Fatalf("output %q; want the warning %q", out, want)
	}
	m, err := workspace.ReadSessionMapping(f.root, passSessionID)
	if err != nil {
		t.Fatalf("the mapping is gone: %v", err)
	}
	if m.OnReapFailures != 0 {
		t.Errorf("on_reap_failures = %d; want none counted for a session not yet removed", m.OnReapFailures)
	}
}

func TestRetire_JSONReportsTheOnReapRunOfAKeptUnit(t *testing.T) {
	f := newRetireFixture(t, true)
	f.keptByOutside(t)
	f.onReapLogged(t, 0)

	out, _, err := f.run(t, "--json", "test-ws-pass")
	if err != nil {
		t.Fatalf("retire: %v", err)
	}
	var doc retireDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	if doc.Removed || len(doc.OnReap) != 1 || doc.OnReap[0].SessionID != passSessionID || !doc.OnReap[0].Succeeded || doc.OnReap[0].Reason != "" {
		t.Fatalf("document %+v; want one successful on-reap run for the session", doc)
	}
}

// A removed unit's on-reap runs once, in the removal's own settle step; retire
// makes no run of its own and reports none.
func TestRetire_ARemovedUnitRunsTheOnReapCommandOnce(t *testing.T) {
	f := newRetireFixture(t, true)
	log := f.onReapLogged(t, 0)

	out, _, err := f.run(t, "test-ws-pass")
	if err != nil {
		t.Fatalf("retire: %v", err)
	}
	if out != "niwa: retired test-ws-pass and removed it\n" {
		t.Fatalf("output %q; want only the removal line", out)
	}
	if n := strings.Count(readLog(t, log), "\n"); n != 1 {
		t.Errorf("on-reap ran %d times; want once", n)
	}
}

// With no on-reap command declared there is nothing to run and nothing to say.
func TestRetire_AKeptUnitWithNoOnReapCommandPrintsNoRunLine(t *testing.T) {
	f := newRetireFixture(t, true)
	f.keptByOutside(t)

	out, _, err := f.run(t, "test-ws-pass")
	if err != nil {
		t.Fatalf("retire: %v", err)
	}
	if strings.Contains(out, "on-reap") {
		t.Fatalf("output %q; want no on-reap line", out)
	}
}

// A session that started working again by the time retire would run the
// command gets no run: the command would close a running session's anchor.
func TestEndRetiredSessions_AWorkingSessionGetsNoRun(t *testing.T) {
	f := newRetireFixture(t, true)
	log := f.onReapLogged(t, 0)
	state := filepath.Join(f.jobsDir, passSessionID[:8], "state.json")
	writeTestFile(t, state, fmt.Sprintf(`{"sessionId":%q,"template":"bg","state":"working","tempo":"active"}`, passSessionID))
	if err := os.Chmod(state, 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := workspace.ReadSessionMapping(f.root, passSessionID)
	if err != nil {
		t.Fatal(err)
	}
	ends := endRetiredSessions(f.root, removalpass.ReapTarget{SessionID: passSessionID, InstancePath: f.inst, Agent: m.Agent, Mapping: m}, f.jobsDir)
	if len(ends) != 1 || ends[0].Ran || !strings.HasPrefix(ends[0].Reason, "not run: ") {
		t.Fatalf("ends %+v; want one not run", ends)
	}
	if got := readLog(t, log); got != "" {
		t.Errorf("on-reap ran (%q); want no run for a working session", got)
	}
}
