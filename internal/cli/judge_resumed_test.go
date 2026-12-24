package cli

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// resumedRunID is the id Claude Code lists a resumed session under when the
// resume gave it a new one; the session's mapping still names passSessionID.
const resumedRunID = "99999999-8888-4777-8666-555555555555"

// spelledRoot returns another path to the workspace root: the root itself
// for "", a symlink to it for "symlink", or the root with its last part in
// upper case for "case", which skips where the file system tells cases apart.
func spelledRoot(t *testing.T, root, how string) string {
	t.Helper()
	switch how {
	case "symlink":
		link := filepath.Join(canonicalTempDir(t), "link")
		if err := os.Symlink(root, link); err != nil {
			t.Fatal(err)
		}
		return link
	case "case":
		upper := filepath.Join(filepath.Dir(root), strings.ToUpper(filepath.Base(root)))
		if _, err := os.Stat(upper); err != nil {
			notSpelledHere(t, err)
		}
		return upper
	}
	return root
}

// askFrom asks niwa's removal question about test-ws-pass with root, as it is
// spelled, for the working directory. It returns the answer and each check as
// "<name>: <evidence>".
func askFrom(t *testing.T, root string) (answer, checks string) {
	t.Helper()
	t.Setenv("PWD", root)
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

// destroyFrom runs an unforced niwa destroy of test-ws-pass with root, as it
// is spelled, for the working directory.
func destroyFrom(t *testing.T, root string) (string, error) {
	t.Helper()
	chdirTo(t, root)
	// os.Getwd answers $PWD when it names the working directory, which is
	// how a shell hands niwa a path that goes through a symlink.
	t.Setenv("PWD", root)
	stderr := quietDestroyCmd()
	setDestroyFlags(t, false, false, "")
	err := runDestroy(destroyCmd, []string{"test-ws-pass"})
	return stderr.String(), err
}

// A session Claude Code resumed after it stopped runs again while its job
// state still says stopped. The reap leaves its instance, and the question and
// an unforced destroy both hold
// its instance and both name it, whether the listing has the id its mapping
// records or the new one the resume gave it, wherever in the instance it
// works, and however the paths to the instance are spelled. Nothing here
// rests on the process listing, which is empty.
func TestResumedSession_HoldsItsInstance(t *testing.T) {
	for _, tc := range []struct {
		name  string
		runID string
		// in is where in the instance the session works.
		in string
		// rowRoot and askRoot spell the workspace root in the session's
		// listed directory and in the command's working directory.
		rowRoot, askRoot string
		marked           bool
	}{
		{name: "the id its mapping records", runID: passSessionID},
		{name: "a new id, at the instance root", runID: resumedRunID},
		{name: "a new id, in a unit marked over", runID: resumedRunID, marked: true},
		{name: "a new id, in a repository", runID: resumedRunID, in: "tools/app"},
		{name: "a new id, in a worktree", runID: resumedRunID, in: ".niwa/worktrees/app-1"},
		{name: "a new id, listed through a symlink", runID: resumedRunID, in: "tools/app", rowRoot: "symlink"},
		{name: "a new id, listed in another case", runID: resumedRunID, in: "tools/app", rowRoot: "case"},
		{name: "a new id, asked through a symlink", runID: resumedRunID, askRoot: "symlink"},
		{name: "a new id, asked in another case", runID: resumedRunID, askRoot: "case"},
		{name: "the recorded id, asked through a symlink", runID: passSessionID, askRoot: "symlink"},
		{name: "the recorded id, asked in another case", runID: passSessionID, askRoot: "case"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMarkedPass(t, 1, true)
			if tc.marked {
				f.setOver(t, 0)
			}
			cwd := filepath.Join(spelledRoot(t, f.root, tc.rowRoot), "test-ws-pass", filepath.FromSlash(tc.in))
			if err := os.MkdirAll(cwd, 0o755); err != nil {
				t.Fatal(err)
			}
			f.fake.rows = []removalpass.ClaudeSessionRow{{ID: tc.runID[:8], SessionID: tc.runID, Cwd: cwd, PID: 4242, Status: "busy"}}
			askRoot := spelledRoot(t, f.root, tc.askRoot)

			answer, checks := askFrom(t, askRoot)
			t.Logf("the question answers %s: %s", answer, checks)
			if answer != clidoc.AnswerHeld {
				t.Errorf("removal_answer = %q, want held", answer)
			}
			if !strings.Contains(checks, "session: Claude session "+tc.runID[:8]) {
				t.Errorf("no session item names %s: %s", tc.runID[:8], checks)
			}

			stderr, err := destroyFrom(t, askRoot)
			if _, serr := os.Stat(f.inst); serr != nil {
				t.Fatalf("an unforced destroy removed a running session's instance: %v\n%s", serr, stderr)
			}
			if err == nil || !strings.Contains(stderr, "Claude session "+tc.runID[:8]) {
				t.Errorf("destroy's refusal (%v) doesn't name the session %s:\n%s", err, tc.runID[:8], stderr)
			}

			// The reap is ready to take a unit whose work is over; it makes
			// the same reading of the listing.
			f.setOver(t, 0)
			f.run(t)
			if _, serr := os.Stat(f.inst); serr != nil {
				t.Errorf("the reap removed a running session's instance: %v\n%s", serr, f.stderr.String())
			}
		})
	}
}

// A session listing that can't be read keeps the instance, with that as the
// reason, for the question and an unforced destroy alike, however the path to
// the workspace is spelled.
func TestResumedSession_AnUnreadableListingKeeps(t *testing.T) {
	for _, how := range []string{"", "symlink", "case"} {
		t.Run("asked through "+how, func(t *testing.T) {
			f := newMarkedPass(t, 0, true)
			f.fake.rows, f.fake.listErr = nil, errors.New("claude agents: exit status 2")
			askRoot := spelledRoot(t, f.root, how)

			const want = "could not list Claude Code's sessions"
			answer, checks := askFrom(t, askRoot)
			if answer != clidoc.AnswerCouldNotCheck || !strings.Contains(checks, "session: "+want) {
				t.Errorf("the question answers %s: %s", answer, checks)
			}
			stderr, err := destroyFrom(t, askRoot)
			if _, serr := os.Stat(f.inst); serr != nil {
				t.Fatalf("an unforced destroy removed an instance it couldn't check: %v\n%s", serr, stderr)
			}
			if err == nil || !strings.Contains(stderr, want) {
				t.Errorf("destroy's refusal (%v) doesn't say the listing failed:\n%s", err, stderr)
			}
		})
	}
}

// removalpass.RunningSessionsIn reads a running session from the listing alone: the mapped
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
		rows []removalpass.ClaudeSessionRow
		want []string
	}{
		{"the mapped session, working elsewhere", []removalpass.ClaudeSessionRow{{SessionID: passSessionID, Cwd: "/", PID: 1}}, []string{passSessionID}},
		{"the mapped session, stopped", []removalpass.ClaudeSessionRow{{SessionID: passSessionID, Cwd: inst}}, nil},
		{"another session in the instance", []removalpass.ClaudeSessionRow{{SessionID: resumedRunID, Cwd: inst + "/tools/app", Status: "busy"}}, []string{resumedRunID}},
		{"another session there, stopped", []removalpass.ClaudeSessionRow{{SessionID: resumedRunID, Cwd: inst}}, nil},
		{"another session in a sibling", []removalpass.ClaudeSessionRow{{SessionID: resumedRunID, Cwd: inst + "-2", PID: 1}}, nil},
		{"both, each once", []removalpass.ClaudeSessionRow{
			{SessionID: resumedRunID, Cwd: inst, PID: 2},
			{SessionID: passSessionID, Cwd: inst, PID: 1},
		}, []string{passSessionID, resumedRunID}},
		{"one session listed twice", []removalpass.ClaudeSessionRow{
			{SessionID: resumedRunID, Cwd: inst, PID: 2},
			{SessionID: resumedRunID, Cwd: inst, PID: 3},
		}, []string{resumedRunID}},
		{"two rows with no session id", []removalpass.ClaudeSessionRow{
			{ID: "aaaaaaaa", Cwd: inst, PID: 2},
			{ID: "bbbbbbbb", Cwd: inst, PID: 3},
		}, []string{"", ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, r := range removalpass.RunningSessionsIn(tc.rows, inst, mapped) {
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
	if got := removalpass.RunningSessionReason(removalpass.ClaudeSessionRow{ID: "a b;c", SessionID: "x\x1b[2J"}, workspace.SessionMapping{SessionID: "x\x1b[2J"}); got != "a Claude session with no usable id is still running" {
		t.Errorf("a row with no usable id reads %q", got)
	}
}
