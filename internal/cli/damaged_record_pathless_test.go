package cli

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// A record that holds no path is damaged, also when its session is gone: no command
// runs for the session, the record stays, named with the way out, and the pass
// removes no other instance either. Once the path is written again, the next pass
// runs the workspace's command for it, once, and removals go on.
func TestDamagedRecord_WithoutAPathIsSettledOnceRepaired(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	command, log := onReapLogCommand(t)
	appendOnReapConfig(t, f.root, fmt.Sprintf("command = %q", command))
	record := filepath.Join(workspace.SessionsDir(f.root), besideID+".json")
	writeTestFile(t, record, fmt.Sprintf(`{"session_id":%q,"ephemeral":true}`, besideID))
	runs := func() (n int) {
		for _, r := range onReapRuns(t, log) {
			if strings.HasPrefix(r, besideID+" ") {
				n++
			}
		}
		return n
	}

	// Every pass says it, not only the first.
	for _, pass := range []string{"first", "second"} {
		f.stderr.Reset()
		f.run(t)
		said := f.stderr.String()
		if n := runs(); n != 0 {
			t.Errorf("%s pass: the command ran %d times for a session whose record holds no path:\n%s", pass, n, said)
		}
		if !exists(record) {
			t.Fatalf("%s pass: the damaged record is gone:\n%s", pass, said)
		}
		if !exists(f.inst) {
			t.Fatalf("%s pass: another instance is gone:\n%s", pass, said)
		}
		for _, w := range []string{"session record " + besideID + ".json is damaged", "until it is repaired or moved out", "repair it in .niwa/sessions"} {
			if !strings.Contains(said, w) {
				t.Errorf("%s pass: it doesn't say %q:\n%s", pass, w, said)
			}
		}
	}

	gone := filepath.Join(f.root, "test-ws-gone")
	writeTestFile(t, record, fmt.Sprintf(`{"session_id":%q,"instance_name":"test-ws-gone","instance_path":%q,"ephemeral":true}`, besideID, gone))
	f.run(t)
	f.run(t)
	if n := runs(); n != 1 {
		t.Errorf("the command ran %d times after the repair, want once:\n%s", n, f.stderr.String())
	}
	if exists(record) {
		t.Errorf("the repaired record is still there:\n%s", f.stderr.String())
	}
	if exists(f.inst) {
		t.Errorf("the other instance, whose work is over, is still there after the repair:\n%s", f.stderr.String())
	}
}
