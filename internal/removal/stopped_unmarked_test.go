package removal

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

// stoppedUnmarkedText is the evidence a stopped unit with no retire mark has
// always kept with, written out so that a change to it is seen.
const stoppedUnmarkedText = "its session is stopped and it carries no retire mark"

// A stopped unit with no retire mark keeps with a reason of its own, first and
// with its evidence unchanged, and what the look at the processes finds, or
// that it couldn't look, is a check beside it with no reason. The unit is held
// in every case, a listing that failed included.
func TestStoppedUnmarkedListsTheProcessesBesideItsReason(t *testing.T) {
	f := newFixture(t)
	inside := Process{PID: 4242, Cwd: filepath.Join(f.instance, "tools")}
	helper := Process{PID: 99, Start: pidStart, Cwd: f.instance}
	cases := map[string]struct {
		listing *Listing
		helpers []PidRecord
		beside  string // the second check's evidence, none when empty
		class   KeepClass
	}{
		"nothing inside":      {listing: &Listing{}},
		"a process elsewhere": {listing: &Listing{Procs: []Process{{PID: 4242, Cwd: f.home}}}},
		"a registered helper": {listing: &Listing{Procs: []Process{helper}}, helpers: []PidRecord{samplePidRecord(99)}},
		"a process inside": {
			listing: &Listing{Procs: []Process{inside}},
			beside:  "a live process has its working directory in the instance: pid 4242 in tools", class: KeepHeld,
		},
		"the listing failed": {
			listing: &Listing{Err: errors.New("no ps")},
			beside:  "the process listing failed: no ps", class: KeepCouldNotCheck,
		},
		"no listing": {beside: "no process listing was taken", class: KeepCouldNotCheck},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			p := f.policy(t)
			p.Processes = c.listing
			u := f.unit()
			u.Liveness, u.Helpers = LivenessStopped, c.helpers
			v := Evaluate(context.Background(), u, p)

			want := 1
			if c.beside != "" {
				want = 2
			}
			if v.Kind != Keep || len(v.Checks) != want {
				t.Fatalf("verdict %s %+v; want keep with %d checks", v.Kind, v.Checks, want)
			}
			first := v.Checks[0]
			if first.Name != CheckLiveness || first.Class != KeepHeld || first.Reason != "stopped-unmarked" || first.Evidence != stoppedUnmarkedText {
				t.Errorf("first check %+v; want liveness, held, stopped-unmarked, %q", first, stoppedUnmarkedText)
			}
			if held, _ := ChecksHeldFailed(v.Checks); !held {
				t.Errorf("checks %+v don't read as held", v.Checks)
			}
			if c.beside == "" {
				return
			}
			if second := v.Checks[1]; second.Name != CheckLiveness || second.Class != c.class || second.Reason != "" || second.Evidence != c.beside {
				t.Errorf("second check %+v; want liveness, class %d, no reason, %q", second, c.class, c.beside)
			}
		})
	}
}

// No other cause of a liveness keep has the reason: not a working session, not
// a session niwa can't read, and not what the look at the processes gives for a
// unit whose session is gone or that carries a mark.
func TestOnlyStoppedUnmarkedHasTheReason(t *testing.T) {
	f := newFixture(t)
	inside := &Listing{Procs: []Process{{PID: 4242, Cwd: f.instance}}}
	failed := &Listing{Err: errors.New("no ps")}
	cases := map[string]struct {
		liveness Liveness
		marked   bool
		listing  *Listing
	}{
		"a running session":                 {LivenessLive, false, &Listing{}},
		"a session that can't be read":      {LivenessUnreadable, false, &Listing{}},
		"a session nobody read":             {LivenessUnknown, false, &Listing{}},
		"gone, a process inside":            {LivenessGone, false, inside},
		"gone, an unreadable list":          {LivenessGone, false, failed},
		"gone, no list":                     {LivenessGone, false, nil},
		"stopped, marked, a process inside": {LivenessStopped, true, inside},
		"stopped, marked, unreadable list":  {LivenessStopped, true, failed},
		"stopped, marked, no list":          {LivenessStopped, true, nil},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			p := f.policy(t)
			p.Processes = c.listing
			u := f.unit()
			u.Liveness, u.Marked = c.liveness, c.marked
			u.LaunchRecord = LaunchRecordState{Checked: true, Present: true}
			v := Evaluate(context.Background(), u, p)
			if v.Kind != Keep || len(v.Checks) != 1 || v.Checks[0].Name != CheckLiveness {
				t.Fatalf("verdict %s %+v; want keep by one liveness check", v.Kind, v.Checks)
			}
			if v.Checks[0].Reason != "" {
				t.Errorf("check %+v has a reason; want none", v.Checks[0])
			}
		})
	}
}

// Work only the instance has is listed beside the reason, so a caller sees that
// a mark alone wouldn't let the unit go.
func TestStoppedUnmarkedListsAnUnpushedCommit(t *testing.T) {
	f := newFixture(t)
	gitRun(t, f.clone, "checkout", "-q", "-b", "never-pushed")
	commitFile(t, f.clone, "work.txt", "w\n", "work")
	u := f.unit()
	u.Liveness = LivenessStopped
	v := Evaluate(context.Background(), u, f.policy(t))
	if v.Kind != Keep || len(v.Checks) != 2 {
		t.Fatalf("verdict %s %+v; want keep with two checks", v.Kind, v.Checks)
	}
	if v.Checks[0].Reason != "stopped-unmarked" || v.Checks[0].Evidence != stoppedUnmarkedText {
		t.Errorf("first check %+v; want the stopped, unmarked one", v.Checks[0])
	}
	if v.Checks[1].Name != CheckRepository || v.Checks[1].Reason != "" {
		t.Errorf("second check %+v; want the repository check with no reason", v.Checks[1])
	}
}
