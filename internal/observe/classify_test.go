package observe

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/observe/sources"
)

const sessA = "aaaaaaaa-1111-4111-8111-111111111111"

func TestClassify(t *testing.T) {
	row := func(pid int, status, state string) runner.Row {
		return runner.Row{ID: "aaaaaaaa", SessionID: sessA, PID: pid, Status: status, State: state}
	}
	for name, tc := range map[string]struct {
		snap   Snapshot
		class  Class
		reason string
	}{
		"busy live row":         {Snapshot{Session: sessA, Rows: []runner.Row{row(4242, "busy", "working")}}, ClassWorking, ReasonBusyLivePID},
		"busy, any state":       {Snapshot{Session: sessA, Rows: []runner.Row{row(4242, "busy", "done")}}, ClassWorking, ReasonBusyLivePID},
		"stopped row":           {Snapshot{Session: sessA, Rows: []runner.Row{row(0, "", "stopped")}}, ClassCantTell, ReasonNoLiveProcess},
		"done row, tree unread": {Snapshot{Session: sessA, Rows: []runner.Row{row(0, "", "done")}}, ClassCantTell, ReasonTreeUnreadable},
		"done row, tree unreadable": {Snapshot{Session: sessA, Rows: []runner.Row{row(0, "", "done")}, Tree: TreeUnreadable, TurnEnd: sources.TurnEndClean},
			ClassCantTell, ReasonTreeUnreadable},
		"finished": {Snapshot{Session: sessA, Rows: []runner.Row{row(0, "", "done")}, Tree: TreeQuiet, TurnEnd: sources.TurnEndClean},
			ClassFinished, ReasonDoneQuietTree},
		"done, quiet, no clean turn end": {Snapshot{Session: sessA, Rows: []runner.Row{row(0, "", "done")}, Tree: TreeQuiet, TurnEnd: sources.TurnEndNotClean},
			ClassCantTell, ReasonNoCleanTurnEnd},
		"done, quiet, transcript unreadable": {Snapshot{Session: sessA, Rows: []runner.Row{row(0, "", "done")}, Tree: TreeQuiet, TurnEnd: sources.TurnEndUnreadable},
			ClassCantTell, ReasonTranscriptUnreadable},
		"done, quiet, transcript unread": {Snapshot{Session: sessA, Rows: []runner.Row{row(0, "", "done")}, Tree: TreeQuiet},
			ClassCantTell, ReasonTranscriptUnreadable},
		"done, tree busy": {Snapshot{Session: sessA, Rows: []runner.Row{row(0, "", "done")}, Tree: TreeBusy, TurnEnd: sources.TurnEndClean},
			ClassCantTell, ReasonTreeBusy},
		"stopped, tree busy": {Snapshot{Session: sessA, Rows: []runner.Row{row(0, "", "stopped")}, Tree: TreeBusy},
			ClassCantTell, ReasonTreeBusy},
		"stopped, tree quiet": {Snapshot{Session: sessA, Rows: []runner.Row{row(0, "", "stopped")}, Tree: TreeQuiet, TurnEnd: sources.TurnEndClean},
			ClassCantTell, ReasonNoLiveProcess},
		"done with a pid, no status": {Snapshot{Session: sessA, Rows: []runner.Row{row(4242, "", "done")}, Tree: TreeQuiet, TurnEnd: sources.TurnEndClean},
			ClassCantTell, ReasonNoLiveProcess},
		"done with a status, no pid": {Snapshot{Session: sessA, Rows: []runner.Row{row(0, "idle", "done")}, Tree: TreeQuiet, TurnEnd: sources.TurnEndClean},
			ClassCantTell, ReasonNoLiveProcess},
		"busy live row ignores a tree": {Snapshot{Session: sessA, Rows: []runner.Row{row(4242, "busy", "working")}, Tree: TreeBusy},
			ClassWorking, ReasonBusyLivePID},
		"busy with no pid":   {Snapshot{Session: sessA, Rows: []runner.Row{row(0, "busy", "working")}}, ClassCantTell, ReasonNoLiveProcess},
		"negative pid":       {Snapshot{Session: sessA, Rows: []runner.Row{row(-1, "busy", "working")}}, ClassCantTell, ReasonNoLiveProcess},
		"pid, no status":     {Snapshot{Session: sessA, Rows: []runner.Row{row(4242, "", "working")}}, ClassCantTell, ReasonNoLiveProcess},
		"idle":               {Snapshot{Session: sessA, Rows: []runner.Row{row(4242, "idle", "working")}}, ClassCantTell, ReasonNotClassifiedYet},
		"waiting":            {Snapshot{Session: sessA, Rows: []runner.Row{{SessionID: sessA, PID: 9, Status: "waiting", WaitingFor: "permission prompt"}}}, ClassCantTell, ReasonNotClassifiedYet},
		"unknown status":     {Snapshot{Session: sessA, Rows: []runner.Row{row(4242, "thinking", "working")}}, ClassCantTell, ReasonUnknownStatus},
		"no row":             {Snapshot{Session: sessA}, ClassCantTell, ReasonNoRow},
		"duplicate rows":     {Snapshot{Session: sessA, Rows: []runner.Row{row(1, "busy", "working"), row(2, "busy", "working")}}, ClassCantTell, ReasonDuplicateRows},
		"unreadable listing": {Snapshot{Session: sessA, ListingUnreadable: true, Rows: []runner.Row{row(4242, "busy", "working")}}, ClassCantTell, ReasonListingUnreadable},
		"unusable field":     {Snapshot{Session: sessA, Rows: []runner.Row{{SessionID: sessA, PID: 4242, Status: "busy", Unusable: true}}}, ClassCantTell, ReasonUnusableField},
		"unusable stopped row": {Snapshot{Session: sessA, Rows: []runner.Row{{SessionID: sessA, State: "done", Unusable: true}}, Tree: TreeQuiet, TurnEnd: sources.TurnEndClean},
			ClassCantTell, ReasonUnusableField},
	} {
		t.Run(name, func(t *testing.T) {
			got := Classify(tc.snap)
			if got.Class != tc.class || got.Reason != tc.reason {
				t.Fatalf("Classify = %q / %q, want %q / %q", got.Class, got.Reason, tc.class, tc.reason)
			}
			if got.Would != tc.class.Would() {
				t.Fatalf("would = %q, want %q", got.Would, tc.class.Would())
			}
			if got.Reason == "" {
				t.Fatal("a reading with no reason")
			}
		})
	}
}

// TestClassifyGivesNoStopClassFromTheListing holds the classifier to working
// and can't tell for every row shape the listing can carry: no stop class is
// read from the listing alone.
func TestClassifyGivesNoStopClassFromTheListing(t *testing.T) {
	for _, pid := range []int{-1, 0, 1, 4242} {
		for _, status := range []string{"", "busy", "idle", "waiting", "stopped", "done", "BUSY"} {
			for _, state := range []string{"", "done", "stopped", "working", "blocked", "crashed"} {
				for _, waiting := range []string{"", "permission prompt", "input needed", "weird"} {
					r := Classify(Snapshot{Session: sessA, Rows: []runner.Row{{SessionID: sessA, PID: pid, Status: status, State: state, WaitingFor: waiting}}})
					want := ClassCantTell
					if pid > 0 && status == "busy" {
						want = ClassWorking
					}
					if r.Class != want {
						t.Fatalf("pid %d status %q state %q waitingFor %q: %q, want %q", pid, status, state, waiting, r.Class, want)
					}
				}
			}
		}
	}
}

// TestClassifyFinishedNeedsEveryPiece holds finished to the class table's
// evidence: state done, no live pid, a clean turn end and a quiet tree, every
// one of them. Any other combination is never finished, and a busy tree on a
// row with no live process is always tree-busy.
func TestClassifyFinishedNeedsEveryPiece(t *testing.T) {
	trees := []Tree{TreeUnread, TreeQuiet, TreeBusy, TreeUnreadable}
	ends := []sources.TurnEnd{sources.TurnEndUnread, sources.TurnEndClean, sources.TurnEndNotClean, sources.TurnEndUnreadable}
	for _, pid := range []int{-1, 0, 4242} {
		for _, status := range []string{"", "busy", "idle"} {
			for _, state := range []string{"", "done", "stopped", "working"} {
				for _, tree := range trees {
					for _, end := range ends {
						row := runner.Row{SessionID: sessA, PID: pid, Status: status, State: state}
						r := Classify(Snapshot{Session: sessA, Rows: []runner.Row{row}, Tree: tree, TurnEnd: end})
						wantFinished := pid == 0 && status == "" && state == "done" && tree == TreeQuiet && end == sources.TurnEndClean
						if (r.Class == ClassFinished) != wantFinished {
							t.Fatalf("pid %d status %q state %q tree %q turn end %q: %q", pid, status, state, tree, end, r.Class)
						}
						if (pid <= 0 || status == "") && tree == TreeBusy && r.Reason != ReasonTreeBusy {
							t.Fatalf("pid %d status %q state %q with a busy tree: %q", pid, status, state, r.Reason)
						}
					}
				}
			}
		}
	}
}

func TestClassifyRecordsTheTreeAndTurnEnd(t *testing.T) {
	r := Classify(Snapshot{Session: sessA, Rows: []runner.Row{{ID: "aaaaaaaa", SessionID: sessA, State: "done"}}, Tree: TreeQuiet, TurnEnd: sources.TurnEndClean})
	want := Sources{ID: "aaaaaaaa", State: "done", Tree: TreeQuiet, TurnEnd: sources.TurnEndClean}
	if r.Sources != want {
		t.Fatalf("sources = %+v, want %+v", r.Sources, want)
	}
	// A live row records neither, whatever the snapshot carries.
	r = Classify(Snapshot{Session: sessA, Rows: []runner.Row{{SessionID: sessA, PID: 3, Status: "busy"}}, Tree: TreeBusy, TurnEnd: sources.TurnEndClean})
	if r.Sources.Tree != TreeUnread || r.Sources.TurnEnd != sources.TurnEndUnread {
		t.Fatalf("a live row recorded %+v", r.Sources)
	}
}

func TestClassifyKeepsTheDecisiveSources(t *testing.T) {
	r := Classify(Snapshot{Session: sessA, Rows: []runner.Row{{ID: "aaaaaaaa", SessionID: sessA, PID: 7, Status: "waiting", State: "blocked", WaitingFor: "dialog open"}}})
	want := Sources{ID: "aaaaaaaa", PID: 7, Status: "waiting", State: "blocked", WaitingFor: "dialog open"}
	if r.Sources != want {
		t.Fatalf("sources = %+v, want %+v", r.Sources, want)
	}
	if r := Classify(Snapshot{Session: sessA, ListingUnreadable: true}); r.Sources != (Sources{}) {
		t.Fatalf("an unreadable listing kept sources %+v", r.Sources)
	}
}
