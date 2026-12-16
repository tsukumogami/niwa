package jobstate

import (
	"os"
	"path/filepath"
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
			if got := ReadPresence(dir, sid, owner); got != c.want {
				t.Fatalf("ReadPresence = %d, want %d", got, c.want)
			}
		})
	}
}
