package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// resumedRunID is the id Claude Code lists a resumed session under when the
// resume gave it a new one; the session's mapping still names passSessionID.
const resumedRunID = "99999999-8888-4777-8666-555555555555"

// askFrom asks niwa's removal question about test-ws-pass from root. It
// returns the answer and each check as "<name>: <evidence>".
func askFrom(t *testing.T, root string) (answer, checks string) {
	t.Helper()
	out, errOut, err := runReapCommand(t, root, "--verdict-only", "--json", "test-ws-pass")
	if err != nil {
		t.Fatalf("the question failed: %v\n%s", err, errOut)
	}
	doc := decodeVerdictsStrictly(t, strings.NewReader(out))
	if len(doc.Units) != 1 {
		t.Fatalf("%d units, want 1:\n%s", len(doc.Units), out)
	}
	var lines []string
	for _, c := range doc.Units[0].Checks {
		lines = append(lines, c.Check+": "+c.Evidence)
	}
	return doc.Units[0].Answer, strings.Join(lines, "; ")
}

// destroyFrom runs an unforced niwa destroy of test-ws-pass from root.
func destroyFrom(t *testing.T, root string) (string, error) {
	t.Helper()
	chdirTo(t, root)
	stderr := quietDestroyCmd()
	setDestroyFlags(t, false, false, "")
	err := runDestroy(destroyCmd, []string{"test-ws-pass"})
	return stderr.String(), err
}

// A session Claude Code resumed after it stopped runs again while its job
// state still says stopped. The question and an unforced destroy both hold
// its instance and both name it, whether the listing has the id its mapping
// records or the new one the resume gave it, and wherever in the instance it
// works. Nothing here rests on the process listing, which is empty.
func TestResumedSession_HoldsItsInstance(t *testing.T) {
	for _, tc := range []struct {
		name  string
		runID string
		// in is where in the instance the session works.
		in     string
		marked bool
	}{
		{name: "the id its mapping records", runID: passSessionID},
		{name: "a new id, at the instance root", runID: resumedRunID},
		{name: "a new id, in a unit marked over", runID: resumedRunID, marked: true},
		{name: "a new id, in a repository", runID: resumedRunID, in: "tools/app"},
		{name: "a new id, in a worktree", runID: resumedRunID, in: ".niwa/worktrees/app-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMarkedPass(t, 1, true)
			if tc.marked {
				f.setOver(t, 0)
			}
			cwd := filepath.Join(f.inst, filepath.FromSlash(tc.in))
			if err := os.MkdirAll(cwd, 0o755); err != nil {
				t.Fatal(err)
			}
			f.fake.rows = []claudeSessionRow{{ID: tc.runID[:8], SessionID: tc.runID, Cwd: cwd, PID: 4242, Status: "busy"}}

			answer, checks := askFrom(t, f.root)
			t.Logf("the question answers %s: %s", answer, checks)
			if answer != clidoc.AnswerHeld {
				t.Errorf("removal_answer = %q, want held", answer)
			}
			if !strings.Contains(checks, "session: Claude session "+tc.runID[:8]) {
				t.Errorf("no session item names %s: %s", tc.runID[:8], checks)
			}

			stderr, err := destroyFrom(t, f.root)
			if _, serr := os.Stat(f.inst); serr != nil {
				t.Fatalf("an unforced destroy removed a running session's instance: %v\n%s", serr, stderr)
			}
			if err == nil || !strings.Contains(stderr, "Claude session "+tc.runID[:8]) {
				t.Errorf("destroy's refusal (%v) doesn't name the session %s:\n%s", err, tc.runID[:8], stderr)
			}
		})
	}
}

// runningSessionsIn reads a running session from the listing alone: the mapped
// one wherever it works, any other only inside the instance, and none once the
// session has stopped.
func TestRunningSessionsIn(t *testing.T) {
	inst := filepath.Join(canonicalTempDir(t), "inst")
	if err := os.MkdirAll(inst+"-2", 0o755); err != nil {
		t.Fatal(err)
	}
	mapped := []workspace.SessionMapping{{SessionID: passSessionID, SessionName: "worker", InstancePath: inst}}
	for _, tc := range []struct {
		name string
		rows []claudeSessionRow
		want []string
	}{
		{"the mapped session, working elsewhere", []claudeSessionRow{{SessionID: passSessionID, Cwd: "/", PID: 1}}, []string{passSessionID}},
		{"the mapped session, stopped", []claudeSessionRow{{SessionID: passSessionID, Cwd: inst}}, nil},
		{"another session in the instance", []claudeSessionRow{{SessionID: resumedRunID, Cwd: inst + "/tools/app", Status: "busy"}}, []string{resumedRunID}},
		{"another session there, stopped", []claudeSessionRow{{SessionID: resumedRunID, Cwd: inst}}, nil},
		{"another session in a sibling", []claudeSessionRow{{SessionID: resumedRunID, Cwd: inst + "-2", PID: 1}}, nil},
		{"both, each once", []claudeSessionRow{
			{SessionID: resumedRunID, Cwd: inst, PID: 2},
			{SessionID: passSessionID, Cwd: inst, PID: 1},
		}, []string{passSessionID, resumedRunID}},
		{"one session listed twice", []claudeSessionRow{
			{SessionID: resumedRunID, Cwd: inst, PID: 2},
			{SessionID: resumedRunID, Cwd: inst, PID: 3},
		}, []string{resumedRunID}},
		{"two rows with no session id", []claudeSessionRow{
			{ID: "aaaaaaaa", Cwd: inst, PID: 2},
			{ID: "bbbbbbbb", Cwd: inst, PID: 3},
		}, []string{"", ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, r := range runningSessionsIn(tc.rows, inst, mapped) {
				got = append(got, r.Row.SessionID)
				if r.Mapping.SessionID != r.Row.SessionID {
					t.Errorf("mapping %+v doesn't carry the id of row %+v", r.Mapping, r.Row)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("running in the instance: %v, want %v", got, tc.want)
			}
		})
	}
}

// A running row with no id niwa can print still gives a reason.
func TestRunningSessionReason_NoUsableID(t *testing.T) {
	if got := runningSessionReason(claudeSessionRow{ID: "a b;c", SessionID: "x\x1b[2J"}, workspace.SessionMapping{SessionID: "x\x1b[2J"}); got != "a Claude session with no usable id is still running" {
		t.Errorf("a row with no usable id reads %q", got)
	}
}
