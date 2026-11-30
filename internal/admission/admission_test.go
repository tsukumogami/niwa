package admission

import (
	"errors"
	"strings"
	"testing"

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
