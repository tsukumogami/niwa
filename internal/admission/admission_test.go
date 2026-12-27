package admission

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/diskspace"
)

func withFree(t *testing.T, free uint64, err error) {
	t.Helper()
	orig := diskspace.Free
	diskspace.Free = func(string) (uint64, error) { return free, err }
	t.Cleanup(func() { diskspace.Free = orig })
}

func TestCheckFloorLevels(t *testing.T) {
	withFree(t, 10*gib, nil)

	vs := Check(Settings{}, "/ws")
	if len(vs) != 1 || !vs[0].Short || vs[0].FloorGiB != 15 || vs[0].FloorFrom != LevelBuiltin {
		t.Fatalf("built-in floor: got %+v", vs)
	}

	vs = Check(Settings{MachineDiskFloorGiB: 5}, "/ws")
	if vs[0].Short || vs[0].FloorGiB != 5 || vs[0].FloorFrom != LevelMachine {
		t.Fatalf("machine floor under reading: got %+v", vs[0])
	}

	vs = Check(Settings{MachineDiskFloorGiB: 20}, "/ws")
	if !vs[0].Short || vs[0].FloorFrom != LevelMachine {
		t.Fatalf("machine floor over reading: got %+v", vs[0])
	}
}

func TestDiskFloorResolutionOrder(t *testing.T) {
	cases := []struct {
		name     string
		s        Settings
		wantGiB  int
		wantFrom Level
	}{
		{"neither", Settings{}, 15, LevelBuiltin},
		{"workspace only", Settings{WorkspaceDiskFloorGiB: 7}, 7, LevelWorkspace},
		{"machine only", Settings{MachineDiskFloorGiB: 9}, 9, LevelMachine},
		{"machine wins over workspace", Settings{MachineDiskFloorGiB: 9, WorkspaceDiskFloorGiB: 7}, 9, LevelMachine},
		{"machine 0 is unset", Settings{MachineDiskFloorGiB: 0, WorkspaceDiskFloorGiB: 7}, 7, LevelWorkspace},
		{"workspace 0 is unset", Settings{WorkspaceDiskFloorGiB: 0}, 15, LevelBuiltin},
		{"both 0 is the default", Settings{}, 15, LevelBuiltin},
	}
	for _, c := range cases {
		gotGiB, gotFrom := c.s.DiskFloor()
		if gotGiB != c.wantGiB || gotFrom != c.wantFrom {
			t.Errorf("%s: got %d (%s), want %d (%s)", c.name, gotGiB, gotFrom, c.wantGiB, c.wantFrom)
		}
	}
}

func TestCheckDisabledReadsNothing(t *testing.T) {
	read := false
	orig := diskspace.Free
	diskspace.Free = func(string) (uint64, error) { read = true; return 0, nil }
	t.Cleanup(func() { diskspace.Free = orig })
	if vs := Check(Settings{MachineDiskFloorGiB: 1000000, Disabled: true}, "/ws"); len(vs) != 0 {
		t.Fatalf("a disabled check returns no verdicts: %+v", vs)
	}
	if read {
		t.Fatal("a disabled check must not read the disk")
	}
}

// TestReadTakesTheFloorFromBothConfigurations: the machine's floor wins over
// the workspace's, the off switch reads nothing, and a workspace configuration
// that can't be read sets no floor.
func TestReadTakesTheFloorFromBothConfigurations(t *testing.T) {
	withFree(t, 10*gib, nil)
	workspace := func(body string) string {
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, ".niwa"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, ".niwa", "workspace.toml"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return root
	}
	floored := workspace("[workspace]\nname = \"ws\"\n\n[session.admission]\ndisk_floor_gib = 7\n")
	machine := &config.GlobalConfig{}
	machine.Global.Admission = &config.AdmissionSettings{DiskFloorGiB: 20}
	off := false
	disabled := &config.GlobalConfig{}
	disabled.Global.Admission = &config.AdmissionSettings{Enabled: &off}

	for _, c := range []struct {
		name  string
		gc    *config.GlobalConfig
		root  string
		floor int
		from  Level
		short bool
	}{
		{"the workspace's floor", &config.GlobalConfig{}, floored, 7, LevelWorkspace, false},
		{"the machine's floor wins", machine, floored, 20, LevelMachine, true},
		{"a configuration that can't be read", &config.GlobalConfig{}, workspace("not toml ["), 15, LevelBuiltin, true},
	} {
		vs := Read(c.gc, c.root)
		if len(vs) != 1 || vs[0].FloorGiB != c.floor || vs[0].FloorFrom != c.from || vs[0].Short != c.short {
			t.Errorf("%s: got %+v", c.name, vs)
		}
	}
	if vs := Read(disabled, floored); len(vs) != 0 {
		t.Errorf("a check turned off gave %+v", vs)
	}
}

func TestCheckExactlyAtFloorIsNotShort(t *testing.T) {
	withFree(t, 15*gib, nil)
	if vs := Check(Settings{}, "/ws"); vs[0].Short {
		t.Fatalf("a reading equal to the floor is not short: %+v", vs[0])
	}
}

func TestCheckFailedReadFailsOpen(t *testing.T) {
	withFree(t, 0, errors.New("boom"))
	vs := Check(Settings{}, "/ws")
	if vs[0].Err == nil || vs[0].Short {
		t.Fatalf("failed read: got %+v", vs[0])
	}
	if _, short := FirstShort(vs); short {
		t.Fatal("a failed read must not be short")
	}
	if !strings.Contains(SkipLine(vs[0]), "skipped") {
		t.Fatalf("skip line: %q", SkipLine(vs[0]))
	}
}

func TestRefusalText(t *testing.T) {
	reading := 9.44
	withFree(t, uint64(reading*float64(gib)), nil)
	v := Check(Settings{}, "/ws")[0]
	got := RefusalText(v)
	wantLines := []string{
		"niwa: refused: free disk is under this machine's launch floor; nothing was created",
		"  resource: disk, volume holding /ws",
		"  reading:  9.4 GiB available",
		"  floor:    15 GiB (built-in default; set [global.admission] disk_floor_gib to change it)",
	}
	if got != strings.Join(wantLines, "\n") {
		t.Fatalf("refusal text:\n%s", got)
	}

	v = Check(Settings{MachineDiskFloorGiB: 1000000}, "/ws")[0]
	if !strings.Contains(RefusalText(v), "floor:    1000000 GiB (machine)") {
		t.Fatalf("machine level not named:\n%s", RefusalText(v))
	}
}

func TestWarningTextLayout(t *testing.T) {
	withFree(t, 10*gib, nil)
	v := Check(Settings{MachineDiskFloorGiB: 1000000}, "/ws")[0]

	want := "niwa: warning: free disk is under this machine's launch floor; the instance was provisioned anyway\n" +
		"  resource: disk, volume holding /ws\n" +
		"  reading:  10.0 GiB available\n" +
		"  floor:    1000000 GiB (machine)\n" +
		"  run 'niwa reap --verdict-only' to see what a reap would remove."
	if got := WarningText(v, ""); got != want {
		t.Fatalf("without a hint:\n got: %q\nwant: %q", got, want)
	}

	withHint := WarningText(v, "see docs/cleanup.md")
	wantHint := strings.Replace(want, "  run 'niwa", "  see docs/cleanup.md\n  run 'niwa", 1)
	if withHint != wantHint {
		t.Fatalf("with a hint:\n got: %q\nwant: %q", withHint, wantHint)
	}

	if strings.HasSuffix(withHint, "\n") {
		t.Fatal("the warning has no trailing newline")
	}
}

func TestWarningTextNamesTheBuiltinLevel(t *testing.T) {
	withFree(t, 1*gib, nil)
	v := Check(Settings{}, "/ws")[0]
	if !strings.Contains(WarningText(v, ""), "floor:    15 GiB (built-in default; set [global.admission] disk_floor_gib to change it)") {
		t.Fatalf("built-in level not explained:\n%s", WarningText(v, ""))
	}
}
