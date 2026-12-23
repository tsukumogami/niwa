package cli

import (
	"bytes"
	"testing"

	"github.com/tsukumogami/niwa/internal/removalpass"
)

// TestOnReap_OutputIsLabelledWithItsSession: each line the on-reap command
// prints on stdout reaches niwa's output under a niwa-owned label naming the
// reap and the session it ran for, so a reader of a dispatch's stderr can't
// take the command's output for the dispatch's own.
func TestOnReap_OutputIsLabelledWithItsSession(t *testing.T) {
	root := setupHookWorkspace(t, true)
	appendOnReapConfig(t, root, `command = "printf 'closed=1\\nsecond line\\n'; printf 'no newline'"`)
	var buf bytes.Buffer
	step := removalpass.NewOnReapStep(root, &buf)
	if step.Run(removalpass.RemovedSession{SessionID: reapDeadSessionID, ReapKey: reapDeadSessionID}) != removalpass.OnReapSucceeded {
		t.Fatalf("the run failed: %q", buf.String())
	}
	label := "niwa: on-reap for session " + reapDeadSessionID + ": "
	want := label + "closed=1\n" + label + "second line\n" + label + "no newline\n"
	if buf.String() != want {
		t.Fatalf("the on-reap command's output reaches niwa's output with no label naming the reap or its session:\ngot  %q\nwant %q", buf.String(), want)
	}
}
