package removal

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/privategroup"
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

// An error with no cause that lasts is a check that couldn't run, with
// run-again as the way out and no chmod.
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
// private group. When the group rule fails, the vet can't say it isn't
// closed, so a write bit below it is could-not-check, not held.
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

// unknown is a group test that can't tell who is in alice's group, for cause.
func unknown(cause string, transient bool) func(uint32) (bool, error) {
	return func(gid uint32) (bool, error) {
		return false, &privategroup.UnknownError{GID: gid, Group: "alice", Cause: cause, Transient: transient}
	}
}

const sssdCause = "sssd is set up here and can add members"

// A group niwa can't tell the members of is named with the directory and the
// cause, and the way out closes the folder the jobs root sits in, since
// running again changes nothing.
func TestVetJobDirUnknownGroupNamesTheCauseAndClosesTheFolder(t *testing.T) {
	f := newVetFixture(t)
	f.openChain(t)
	chmodAll(t, 0o775, f.jobDir)
	run := func() error {
		return vetWith(unknown(sssdCause, false)).run(context.Background(), f.jobs, f.home, f.id, f.id)
	}
	err := run()
	ve := vetErr(t, err)
	if want := "can't tell whether another account can write to " + f.jobDir + " through group alice (1500): " + sssdCause; strings.Replace(ve.Reason, gidLabel(t, f.jobDir), "(1500)", 1) != want {
		t.Errorf("reason %q, want %q", ve.Reason, want)
	}
	if VetClass(err) != KeepCouldNotCheck || VetWritablePath(err) != "" {
		t.Errorf("class %v, writable path %q; want could-not-check and none", VetClass(err), VetWritablePath(err))
	}
	config := filepath.Join(f.home, ".claude")
	want := "Running this again gives the same answer. If no other account is in group alice, run chmod 700 " + ShellWord(config) +
		" and then run this again. That closes the folder to other accounts, for later sessions too."
	if ve.Remedy != want || VetRemedyByHand(err) != want {
		t.Errorf("remedy\n%q and\n%q, want\n%q", ve.Remedy, VetRemedyByHand(err), want)
	}
	// The way out works: the same group test, asked of nothing.
	chmodAll(t, 0o700, config)
	if err := run(); err != nil {
		t.Errorf("refused after the way out was taken: %v", err)
	}
}

// gidLabel is the group id of the directory at p as a message shows it.
func gidLabel(t *testing.T, p string) string {
	t.Helper()
	info, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	gid, ok := statGID(info)
	if !ok {
		t.Fatal("no group id")
	}
	return "(" + strconv.FormatUint(uint64(gid), 10) + ")"
}

// A directory on the way that its group may search is the one niwa can't call
// closed, so the refusal names it.
func TestVetJobDirUnknownGroupOnTheWay(t *testing.T) {
	f := newVetFixture(t)
	config := filepath.Join(f.home, ".claude")
	chmodAll(t, 0o770, config)
	chmodAll(t, 0o777, f.jobs)
	err := vetWith(unknown(sssdCause, false)).run(context.Background(), f.jobs, f.home, f.id, f.id)
	ve := vetErr(t, err)
	if !strings.HasPrefix(ve.Reason, "can't tell whether another account can reach "+config+" through group alice (") || !strings.HasSuffix(ve.Reason, sssdCause) {
		t.Errorf("reason %q", ve.Reason)
	}
	if VetClass(err) != KeepCouldNotCheck || !strings.Contains(ve.Remedy, "chmod 700 "+ShellWord(config)) {
		t.Errorf("class %v, remedy %q", VetClass(err), ve.Remedy)
	}
}

// A file that changed while it was read may read well the next time.
func TestVetJobDirGroupFileThatChangedSaysRunAgain(t *testing.T) {
	f := newVetFixture(t)
	f.openChain(t)
	chmodAll(t, 0o775, f.jobDir)
	err := vetWith(unknown("/etc/group changed while it was read", true)).run(context.Background(), f.jobs, f.home, f.id, f.id)
	if ve := vetErr(t, err); ve.Remedy != unreadableRemedy {
		t.Errorf("remedy %q, want %q", ve.Remedy, unreadableRemedy)
	}
}

// Where closing the folder isn't the person's to do, or wouldn't count, the
// way out names what keeps the check from passing, and no command.
func TestVetJobDirUnknownGroupWithNoFolderToClose(t *testing.T) {
	for _, c := range []struct {
		name string
		vet  func(v *jobDirVet, f vetFixture)
		home func(f vetFixture) string
	}{
		{"the folder belongs to another account", func(v *jobDirVet, f vetFixture) {
			v.ids = func(info os.FileInfo) (uint32, uint64, bool) {
				uid, dev, ok := statIDs(info)
				if info.Name() == ".claude" {
					uid++
				}
				return uid, dev, ok
			}
		}, func(f vetFixture) string { return f.home }},
		{"the jobs root is right in the home directory", func(*jobDirVet, vetFixture) {},
			func(f vetFixture) string { return filepath.Join(f.home, ".claude") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newVetFixture(t)
			f.openChain(t)
			chmodAll(t, 0o775, f.jobDir)
			v := vetWith(unknown(sssdCause, false))
			c.vet(&v, f)
			ve := vetErr(t, v.run(context.Background(), f.jobs, c.home(f), f.id, f.id))
			if want := "Running this again gives the same answer until niwa can tell who is in group alice: " + sssdCause + "."; ve.Remedy != want {
				t.Errorf("remedy %q, want %q", ve.Remedy, want)
			}
		})
	}
}

// A folder whose name doesn't show as it is gets no command to paste.
func TestVetJobDirUnknownGroupPrintsNoCommandForAHiddenName(t *testing.T) {
	v := vetWith(unknown(sssdCause, false))
	dir := filepath.Join(t.TempDir(), "con\u202efig")
	if err := os.MkdirAll(filepath.Join(dir, "jobs"), 0o755); err != nil {
		t.Fatal(err)
	}
	got := v.groupWayOut(filepath.Join(dir, "jobs"), "", &privategroup.UnknownError{GID: 1500, Group: "alice", Cause: sssdCause})
	if !strings.Contains(got, "no command is printed") || !strings.Contains(got, "<U+202E>") || strings.Contains(got, "run chmod") {
		t.Errorf("way out %q", got)
	}
}

// A kept line cuts the reason at 200 characters. The folder, the group and
// the cause all stand before that, with a long name in the home path too.
func TestVetGroupUnknownFitsTheKeptLine(t *testing.T) {
	const name = "maximiliane.oberhuber"
	p := "/home/" + name + "/.claude/jobs/ab12cd34"
	for _, cause := range []string{
		sssdCause,
		"/etc/userdb has entries that can add members",
		"the user service io.systemd.Home can add members",
		"/etc/nsswitch.conf also names ldap",
		"/etc/nsswitch.conf is a symbolic link",
	} {
		err := vetGroupUnknown(p, "write to", &privategroup.UnknownError{GID: 1500, Group: name, Cause: cause})
		if got := err.Error(); len(got) > 200 || !strings.HasSuffix(got, cause) || !strings.Contains(got, p) || !strings.Contains(got, name+" (1500)") {
			t.Errorf("%d characters: %s", len(got), got)
		}
	}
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
