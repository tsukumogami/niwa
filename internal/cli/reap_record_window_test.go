package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
)

// The window between the rule's judgment and the re-read: the workspace's
// [session.before_remove] command runs there, after the rule let the unit go.
// A keep record written or changed in that window must keep the unit, as one
// written at the flip does; an instance whose records don't change in it is
// still removed.

// keepRecordJSON is a valid keep record for the instance at inst that
// protects what protects names.
func keepRecordJSON(t *testing.T, inst string, protects ...string) string {
	t.Helper()
	now := time.Now()
	b, err := json.Marshal(map[string]any{
		"schema":     removal.KeepSchema,
		"instance":   filepath.Base(inst),
		"owner":      "dana",
		"reason":     "benchmark results",
		"written":    now.UTC().Format(time.DateOnly),
		"written_at": now.UTC().Format(time.RFC3339),
		"protects":   protects,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// gateCopies configures a before_remove command that copies src to dst and
// allows the removal.
func (f passFixture) gateCopies(t *testing.T, src, dst string) {
	t.Helper()
	f.appendConfig(t, "\n[session.before_remove]\ncommand = \"cp "+src+" "+dst+"\"\n")
}

// namedResults puts an untracked file in the instance's clone and a keep
// record that names it, so the rule lets the unit go with the file set
// aside in the kept set.
func (f passFixture) namedResults(t *testing.T) {
	t.Helper()
	const rel = "tools/app/results.txt"
	writeTestFile(t, filepath.Join(f.inst, filepath.FromSlash(rel)), "benchmark results\n")
	writeNamingKeep(t, f.inst, rel)
}

func TestReap_KeepRecordWrittenWhileBeforeRemoveRunsKeepsTheInstance(t *testing.T) {
	f := newPassFixture(t)
	src := filepath.Join(t.TempDir(), "keep.json")
	writeTestFile(t, src, keepRecordJSON(t, f.inst, removal.ProtectsInstance))
	f.gateCopies(t, src, filepath.Join(f.inst, removal.KeepRecordPath))

	n, err := reapWorkspace(f.root, f.jobsDir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 || len(*f.destroyed) != 0 {
		t.Errorf("reaped %d, destroyed %v; want the instance kept by the record the gate wrote", n, *f.destroyed)
	}
	want := "changed during the pass: " + removal.KeepRecordPath + " (new)"
	if out := f.stderr.String(); !strings.Contains(out, "niwa: kept test-ws-pass:") || !strings.Contains(out, want) {
		t.Errorf("reap output %q; want the kept line naming %q", out, want)
	}
}

func TestReap_KeepRecordChangedWhileBeforeRemoveRunsKeepsTheInstance(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	// A record that names a file lets the rule remove the instance once the
	// file is set aside; the gate rewrites it to hold the instance.
	f.namedResults(t)
	dst := filepath.Join(f.inst, removal.KeepRecordPath)
	src := filepath.Join(t.TempDir(), "keep.json")
	writeTestFile(t, src, keepRecordJSON(t, f.inst, removal.ProtectsInstance))
	f.gateCopies(t, src, dst)

	n, err := reapWorkspace(f.root, f.jobsDir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 || len(*f.destroyed) != 0 {
		t.Errorf("reaped %d, destroyed %v; want the instance kept by the record the gate changed", n, *f.destroyed)
	}
	want := "changed during the pass: " + removal.KeepRecordPath
	if out := f.stderr.String(); !strings.Contains(out, "niwa: kept test-ws-pass:") || !strings.Contains(out, want) {
		t.Errorf("reap output %q; want the kept line naming %q", out, want)
	}
}

func TestReap_BeforeRemoveThatChangesNoRecordStillRemovesTheInstance(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	// A record that names a file stays as it is; the gate writes outside
	// the instance.
	f.namedResults(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "keep.json")
	writeTestFile(t, src, keepRecordJSON(t, f.inst, removal.ProtectsInstance))
	f.gateCopies(t, src, filepath.Join(dir, "copy.json"))

	n, err := reapWorkspace(f.root, f.jobsDir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || len(*f.destroyed) != 1 || (*f.destroyed)[0] != f.inst {
		t.Fatalf("reaped %d, destroyed %v; want %s removed\n%s", n, *f.destroyed, f.inst, f.stderr.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "copy.json")); err != nil {
		t.Errorf("the before_remove command didn't run: %v", err)
	}
}
