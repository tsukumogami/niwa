//go:build darwin

package callerplace

import (
	"encoding/binary"
	"os"
	"reflect"
	"testing"
)

func TestParseProcArgs2(t *testing.T) {
	buf := make([]byte, 4)
	binary.LittleEndian.PutUint32(buf, 2)
	buf = append(buf, []byte("/opt/codex\x00\x00\x00codex\x00exec\x00HOME=/h\x00CLAUDECODE=secret\x00\x00junk=1\x00")...)
	exe, argv0, names := parseProcArgs2(buf)
	if exe != "/opt/codex" {
		t.Errorf("exe = %q, want /opt/codex", exe)
	}
	if argv0 != "codex" {
		t.Errorf("argv0 = %q, want codex", argv0)
	}
	if want := []string{"HOME", "CLAUDECODE"}; !reflect.DeepEqual(names, want) {
		t.Errorf("names = %q, want %q", names, want)
	}
}

// TestReadProc_ThisProcess: the real reader finds this process's parent and
// a start time no earlier than its parent's.
func TestReadProc_ThisProcess(t *testing.T) {
	got, err := ReadProc(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if got.PPid != os.Getppid() {
		t.Errorf("ppid = %d, want %d", got.PPid, os.Getppid())
	}
	parent, err := ReadProc(got.PPid)
	if err != nil {
		t.Skipf("the parent can't be read here: %v", err)
	}
	if parent.Start > got.Start {
		t.Errorf("the parent started at %d, after this process at %d", parent.Start, got.Start)
	}
}
