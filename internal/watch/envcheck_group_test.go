package watch

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// withAccounts points userPrivateGroup at a fake passwd and group file for
// the rest of the test.
func withAccounts(t *testing.T, passwd, group string) {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "passwd")
	g := filepath.Join(dir, "group")
	if err := os.WriteFile(p, []byte(passwd), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(g, []byte(group), 0o600); err != nil {
		t.Fatal(err)
	}
	oldP, oldG := passwdFile, groupFile
	passwdFile, groupFile = p, g
	t.Cleanup(func() { passwdFile, groupFile = oldP, oldG })
}

// sharedGroupAccounts points userPrivateGroup at account files where gid has
// a member other than the test user, so a group-writable path is refused
// whatever the host's own files say.
func sharedGroupAccounts(t *testing.T, gid int) {
	t.Helper()
	withAccounts(t, fmt.Sprintf("me:x:%d:%d::/h:/bin/sh\n", os.Getuid(), gid), fmt.Sprintf("me:x:%d:me,other\n", gid))
}

// privateGroupAccounts points userPrivateGroup at account files where gid is
// the test user's private group.
func privateGroupAccounts(t *testing.T, gid int) {
	t.Helper()
	withAccounts(t, fmt.Sprintf("me:x:%d:%d::/h:/bin/sh\n", os.Getuid(), gid), fmt.Sprintf("me:x:%d:\n", gid))
}

// groupOf is the group that owns path.
func groupOf(t *testing.T, path string) int {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	_, gid, ok := fileOwner(info)
	if !ok {
		t.Fatal("no owner")
	}
	return gid
}

// groupWritableDir is a 0775 directory the test user owns, and its group.
func groupWritableDir(t *testing.T) (string, int) {
	t.Helper()
	d := privateDir(t)
	if err := os.Chmod(d, 0o775); err != nil {
		t.Fatal(err)
	}
	return d, groupOf(t, d)
}

// TestCheckPathValue_UserPrivateGroup: a group-writable path the user owns
// passes only when its group is one no other user can belong to, read from
// the local account files, failing closed on anything it can't vouch for.
// A world bit, and an owner other than the user, are still refused.
func TestCheckPathValue_UserPrivateGroup(t *testing.T) {
	uid := os.Getuid()
	dir, gid := groupWritableDir(t)
	me := fmt.Sprintf("me:x:%d:%d::/home/me:/bin/sh\n", uid, gid)
	other := fmt.Sprintf("other:x:%d:%d::/home/other:/bin/sh\n", uid+4242, gid+4242)
	otherPrimary := fmt.Sprintf("other:x:%d:%d::/home/other:/bin/sh\n", uid+4242, gid)
	privateGroup := fmt.Sprintf("me:x:%d:\n", gid)

	pass := map[string][2]string{
		"no members":           {me + other, privateGroup},
		"only the user listed": {me + other, fmt.Sprintf("me:x:%d:me\n", gid)},
		"comments and blanks":  {"# local\n\n" + me + other, "# groups\n" + privateGroup},
	}
	for name, db := range pass {
		t.Run("pass/"+name, func(t *testing.T) {
			withAccounts(t, db[0], db[1])
			if err := CheckPathValue("X", dir, t.TempDir(), uid); err != nil {
				t.Errorf("a 0775 directory in a user-private group failed: %v", err)
			}
		})
	}

	refuse := map[string][2]string{
		"another member":               {me + other, fmt.Sprintf("me:x:%d:me,other\n", gid)},
		"another user's primary group": {me + otherPrimary, privateGroup},
		"group not listed":             {me + other, fmt.Sprintf("me:x:%d:\n", gid+1)},
		"user not listed":              {other, privateGroup},
		"NIS compat line in group":     {me + other, privateGroup + "+:::\n"},
		"NIS compat line in passwd":    {me + other + "+::::::\n", privateGroup},
		"malformed group line":         {me + other, privateGroup + "broken\n"},
		"group file unreadable":        {me + other, privateGroup},
	}
	for name, db := range refuse {
		t.Run("refuse/"+name, func(t *testing.T) {
			withAccounts(t, db[0], db[1])
			if name == "group file unreadable" {
				groupFile = filepath.Join(t.TempDir(), "absent")
			}
			err := CheckPathValue("X", dir, t.TempDir(), uid)
			if err == nil || !strings.Contains(err.Error(), "is group-writable") || !strings.Contains(err.Error(), "chmod g-w") {
				t.Errorf("CheckPathValue = %v, want a group-writable refusal that names chmod g-w", err)
			}
		})
	}

	t.Run("refuse/world-writable", func(t *testing.T) {
		withAccounts(t, me+other, privateGroup)
		ww := privateDir(t)
		if err := os.Chmod(ww, 0o777); err != nil {
			t.Fatal(err)
		}
		err := CheckPathValue("X", ww, t.TempDir(), uid)
		if err == nil || !strings.Contains(err.Error(), "is world-writable") {
			t.Errorf("CheckPathValue = %v, want a world-writable refusal", err)
		}
	})
	t.Run("refuse/owned by someone else", func(t *testing.T) {
		// Asked as another uid whose private group the directory is in: the
		// owner rule refuses it before the group rule is read.
		withAccounts(t, otherPrimary, privateGroup)
		err := CheckPathValue("X", dir, t.TempDir(), uid+4242)
		if err == nil || !strings.Contains(err.Error(), "is owned by uid") {
			t.Errorf("CheckPathValue = %v, want an owner refusal", err)
		}
	})
}

// TestCheckScheduleEnv_DroppedEntryCarriesReason: a user-private-group PATH
// entry is kept, and one whose group has another member is dropped with the
// reason it failed.
func TestCheckScheduleEnv_DroppedEntryCarriesReason(t *testing.T) {
	uid := os.Getuid()
	dir, gid := groupWritableDir(t)

	privateGroupAccounts(t, gid)
	got, err := CheckScheduleEnv(map[string]string{"PATH": dir}, t.TempDir(), uid)
	if err != nil || got.Values["PATH"] != dir || len(got.Dropped) != 0 {
		t.Fatalf("private group: values %v, dropped %v, err %v; want %s kept", got.Values, got.Dropped, err, dir)
	}

	sharedGroupAccounts(t, gid)
	got, err = CheckScheduleEnv(map[string]string{"PATH": dir + string(os.PathListSeparator) + "/usr/bin"}, t.TempDir(), uid)
	if err != nil {
		t.Fatalf("CheckScheduleEnv: %v", err)
	}
	if got.Values["PATH"] != "/usr/bin" {
		t.Errorf("PATH = %q, want only /usr/bin kept", got.Values["PATH"])
	}
	if len(got.Dropped) != 1 || got.Dropped[0].Entry != dir || !strings.HasPrefix(got.Dropped[0].Reason, "is group-writable (mode drwxrwxr-x)") {
		t.Errorf("dropped %+v, want %s with a group-writable reason", got.Dropped, dir)
	}
}

// TestCheckBinary_UserPrivateGroup: a binary and its directory, both 0775
// in the user's private group, pass the check every scheduled pass runs, so
// a pass doesn't refuse what install accepted; a shared group still fails.
func TestCheckBinary_UserPrivateGroup(t *testing.T) {
	uid := os.Getuid()
	dir, gid := groupWritableDir(t)
	bin := filepath.Join(dir, "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o775); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(bin, 0o775); err != nil {
		t.Fatal(err)
	}
	rec := ScheduleBinary{Name: "claude", Path: bin, RealPath: bin, UID: uid, Mode: 0o775}

	privateGroupAccounts(t, gid)
	if err := CheckBinary(rec, bin, uid); err != nil {
		t.Errorf("a binary in the user's private group failed: %v", err)
	}
	sharedGroupAccounts(t, gid)
	if err := CheckBinary(rec, bin, uid); err == nil || !strings.Contains(err.Error(), "is group-writable") {
		t.Errorf("a binary writable by a shared group: %v, want a group-writable refusal", err)
	}
}
