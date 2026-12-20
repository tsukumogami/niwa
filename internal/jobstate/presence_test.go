package jobstate

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestReadPresence(t *testing.T) {
	uid := os.Getuid()
	valid := `{"sessionId":"` + sid + `","state":"done"}`
	for _, c := range []struct {
		name  string
		setup func(t *testing.T) (string, int)
		want  Presence
	}{
		{"present under its short id", func(t *testing.T) (string, int) {
			d := t.TempDir()
			writeState(t, d, "77777777", valid)
			return d, uid
		}, PresencePresent},
		{"absent from a listed root", func(t *testing.T) (string, int) {
			d := t.TempDir()
			writeState(t, d, "88888888", `{"sessionId":"88888888-8888-4888-8888-888888888888"}`)
			return d, uid
		}, PresenceAbsent},
		{"a missing root is unknown", func(t *testing.T) (string, int) {
			return filepath.Join(t.TempDir(), "jobs"), uid
		}, PresenceUnknown},
		{"no root named", func(*testing.T) (string, int) { return "", uid }, PresenceUnknown},
		{"a root others can write", func(t *testing.T) (string, int) {
			d := t.TempDir()
			if err := os.Chmod(d, 0o777); err != nil {
				t.Fatal(err)
			}
			return d, uid
		}, PresenceUnknown},
		{"a root through a symlink", func(t *testing.T) (string, int) {
			d := t.TempDir()
			link := filepath.Join(t.TempDir(), "jobs")
			if err := os.Symlink(d, link); err != nil {
				t.Fatal(err)
			}
			return link, uid
		}, PresenceUnknown},
		{"a root someone else owns", func(t *testing.T) (string, int) {
			return t.TempDir(), uid + 1
		}, PresenceUnknown},
		{"an entry that fails the checked read", func(t *testing.T) (string, int) {
			d := t.TempDir()
			path := writeState(t, d, "77777777", valid)
			if err := os.Chmod(path, 0o000); err != nil {
				t.Fatal(err)
			}
			return d, uid
		}, PresenceUnknown},
		{"an entry naming another session", func(t *testing.T) (string, int) {
			d := t.TempDir()
			writeState(t, d, "77777777", `{"sessionId":"77777777-0000-4000-8000-000000000000"}`)
			return d, uid
		}, PresenceUnknown},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.name == "an entry that fails the checked read" && os.Geteuid() == 0 {
				t.Skip("root reads a 0000 file")
			}
			dir, owner := c.setup(t)
			if info, err := os.Lstat(dir); err == nil && info.IsDir() && info.Mode().Perm() != 0o777 {
				// A temporary directory takes the umask; the root a runner
				// makes is the user's alone.
				if err := os.Chmod(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if got := ReadPresence(dir, sid, owner, os.Getgid()); got != c.want {
				t.Fatalf("ReadPresence = %d, want %d", got, c.want)
			}
		})
	}
}

// groupOf returns the group id dir is recorded with.
func groupOf(t *testing.T, dir string) int {
	t.Helper()
	info, err := os.Lstat(dir)
	if err != nil {
		t.Fatal(err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Skip("no owner record on this platform")
	}
	return int(st.Gid)
}

// A jobs root made under umask 002 is group-writable. Its group is the user's
// own primary group, so it is trusted; one writable by another group, or by
// everyone, isn't. Each fixture sets its mode, whatever the runner's umask.
func TestCheckPresenceGroupWritableRoot(t *testing.T) {
	uid := os.Getuid()
	for _, c := range []struct {
		name     string
		mode     os.FileMode
		entry    bool
		otherGID bool
		want     Presence
		why      string
		fix      string
	}{
		{"0775 with the user's own group, no entry", 0o775, false, false, PresenceAbsent, "", ""},
		{"0775 with the user's own group, an entry", 0o775, true, false, PresencePresent, "", ""},
		{"0775 with another group", 0o775, false, true, PresenceUnknown, "is writable by its group ", "chmod g-w"},
		{"0777", 0o777, false, false, PresenceUnknown, "is writable by everyone (mode 0777)", "chmod go-w"},
		{"0757", 0o757, false, false, PresenceUnknown, "is writable by everyone (mode 0757)", "chmod go-w"},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := t.TempDir()
			if c.entry {
				writeState(t, d, "77777777", `{"sessionId":"`+sid+`"}`)
			}
			if err := os.Chmod(d, c.mode); err != nil {
				t.Fatal(err)
			}
			gid := groupOf(t, d)
			if c.otherGID {
				gid++
			}
			got, err := CheckPresence(d, sid, uid, gid)
			if got != c.want {
				t.Fatalf("CheckPresence = %d (%v), want %d", got, err, c.want)
			}
			if c.why == "" {
				if err != nil {
					t.Fatalf("CheckPresence error %v, want none", err)
				}
				return
			}
			var root *RootError
			if !errors.As(err, &root) || !strings.Contains(root.Why, c.why) {
				t.Fatalf("CheckPresence error %v, want a root error saying %q", err, c.why)
			}
			if root.Fix != c.fix {
				t.Fatalf("RootError.Fix = %q, want %q", root.Fix, c.fix)
			}
		})
	}
}
