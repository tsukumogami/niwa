package removal

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"golang.org/x/sys/unix"
)

// Fingerprints of loose files.
//
// git status names an untracked or git-ignored file once, and the re-read
// compares those names. A file rewritten in place between the two reads keeps
// its name, so the status output is the same and the rewrite would go
// unseen. The rule therefore also records a fingerprint of each loose path
// it counted as unique, and the re-read and the check after the flip take it
// again and compare.
//
// A fingerprint is the record hash's own: lstat first, a regular file opened
// without following a link and without blocking, its content hashed up to
// maxRecordHashBytes and its size and modification time above that, a link
// by its text, anything else by its type. A directory the status reported as
// one entry is the fingerprint of what is under it.
//
// One residual is accepted: a file above maxRecordHashBytes rewritten to the
// same size and modification time is not seen, since only its size and time
// are compared.

// maxFingerprintEntries bounds how many entries one directory's fingerprint
// reads; more is a read that couldn't be made, which keeps.
const maxFingerprintEntries = 4096

// fingerprintUnreadable marks a fingerprint that is the reason a path could
// not be read.
const fingerprintUnreadable = "unreadable: "

// fingerprintIsUnread reports whether fp is the reason a read failed.
func fingerprintIsUnread(fp string) bool {
	return strings.HasPrefix(fp, fingerprintUnreadable)
}

// fingerprintLoose fingerprints each path (relative to the work tree, a
// trailing slash marking a directory) and returns them keyed by the path as
// given.
func fingerprintLoose(workTree string, paths []string) map[string]string {
	out := make(map[string]string, len(paths))
	for _, p := range paths {
		out[p] = fingerprintRel(workTree, strings.TrimSuffix(p, "/"))
	}
	return out
}

// fingerprintRel fingerprints the path rel under the work tree, opening
// every directory on the way without following a link.
func fingerprintRel(workTree, rel string) string {
	parts := strings.Split(rel, "/")
	fd, err := retryEINTR(func() (int, error) { return unix.Open(workTree, dirOpenFlags, 0) })
	if err != nil {
		return fingerprintUnreadable + errText(err)
	}
	for _, part := range parts[:len(parts)-1] {
		next, err := retryEINTR(func() (int, error) { return unix.Openat(fd, part, dirOpenFlags, 0) })
		unix.Close(fd)
		if err != nil {
			if isNotExist(err) {
				return "absent"
			}
			return fingerprintUnreadable + errText(err)
		}
		fd = next
	}
	defer unix.Close(fd)
	count := 0
	return fingerprintAt(fd, parts[len(parts)-1], &count)
}

func isNotExist(err error) bool {
	return err == unix.ENOENT
}

// fingerprintAt fingerprints the entry name of the directory open at dirfd.
func fingerprintAt(dirfd int, name string, count *int) string {
	var st unix.Stat_t
	if err := unix.Fstatat(dirfd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if isNotExist(err) {
			return "absent"
		}
		return fingerprintUnreadable + errText(err)
	}
	switch uint32(st.Mode) & unix.S_IFMT {
	case unix.S_IFREG:
		return hashRecordAt(dirfd, name, "", &st)
	case unix.S_IFLNK:
		buf := make([]byte, 4096)
		n, err := unix.Readlinkat(dirfd, name, buf)
		if err != nil {
			return fingerprintUnreadable + errText(err)
		}
		return "symlink to " + string(buf[:n])
	case unix.S_IFDIR:
		return fingerprintDirAt(dirfd, name, &st, count)
	default:
		return fmt.Sprintf("type %o", uint32(st.Mode)&unix.S_IFMT)
	}
}

// fingerprintDirAt hashes what is under the directory name: each entry's name
// and fingerprint, in name order. An entry that can't be read puts its
// reason in the result, so the whole fingerprint reads as unreadable.
func fingerprintDirAt(dirfd int, name string, lst *unix.Stat_t, count *int) string {
	fd, err := retryEINTR(func() (int, error) { return unix.Openat(dirfd, name, dirOpenFlags, 0) })
	if err != nil {
		return fingerprintUnreadable + errText(err)
	}
	defer unix.Close(fd)
	var got unix.Stat_t
	if err := unix.Fstat(fd, &got); err != nil {
		return fingerprintUnreadable + errText(err)
	}
	if !sameFile(lst, &got) {
		return fingerprintUnreadable + name + " changed while it was opened"
	}
	names, err := readDirNames(fd)
	if err != nil {
		return fingerprintUnreadable + errText(err)
	}
	h := sha256.New()
	for _, n := range names {
		*count++
		if *count > maxFingerprintEntries {
			return fmt.Sprintf("%smore than %d entries", fingerprintUnreadable, maxFingerprintEntries)
		}
		fp := fingerprintAt(fd, n, count)
		fmt.Fprintf(h, "%d:%s=%d:%s\n", len(n), n, len(fp), fp)
		if fingerprintIsUnread(fp) {
			return fingerprintUnreadable + n + ": " + fp
		}
	}
	return "directory sha256 " + hex.EncodeToString(h.Sum(nil))
}
