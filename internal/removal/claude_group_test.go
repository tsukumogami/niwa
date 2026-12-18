package removal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// openChain makes every directory on the way to the job directory open to
// search by group and others, so a write bit on the jobs root or the job
// directory is judged on its own and no closed directory excuses it.
func (f vetFixture) openChain(t *testing.T) {
	t.Helper()
	for _, d := range []string{filepath.Join(f.home, ".claude"), f.jobs} {
		if err := os.Chmod(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func chmodAll(t *testing.T, mode os.FileMode, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
	}
}

// vetWith is the vet with the group test replaced.
func vetWith(private func(gid uint32) (bool, error)) jobDirVet {
	v := defaultJobDirVet()
	v.groupIsPrivate = private
	return v
}

func never(t *testing.T) func(uint32) (bool, error) {
	return func(gid uint32) (bool, error) {
		t.Errorf("the group test ran for gid %d, though a closed directory excuses the write bit", gid)
		return false, nil
	}
}

func always(uint32) (bool, error) { return true, nil }
func shared(uint32) (bool, error) { return false, nil }

// A job directory made under umask 0002 is mode 775. With ~/.claude at mode
// 700 no other account can reach it, so it passes whatever the group, on
// every platform, and the group files are not read.
func TestVetJobDirPassesAGroupWritableDirectoryBehindAClosedDirectory(t *testing.T) {
	f := newVetFixture(t)
	chmodAll(t, 0o775, f.jobs, f.jobDir, filepath.Join(f.jobDir, "scratch"))
	if err := vetWith(never(t)).run(context.Background(), f.jobs, f.home, f.id, f.id); err != nil {
		t.Fatalf("the vet refused a 775 job directory behind a 700 directory: %v", err)
	}
	// Other write too: nobody but the person can reach it.
	chmodAll(t, 0o777, f.jobs, f.jobDir)
	if err := vetWith(never(t)).run(context.Background(), f.jobs, f.home, f.id, f.id); err != nil {
		t.Fatalf("the vet refused a 777 job directory behind a 700 directory: %v", err)
	}
}

// A closed directory whose group may search closes only when that group is
// the person's private group.
func TestVetJobDirGroupSearchableDirectoryClosesOnlyForAPrivateGroup(t *testing.T) {
	for _, c := range []struct {
		name    string
		private func(uint32) (bool, error)
		ok      bool
	}{
		{"private group", always, true},
		{"shared group", shared, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newVetFixture(t)
			chmodAll(t, 0o710, filepath.Join(f.home, ".claude"))
			chmodAll(t, 0o775, f.jobs, f.jobDir)
			// The jobs root is open to group search with a shared group too, so only
			// a directory further up could close it.
			err := vetWith(c.private).run(context.Background(), f.jobs, f.home, f.id, f.id)
			if c.ok && err != nil {
				t.Fatalf("refused: %v", err)
			}
			if !c.ok {
				ve := vetErr(t, err)
				if VetClass(ve) != KeepHeld || VetWritablePath(ve) == "" {
					t.Errorf("want a held refusal naming a directory, got %q (class %v)", ve.Reason, VetClass(ve))
				}
			}
		})
	}
}

// Without a closed directory, a group-write bit passes only for the person's
// private group; other write never passes.
func TestVetJobDirGroupWriteNeedsAPrivateGroup(t *testing.T) {
	f := newVetFixture(t)
	f.openChain(t)
	chmodAll(t, 0o775, f.jobs, f.jobDir, filepath.Join(f.jobDir, "scratch"))

	if err := vetWith(always).run(context.Background(), f.jobs, f.home, f.id, f.id); err != nil {
		t.Fatalf("a 775 job directory of a private group was refused: %v", err)
	}

	err := vetWith(shared).run(context.Background(), f.jobs, f.home, f.id, f.id)
	ve := vetErr(t, err)
	if VetClass(err) != KeepHeld {
		t.Errorf("a shared group is %v, want held", VetClass(err))
	}
	if ve.Path != f.jobs || !strings.Contains(ve.Reason, "writable by group or others (mode 775)") {
		t.Errorf("vet named %q: %s", ve.Path, ve.Reason)
	}
	if want := "chmod go-w " + f.jobs; !strings.Contains(ve.Remedy, want) {
		t.Errorf("remedy %q doesn't name %q", ve.Remedy, want)
	}

	chmodAll(t, 0o777, f.jobDir)
	chmodAll(t, 0o755, f.jobs)
	ve = vetErr(t, vetWith(always).run(context.Background(), f.jobs, f.home, f.id, f.id))
	if ve.Path != f.jobDir || VetClass(ve) != KeepHeld {
		t.Errorf("other write passed a private group: %q (%s)", ve.Path, ve.Reason)
	}
}

// A subdirectory changed to a shared group refuses, though the job
// directory's own group is private.
func TestVetJobDirNestedDirectoryOfAnotherGroupRefuses(t *testing.T) {
	f := newVetFixture(t)
	f.openChain(t)
	nested := filepath.Join(f.jobDir, "scratch")
	chmodAll(t, 0o775, f.jobs, f.jobDir, nested)
	v := defaultJobDirVet()
	v.gid = func(info os.FileInfo) (uint32, bool) {
		if info.Name() == "scratch" {
			return 2, true
		}
		return 1, true
	}
	v.groupIsPrivate = func(gid uint32) (bool, error) { return gid == 1, nil }
	ve := vetErr(t, v.run(context.Background(), f.jobs, f.home, f.id, f.id))
	if ve.Path != nested || VetWritablePath(ve) != nested {
		t.Errorf("vet named %q (%s), want the nested directory %s", ve.Path, ve.Reason, nested)
	}
}

// A group the vet can't read the answer for is a check that couldn't run,
// with run-again as the way out and no chmod.
func TestVetJobDirUnreadableGroupIsCouldNotCheck(t *testing.T) {
	f := newVetFixture(t)
	f.openChain(t)
	chmodAll(t, 0o775, f.jobDir)
	err := vetWith(func(uint32) (bool, error) { return false, os.ErrPermission }).run(context.Background(), f.jobs, f.home, f.id, f.id)
	ve := vetErr(t, err)
	if VetClass(err) != KeepCouldNotCheck {
		t.Fatalf("class %v, want could-not-check (%s)", VetClass(err), ve.Reason)
	}
	if VetWritablePath(err) != "" || strings.Contains(ve.Remedy, "chmod") {
		t.Errorf("an unreadable group named a chmod: %q", ve.Remedy)
	}
	if !strings.Contains(ve.Remedy, "Run this again") {
		t.Errorf("remedy %q doesn't say to run it again", ve.Remedy)
	}
}

// A directory on the way that grants its group search is closed only for a
// private group. When the group files can't be read, the vet can't say it
// isn't closed, so a write bit below it is could-not-check, not held.
func TestVetJobDirUnreadableGroupOnTheWayIsCouldNotCheck(t *testing.T) {
	f := newVetFixture(t)
	chmodAll(t, 0o710, filepath.Join(f.home, ".claude"))
	chmodAll(t, 0o777, f.jobs, f.jobDir)
	err := vetWith(func(uint32) (bool, error) { return false, os.ErrPermission }).run(context.Background(), f.jobs, f.home, f.id, f.id)
	ve := vetErr(t, err)
	if VetClass(err) != KeepCouldNotCheck {
		t.Fatalf("class %v, want could-not-check (%s)", VetClass(err), ve.Reason)
	}
	if VetWritablePath(err) != "" || strings.Contains(ve.Remedy, "chmod") {
		t.Errorf("an unreadable group named a chmod: %q", ve.Remedy)
	}
	if !strings.Contains(ve.Remedy, "Run this again") {
		t.Errorf("remedy %q doesn't say to run it again", ve.Remedy)
	}
}

// A vet that runs out of time or can't read an entry is could-not-check; one
// that finds a link, a foreign owner or an open directory is held.
func TestVetClass(t *testing.T) {
	f := newVetFixture(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := VetJobDir(ctx, f.jobs, f.home, f.id, f.id)
	vetErr(t, err)
	if VetClass(err) != KeepCouldNotCheck {
		t.Errorf("a vet out of time is %v, want could-not-check", VetClass(err))
	}

	// A directory the vet can't list.
	unreadable := filepath.Join(f.jobDir, "scratch")
	chmodAll(t, 0o000, unreadable)
	t.Cleanup(func() { _ = os.Chmod(unreadable, 0o700) })
	if os.Geteuid() != 0 {
		err = VetJobDir(context.Background(), f.jobs, f.home, f.id, f.id)
		vetErr(t, err)
		if VetClass(err) != KeepCouldNotCheck {
			t.Errorf("an unreadable directory is %v, want could-not-check", VetClass(err))
		}
	}
	chmodAll(t, 0o700, unreadable)

	link := filepath.Join(f.jobDir, "dir-link")
	if err := os.Symlink(f.base, link); err != nil {
		t.Fatal(err)
	}
	err = VetJobDir(context.Background(), f.jobs, f.home, f.id, f.id)
	vetErr(t, err)
	if VetClass(err) != KeepHeld {
		t.Errorf("a link is %v, want held", VetClass(err))
	}

	v := defaultJobDirVet()
	v.uid++
	err = v.run(context.Background(), f.jobs, f.home, f.id, f.id)
	vetErr(t, err)
	if VetClass(err) != KeepHeld {
		t.Errorf("a foreign owner is %v, want held", VetClass(err))
	}
	if VetClass(os.ErrNotExist) != KeepHeld {
		t.Errorf("a plain error is %v, want held", VetClass(os.ErrNotExist))
	}
}

// modeShift reports a different mode for one path from the nth read on.
type shiftedInfo struct {
	os.FileInfo
	mode os.FileMode
}

func (s shiftedInfo) Mode() os.FileMode { return s.mode }

// A closed directory the vet relied on is read again before the removal, so
// a mode opened in between refuses.
func TestVetJobDirRefusesWhenTheClosedDirectoryIsOpenedAfterTheVet(t *testing.T) {
	f := newVetFixture(t)
	chmodAll(t, 0o775, f.jobDir)
	closedDir := filepath.Join(f.home, ".claude")
	v := vetWith(shared)
	reads := 0
	v.lstat = func(p string) (os.FileInfo, error) {
		info, err := os.Lstat(p)
		if err == nil && p == closedDir {
			reads++
			if reads > 1 {
				return shiftedInfo{info, os.ModeDir | 0o755}, nil
			}
		}
		return info, err
	}
	ve := vetErr(t, v.run(context.Background(), f.jobs, f.home, f.id, f.id))
	if ve.Path != closedDir || VetClass(ve) != KeepHeld {
		t.Errorf("vet named %q (%s), want the opened directory %s as held", ve.Path, ve.Reason, closedDir)
	}
	if reads < 2 {
		t.Errorf("the closed directory was read %d time(s); want a second read before the removal", reads)
	}
}

// The group's answer is read again before the removal too.
func TestVetJobDirRefusesWhenThePrivateGroupGainsAMemberAfterTheVet(t *testing.T) {
	f := newVetFixture(t)
	f.openChain(t)
	chmodAll(t, 0o775, f.jobDir)
	asked := 0
	v := vetWith(func(uint32) (bool, error) {
		asked++
		return asked == 1, nil
	})
	ve := vetErr(t, v.run(context.Background(), f.jobs, f.home, f.id, f.id))
	if ve.Path != f.jobDir || VetWritablePath(ve) != f.jobDir {
		t.Errorf("vet named %q (%s), want the job directory", ve.Path, ve.Reason)
	}
}

// groupFixture writes passwd, group and nsswitch.conf files for the person
// (uid 1500, named me) and returns the account files.
type groupFixture struct {
	dir                     string
	passwd, group, nsswitch string
}

func newGroupFixture(t *testing.T) groupFixture {
	t.Helper()
	g := groupFixture{
		dir: t.TempDir(),
		passwd: "root:x:0:0:root:/root:/bin/sh\n" +
			"me:x:1500:1500:me:/home/me:/bin/sh\n" +
			"other:x:1600:1600:other:/home/other:/bin/sh\n",
		group:    "root:x:0:\nme:x:1500:\nother:x:1600:\nstaff:x:50:me,other\n",
		nsswitch: "# a comment\npasswd:         files systemd\nhosts: files dns\n",
	}
	g.nsswitch = "passwd: files\ngroup: files\nhosts: files dns\n"
	return g
}

func (g groupFixture) files(t *testing.T) accountFiles {
	t.Helper()
	write := func(name, content string) string {
		p := filepath.Join(g.dir, name)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	return accountFiles{
		passwd:   write("passwd", g.passwd),
		group:    write("group", g.group),
		nsswitch: write("nsswitch.conf", g.nsswitch),
		goos:     "linux",
	}
}

func TestGroupIsPrivate(t *testing.T) {
	t.Run("the person's own group with no other member", func(t *testing.T) {
		g := newGroupFixture(t)
		ok, err := g.files(t).groupIsPrivate(1500, 1500)
		if err != nil || !ok {
			t.Fatalf("= %v, %v; want true", ok, err)
		}
	})
	t.Run("a second member in the group file", func(t *testing.T) {
		g := newGroupFixture(t)
		g.group = strings.Replace(g.group, "me:x:1500:", "me:x:1500:other", 1)
		if ok, err := g.files(t).groupIsPrivate(1500, 1500); err != nil || ok {
			t.Fatalf("= %v, %v; want false", ok, err)
		}
	})
	t.Run("another account has it as its primary group", func(t *testing.T) {
		g := newGroupFixture(t)
		g.passwd = strings.Replace(g.passwd, "other:x:1600:1600", "other:x:1600:1500", 1)
		if ok, err := g.files(t).groupIsPrivate(1500, 1500); err != nil || ok {
			t.Fatalf("= %v, %v; want false", ok, err)
		}
	})
	t.Run("a group that isn't the person's primary group", func(t *testing.T) {
		g := newGroupFixture(t)
		if ok, err := g.files(t).groupIsPrivate(1500, 1600); err != nil || ok {
			t.Fatalf("= %v, %v; want false", ok, err)
		}
	})
	t.Run("root and system groups", func(t *testing.T) {
		g := newGroupFixture(t)
		g.passwd = strings.Replace(g.passwd, "me:x:1500:1500", "me:x:1500:50", 1)
		if ok, err := g.files(t).groupIsPrivate(1500, 50); err != nil || ok {
			t.Fatalf("system group = %v, %v; want false", ok, err)
		}
		if ok, err := g.files(t).groupIsPrivate(0, 0); err != nil || ok {
			t.Fatalf("root = %v, %v; want false", ok, err)
		}
	})
	t.Run("darwin never passes", func(t *testing.T) {
		g := newGroupFixture(t)
		f := g.files(t)
		f.goos = "darwin"
		if ok, err := f.groupIsPrivate(1500, 1500); err != nil || ok {
			t.Fatalf("= %v, %v; want false, whatever the files say", ok, err)
		}
	})
	for _, c := range []struct {
		name   string
		break_ func(*groupFixture)
	}{
		{"a source besides files for group", func(g *groupFixture) { g.nsswitch = "passwd: files\ngroup: files sss\n" }},
		{"a source besides files for passwd", func(g *groupFixture) { g.nsswitch = "passwd: ldap files\ngroup: files\n" }},
		{"no line for group", func(g *groupFixture) { g.nsswitch = "passwd: files\n" }},
		{"two group lines for the id", func(g *groupFixture) { g.group += "dup:x:1500:\n" }},
		{"a malformed group line", func(g *groupFixture) { g.group += "broken\n" }},
		{"a malformed passwd line", func(g *groupFixture) { g.passwd += "broken:x\n" }},
		{"no final newline", func(g *groupFixture) { g.group = strings.TrimSuffix(g.group, "\n") }},
		{"no account for the person", func(g *groupFixture) { g.passwd = strings.Replace(g.passwd, "me:x:1500", "me:x:1501", 1) }},
	} {
		t.Run(c.name+" is an error", func(t *testing.T) {
			g := newGroupFixture(t)
			c.break_(&g)
			ok, err := g.files(t).groupIsPrivate(1500, 1500)
			if err == nil || ok {
				t.Fatalf("= %v, %v; want false and an error", ok, err)
			}
			if strings.Contains(err.Error(), "other") && !strings.Contains(err.Error(), g.dir) {
				t.Errorf("the error names an account: %v", err)
			}
		})
	}
	t.Run("a missing file and a symbolic link are errors", func(t *testing.T) {
		g := newGroupFixture(t)
		f := g.files(t)
		f.nsswitch = filepath.Join(g.dir, "missing")
		if ok, err := f.groupIsPrivate(1500, 1500); err == nil || ok {
			t.Fatalf("a missing nsswitch.conf = %v, %v; want an error", ok, err)
		}
		f = g.files(t)
		real := f.group + ".real"
		if err := os.Rename(f.group, real); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, f.group); err != nil {
			t.Fatal(err)
		}
		if ok, err := f.groupIsPrivate(1500, 1500); err == nil || ok {
			t.Fatalf("a linked group file = %v, %v; want an error", ok, err)
		}
	})
	t.Run("a file larger than the bound is an error", func(t *testing.T) {
		g := newGroupFixture(t)
		g.group += strings.Repeat("x", maxAccountFile) + "\n"
		if ok, err := g.files(t).groupIsPrivate(1500, 1500); err == nil || ok {
			t.Fatalf("= %v, %v; want an error", ok, err)
		}
	})
}

// A context that has run out is checked at the start, so a vet over a
// directory tree stops at the deadline.
func TestVetJobDirDeadlineIsCouldNotCheck(t *testing.T) {
	f := newVetFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	time.Sleep(time.Millisecond)
	err := VetJobDir(ctx, f.jobs, f.home, f.id, f.id)
	vetErr(t, err)
	if VetClass(err) != KeepCouldNotCheck || !strings.Contains(VetRemedy(err), "Run this again") {
		t.Errorf("class %v, remedy %q", VetClass(err), VetRemedy(err))
	}
}
