package watch

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/tsukumogami/niwa/internal/privategroup"
)

// groupRule makes the private-group rule answer private and err for the rest
// of the test, whatever the host's own account files say. The rule's own
// cases are internal/privategroup's.
func groupRule(t *testing.T, private bool, err error) {
	t.Helper()
	old := groupIsPrivate
	groupIsPrivate = func(uint32, uint32) (bool, error) { return private, err }
	t.Cleanup(func() { groupIsPrivate = old })
}

// groupUnknown makes the private-group rule answer that it can't tell, as on a
// host where sssd has run.
func groupUnknown(t *testing.T) {
	t.Helper()
	groupRule(t, false, &privategroup.UnknownError{GID: 1500, Group: "alice", Cause: "sssd is set up here and can add members"})
}

// unknownReason is what a refusal under groupUnknown says of the group.
const unknownReason = "by group alice (1500), and niwa can't tell whether that is your own private group: sssd is set up here and can add members; run `chmod g-w "

// groupWritableDir is a 0775 directory the test user owns.
func groupWritableDir(t *testing.T) string {
	t.Helper()
	d := privateDir(t)
	if err := os.Chmod(d, 0o775); err != nil {
		t.Fatal(err)
	}
	return d
}

// TestCheckPathValue_GroupWritable: a group-writable path the user owns
// passes only when its group is the user's private group. One whose group
// can't be told is refused with the group and the cause, and isn't said to
// have another user in its group. A world bit, and an owner other than the
// user, are refused whatever the group.
func TestCheckPathValue_GroupWritable(t *testing.T) {
	uid := os.Getuid()
	dir := groupWritableDir(t)
	check := func() string {
		if err := CheckPathValue("X", dir, "", uid); err != nil {
			return err.Error()
		}
		return ""
	}

	t.Run("private", func(t *testing.T) {
		groupRule(t, true, nil)
		if got := check(); got != "" {
			t.Errorf("a 0775 directory in the user's private group failed: %s", got)
		}
	})
	t.Run("not private", func(t *testing.T) {
		groupRule(t, false, nil)
		got := check()
		for _, want := range []string{"is group-writable", "which a user other than you can belong to", "run `chmod g-w " + dir} {
			if !strings.Contains(got, want) {
				t.Errorf("refusal %q, want it to say %q", got, want)
			}
		}
	})
	t.Run("can't tell", func(t *testing.T) {
		groupUnknown(t)
		got := check()
		if want := "is group-writable (mode drwxrwxr-x) " + unknownReason + dir + "`"; !strings.HasSuffix(got, want) {
			t.Errorf("refusal %q, want it to end %q", got, want)
		}
		if strings.Contains(got, "user other than you") {
			t.Errorf("refusal %q says another user is in the group", got)
		}
	})
	t.Run("can't tell, with characters that don't show", func(t *testing.T) {
		groupRule(t, false, &privategroup.UnknownError{GID: 1500, Group: "al\x1b[2Jice", Cause: "the user service a\nb\u202ec can add members"})
		got := check()
		for _, want := range []string{"group al<U+001B>[2Jice (1500)", "service a<U+000A>b<U+202E>c can add"} {
			if !strings.Contains(got, want) {
				t.Errorf("refusal %q, want it to show %q", got, want)
			}
		}
	})
	t.Run("asked about the user and the path's group", func(t *testing.T) {
		// A group whose number isn't the uid's, where the user has one, so
		// the two can't be taken for each other.
		dir := groupWritableDir(t)
		groups, err := os.Getgroups()
		if err != nil {
			t.Fatal(err)
		}
		for _, gid := range groups {
			if gid != uid && os.Chown(dir, -1, gid) == nil {
				break
			}
		}
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		want := [2]uint32{uint32(uid), info.Sys().(*syscall.Stat_t).Gid}
		var got [2]uint32
		groupRule(t, true, nil)
		groupIsPrivate = func(uid, gid uint32) (bool, error) {
			got = [2]uint32{uid, gid}
			return true, nil
		}
		if err := CheckPathValue("X", dir, "", uid); err != nil || got != want {
			t.Errorf("asked about uid and gid %v, want %v; refusal %v", got, want, err)
		}
	})
	t.Run("world-writable", func(t *testing.T) {
		groupRule(t, true, nil)
		ww := privateDir(t)
		if err := os.Chmod(ww, 0o777); err != nil {
			t.Fatal(err)
		}
		if err := CheckPathValue("X", ww, "", uid); err == nil || !strings.Contains(err.Error(), "is world-writable") {
			t.Errorf("CheckPathValue = %v, want a world-writable refusal", err)
		}
	})
	t.Run("owned by someone else", func(t *testing.T) {
		groupRule(t, true, nil)
		if err := CheckPathValue("X", dir, "", uid+4242); err == nil || !strings.Contains(err.Error(), "is owned by uid") {
			t.Errorf("CheckPathValue = %v, want an owner refusal", err)
		}
	})
	t.Run("owned by root", func(t *testing.T) {
		// Debian and Ubuntu ship this one 2775, owned by root and group staff.
		const local = "/var/local"
		info, err := os.Stat(local)
		if err != nil || uid == 0 || info.Mode().Perm() != 0o775 || info.Sys().(*syscall.Stat_t).Uid != 0 {
			t.Skipf("%s isn't a group-writable directory of root's here", local)
		}
		groupRule(t, true, nil)
		if err := CheckPathValue("X", local, "", uid); err == nil || !strings.Contains(err.Error(), "is group-writable") {
			t.Errorf("CheckPathValue = %v, want a group-writable refusal", err)
		}
	})
}

// TestCheckScheduleEnv_DroppedEntryCarriesReason: a PATH entry in the user's
// private group is kept, and one whose group isn't private, or can't be told,
// is dropped with the reason it failed.
func TestCheckScheduleEnv_DroppedEntryCarriesReason(t *testing.T) {
	uid := os.Getuid()
	dir := groupWritableDir(t)

	groupRule(t, true, nil)
	got, err := CheckScheduleEnv(map[string]string{"PATH": dir}, t.TempDir(), uid)
	if err != nil || got.Values["PATH"] != dir || len(got.Dropped) != 0 {
		t.Fatalf("private group: values %v, dropped %v, err %v; want %s kept", got.Values, got.Dropped, err, dir)
	}

	for name, c := range map[string]struct {
		rule func(*testing.T)
		want string
	}{
		"not private": {func(t *testing.T) { groupRule(t, false, nil) }, "which a user other than you can belong to"},
		"can't tell":  {groupUnknown, unknownReason + dir + "`"},
	} {
		t.Run(name, func(t *testing.T) {
			c.rule(t)
			got, err := CheckScheduleEnv(map[string]string{"PATH": dir + string(os.PathListSeparator) + "/usr/bin"}, t.TempDir(), uid)
			if err != nil {
				t.Fatalf("CheckScheduleEnv: %v", err)
			}
			if got.Values["PATH"] != "/usr/bin" {
				t.Errorf("PATH = %q, want only /usr/bin kept", got.Values["PATH"])
			}
			if len(got.Dropped) != 1 || got.Dropped[0].Entry != dir ||
				!strings.HasPrefix(got.Dropped[0].Reason, "is group-writable (mode drwxrwxr-x)") || !strings.Contains(got.Dropped[0].Reason, c.want) {
				t.Errorf("dropped %+v, want %s with a group-writable reason that says %q", got.Dropped, dir, c.want)
			}
		})
	}
}

// TestCheckBinary_GroupWritable: a binary and its directory, both 0775 in the
// user's private group, pass the check every scheduled pass runs, so a pass
// doesn't refuse what install accepted; a group that isn't private, or can't
// be told, fails either one.
func TestCheckBinary_GroupWritable(t *testing.T) {
	uid := os.Getuid()
	dir := groupWritableDir(t)
	bin := filepath.Join(dir, "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o775); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(bin, 0o775); err != nil {
		t.Fatal(err)
	}
	rec := ScheduleBinary{Name: "claude", Path: bin, RealPath: bin, UID: uid, Mode: 0o775}

	groupRule(t, true, nil)
	if err := CheckBinary(rec, bin, uid); err != nil {
		t.Errorf("a binary in the user's private group failed: %v", err)
	}
	groupRule(t, false, nil)
	if err := CheckBinary(rec, bin, uid); err == nil || !strings.Contains(err.Error(), "is group-writable") {
		t.Errorf("a binary writable by a shared group: %v, want a group-writable refusal", err)
	}
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := CheckBinary(rec, bin, uid); err == nil || !strings.Contains(err.Error(), "claude directory "+dir+" is group-writable") {
		t.Errorf("a binary in a directory writable by a shared group: %v, want a group-writable refusal", err)
	}
	if err := os.Chmod(bin, 0o775); err != nil {
		t.Fatal(err)
	}
	groupUnknown(t)
	if err := CheckBinary(rec, bin, uid); err == nil || !strings.Contains(err.Error(), "claude at "+bin+" is group-writable") || !strings.Contains(err.Error(), unknownReason+bin+"`") {
		t.Errorf("a binary whose group can't be told: %v, want a refusal that says why", err)
	}
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := CheckBinary(rec, bin, uid); err == nil || !strings.Contains(err.Error(), "claude directory "+dir+" is group-writable") || !strings.Contains(err.Error(), unknownReason+dir+"`") {
		t.Errorf("a binary in a directory whose group can't be told: %v, want a refusal that says why", err)
	}
}
