package watch

import (
	"bufio"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// hostHasUserPrivateGroup reports whether the test user's primary group is a
// user-private group in the host's own files: /etc/group lists it with no
// member but the user, and no other /etc/passwd entry has it as its primary
// group. It is the Ubuntu default (umask 0002, a group per user).
func hostHasUserPrivateGroup(t *testing.T) bool {
	t.Helper()
	u, err := user.Current()
	if err != nil {
		return false
	}
	gid := strconv.Itoa(os.Getgid())
	listed := false
	ok := scanColonFile(t, "/etc/group", func(f []string) bool {
		if len(f) < 4 || f[2] != gid {
			return true
		}
		listed = true
		for _, m := range strings.Split(f[3], ",") {
			if m != "" && m != u.Username {
				return false
			}
		}
		return true
	})
	if !ok || !listed {
		return false
	}
	return scanColonFile(t, "/etc/passwd", func(f []string) bool {
		return len(f) < 4 || f[3] != gid || f[0] == u.Username
	})
}

// scanColonFile calls each for every line's fields until it returns false;
// it reports false then, or when the file can't be read.
func scanColonFile(t *testing.T, path string, each func([]string) bool) bool {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		if !each(strings.Split(s.Text(), ":")) {
			return false
		}
	}
	return s.Err() == nil
}

// TestCheckScheduleEnv_KeepsHostUserPrivateGroupDir reproduces niwa#834 on a
// host with user-private groups: a 0775 directory the user owns, whose group
// is the user's own private group, can't be written by any other user, so
// install keeps it on PATH instead of dropping it.
func TestCheckScheduleEnv_KeepsHostUserPrivateGroupDir(t *testing.T) {
	if !hostHasUserPrivateGroup(t) {
		t.Skip("the test user's primary group isn't a user-private group on this host")
	}
	dir := privateDir(t)
	if err := os.Chmod(dir, 0o775); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o775); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(bin, 0o775); err != nil {
		t.Fatal(err)
	}
	if err := CheckPathValue("PATH entry", bin, t.TempDir(), os.Getuid()); err != nil {
		t.Fatalf("a 0775 directory in the user's private group failed its check: %v", err)
	}
	got, err := CheckScheduleEnv(map[string]string{"PATH": bin + string(os.PathListSeparator) + "/usr/bin"}, t.TempDir(), os.Getuid())
	if err != nil {
		t.Fatalf("CheckScheduleEnv: %v", err)
	}
	if len(got.Dropped) != 0 {
		t.Errorf("dropped %v, want nothing dropped", got.Dropped)
	}
}
