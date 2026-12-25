package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// TestRemoveOwningSessions_KeptSessionSaysWhenOnReapRuns: destroy keeps a
// session that is still running and never runs the on-reap command for it.
// When the workspace declares one, destroy says when it will run (a later
// reap, once the session is removed) and which order runs it during the
// destroy (stop the session, then destroy). With no command declared there is
// nothing to say.
func TestRemoveOwningSessions_KeptSessionSaysWhenOnReapRuns(t *testing.T) {
	const note = "on-reap runs for session 11111111 at a later niwa reap, once it is removed; to have destroy run it, stop the session first with niwa stop 11111111, then destroy"
	for _, declared := range []bool{true, false} {
		t.Run(fmt.Sprintf("declared=%v", declared), func(t *testing.T) {
			root := destroyTestSetup(t, []string{"alpha"})
			instance := filepath.Join(root, "alpha")
			writeTestMapping(t, root, ownerSID, instance, "")
			logPath := filepath.Join(t.TempDir(), "runs.log")
			if declared {
				appendOnReapConfig(t, root, fmt.Sprintf(`command = "echo run >> '%s'"`, logPath))
			}
			installFakeClaudeSessions(t, &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{{ID: "11111111", SessionID: ownerSID, PID: 4242, Status: "idle"}}})

			var out bytes.Buffer
			removeOwningSessions(workspace.NewReporterWithTTY(&out, false), root, []string{instance})

			if runs := onReapRuns(t, logPath); len(runs) != 0 {
				t.Fatalf("the on-reap command ran %d times for a session that is still running", len(runs))
			}
			if !mappingExists(t, root, ownerSID) {
				t.Fatal("a kept session must keep its mapping for the next reap")
			}
			got := out.String()
			if !strings.Contains(got, "kept Claude session 11111111") {
				t.Fatalf("output lacks the kept-session line:\n%s", got)
			}
			if declared && !strings.Contains(got, note) {
				t.Errorf("destroy kept a running session with an on-reap command declared and did not say when the command runs or which order runs it:\ngot:\n%s\nwant a line holding:\n%s", got, note)
			}
			if !declared && strings.Contains(got, "on-reap") {
				t.Errorf("no on-reap command is declared, yet destroy mentions one:\n%s", got)
			}
			if !declared {
				return
			}

			// What the note promises: once destroy has removed the instance
			// and the session is gone, the next reap runs the command once
			// and drops the mapping.
			if err := os.RemoveAll(instance); err != nil {
				t.Fatal(err)
			}
			captureReapStderr(t)
			if _, err := reapWorkspace(root, emptyJobsRoot(t), time.Now()); err != nil {
				t.Fatal(err)
			}
			if runs := onReapRuns(t, logPath); len(runs) != 1 {
				t.Errorf("the reap after the session was removed ran the command %d times, want 1", len(runs))
			}
			if mappingExists(t, root, ownerSID) {
				t.Error("the reap's successful run did not drop the kept mapping")
			}
		})
	}
}

// TestRemoveOwningSessions_KeptSessionUnderWorkspaceDestroy: niwa destroy
// --workspace means to remove the workspace root after its session step, and
// the kept mapping and the on-reap configuration with it. Whether the root
// goes is known only after that removal, so the session step says nothing
// about the command and hands back the kept session's id; the caller then
// says it won't run when the root went, and promises a later reap when the
// root was kept.
func TestRemoveOwningSessions_KeptSessionUnderWorkspaceDestroy(t *testing.T) {
	root := destroyTestSetup(t, []string{"alpha"})
	instance := filepath.Join(root, "alpha")
	writeTestMapping(t, root, ownerSID, instance, "")
	appendOnReapConfig(t, root, `command = "true"`)
	installFakeClaudeSessions(t, &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{{ID: "11111111", SessionID: ownerSID, PID: 4242, Status: "idle"}}})

	var out bytes.Buffer
	reporter := workspace.NewReporterWithTTY(&out, false)
	cc := newClaudeCalls(root)
	defer cc.Close()
	finisher, closeFinisher := newHandFinisher(cc, root, false)
	defer closeFinisher()
	kept, settle, err := removeOwningSessionsListed(context.Background(), reporter, root, []string{instance}, removalpass.ListClaudeSessionsFunc, nil, finisher, true)
	if err != nil {
		t.Fatal(err)
	}
	settleRemovedSessions(root, reporter.Writer(), settle, true)
	if len(kept) != 1 || kept[0] != "11111111" {
		t.Fatalf("kept running sessions = %v, want [11111111]", kept)
	}
	if got := out.String(); strings.Contains(got, "on-reap") {
		t.Errorf("the session step spoke of the on-reap command before the root's removal ran:\n%s", got)
	}

	out.Reset()
	reportKeptOnReap(reporter, "11111111", true)
	const gone = "on-reap will not run for session 11111111: its record went with the workspace root; to have destroy run it, stop the session first with niwa stop 11111111, then destroy"
	if got := out.String(); !strings.Contains(got, gone) {
		t.Errorf("a removed root:\ngot:\n%s\nwant a line holding:\n%s", got, gone)
	}

	out.Reset()
	reportKeptOnReap(reporter, "11111111", false)
	const later = "on-reap runs for session 11111111 at a later niwa reap, once it is removed"
	if got := out.String(); !strings.Contains(got, later) || strings.Contains(got, "will not run") {
		t.Errorf("a kept root:\ngot:\n%s\nwant a line holding:\n%s", got, later)
	}
}
