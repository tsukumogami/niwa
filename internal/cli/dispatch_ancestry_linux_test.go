//go:build linux

package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// TestReadProcInfo reads a fake /proc entry: the parent pid after a command
// name holding spaces and ')', argv[0], the executable link and the
// environment's names.
func TestReadProcInfo(t *testing.T) {
	root := t.TempDir()
	prev := procRoot
	procRoot = root
	t.Cleanup(func() { procRoot = prev })
	dir := filepath.Join(root, "42")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"stat":    "42 (a) b (c) S 7 42 42 0 -1",
		"cmdline": "claude\x00--bg\x00",
		"environ": "HOME=/h\x00CLAUDECODE=1\x00",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("/opt/claude/versions/2.1.346", filepath.Join(dir, "exe")); err != nil {
		t.Fatal(err)
	}
	got, err := readProcInfo(42)
	if err != nil {
		t.Fatal(err)
	}
	want := procInfo{PPid: 7, Argv0: "claude", Exe: "/opt/claude/versions/2.1.346", EnvNames: []string{"HOME", "CLAUDECODE"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("info = %+v, want %+v", got, want)
	}
	if _, err := readProcInfo(43); err == nil {
		t.Error("a missing process read without an error")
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
