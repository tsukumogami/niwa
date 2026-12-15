//go:build linux

package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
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

// TestReadProcInfo_Environment: an environment this user's process won't
// give up reads as unreadable, never as an empty one (niwa#904); another
// user's reads as foreign.
func TestReadProcInfo_Environment(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file with no permissions, so the unreadable environment can't be faked")
	}
	root := t.TempDir()
	prev := procRoot
	procRoot = root
	t.Cleanup(func() { procRoot = prev })
	for _, tc := range []struct {
		pid    int
		status string
		want   envReading
	}{
		{50, fmt.Sprintf("Name:\tbash\nUid:\t%d\t%d\t%d\t%d\n", os.Getuid(), os.Geteuid(), os.Geteuid(), os.Geteuid()), envUnreadable},
		{51, "Name:\tlogin\nUid:\t0\t0\t0\t0\n", envForeign},
		{52, "", envUnreadable},
	} {
		dir := filepath.Join(root, strconv.Itoa(tc.pid))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(strconv.Itoa(tc.pid)+" (x) S 1 1 1 0 -1"), 0o600); err != nil {
			t.Fatal(err)
		}
		if tc.status != "" {
			if err := os.WriteFile(filepath.Join(dir, "status"), []byte(tc.status), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, "environ"), []byte("CLAUDECODE=1\x00"), 0o000); err != nil {
			t.Fatal(err)
		}
		got, err := readProcInfo(tc.pid)
		if err != nil {
			t.Fatal(err)
		}
		if got.Env != tc.want || len(got.EnvNames) != 0 {
			t.Errorf("pid %d: env reading %d with names %q, want %d with none", tc.pid, got.Env, got.EnvNames, tc.want)
		}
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
