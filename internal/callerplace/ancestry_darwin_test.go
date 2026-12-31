//go:build darwin

package callerplace

import (
	"encoding/binary"
	"os"
	"os/exec"
	"reflect"
	"testing"

	"golang.org/x/sys/unix"
)

func TestParseProcArgs2(t *testing.T) {
	buf := make([]byte, 4)
	binary.LittleEndian.PutUint32(buf, 2)
	buf = append(buf, []byte("/opt/codex\x00\x00\x00codex\x00exec\x00HOME=/h\x00CLAUDECODE=secret\x00\x00junk=1\x00")...)
	exe, argv0, names, whole := parseProcArgs2(buf)
	if !whole {
		t.Error("a whole buffer reads as cut short")
	}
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

// TestParseProcArgs2_Whole: a buffer that ends before its arguments do isn't
// whole. One that ends with them is, though it holds no environment.
func TestParseProcArgs2_Whole(t *testing.T) {
	const argc2 = "\x02\x00\x00\x00"
	for name, tc := range map[string]struct {
		raw   string
		whole bool
	}{
		"nothing":                      {"", false},
		"less than a count":            {"\x02\x00", false},
		"a count alone":                {argc2, false},
		"only zeros":                   {"\x00\x00\x00\x00\x00\x00\x00\x00", false},
		"cut in the path":              {argc2 + "/bin/z", false},
		"the path alone":               {argc2 + "/bin/zsh\x00\x00", false},
		"cut in the arguments":         {argc2 + "/bin/zsh\x00\x00zsh\x00-", false},
		"a system program's arguments": {argc2 + "/bin/zsh\x00\x00zsh\x00-l\x00", true},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, names, whole := parseProcArgs2([]byte(tc.raw))
			if whole != tc.whole || names != nil {
				t.Errorf("whole = %v, names %q; want %v and no names", whole, names, tc.whole)
			}
		})
	}
}

// TestWithheldFromSameUser: the OS withholds another user's process, and none
// from root.
func TestWithheldFromSameUser(t *testing.T) {
	for _, tc := range []struct {
		name  string
		owner uint32
		euid  int
		want  bool
	}{
		{"its own", 501, 501, false},
		{"another user's", 502, 501, true},
		{"root's", 0, 501, true},
		{"root reads another user's", 501, 0, false},
		{"root reads its own", 0, 0, false},
	} {
		var kp unix.KinfoProc
		kp.Eproc.Ucred.Uid = tc.owner
		if got := withheldFromSameUser(&kp, tc.euid); got != tc.want {
			t.Errorf("%s: withheld = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestReadProc_SystemProgram: a real system shell, whose environment macOS
// leaves out, is read in full.
func TestReadProc_SystemProgram(t *testing.T) {
	cmd := exec.Command("/bin/zsh", "-f", "-c", "read")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Skipf("no zsh here: %v", err)
	}
	t.Cleanup(func() {
		stdin.Close()
		_ = cmd.Wait()
	})
	got, err := ReadProc(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if got.EnvUnreadable || got.Withheld || got.Argv0 != "/bin/zsh" {
		t.Errorf("info = %+v, want a zsh that was read", got)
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
