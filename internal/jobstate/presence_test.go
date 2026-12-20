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
			if got := ReadPresence(dir, sid, owner, nil, nil); got != c.want {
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

// The group rules a test passes for a root's group.
type groupRule int

const (
	// noRule passes no group rule, which trusts no group.
	noRule groupRule = iota
	// private says the root's group is private.
	private
	// notPrivate says the root's group isn't private: the user's primary
	// group shared with other accounts, such as macOS's staff or a Linux
	// host's users.
	notPrivate
	// otherPrivate says only a group other than the root's is private.
	otherPrivate
	// unreadable can't read the root's group's members.
	unreadable
	// neverAsked fails the test if the rule is asked at all.
	neverAsked
)

// A jobs root made under umask 002 is group-writable. Its group is trusted
// only when the group rule says it is private; a group that isn't, one whose
// members can't be read, or a missing rule refuses it with the chmod g-w way
// out. Each group-writable fixture's group is the user's own primary group,
// which the user can always set, so a primary group that isn't private is
// refused too. Each fixture sets its mode, whatever the runner's umask.
func TestCheckPresenceGroupWritableRoot(t *testing.T) {
	uid := os.Getuid()
	for _, c := range []struct {
		name  string
		mode  os.FileMode
		entry bool
		rule  groupRule
		want  Presence
		why   string
		fix   string
	}{
		{"0775 with a private group, no entry", 0o775, false, private, PresenceAbsent, "", ""},
		{"0775 with a private group, an entry", 0o775, true, private, PresencePresent, "", ""},
		{"0775 with the user's primary group that isn't private", 0o775, false, notPrivate, PresenceUnknown, "is writable by its group ", "chmod g-w"},
		{"0775 with the user's primary group that isn't private, an entry", 0o775, true, notPrivate, PresenceUnknown, "is writable by its group ", "chmod g-w"},
		{"0775 when only another group is private", 0o775, false, otherPrivate, PresenceUnknown, "is writable by its group ", "chmod g-w"},
		{"0775 whose group's members can't be read", 0o775, false, unreadable, PresenceUnknown, "can't be read", "chmod g-w"},
		{"0775 with no group rule", 0o775, false, noRule, PresenceUnknown, "is writable by its group ", "chmod g-w"},
		{"0755 never asks the group rule", 0o755, false, neverAsked, PresenceAbsent, "", ""},
		{"0777", 0o777, false, private, PresenceUnknown, "is writable by everyone (mode 0777)", "chmod go-w"},
		{"0757", 0o757, false, private, PresenceUnknown, "is writable by everyone (mode 0757)", "chmod go-w"},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := t.TempDir()
			if c.entry {
				writeState(t, d, "77777777", `{"sessionId":"`+sid+`"}`)
			}
			if err := os.Chown(d, -1, os.Getgid()); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(d, c.mode); err != nil {
				t.Fatal(err)
			}
			gid := uint32(groupOf(t, d))
			var rule func(uint32) (bool, error)
			switch c.rule {
			case private:
				rule = func(g uint32) (bool, error) { return g == gid, nil }
			case notPrivate:
				rule = func(uint32) (bool, error) { return false, nil }
			case otherPrivate:
				rule = func(g uint32) (bool, error) { return g == gid+1, nil }
			case unreadable:
				rule = func(uint32) (bool, error) { return false, errors.New("/etc/group can't be read") }
			case neverAsked:
				rule = func(uint32) (bool, error) {
					t.Error("the group rule was asked about a root its group can't write")
					return true, nil
				}
			}
			got, err := CheckPresence(d, sid, uid, rule, nil)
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
			if !errors.As(err, &root) || !strings.Contains(root.Error(), c.why) {
				t.Fatalf("CheckPresence error %v, want a root error saying %q", err, c.why)
			}
			if root.Fix != c.fix {
				t.Fatalf("RootError.Fix = %q, want %q", root.Fix, c.fix)
			}
		})
	}
}

// A write bit on the jobs root is trusted when the closed rule says a
// directory on the way to it is closed to other accounts, the rule the check
// before claude rm uses; the group rule isn't asked then. The closed rule is
// asked only about a root with a write bit, and an error from it trusts no
// write bit and says so after the fault.
func TestCheckPresenceClosedRule(t *testing.T) {
	uid := os.Getuid()
	shared := func(uint32) (bool, error) { return false, nil }
	for _, c := range []struct {
		name   string
		mode   os.FileMode
		closed func(t *testing.T, root string) func(string) (bool, error)
		want   Presence
		why    string
	}{
		{"0775 under a closed directory", 0o775, func(t *testing.T, root string) func(string) (bool, error) {
			return func(dir string) (bool, error) {
				if dir != root {
					t.Errorf("closed rule asked about %s, want %s", dir, root)
				}
				return true, nil
			}
		}, PresenceAbsent, ""},
		{"0777 under a closed directory", 0o777, func(*testing.T, string) func(string) (bool, error) {
			return func(string) (bool, error) { return true, nil }
		}, PresenceAbsent, ""},
		{"0775 with nothing closed", 0o775, func(*testing.T, string) func(string) (bool, error) {
			return func(string) (bool, error) { return false, nil }
		}, PresenceUnknown, "group"},
		{"0775 when whether a directory is closed can't be read", 0o775, func(*testing.T, string) func(string) (bool, error) {
			return func(string) (bool, error) { return false, errors.New("/home/a/.claude can't be read") }
		}, PresenceUnknown, "whether a directory on the way to it is closed to other accounts can't be read: /home/a/.claude can't be read"},
		{"0755 never asks the closed rule", 0o755, func(t *testing.T, _ string) func(string) (bool, error) {
			return func(string) (bool, error) {
				t.Error("the closed rule was asked about a root with no write bit")
				return true, nil
			}
		}, PresenceAbsent, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := t.TempDir()
			if err := os.Chown(d, -1, os.Getgid()); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(d, c.mode); err != nil {
				t.Fatal(err)
			}
			got, err := CheckPresence(d, sid, uid, shared, c.closed(t, d))
			if got != c.want {
				t.Fatalf("CheckPresence = %d (%v), want %d", got, err, c.want)
			}
			if c.why == "" {
				return
			}
			var root *RootError
			if !errors.As(err, &root) || !strings.Contains(root.Error(), c.why) || root.Fix != "chmod g-w" {
				t.Fatalf("CheckPresence error %v, want a root error saying %q with chmod g-w", err, c.why)
			}
		})
	}
}
