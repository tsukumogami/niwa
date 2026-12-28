package gaterecord

import (
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	// maxRemove bounds the files one removal takes, since it runs in the
	// hook's process, in what is left of the entry's limit.
	maxRemove = 500
	// removedFile holds the day the last removal finished. No session id
	// gives this name.
	removedFile = "removed-on"
)

// removeExpired removes the files in dir whose last entry is more than Keep
// before now, at most maxRemove of them at a time. Once it has been
// through them all it writes the day (UTC) down and doesn't look again that
// day, so a removal cut off by maxRemove or by the end of its process goes on
// at the next write.
//
// A session's set-aside file goes only when the file that replaced it is
// gone, so a session still writing keeps its newest entries whatever the age
// of the older file.
//
// It stays inside the folder and takes only a regular file of the user's
// whose name is exactly a record file's; a link, a folder and any other name
// stay. Under the file's lock it reads the age again and checks that the
// name still means the file, and it passes over a file whose lock is taken:
// a session is writing to it.
func removeExpired(dir string, now time.Time) error {
	d, err := openDir(dir, false)
	if err != nil {
		return err
	}
	defer unix.Close(d)
	today := now.UTC().Format(time.DateOnly)
	if removedOn(d) == today {
		return nil
	}
	all, err := names(d)
	if err != nil {
		return err
	}
	slices.Sort(all)
	left := maxRemove
	for _, name := range all {
		if left == 0 {
			return nil
		}
		// The current file's name sorts before its set-aside one's.
		if cur, old := strings.CutSuffix(name, oldSuffix); old && present(d, cur) {
			continue
		}
		if _, ok := recordName(name); ok && removeOne(d, name, now) {
			left--
		}
	}
	return markRemoved(d, today)
}

// present reports whether d holds a file of the user's called name.
func present(d int, name string) bool {
	var st unix.Stat_t
	return unix.Fstatat(d, name, &st, unix.AT_SYMLINK_NOFOLLOW) == nil && ours(st)
}

// removeOne removes name when it is expired, and reports whether it did.
func removeOne(d int, name string, now time.Time) bool {
	var st unix.Stat_t
	if unix.Fstatat(d, name, &st, unix.AT_SYMLINK_NOFOLLOW) != nil || !ours(st) || !expired(st, now) {
		return false
	}
	if beforeRemove != nil {
		beforeRemove(name)
	}
	f, st, err := openFile(d, name, unix.O_RDWR)
	if err != nil {
		return false
	}
	defer f.Close()
	if unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return false
	}
	if unix.Fstat(int(f.Fd()), &st) != nil || !expired(st, now) || !stillNamed(d, name, st) {
		return false
	}
	return unix.Unlinkat(d, name, 0) == nil
}

// expired reports whether the file was last written more than Keep before
// now.
func expired(st unix.Stat_t, now time.Time) bool {
	return now.Sub(time.Unix(st.Mtim.Unix())) > Keep
}

// beforeRemove runs between the first look at an expired file and the lock.
// Only a test sets it.
var beforeRemove func(name string)

// removedOn is the day in removedFile, or "" when it can't be read.
func removedOn(d int) string {
	f, _, err := openFile(d, removedFile, unix.O_RDONLY)
	if err != nil {
		return ""
	}
	defer f.Close()
	b := make([]byte, len(time.DateOnly))
	n, _ := f.Read(b)
	return string(b[:n])
}

func markRemoved(d int, day string) error {
	f, _, err := openFile(d, removedFile, unix.O_WRONLY|unix.O_CREAT|unix.O_TRUNC)
	if err != nil {
		return err
	}
	_, err = f.WriteString(day + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
