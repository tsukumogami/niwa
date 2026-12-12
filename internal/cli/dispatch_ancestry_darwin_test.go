//go:build darwin

package cli

import (
	"encoding/binary"
	"os"
	"reflect"
	"testing"
)

func TestParseProcArgs2(t *testing.T) {
	buf := make([]byte, 4)
	binary.LittleEndian.PutUint32(buf, 2)
	buf = append(buf, []byte("/opt/codex\x00\x00\x00codex\x00exec\x00HOME=/h\x00CLAUDECODE=1\x00\x00junk=1\x00")...)
	argv0, names := parseProcArgs2(buf)
	if argv0 != "codex" {
		t.Errorf("argv0 = %q, want codex", argv0)
	}
	if want := []string{"HOME", "CLAUDECODE"}; !reflect.DeepEqual(names, want) {
		t.Errorf("names = %q, want %q", names, want)
	}
}

// TestReadProcInfo_ThisProcess: the real reader finds this process's parent.
func TestReadProcInfo_ThisProcess(t *testing.T) {
	got, err := readProcInfo(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if got.PPid != os.Getppid() {
		t.Errorf("ppid = %d, want %d", got.PPid, os.Getppid())
	}
}
