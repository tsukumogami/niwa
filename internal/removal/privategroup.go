package removal

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// accountFiles are the files groupIsPrivate reads. They are fields so a test
// can point them at fixtures; the defaults are the system's own.
type accountFiles struct {
	passwd, group, nsswitch string
	// goos is the platform the answer is for; empty is this one.
	goos string
}

var systemAccountFiles = accountFiles{
	passwd:   "/etc/passwd",
	group:    "/etc/group",
	nsswitch: "/etc/nsswitch.conf",
}

// maxAccountFile bounds one read of an account file. A real one is far
// smaller; a larger one is read as unreadable, never as a partial list.
const maxAccountFile = 1 << 20

// firstUserGID is the lowest group id niwa takes for a person's own group.
// Lower ids are system groups, which hold accounts a person didn't make.
const firstUserGID = 1000

// GroupIsPrivate reports whether gid is a group no account but the current
// user's own can use, under groupIsPrivate's rule read from this host's
// account files. Both checks of a group-writable directory under Claude
// Code's jobs root use it: the vet before claude rm, and the presence read
// that decides whether a session was deleted.
func GroupIsPrivate(gid uint32) (bool, error) {
	return systemAccountFiles.groupIsPrivate(uint32(os.Getuid()), gid)
}

// groupIsPrivate reports whether gid is a group no account but the person's
// own can use, so a group-write bit on a directory of that group lets no
// one else write. It is true only when all of these hold:
//
//   - the person's account in passwd has gid as its primary group, and gid
//     isn't 0 or a system group;
//   - nsswitch.conf names only "files" for passwd and group, so a group
//     served by LDAP or sssd, whose members the local files don't list, is
//     never read as private;
//   - no other account is a member: not in the group file's member list for
//     gid, and no other passwd entry has gid as its primary group.
//
// A file it can't read in full, a malformed line, or two group lines for gid
// is an error, never an answer: the vet then refuses as could-not-check.
// Each file is read once, through one bounded read that follows no
// symbolic link. On darwin the answer is always false, because a darwin
// host's account data isn't in these files.
func (f accountFiles) groupIsPrivate(uid, gid uint32) (bool, error) {
	goos := f.goos
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos == "darwin" {
		return false, nil
	}
	if gid == 0 || gid < firstUserGID {
		return false, nil
	}
	if err := f.filesOnly(); err != nil {
		return false, err
	}
	passwd, err := readColonFile(f.passwd, 7)
	if err != nil {
		return false, err
	}
	group, err := readColonFile(f.group, 4)
	if err != nil {
		return false, err
	}

	uidS, gidS := strconv.FormatUint(uint64(uid), 10), strconv.FormatUint(uint64(gid), 10)
	var self string
	for _, e := range passwd {
		if e[2] == uidS {
			if self != "" && self != e[0] {
				return false, errors.New("two accounts share the person's uid in " + f.passwd)
			}
			self = e[0]
		}
	}
	if self == "" {
		return false, errors.New("the person's account isn't in " + f.passwd)
	}
	selfPrimary := false
	for _, e := range passwd {
		if e[3] != gidS {
			continue
		}
		if e[0] != self {
			return false, nil
		}
		selfPrimary = true
	}
	if !selfPrimary {
		return false, nil
	}
	lines := 0
	for _, e := range group {
		if e[2] != gidS {
			continue
		}
		lines++
		for _, m := range strings.Split(e[3], ",") {
			if m != "" && m != self {
				return false, nil
			}
		}
	}
	if lines > 1 {
		return false, errors.New("more than one group line for the same id in " + f.group)
	}
	return true, nil
}

// filesOnly fails unless nsswitch.conf names "files" and nothing else for
// both passwd and group. A missing or unreadable file fails too.
func (f accountFiles) filesOnly() error {
	data, err := readBounded(f.nsswitch)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		db, sources, ok := strings.Cut(line, ":")
		db = strings.TrimSpace(db)
		if !ok || (db != "passwd" && db != "group") {
			continue
		}
		if seen[db] {
			return fmt.Errorf("%s names %s twice", f.nsswitch, db)
		}
		seen[db] = true
		if fields := strings.Fields(sources); len(fields) != 1 || fields[0] != "files" {
			return fmt.Errorf("%s names a source for %s besides the local file", f.nsswitch, db)
		}
	}
	if !seen["passwd"] || !seen["group"] {
		return errors.New(f.nsswitch + " doesn't say where passwd and group come from")
	}
	return nil
}

// readColonFile reads an account file and splits each line into fields. A
// line with fewer than want fields is malformed, which fails the read;
// comment and blank lines are skipped.
func readColonFile(path string, want int) ([][]string, error) {
	data, err := readBounded(path)
	if err != nil {
		return nil, err
	}
	var out [][]string
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, ":")
		if len(fields) < want {
			return nil, errors.New("a malformed line in " + path)
		}
		out = append(out, fields)
	}
	return out, nil
}

// readBounded reads a whole regular file of at most maxAccountFile bytes,
// opened without following a symbolic link, and fails on a short read or on
// content with no final newline.
func readBounded(path string) ([]byte, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("%s can't be read: %w", path, err)
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("%s can't be read: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New(path + " isn't a regular file")
	}
	if info.Size() > maxAccountFile {
		return nil, errors.New(path + " is larger than niwa reads")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxAccountFile+1))
	if err != nil {
		return nil, fmt.Errorf("%s can't be read: %w", path, err)
	}
	if int64(len(data)) != info.Size() || len(data) > maxAccountFile {
		return nil, errors.New(path + " changed while it was read")
	}
	if len(data) == 0 || data[len(data)-1] != '\n' {
		return nil, errors.New(path + " ends in the middle of a line")
	}
	return data, nil
}
