package removal

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tsukumogami/niwa/internal/watch"
)

// maxClearRounds bounds how often ClearJobDir vets and clears again. A link
// can pass the vet only through a chain far shorter than this, so more rounds
// mean something is still putting entries there.
const maxClearRounds = 64

// clearHook runs right before ClearJobDir checks an entry again and unlinks
// it. Tests swap the entry there.
var clearHook = func(path string) {}

// ClearedJobDir is what a ClearJobDir call removed, kept so the links can go
// back. Close it when done.
type ClearedJobDir struct {
	jobDir string
	uid    uint32
	// fd is the job directory, or -1 before one was opened, and st what it
	// was when it was.
	fd      int
	st      unix.Stat_t
	cleared []clearedEntry
}

// clearedEntry is one entry removed, with the target a link had.
type clearedEntry struct {
	clearEntry
	target string
}

// ClearJobDir unlinks from session id's job directory the pipes, sockets and
// refused symbolic links under its tmp directory, when they are all the
// job-directory vet refuses. Each vet it makes gets at most vetTime.
//
// An entry is never opened and a link never followed: every directory down to
// it is opened from the job directory's descriptor with O_NOFOLLOW and must
// be the person's and on the same device, the entry is read again without
// following it and must be the one the vet refused (inode, type and owner),
// and unlinkat then removes that name alone. unlinkat without AT_REMOVEDIR
// never removes a directory. A directory without its owner's write bit gets
// it, as OwnerWritableJobDir gives it. An entry that is already gone is
// passed over.
//
// Clearing one link can leave another that went through it dangling, so the
// directory is vetted and cleared again until the vet passes. When an entry
// can't be cleared, or a vet refuses something else, that is the error, and it
// says what wasn't cleared. The result is never nil, and with an error it
// holds what was cleared before it: the caller puts the links back.
func ClearJobDir(ctx context.Context, jobsRoot, home, id, rmID string, vetTime time.Duration) (*ClearedJobDir, error) {
	v := defaultJobDirVet()
	c := &ClearedJobDir{fd: -1, uid: v.uid}
	for range maxClearRounds {
		vctx, cancel := context.WithTimeout(ctx, vetTime)
		vetted, err := v.vet(vctx, jobsRoot, home, id, rmID)
		cancel()
		if err == nil {
			return c, nil
		}
		var ve *VetError
		if !VetClearable(err) || !errors.As(err, &ve) {
			return c, err
		}
		if err := c.open(vetted); err != nil {
			return c, err
		}
		for i, b := range ve.blockers {
			err := ctx.Err()
			if err == nil {
				err = c.clear(*b.clear)
			}
			if err != nil {
				return c, c.stopped(ve.blockers[i:], err)
			}
		}
	}
	return c, errors.New("pipes, sockets or symbolic links kept appearing in its job directory while they were removed")
}

// stopped is the error for a clear that stopped at the first of left.
func (c *ClearedJobDir) stopped(left []*VetError, err error) error {
	msg := fmt.Sprintf("%s in its job directory couldn't be removed: %s", left[0].clear.what(c.jobDir), errText(err))
	if len(left) > 1 {
		var rest []string
		for _, b := range left[1:] {
			rest = append(rest, b.clear.what(c.jobDir))
		}
		msg += "; not tried after it: " + listSome(rest)
	}
	return errors.New(msg)
}

// open opens the job directory the vet read, which must be the same one every
// round.
func (c *ClearedJobDir) open(vetted vettedJobDir) error {
	if c.fd >= 0 {
		if !sameStat(&c.st, vetted.info) {
			return errors.New("the job directory changed while it was cleared")
		}
		return nil
	}
	fd, st, err := openVetted(vetted)
	if err != nil {
		return err
	}
	c.fd, c.st, c.jobDir = fd, *st, vetted.path
	return nil
}

// Close closes the job directory. A nil c has nothing to close.
func (c *ClearedJobDir) Close() {
	if c != nil && c.fd >= 0 {
		unix.Close(c.fd)
		c.fd = -1
	}
}

// parent opens the directory holding the entry at rel, one component at a
// time from the job directory, following no link.
func (c *ClearedJobDir) parent(rel string) (int, *unix.Stat_t, error) {
	fd, err := unix.FcntlInt(uintptr(c.fd), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return -1, nil, err
	}
	st := c.st
	for _, part := range strings.Split(path.Dir(filepath.ToSlash(rel)), "/") {
		next, err := retryEINTR(func() (int, error) { return unix.Openat(fd, part, dirOpenFlags, 0) })
		unix.Close(fd)
		if err != nil {
			return -1, nil, err
		}
		fd = next
		if err := unix.Fstat(fd, &st); err != nil {
			unix.Close(fd)
			return -1, nil, err
		}
		if st.Uid != c.uid || st.Dev != c.st.Dev {
			unix.Close(fd)
			return -1, nil, errors.New("a directory it is in belongs to another account or filesystem")
		}
	}
	return fd, &st, nil
}

// clear unlinks e, unless it is already gone, and records it.
func (c *ClearedJobDir) clear(e clearEntry) error {
	clearHook(filepath.Join(c.jobDir, e.rel))
	dir, dirStat, err := c.parent(e.rel)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	defer unix.Close(dir)
	name := path.Base(filepath.ToSlash(e.rel))
	w := writableWalk{uid: c.uid, dev: uint64(c.st.Dev)}
	if err := w.fix(dir, dirStat, path.Dir(filepath.ToSlash(e.rel))); err != nil {
		return err
	}

	var st unix.Stat_t
	err = unix.Fstatat(dir, name, &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	want, ok := e.info.Sys().(*syscall.Stat_t)
	if !ok || !sameStat(&st, e.info) || st.Uid != c.uid || uint32(st.Mode)&unix.S_IFMT != uint32(want.Mode)&unix.S_IFMT {
		return errors.New("it changed after it was checked")
	}
	done := clearedEntry{clearEntry: e}
	if uint32(st.Mode)&unix.S_IFMT == unix.S_IFLNK {
		if done.target, err = readLinkAt(dir, name); err != nil {
			return err
		}
	}
	if err := unix.Unlinkat(dir, name, 0); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil
		}
		return err
	}
	c.cleared = append(c.cleared, done)
	return nil
}

// readLinkAt reads the whole target of the link name in dir.
func readLinkAt(dir int, name string) (string, error) {
	for size := 4096; size <= 1<<20; size *= 2 {
		buf := make([]byte, size)
		n, err := unix.Readlinkat(dir, name, buf)
		if err != nil {
			return "", err
		}
		if n < size {
			return string(buf[:n]), nil
		}
	}
	return "", errors.New("its target is too long to read")
}

// PutBack makes every cleared link again, last cleared first, and says what
// became of everything cleared, or "" when nothing was. Pipes and sockets
// don't come back: with their processes gone nothing can use them. A link
// can't when its directory is gone, or when something else is in its place.
func (c *ClearedJobDir) PutBack() string {
	if c == nil {
		return ""
	}
	var back, failed, stay []string
	for i := len(c.cleared) - 1; i >= 0; i-- {
		e := c.cleared[i]
		what := e.what(c.jobDir)
		if e.target == "" {
			stay = append(stay, what)
			continue
		}
		if err := c.link(e); err != nil {
			failed = append(failed, fmt.Sprintf("%s, which pointed to %s (%s)", what, watch.ShowPath(e.target), errText(err)))
			continue
		}
		back = append(back, what)
	}
	c.cleared = nil
	var parts []string
	if len(back) > 0 {
		parts = append(parts, "niwa had cleared and put back "+listSome(back))
	}
	if len(failed) > 0 {
		parts = append(parts, "niwa had cleared and couldn't put back "+listSome(failed))
	}
	if len(stay) > 0 {
		parts = append(parts, "niwa cleared "+listSome(stay)+", which it doesn't put back")
	}
	return strings.Join(parts, "; ")
}

// link makes the cleared link e again where it was.
func (c *ClearedJobDir) link(e clearedEntry) error {
	dir, _, err := c.parent(e.rel)
	if err != nil {
		return err
	}
	defer unix.Close(dir)
	return unix.Symlinkat(e.target, dir, path.Base(filepath.ToSlash(e.rel)))
}

// listSome joins items, naming at most maxListedBlockers of them.
func listSome(items []string) string {
	if n := len(items); n > maxListedBlockers {
		items = append(items[:maxListedBlockers:maxListedBlockers], fmt.Sprintf("%d more", n-maxListedBlockers))
	}
	return strings.Join(items, ", ")
}
