package removal

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// Opening a named file.
//
// A file a keep record names is read, hashed and moved only through the
// descriptor this open returns. The open starts from a descriptor for the
// base (the instance, or the job directory for a "job:" path), opens every
// directory on the way relative to the one before it with
// O_DIRECTORY|O_NOFOLLOW, checks each against the base's device, and opens
// the file itself with O_NOFOLLOW|O_NONBLOCK. Before that open it reads the
// entry's type with fstatat and no link following, so a device or a FIFO is
// refused without being opened; after it, it fstats the descriptor and
// takes the file only when it is the same file, a regular one the user
// owns, on the base's device, with exactly one link. Nothing is ever read
// from or done to the path by name.

// namedSource is a named file opened for the named-files check or the move.
type namedSource struct {
	// Path is the path as the keep record names it.
	Path string
	// rel is Path without its "job:" prefix, relative to the base.
	rel      string
	parentFd int
	name     string
	fd       int
	st       unix.Stat_t
	dev      uint64
}

// close releases the source's descriptors.
func (n *namedSource) close() {
	if n == nil {
		return
	}
	if n.fd >= 0 {
		unix.Close(n.fd)
		n.fd = -1
	}
	if n.parentFd >= 0 {
		unix.Close(n.parentFd)
		n.parentFd = -1
	}
}

// size is the file's size as its descriptor reports it.
func (n *namedSource) size() int64 { return n.st.Size }

// mode is the permission bits the kept copy gets: the file's own, with
// setuid, setgid and sticky cleared.
func (n *namedSource) mode() os.FileMode { return os.FileMode(n.st.Mode & 0o777) }

// errNamedMissing marks a named path that doesn't exist.
var errNamedMissing = errors.New("missing")

// namedRefusal is why a named file can't be taken: what was at the path,
// in words the keep's evidence carries.
type namedRefusal struct{ what string }

func (r *namedRefusal) Error() string { return r.what }

// namedTypeStat reads the type of name under the directory open at dirfd,
// without following a link. A variable so a test can show a device without
// creating one.
var namedTypeStat = func(dirfd int, name string, st *unix.Stat_t) error {
	return unix.Fstatat(dirfd, name, st, unix.AT_SYMLINK_NOFOLLOW)
}

// splitNamed returns the base directory and the relative path a recorded
// path resolves against, refusing a path ResolveRecorded would refuse.
func splitNamed(base Base, p string) (root, rel string, err error) {
	switch {
	case p == "":
		return "", "", errors.New("the path is empty")
	case strings.ContainsRune(p, 0):
		return "", "", errors.New("the path holds a NUL")
	case strings.Contains(p, `\`):
		return "", "", errors.New("the path holds a backslash")
	}
	root, rel = base.Instance, p
	if r, ok := strings.CutPrefix(p, jobPrefix); ok {
		if base.JobDir == "" {
			return "", "", errors.New("the unit has no job directory")
		}
		root, rel = base.JobDir, r
	}
	if root == "" {
		return "", "", errors.New("there is no base to resolve it against")
	}
	if strings.HasPrefix(rel, "/") || strings.HasSuffix(rel, "/") || rel == "" {
		return "", "", errors.New("the path names no file")
	}
	for _, part := range strings.Split(rel, "/") {
		switch part {
		case "":
			return "", "", errors.New("the path has an empty component")
		case ".", "..":
			return "", "", fmt.Errorf("the path has a %q component", part)
		}
	}
	return root, rel, nil
}

// openNamed opens the file the keep record names at p, under base, for the
// named-files check or the move. A missing component wraps
// errNamedMissing; anything at the path that can't be taken is a
// *namedRefusal naming what it is.
func openNamed(base Base, p string) (*namedSource, error) {
	root, rel, err := splitNamed(base, p)
	if err != nil {
		return nil, &namedRefusal{what: err.Error()}
	}
	rootFd, err := retryEINTR(func() (int, error) { return unix.Open(root, dirOpenFlags, 0) })
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil, fmt.Errorf("its base does not exist: %w", errNamedMissing)
		}
		return nil, &namedRefusal{what: "its base can't be opened: " + err.Error()}
	}
	dev, err := fdDevice(rootFd)
	if err != nil {
		unix.Close(rootFd)
		return nil, &namedRefusal{what: "its base can't be read: " + err.Error()}
	}
	parts := strings.Split(rel, "/")
	cur := rootFd
	shown := ""
	for _, part := range parts[:len(parts)-1] {
		if shown == "" {
			shown = part
		} else {
			shown += "/" + part
		}
		next, err := retryEINTR(func() (int, error) { return unix.Openat(cur, part, dirOpenFlags, 0) })
		if err != nil {
			// O_DIRECTORY|O_NOFOLLOW on a link fails with ENOTDIR on
			// some systems; the entry's own type says which it was.
			var st unix.Stat_t
			if errors.Is(err, unix.ENOTDIR) && unix.Fstatat(cur, part, &st, unix.AT_SYMLINK_NOFOLLOW) == nil && st.Mode&unix.S_IFMT == unix.S_IFLNK {
				err = unix.ELOOP
			}
			unix.Close(cur)
			return nil, namedOpenError(shown, err)
		}
		unix.Close(cur)
		cur = next
		d, err := fdDevice(cur)
		if err != nil || d != dev {
			unix.Close(cur)
			return nil, &namedRefusal{what: shown + " is on another device"}
		}
	}
	name := parts[len(parts)-1]
	n := &namedSource{Path: p, rel: rel, parentFd: cur, name: name, fd: -1, dev: dev}
	var pre unix.Stat_t
	if err := namedTypeStat(cur, name, &pre); err != nil {
		n.close()
		return nil, namedOpenError(p, err)
	}
	if what := namedTypeRefusal(uint32(pre.Mode)); what != "" {
		n.close()
		return nil, &namedRefusal{what: what}
	}
	fd, err := retryEINTR(func() (int, error) { return unix.Openat(cur, name, readOpenFlags, 0) })
	if err != nil {
		n.close()
		return nil, namedOpenError(p, err)
	}
	n.fd = fd
	if err := unix.Fstat(fd, &n.st); err != nil {
		n.close()
		return nil, &namedRefusal{what: "it can't be read: " + err.Error()}
	}
	if n.st.Dev != pre.Dev || n.st.Ino != pre.Ino {
		n.close()
		return nil, &namedRefusal{what: "it changed while it was opened"}
	}
	if what := namedTypeRefusal(uint32(n.st.Mode)); what != "" {
		n.close()
		return nil, &namedRefusal{what: what}
	}
	switch {
	case int(n.st.Uid) != currentUID():
		n.close()
		return nil, &namedRefusal{what: "it is another user's file"}
	case statDevice(&n.st) != dev:
		n.close()
		return nil, &namedRefusal{what: "it is on another device"}
	case n.st.Nlink != 1:
		n.close()
		return nil, &namedRefusal{what: fmt.Sprintf("it has %d hard links", n.st.Nlink)}
	}
	return n, nil
}

// namedTypeRefusal names what a mode is when it isn't a regular file, and
// is empty for one.
func namedTypeRefusal(mode uint32) string {
	switch mode & unix.S_IFMT {
	case unix.S_IFREG:
		return ""
	case unix.S_IFLNK:
		return "it is a symlink"
	case unix.S_IFDIR:
		return "it is a directory"
	case unix.S_IFIFO:
		return "it is a FIFO"
	case unix.S_IFCHR, unix.S_IFBLK:
		return "it is a device"
	case unix.S_IFSOCK:
		return "it is a socket"
	}
	return "it is not a regular file"
}

// namedOpenError turns a failed open or stat of shown into the open's
// errors: a missing component wraps errNamedMissing, a link where a
// directory or the file should be is refused as a symlink.
func namedOpenError(shown string, err error) error {
	switch {
	case errors.Is(err, unix.ENOENT):
		return fmt.Errorf("%s does not exist: %w", shown, errNamedMissing)
	case errors.Is(err, unix.ELOOP):
		return &namedRefusal{what: shown + " is a symlink"}
	case errors.Is(err, unix.ENOTDIR):
		return &namedRefusal{what: shown + " is not a directory"}
	}
	return &namedRefusal{what: shown + " can't be opened: " + err.Error()}
}

// hash reads the whole file from its descriptor, from the start, and
// returns its SHA-256 in lower-case hex and the bytes read.
func (n *namedSource) hash() (string, int64, error) {
	h := sha256.New()
	f := os.NewFile(uintptr(dupFd(n.fd)), n.name)
	if f == nil {
		return "", 0, errors.New("the file's descriptor can't be duplicated")
	}
	defer f.Close()
	read, err := io.Copy(h, io.NewSectionReader(f, 0, 1<<62))
	if err != nil {
		return "", read, err
	}
	return hex.EncodeToString(h.Sum(nil)), read, nil
}

// dupFd duplicates fd, -1 when it can't.
func dupFd(fd int) int {
	d, err := unix.Dup(fd)
	if err != nil {
		return -1
	}
	unix.CloseOnExec(d)
	return d
}

// sameHash reports whether a hash niwa computed matches the one a record
// carries, which may be in upper-case hex.
func sameHash(got, recorded string) bool {
	return recorded != "" && strings.EqualFold(got, strings.TrimSpace(recorded))
}

// verifyNamed opens the file named at p under base and checks its hash
// against recorded. It returns the open source when they match; the caller
// closes it. Every other outcome is an error: a missing file wraps
// errNamedMissing, a refused one is a *namedRefusal, and a mismatch is
// errNamedChanged.
func verifyNamed(base Base, p, recorded string) (*namedSource, error) {
	if strings.TrimSpace(recorded) == "" {
		return nil, errNamedNoHash
	}
	n, err := openNamed(base, p)
	if err != nil {
		return nil, err
	}
	got, _, err := n.hash()
	if err != nil {
		n.close()
		return nil, &namedRefusal{what: "it can't be read: " + err.Error()}
	}
	if !sameHash(got, recorded) {
		n.close()
		return nil, errNamedChanged
	}
	return n, nil
}

// errNamedChanged is a named file whose hash no longer matches its record.
var errNamedChanged = errors.New("its SHA-256 doesn't match the keep record's")

// errNamedNoHash is a named file whose record carries no SHA-256.
var errNamedNoHash = errors.New("the keep record carries no sha256 for it")

// How the evidence says which record names a file.
const (
	byKeepRecord    = "named by the keep record"
	byDiscardRecord = "named by the discard record"
	byDiscardPatch  = "named by the discard record as its patch"
)

// namedEvidence is the evidence a named file that can't be let go keeps
// with: the record that names it (by), then what is wrong with it.
func namedEvidence(by string, err error) string {
	var r *namedRefusal
	switch {
	case errors.Is(err, errNamedMissing):
		return by + " and missing"
	case errors.Is(err, errNamedChanged):
		return by + " and changed since it was recorded"
	case errors.Is(err, errNamedNoHash):
		return by + " with no sha256"
	case errors.As(err, &r):
		return by + " and refused (" + r.what + ")"
	}
	return by + " and could not be checked (" + err.Error() + ")"
}

// isNamedMissing reports whether err is a missing named file.
func isNamedMissing(err error) bool {
	return errors.Is(err, errNamedMissing) || errors.Is(err, fs.ErrNotExist)
}
