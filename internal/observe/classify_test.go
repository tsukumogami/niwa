package observe

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/observe/runner"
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
		"busy live row":      {Snapshot{Session: sessA, Rows: []runner.Row{row(4242, "busy", "working")}}, ClassWorking, ReasonBusyLivePID},
		"busy, any state":    {Snapshot{Session: sessA, Rows: []runner.Row{row(4242, "busy", "done")}}, ClassWorking, ReasonBusyLivePID},
		"stopped row":        {Snapshot{Session: sessA, Rows: []runner.Row{row(0, "", "stopped")}}, ClassCantTell, ReasonNoLiveProcess},
		"done row":           {Snapshot{Session: sessA, Rows: []runner.Row{row(0, "", "done")}}, ClassCantTell, ReasonNoLiveProcess},
		"busy with no pid":   {Snapshot{Session: sessA, Rows: []runner.Row{row(0, "busy", "working")}}, ClassCantTell, ReasonNoLiveProcess},
		"negative pid":       {Snapshot{Session: sessA, Rows: []runner.Row{row(-1, "busy", "working")}}, ClassCantTell, ReasonNoLiveProcess},
		"pid, no status":     {Snapshot{Session: sessA, Rows: []runner.Row{row(4242, "", "working")}}, ClassCantTell, ReasonNoLiveProcess},
		"idle":               {Snapshot{Session: sessA, Rows: []runner.Row{row(4242, "idle", "working")}}, ClassCantTell, ReasonNotClassifiedYet},
		"waiting":            {Snapshot{Session: sessA, Rows: []runner.Row{{SessionID: sessA, PID: 9, Status: "waiting", WaitingFor: "permission prompt"}}}, ClassCantTell, ReasonNotClassifiedYet},
		"unknown status":     {Snapshot{Session: sessA, Rows: []runner.Row{row(4242, "thinking", "working")}}, ClassCantTell, ReasonUnknownStatus},
		"no row":             {Snapshot{Session: sessA}, ClassCantTell, ReasonNoRow},
		"duplicate rows":     {Snapshot{Session: sessA, Rows: []runner.Row{row(1, "busy", "working"), row(2, "busy", "working")}}, ClassCantTell, ReasonDuplicateRows},
		"unreadable listing": {Snapshot{Session: sessA, ListingUnreadable: true, Rows: []runner.Row{row(4242, "busy", "working")}}, ClassCantTell, ReasonListingUnreadable},
		"unusable field":     {Snapshot{Session: sessA, Rows: []runner.Row{{SessionID: sessA, PID: 4242, Status: "busy", Unusable: "state"}}}, ClassCantTell, ReasonUnusableField},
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
