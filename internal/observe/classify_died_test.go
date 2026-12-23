package observe

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/observe/sources"
)

// TestKilledMidTurnIsProcessDied is the reading a pass takes of a dispatched
// session whose process was killed mid-turn: the runner writes no settle for
// it, so the row keeps state working with no pid and no status, the daemon
// log's last word on the job is its claim, and no process is left in the
// instance, though the watcher saw the session run since the job's last
// settle. Whether the runner relaunches the session later or not, that stop
// is a process that died. The same row for a session not seen live since its
// last settle is a launch with no process yet, and stays can't tell.
func TestKilledMidTurnIsProcessDied(t *testing.T) {
	for _, end := range []sources.TurnEnd{sources.TurnEndNotClean, sources.TurnEndClean} {
		snap := Snapshot{Session: sessA, Rows: one(row(0, "", "working")), Tree: quiet, TurnEnd: end, Daemon: sources.DaemonRunning, SeenLive: true}
		got := Classify(snap)
		if got.Class != ClassProcessDied {
			t.Fatalf("turn end %q: class %q, reason %s; want %q", end, got.Class, got.Reason, ClassProcessDied)
		}
		snap.SeenLive = false
		if got := Classify(snap); got.Class != ClassCantTell || got.Reason != ReasonDaemonRunning {
			t.Fatalf("turn end %q, not seen live: %q / %s, want can't tell / %s", end, got.Class, got.Reason, ReasonDaemonRunning)
		}
	}
}
