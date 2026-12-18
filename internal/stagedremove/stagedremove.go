// Package stagedremove deletes the contents of an instance directory without
// following a link, and without leaving a half-deleted clone where the keep
// rules would read it.
//
// A clone or another top-level entry is first renamed, whole, into a staging
// directory under the instance's .niwa/, then deleted from there. A delete that
// stops partway through a clone leaves a tree the keep rules misread (tracked
// files gone read as uncommitted changes), so an entry is only ever
// half-deleted inside staging, where nothing judges it.
//
// Every directory the walk opens is opened without following a link and must
// be on the instance's device; a link is removed as a link. The package is
// separate from internal/removal on purpose: the workspace package deletes
// with it and takes nothing from the keep rules.
package stagedremove

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/sys/unix"
)

// NiwaDir is the instance's own record directory.
const NiwaDir = ".niwa"

// StagingDirName is the directory under .niwa/ entries are staged in.
const StagingDirName = "removing"

// StagingRel is the staging directory's path below the instance.
const StagingRel = NiwaDir + "/" + StagingDirName

const dirOpenFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC

// Stop is why the walk stopped: something it won't follow, another
// filesystem, or an open, read or delete that failed.
type Stop struct {
	Path   string
	Reason string
}

func (s *Stop) Error() string { return s.Reason }

func stop(rel, why string) error { return &Stop{Path: rel, Reason: why + ": " + rel} }

func retryEINTR(f func() (int, error)) (int, error) {
	for {
		fd, err := f()
		if !errors.Is(err, unix.EINTR) {
			return fd, err
		}
	}
}

func cleanRel(rel string) (string, error) {
	rel = filepath.ToSlash(rel)
	if rel == "" || rel == "." || path.IsAbs(rel) || path.Clean(rel) != rel || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", fmt.Errorf("%q is not a path below the instance", rel)
	}
	return rel, nil
}

type walker struct {
	dev uint64
}

// openDir opens the directory name under parent without following a link.
// It must be the directory the Fstatat saw and be on the walk's device.
func (w *walker) openDir(parent int, name, rel string, st *unix.Stat_t) (int, error) {
	if st == nil {
		st = new(unix.Stat_t)
		if err := unix.Fstatat(parent, name, st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return -1, stop(rel, "can't read")
		}
	}
	if uint32(st.Mode)&unix.S_IFMT != unix.S_IFDIR {
		return -1, stop(rel, "not a real directory")
	}
	fd, err := retryEINTR(func() (int, error) { return unix.Openat(parent, name, dirOpenFlags, 0) })
	if err != nil {
		return -1, stop(rel, "can't open")
	}
	var got unix.Stat_t
	if err := unix.Fstat(fd, &got); err != nil || got.Dev != st.Dev || got.Ino != st.Ino {
		unix.Close(fd)
		return -1, stop(rel, "changed while it was opened")
	}
	if uint64(got.Dev) != w.dev {
		unix.Close(fd)
		return -1, stop(rel, "another filesystem at")
	}
	return fd, nil
}

// openParent opens every directory on the way to rel and returns the
// descriptor of rel's parent (rootFd itself for a one-part rel, which the
// caller must not close) and rel's last part.
func (w *walker) openParent(rootFd int, rel string) (int, string, error) {
	parts := strings.Split(rel, "/")
	cur := rootFd
	shown := ""
	for _, part := range parts[:len(parts)-1] {
		shown = path.Join(shown, part)
		next, err := w.openDir(cur, part, shown, nil)
		if cur != rootFd {
			unix.Close(cur)
		}
		if err != nil {
			return -1, "", err
		}
		cur = next
	}
	return cur, parts[len(parts)-1], nil
}

func dirNames(fd int) ([]string, error) {
	dup, err := unix.Dup(fd)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(dup), "dir")
	defer f.Close()
	if _, err := unix.Seek(dup, 0, 0); err != nil {
		return nil, err
	}
	names, err := f.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	return names, nil
}

// removeContents removes every entry of the directory open at fd, each
// directory once it is empty.
func (w *walker) removeContents(fd int, rel string) error {
	names, err := dirNames(fd)
	if err != nil {
		return stop(rel, "can't read")
	}
	for _, name := range names {
		child := path.Join(rel, name)
		var st unix.Stat_t
		if err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			if errors.Is(err, unix.ENOENT) {
				continue
			}
			return stop(child, "can't read")
		}
		if uint32(st.Mode)&unix.S_IFMT == unix.S_IFDIR {
			cfd, err := w.openDir(fd, name, child, &st)
			if err != nil {
				return err
			}
			err = w.removeContents(cfd, child)
			unix.Close(cfd)
			if err != nil {
				return err
			}
			if err := unix.Unlinkat(fd, name, unix.AT_REMOVEDIR); err != nil {
				return stop(child, "can't remove")
			}
			continue
		}
		// unlinkat with no flag removes a link as a link and refuses a
		// directory, so an entry swapped for a directory stops the walk.
		if err := unix.Unlinkat(fd, name, 0); err != nil {
			return stop(child, "can't remove")
		}
	}
	return nil
}

func openInstance(instance string) (int, *walker, error) {
	fd, err := retryEINTR(func() (int, error) { return unix.Open(instance, dirOpenFlags, 0) })
	if err != nil {
		return -1, nil, stop(".", "can't open the instance directory")
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return -1, nil, stop(".", "can't read the instance directory")
	}
	return fd, &walker{dev: uint64(st.Dev)}, nil
}

// StageEntry renames the entry rel names, below the instance, atomically into
// the instance's staging directory under a unique name, making the staging
// directory if it isn't there, and returns that name. The instance, .niwa/ and
// the staging directory are each opened without following a link and must be
// real directories on one device. rel may not be .niwa or below it.
func StageEntry(instance, rel string) (string, error) {
	rel, err := cleanRel(rel)
	if err != nil {
		return "", &Stop{Path: rel, Reason: err.Error()}
	}
	if rel == NiwaDir || strings.HasPrefix(rel, NiwaDir+"/") {
		return "", stop(rel, "refusing to stage niwa's own directory")
	}
	rootFd, w, err := openInstance(instance)
	if err != nil {
		return "", err
	}
	defer unix.Close(rootFd)
	nfd, err := w.openDir(rootFd, NiwaDir, NiwaDir, nil)
	if err != nil {
		return "", err
	}
	defer unix.Close(nfd)
	if err := unix.Mkdirat(nfd, StagingDirName, 0o700); err != nil && !errors.Is(err, unix.EEXIST) {
		return "", stop(StagingRel, "can't make")
	}
	sfd, err := w.openDir(nfd, StagingDirName, StagingRel, nil)
	if err != nil {
		return "", err
	}
	defer unix.Close(sfd)
	parent, name, err := w.openParent(rootFd, rel)
	if err != nil {
		return "", err
	}
	if parent != rootFd {
		defer unix.Close(parent)
	}
	var st unix.Stat_t
	if err := unix.Fstatat(parent, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return "", stop(rel, "can't read")
	}
	if uint64(st.Dev) != w.dev {
		return "", stop(rel, "another filesystem at")
	}
	var salt [6]byte
	if _, err := rand.Read(salt[:]); err != nil {
		return "", stop(rel, "can't name the staged entry")
	}
	staged := hex.EncodeToString(salt[:]) + "-" + name
	if err := unix.Renameat(parent, name, sfd, staged); err != nil {
		return "", stop(rel, "can't move into staging")
	}
	return staged, nil
}

// RemoveStaged deletes the staged entry name from the staging directory.
func RemoveStaged(instance, name string) error {
	return RemoveEntry(instance, StagingRel+"/"+name)
}

// RemoveStagingDir deletes the staging directory and everything in it, with
// no judgment: what is there was judged and moved by an earlier attempt. A
// staging directory that isn't there is not an error.
func RemoveStagingDir(instance string) error {
	err := RemoveEntry(instance, StagingRel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// HasStaging reports whether the instance has a staging entry under .niwa/,
// of any type, read with Lstat.
func HasStaging(instance string) bool {
	_, err := os.Lstat(filepath.Join(instance, filepath.FromSlash(StagingRel)))
	return err == nil
}

// RemoveEntry deletes the entry rel names below the instance: a file or link
// is unlinked, a directory's contents go with the no-follow walk, whatever
// they are, then the directory. An entry that isn't there returns an error
// that errors.Is fs.ErrNotExist.
func RemoveEntry(instance, rel string) error {
	rel, err := cleanRel(rel)
	if err != nil {
		return &Stop{Path: rel, Reason: err.Error()}
	}
	rootFd, w, err := openInstance(instance)
	if err != nil {
		return err
	}
	defer unix.Close(rootFd)
	parent, name, err := w.openParent(rootFd, rel)
	if err != nil {
		var s *Stop
		if errors.As(err, &s) && !pathExists(instance, s.Path) {
			return fmt.Errorf("%s: %w", rel, fs.ErrNotExist)
		}
		return err
	}
	if parent != rootFd {
		defer unix.Close(parent)
	}
	var st unix.Stat_t
	if err := unix.Fstatat(parent, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return fmt.Errorf("%s: %w", rel, fs.ErrNotExist)
		}
		return stop(rel, "can't read")
	}
	if uint32(st.Mode)&unix.S_IFMT != unix.S_IFDIR {
		if err := unix.Unlinkat(parent, name, 0); err != nil {
			return stop(rel, "can't remove")
		}
		return nil
	}
	fd, err := w.openDir(parent, name, rel, &st)
	if err != nil {
		return err
	}
	err = w.removeContents(fd, rel)
	unix.Close(fd)
	if err != nil {
		return err
	}
	if err := unix.Unlinkat(parent, name, unix.AT_REMOVEDIR); err != nil {
		return stop(rel, "can't remove")
	}
	return nil
}

func pathExists(instance, rel string) bool {
	_, err := os.Lstat(filepath.Join(instance, filepath.FromSlash(rel)))
	return err == nil
}
