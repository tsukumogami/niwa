package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/admission"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/diskspace"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// writeNamingKeep writes a keep record, written an hour ago, that protects
// files and names rel in the instance at inst with its current SHA-256.
func writeNamingKeep(t *testing.T, inst, rel string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(inst, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-time.Hour).UTC()
	rec := map[string]any{
		"schema":     removal.KeepSchema,
		"instance":   filepath.Base(inst),
		"owner":      "dana",
		"reason":     "results",
		"written":    at.Format(time.DateOnly),
		"written_at": at.Format(time.RFC3339),
		"protects":   []string{removal.ProtectsFiles},
		"files":      []map[string]any{{"path": rel, "sha256": keptSum(string(b)), "bytes": len(b)}},
	}
	out, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(inst, removal.KeepRecordPath), string(out))
}

// keptEntriesOf lists the kept-set entry directories for the instance at
// inst in the workspace at root.
func keptEntriesOf(t *testing.T, root, inst string) []string {
	t.Helper()
	dir := filepath.Join(hostdir.KeptFilesDir(enginebase.HomeDir(), root), filepath.Base(inst))
	names, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, n := range names {
		out = append(out, filepath.Join(dir, n.Name()))
	}
	return out
}

// A pass whose move into the kept set finished and whose worktree removal
// then failed keeps the unit, its named file in the kept set. The next pass
// finds the file held there for this instance with its recorded hash,
// moves nothing again and reaps the unit, and the entry stays recorded as
// moved.
func TestPass_AFailedRemovalAfterTheMoveIsFinishedByTheNextPass(t *testing.T) {
	f, _ := swapPassUnit(t)
	const rel = "tools/app/results.txt"
	writeTestFile(t, filepath.Join(f.inst, filepath.FromSlash(rel)), "benchmark results\n")
	writeNamingKeep(t, f.inst, rel)

	prevRm := removalpass.WorktreeRemover
	removalpass.WorktreeRemover = removerFunc(func(string, string, string) error { return errors.New("device busy") })
	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	removalpass.WorktreeRemover = prevRm
	if err != nil {
		t.Fatal(err)
	}
	if res.Reaped != 0 || len(res.Kept) != 1 || !strings.Contains(res.Kept[0].Reason, "device busy") {
		t.Fatalf("first pass reaped %d, kept %+v; want the unit kept on its worktree\nstderr:\n%s", res.Reaped, res.Kept, f.stderr.String())
	}
	entries := keptEntriesOf(t, f.root, f.inst)
	if len(entries) != 1 {
		t.Fatalf("kept-set entries after the first pass: %v; want one", entries)
	}
	if _, err := os.Lstat(filepath.Join(f.inst, filepath.FromSlash(rel))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the named file is still in the instance: %v", err)
	}

	f.stderr.Reset()
	removed := realRemoval(t)
	res, err = runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reaped != 1 || len(*removed) != 1 || exists(f.inst) {
		t.Fatalf("second pass reaped %d, removed %v, kept %+v; want the unit reaped\nstderr:\n%s", res.Reaped, *removed, res.Kept, f.stderr.String())
	}
	after := keptEntriesOf(t, f.root, f.inst)
	if len(after) != 1 || after[0] != entries[0] {
		t.Fatalf("kept-set entries after the second pass: %v; want the first pass's %v alone", after, entries)
	}
	got, err := os.ReadFile(filepath.Join(entries[0], "files", filepath.FromSlash(rel)))
	if err != nil || string(got) != "benchmark results\n" {
		t.Fatalf("the kept file: %q %v", got, err)
	}
}

// A named file missing from the unit that no kept-set entry of this
// instance holds still keeps the unit: one held for an instance of the same
// name made at another time doesn't count.
func TestPass_AMissingNamedFileHeldForAnotherInstanceKeeps(t *testing.T) {
	f, _ := swapPassUnit(t)
	const rel = "tools/app/results.txt"
	path := filepath.Join(f.inst, filepath.FromSlash(rel))
	writeTestFile(t, path, "benchmark results\n")
	writeNamingKeep(t, f.inst, rel)
	ks := removalpass.WorkspaceKeptSet(f.root, nil, "test")
	other := time.Now().Add(-48 * time.Hour)
	if _, err := ks.Move(context.Background(), removal.KeptMove{Base: removal.Base{Instance: f.inst}, Instance: filepath.Base(f.inst),
		Created: other, Files: []removal.KeepFile{{Path: rel, SHA256: keptSum("benchmark results\n")}}, Now: time.Now(), Window: time.Hour}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the move left the file: %v", err)
	}
	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reaped != 0 || len(res.Kept) != 1 || !strings.Contains(res.Kept[0].Check.Evidence, "named by the keep record and missing: "+rel) {
		t.Fatalf("reaped %d, kept %+v; want the unit kept on its missing file\nstderr:\n%s", res.Reaped, res.Kept, f.stderr.String())
	}
}

// The kept set's floor is launch admission's: the machine's floor wins, the
// workspace's applies when the machine sets none, the built-in default
// otherwise, and turning admission off on the machine leaves the floor in
// place.
func TestKeptDiskFloor(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ws := &config.WorkspaceConfig{}
	if b, from := removalpass.KeptDiskFloor(ws); b != 15<<30 || from != string(admission.LevelBuiltin) {
		t.Fatalf("built-in floor %d %q", b, from)
	}
	ws.Session.Admission.DiskFloorGiB = 20
	if b, from := removalpass.KeptDiskFloor(ws); b != 20<<30 || from != string(admission.LevelWorkspace) {
		t.Fatalf("workspace floor %d %q", b, from)
	}
	writeMachineConfig(t, "[global.admission]\ndisk_floor_gib = 30\n")
	if b, from := removalpass.KeptDiskFloor(ws); b != 30<<30 || from != string(admission.LevelMachine) {
		t.Fatalf("machine floor %d %q", b, from)
	}
	writeMachineConfig(t, "[global.admission]\nenabled = false\ndisk_floor_gib = 30\n")
	if b, from := removalpass.KeptDiskFloor(ws); b != 30<<30 || from != string(admission.LevelMachine) {
		t.Fatalf("floor with admission off %d %q; want the machine's", b, from)
	}
	writeMachineConfig(t, "[global.admission]\nenabled = false\n")
	if b, from := removalpass.KeptDiskFloor(ws); b != 20<<30 || from != string(admission.LevelWorkspace) {
		t.Fatalf("floor with admission off and no machine floor %d %q; want the workspace's", b, from)
	}
}

// With admission turned off on the machine, a pass whose move would leave
// the kept set's volume under the floor still moves nothing and keeps the
// unit, its named file in place.
func TestPass_AMoveUnderTheFloorKeepsWithAdmissionOff(t *testing.T) {
	f, _ := swapPassUnit(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	writeMachineConfig(t, "[global.admission]\nenabled = false\n")
	prev := diskspace.Free
	t.Cleanup(func() { diskspace.Free = prev })
	diskspace.Free = func(string) (uint64, error) { return 1 << 30, nil }
	const rel = "tools/app/results.txt"
	path := filepath.Join(f.inst, filepath.FromSlash(rel))
	writeTestFile(t, path, "benchmark results\n")
	writeNamingKeep(t, f.inst, rel)
	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reaped != 0 || len(res.Kept) != 1 || !strings.Contains(res.Kept[0].Reason, "15.0 GiB free-disk floor (launch admission's, built-in default), so nothing was moved") {
		t.Fatalf("reaped %d, kept %+v; want the unit kept on the floor\nstderr:\n%s", res.Reaped, res.Kept, f.stderr.String())
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("the named file left the unit: %v", err)
	}
	if entries := keptEntriesOf(t, f.root, filepath.Base(f.inst)); len(entries) != 0 {
		t.Fatalf("kept entries %v; want none", entries)
	}
}
