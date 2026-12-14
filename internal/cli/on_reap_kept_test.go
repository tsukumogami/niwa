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

	"github.com/tsukumogami/niwa/internal/workspace"
)

// TestRemoveOwningSessions_KeptSessionSaysWhenOnReapRuns: destroy keeps a
// session that is still running and never runs the on-reap command for it.
// When the workspace declares one, destroy says when it will run (the first
// reap after the session is removed) and which order runs it during the
// destroy (stop the session, then destroy). With no command declared there is
// nothing to say.
func TestRemoveOwningSessions_KeptSessionSaysWhenOnReapRuns(t *testing.T) {
	const note = "on-reap runs for session 11111111 at the first niwa reap after it is removed; to have destroy run it, stop the session first (claude stop 11111111), then destroy"
	for _, declared := range []bool{true, false} {
		t.Run(fmt.Sprintf("declared=%v", declared), func(t *testing.T) {
			root := destroyTestSetup(t, []string{"alpha"})
			instance := filepath.Join(root, "alpha")
			writeTestMapping(t, root, ownerSID, instance, "")
			logPath := filepath.Join(t.TempDir(), "runs.log")
			if declared {
				appendOnReapConfig(t, root, fmt.Sprintf(`command = "echo run >> '%s'"`, logPath))
			}
			installFakeClaudeSessions(t, &fakeClaudeSessions{rows: []claudeSessionRow{{ID: "11111111", SessionID: ownerSID, PID: 4242, Status: "idle"}}})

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
			if _, err := reapWorkspace(root, t.TempDir(), time.Now()); err != nil {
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
// --workspace removes the workspace root after its session step, and the
// kept mapping and the on-reap configuration with it, so no later reap runs
// the command. The note says it won't run instead of promising a reap.
func TestRemoveOwningSessions_KeptSessionUnderWorkspaceDestroy(t *testing.T) {
	root := destroyTestSetup(t, []string{"alpha"})
	instance := filepath.Join(root, "alpha")
	writeTestMapping(t, root, ownerSID, instance, "")
	appendOnReapConfig(t, root, `command = "true"`)
	installFakeClaudeSessions(t, &fakeClaudeSessions{rows: []claudeSessionRow{{ID: "11111111", SessionID: ownerSID, PID: 4242, Status: "idle"}}})

	var out bytes.Buffer
	removeOwningSessionsListed(context.Background(), workspace.NewReporterWithTTY(&out, false), root, []string{instance}, listClaudeSessionsFunc, true)

	got := out.String()
	const want = "on-reap will not run for session 11111111: its record goes with the workspace root; to have destroy run it, stop the session first (claude stop 11111111), then destroy"
	if !strings.Contains(got, want) {
		t.Errorf("workspace destroy kept a running session and did not say the on-reap command won't run:\ngot:\n%s\nwant a line holding:\n%s", got, want)
	}
	if strings.Contains(got, "at the first niwa reap") {
		t.Errorf("workspace destroy promised a reap that can't happen once the root is gone:\n%s", got)
	}
}
