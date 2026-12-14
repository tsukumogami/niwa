package removal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A stopped, validly marked unit is judged as a gone one: no process inside
// lets it go, and a live process inside the instance still keeps it.
func TestEvaluateStoppedLivenessReadsTheTree(t *testing.T) {
	f := newFixture(t)
	p := f.policy(t)
	u := f.unit()
	u.Liveness, u.Marked = LivenessStopped, true
	u.LaunchRecord = LaunchRecordState{Checked: true, Present: true}

	if v := Evaluate(context.Background(), u, p); v.Kind != Reap {
		t.Fatalf("no process inside: verdict %s %+v; want reap", v.Kind, v.Checks)
	}

	p.Processes = &Listing{Procs: []Process{{PID: 4242, Cwd: filepath.Join(f.instance, "tools")}}}
	v := Evaluate(context.Background(), u, p)
	first, _ := v.First()
	if v.Kind != Keep || first.Name != CheckLiveness {
		t.Fatalf("a process inside: verdict %s %+v; want keep by liveness", v.Kind, v.Checks)
	}
}

// A stopped session passes liveness only on a retire mark: a stopped unit
// with no mark keeps by liveness, and the same unit marked passes it.
func TestCheckLivenessStoppedNeedsAMark(t *testing.T) {
	f := newFixture(t)
	p := f.policy(t)
	cases := []struct {
		name     string
		marked   bool
		wantKeep bool
	}{
		{name: "stopped, unmarked", marked: false, wantKeep: true},
		{name: "stopped, marked", marked: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			u := f.unit()
			u.Liveness, u.Marked = LivenessStopped, c.marked
			u.LaunchRecord = LaunchRecordState{Checked: true, Present: true}
			keeps := checkLiveness(context.Background(), u, p, nil)
			if !c.wantKeep {
				if len(keeps) != 0 {
					t.Fatalf("liveness keeps %+v; want it to pass", keeps)
				}
				if v := Evaluate(context.Background(), u, p); v.Kind != Reap {
					t.Fatalf("verdict %s %+v; want reap", v.Kind, v.Checks)
				}
				return
			}
			if len(keeps) != 1 || keeps[0].Evidence != EvidenceStoppedUnmarked {
				t.Fatalf("liveness keeps %+v; want one keep with %q", keeps, EvidenceStoppedUnmarked)
			}
			v := Evaluate(context.Background(), u, p)
			if first, _ := v.First(); v.Kind != Keep || first.Name != CheckLiveness || first.Evidence != EvidenceStoppedUnmarked {
				t.Fatalf("verdict %s %+v; want keep by liveness with %q", v.Kind, v.Checks, EvidenceStoppedUnmarked)
			}
		})
	}
}

func TestEvaluateMarkedUnitLaunchRecord(t *testing.T) {
	f := newFixture(t)
	p := f.policy(t)
	recPath := filepath.Join(f.root, ".niwa-launch", "d1.json")
	cases := []struct {
		name      string
		marked    bool
		rec       LaunchRecordState
		wantKeep  bool
		evidence  string
		wantPaths []string
	}{
		{name: "marked with a record", marked: true, rec: LaunchRecordState{Checked: true, Present: true, Path: recPath}},
		{name: "marked with no record", marked: true, rec: LaunchRecordState{Checked: true}, wantKeep: true, evidence: EvidenceNoLaunchRecord},
		{name: "marked, record not looked up", marked: true, wantKeep: true, evidence: "not looked up"},
		{name: "marked, unreadable record", marked: true, rec: LaunchRecordState{Checked: true, Path: recPath, Unreadable: "unknown field"},
			wantKeep: true, evidence: "launch record " + recPath + " could not be read: unknown field", wantPaths: []string{recPath}},
		{name: "unmarked needs no record", marked: false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			u := f.unit()
			u.Liveness = LivenessStopped
			if !c.marked {
				u.Liveness = LivenessGone
			}
			u.Marked, u.LaunchRecord = c.marked, c.rec
			v := Evaluate(context.Background(), u, p)
			if !c.wantKeep {
				if v.Kind != Reap {
					t.Fatalf("verdict %s %+v; want reap", v.Kind, v.Checks)
				}
				return
			}
			first, _ := v.First()
			if v.Kind != Keep || first.Name != CheckRecords || !strings.Contains(first.Evidence, c.evidence) {
				t.Fatalf("verdict %s %+v; want keep by records with %q", v.Kind, v.Checks, c.evidence)
			}
			if strings.Join(first.Paths, ",") != strings.Join(c.wantPaths, ",") {
				t.Fatalf("paths %v, want %v", first.Paths, c.wantPaths)
			}
		})
	}
}

// The records check runs before the repository check, so a marked unit
// with no launch record and an unpushed commit names the missing record
// first and still lists the commit after it.
func TestEvaluateNoLaunchRecordComesBeforeAnUnpushedCommit(t *testing.T) {
	f := newFixture(t)
	gitRun(t, f.clone, "checkout", "-q", "-b", "never-pushed")
	if err := os.WriteFile(filepath.Join(f.clone, "work.txt"), []byte("w\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, f.clone, "add", "work.txt")
	gitRun(t, f.clone, "commit", "-q", "-m", "work")

	u := f.unit()
	u.Liveness, u.Marked, u.LaunchRecord = LivenessStopped, true, LaunchRecordState{Checked: true}
	v := Evaluate(context.Background(), u, f.policy(t))
	if len(v.Checks) < 2 {
		t.Fatalf("checks %+v; want the records check and the repository check", v.Checks)
	}
	if v.Checks[0].Name != CheckRecords || v.Checks[0].Evidence != EvidenceNoLaunchRecord {
		t.Fatalf("first check %+v; want records with %q", v.Checks[0], EvidenceNoLaunchRecord)
	}
	if v.Checks[1].Name != CheckRepository {
		t.Fatalf("second check %+v; want the repository check", v.Checks[1])
	}

	// With the record present, the commit is what keeps it.
	u.LaunchRecord = LaunchRecordState{Checked: true, Present: true}
	v = Evaluate(context.Background(), u, f.policy(t))
	if first, _ := v.First(); v.Kind != Keep || first.Name != CheckRepository {
		t.Fatalf("verdict %s %+v; want keep by the repository check", v.Kind, v.Checks)
	}
}
