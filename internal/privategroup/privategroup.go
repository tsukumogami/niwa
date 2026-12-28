// Package privategroup tells whether a group is one no other account can use,
// so that a directory its group may write to is still one person's own.
//
// It reads files and folder listings only. It starts no program and connects
// to no socket: a frozen sssd or userdb service would keep either waiting. An
// account source it can't see into is never read as adding nothing.
package privategroup

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/sys/unix"
)

// host is where the account data of a host lies. The paths are fields so a
// test can point them at fixtures.
type host struct {
	passwd, group, nsswitch string
	// userdbDirs are the folders systemd's NSS module reads account and
	// membership entries from.
	userdbDirs []string
	// userdbSockets is the folder its account services listen in, one socket
	// named for each.
	userdbSockets string
	// sssPipe is the socket sssd's NSS module asks. sssd makes it when it first
	// starts, and it stays there when sssd stops.
	sssPipe string
	// goos is the platform the answer is for.
	goos string
}

var system = host{
	passwd:   "/etc/passwd",
	group:    "/etc/group",
	nsswitch: "/etc/nsswitch.conf",
	userdbDirs: []string{
		"/etc/userdb", "/run/userdb", "/run/host/userdb",
		"/usr/local/lib/userdb", "/usr/lib/userdb",
	},
	userdbSockets: "/run/systemd/userdb",
	sssPipe:       "/var/lib/sss/pipes/nss",
	goos:          runtime.GOOS,
}

// harmlessServices are the account services of systemd's own that add no
// account to a person's group: they serve made-up accounts and machines, or
// pass on what the other sources here say.
var harmlessServices = map[string]bool{
	"io.systemd.DynamicUser":       true,
	"io.systemd.Machine":           true,
	"io.systemd.NamespaceResource": true,
	"io.systemd.Multiplexer":       true,
	"io.systemd.NameServiceSwitch": true,
	"io.systemd.DropIn":            true,
}

// maxFile bounds one read of an account file. A real one is far smaller; a
// larger one is an error, never a partial list.
const maxFile = 1 << 20

// firstUserGID is the lowest group id taken for a person's own group. Lower
// ids are system groups, which hold accounts a person didn't make.
const firstUserGID = 1000

// UnknownError says why it can't be told whether a group is private.
type UnknownError struct {
	GID uint32
	// Group is the group's name, or "" when the group file gave none.
	Group string
	// Transient is set when asking again may well give an answer: a file
	// changed while it was read. Any other cause stays until someone changes
	// the host.
	Transient bool
	// Cause is what keeps it from being told, in words for a message. It and
	// Group can hold names as the host's files and folders have them, so a
	// caller that prints them shows unprintable characters its own way.
	Cause string
}

// Error is the cause alone, so a caller can put its own words before it.
func (e *UnknownError) Error() string { return e.Cause }

// GroupName is the group in a message: its name, or its id without one.
func (e *UnknownError) GroupName() string {
	if e.Group == "" {
		return strconv.FormatUint(uint64(e.GID), 10)
	}
	return e.Group
}

// GroupLabel is GroupName with the id after a name.
func (e *UnknownError) GroupLabel() string {
	if e.Group == "" {
		return e.GroupName()
	}
	return fmt.Sprintf("%s (%d)", e.Group, e.GID)
}

// errChanged is a file that changed while it was read.
var errChanged = errors.New("changed while it was read")

// Check reports whether gid is a group no account but uid's can use. It is
// true only when all of these hold:
//
//   - gid is the primary group of uid's account, and isn't a system group;
//   - /etc/passwd and /etc/group show no other account in it;
//   - every other source nsswitch.conf names for passwd, group and initgroups
//     visibly has nothing to add now. That can be seen of systemd (its userdb
//     folders are empty and no service but systemd's own listens) and of sss
//     (sssd never ran here). Of any other source it can't.
//
// It is false once the local files show another account in the group, for a
// system group and for one that isn't the account's primary group, and always
// on darwin, whose account data isn't in these files. Everything else is an
// *UnknownError, never an answer.
//
// It guards against mistakes, not against an administrator who hides a
// member. A service that is stopped now and adds members once started isn't
// seen.
func Check(uid, gid uint32) (bool, error) { return system.check(uid, gid) }

func (h host) check(uid, gid uint32) (bool, error) {
	if h.goos == "darwin" || gid < firstUserGID {
		return false, nil
	}
	name, private, err := h.local(uid, gid)
	if err == nil && private {
		err = h.othersAddNothing()
	}
	if err != nil {
		return false, &UnknownError{
			GID: gid, Group: name, Transient: errors.Is(err, errChanged),
			Cause: err.Error(),
		}
	}
	return private, nil
}

// local answers from the passwd and group files alone, and gives the group's
// name when it found one. It reads the group file first, so an error in the
// passwd file can still name the group. It looks for another account before it
// counts the group's lines, since one found on a second line settles the
// answer.
func (h host) local(uid, gid uint32) (name string, private bool, err error) {
	group, err := readColonFile(h.group, 4)
	if err != nil {
		return "", false, err
	}
	uidS, gidS := strconv.FormatUint(uint64(uid), 10), strconv.FormatUint(uint64(gid), 10)
	var members []string
	lines := 0
	for _, e := range group {
		if e[2] == gidS {
			lines++
			name = e[0]
			members = append(members, strings.Split(e[3], ",")...)
		}
	}
	passwd, err := readColonFile(h.passwd, 7)
	if err != nil {
		return name, false, err
	}
	self := ""
	for _, e := range passwd {
		if e[2] == uidS {
			if self != "" && self != e[0] {
				return name, false, errors.New("two accounts in " + h.passwd + " have this account's id")
			}
			self = e[0]
		}
	}
	if self == "" {
		return name, false, errors.New("this account isn't in " + h.passwd)
	}
	primary := false
	for _, e := range passwd {
		if e[3] != gidS {
			continue
		}
		if e[0] != self {
			return name, false, nil
		}
		primary = true
	}
	if !primary {
		return name, false, nil
	}
	for _, m := range members {
		if m != "" && m != self {
			return name, false, nil
		}
	}
	switch lines {
	case 0:
		return name, false, errors.New(h.group + " has no line for it")
	case 1:
		return name, true, nil
	}
	return name, false, errors.New(h.group + " has more than one line for it")
}

// othersAddNothing fails unless every source nsswitch.conf names besides the
// local files visibly has no account or member to add.
func (h host) othersAddNothing() error {
	sources, err := h.sources()
	if err != nil {
		return err
	}
	for _, s := range sources {
		switch s {
		case "files":
		case "systemd":
			err = h.systemdAddsNothing()
		case "sss":
			err = h.sssAddsNothing()
		default:
			err = fmt.Errorf("%s also names %s", h.nsswitch, s)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// sources are the sources nsswitch.conf names for passwd, group and
// initgroups, each once. initgroups decides an account's groups at login when
// it is there; without it the group line does.
func (h host) sources() ([]string, error) {
	data, err := readBounded(h.nsswitch)
	if err != nil {
		return nil, err
	}
	named := map[string][]string{}
	for _, line := range strings.Split(string(data), "\n") {
		line, _, _ = strings.Cut(line, "#")
		db, rest := databaseName(line)
		if db != "passwd" && db != "group" && db != "initgroups" {
			continue
		}
		if _, twice := named[db]; twice {
			return nil, fmt.Errorf("%s names %s twice", h.nsswitch, db)
		}
		rest, colon := strings.CutPrefix(rest, ":")
		fields, ok := sourceNames(rest)
		if !colon || !ok {
			return nil, fmt.Errorf("%s has a malformed %s line", h.nsswitch, db)
		}
		named[db] = fields
	}
	var out []string
	seen := map[string]bool{}
	for _, db := range []string{"passwd", "group", "initgroups"} {
		local := false
		for _, s := range named[db] {
			local = local || s == "files"
			if !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
		if !local && db != "initgroups" {
			return nil, fmt.Errorf("%s doesn't name files for %s", h.nsswitch, db)
		}
	}
	return out, nil
}

// databaseName splits a line into its database and what follows. As in glibc,
// white space ends the name as well as a colon does, so a line that lacks its
// colon, which glibc reads all the same, isn't taken for another database's.
func databaseName(line string) (db, rest string) {
	line = strings.TrimSpace(line)
	i := strings.IndexFunc(line, func(r rune) bool { return r == ':' || unicode.IsSpace(r) })
	if i < 0 {
		return line, ""
	}
	return line[:i], strings.TrimSpace(line[i:])
}

// sourceNames splits what follows a database's colon into its sources,
// leaving out bracketed actions such as [NOTFOUND=return]. It is false when a
// bracket has no partner.
func sourceNames(s string) ([]string, bool) {
	var names strings.Builder
	for {
		before, rest, open := strings.Cut(s, "[")
		if strings.Contains(before, "]") {
			return nil, false
		}
		names.WriteString(before + " ")
		if !open {
			return strings.Fields(names.String()), true
		}
		action, after, closed := strings.Cut(rest, "]")
		if !closed || strings.Contains(action, "[") {
			return nil, false
		}
		s = after
	}
}

// systemdAddsNothing fails when systemd's NSS module has an entry to read, or
// a service to ask, that could add an account or a member.
func (h host) systemdAddsNothing() error {
	for _, dir := range h.userdbDirs {
		entries, err := dirNames(dir, 1)
		if err != nil {
			return err
		}
		if len(entries) > 0 {
			return errors.New(dir + " has entries that can add members")
		}
	}
	services, err := dirNames(h.userdbSockets, -1)
	if err != nil {
		return err
	}
	sort.Strings(services)
	for _, s := range services {
		if !harmlessServices[s] {
			return fmt.Errorf("the user service %s can add members", s)
		}
	}
	return nil
}

// sssAddsNothing fails unless sssd never ran here. Its packages alone, with no
// domain set up, don't start it.
func (h host) sssAddsNothing() error {
	_, err := os.Lstat(h.sssPipe)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("%s can't be read, so sssd may be set up here: %w", h.sssPipe, bare(err))
	}
	return errors.New("sssd is set up here and can add members")
}

// dirNames gives up to n names in dir, all of them when n is negative, and
// none for a directory that doesn't exist.
func dirNames(dir string, n int) ([]string, error) {
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s can't be read: %w", dir, err)
	}
	f := os.NewFile(uintptr(fd), filepath.Clean(dir))
	defer f.Close()
	names, err := f.Readdirnames(n)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s can't be read: %w", dir, bare(err))
	}
	return names, nil
}

// readColonFile reads an account file and splits each line into fields. A
// line with fewer than want fields fails the read; comment and blank lines
// are skipped.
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
			return nil, errors.New(path + " has a malformed line")
		}
		out = append(out, fields)
	}
	return out, nil
}

// readBounded reads a whole regular file of at most maxFile bytes. It follows
// no symbolic link, and fails on a short read or on content with no final
// newline.
func readBounded(path string) ([]byte, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ELOOP) {
		return nil, errors.New(path + " is a symbolic link")
	}
	if err != nil {
		return nil, fmt.Errorf("%s can't be read: %w", path, err)
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("%s can't be read: %w", path, bare(err))
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New(path + " isn't a regular file")
	}
	if info.Size() > maxFile {
		return nil, errors.New(path + " is larger than niwa reads")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return nil, fmt.Errorf("%s can't be read: %w", path, bare(err))
	}
	if int64(len(data)) != info.Size() {
		return nil, fmt.Errorf("%s %w", path, errChanged)
	}
	if len(data) == 0 || data[len(data)-1] != '\n' {
		return nil, errors.New(path + " ends in the middle of a line")
	}
	return data, nil
}

// bare is err without the path a *PathError carries, for a message that
// names the path already.
func bare(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}
