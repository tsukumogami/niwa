// Package hostlog appends lines to the small logs niwa keeps for the machine
// under ~/.niwa/, such as admission.log and koto-dispatcher.log.
package hostlog

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

// Append writes line, which ends in a newline, to the log at path, rotating
// first once the file reaches limit: a line is never started in a file that
// big, so there is at most the log and one older generation, path.1, each
// about that size. The line is one write to a file opened O_APPEND, so it
// lands whole beside another command's lines.
//
// Nothing is written unless the directory holding the file is a real
// directory for which owned answers true. It is created 0700 when missing,
// though its parent isn't, so no line is ever written through a link to
// somewhere else. The file is created 0600 and has to be a regular one that
// owned accepts.
func Append(path string, limit int64, line []byte, owned func(os.FileInfo) bool) error {
	if err := ensureDir(filepath.Dir(path), owned); err != nil {
		return err
	}
	f, err := open(path, owned)
	if err != nil {
		return err
	}
	defer func() { f.Close() }()
	// A file reopened because another command rotated first is checked again;
	// that it's full too takes several commands rotating at once, so a few
	// tries bound the loop.
	var rotateErr error
	for try := 0; try < 3; try++ {
		next, err := rotate(f, path, limit, owned)
		if err != nil && rotateErr == nil {
			rotateErr = err
		}
		if next == f {
			break
		}
		f = next
	}
	if _, err := f.Write(line); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return rotateErr
}

// ensureDir makes dir a real directory the user owns, creating it 0700 when it
// is missing. A link, a file or another user's directory is refused.
func ensureDir(dir string, owned func(os.FileInfo) bool) error {
	if err := os.Mkdir(dir, 0o700); err != nil && !os.IsExist(err) {
		return fmt.Errorf("creating %s: %w", dir, err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("inspecting %s: %w", dir, err)
	}
	if !info.IsDir() || !owned(info) {
		return fmt.Errorf("%s is not a directory the user owns", dir)
	}
	return nil
}

// open opens the log at path for appending, creating it 0600. It never follows
// a link at path and never waits on a fifo there, and it refuses anything
// that, once open, isn't a regular file the user owns.
func open(path string, owned func(os.FileInfo) bool) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening the log: %w", err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("inspecting %s: %w", path, err)
	}
	if !info.Mode().IsRegular() || !owned(info) {
		f.Close()
		return nil, fmt.Errorf("%s is not a regular file the user owns", path)
	}
	return f, nil
}

// rotate returns the file the next line goes to. While f is smaller than
// limit, or isn't a regular file, that's f. Once it's full, and the path still
// names it, the log is renamed over path.1 and a new one is opened; when the
// path names another file, another command rotated first, and that file is
// opened instead. f is closed whenever another file is returned.
//
// The check and the rename run under an exclusive flock on the full file: two
// commands that both find it full take turns, and the second finds the path
// naming the first one's new file and reopens it, rather than renaming that new
// file over the generation just kept. A failure leaves the line going to f, the
// full file, and is returned to be reported.
func rotate(f *os.File, path string, limit int64, owned func(os.FileInfo) bool) (*os.File, error) {
	info, err := f.Stat()
	if err != nil {
		return f, fmt.Errorf("inspecting %s: %w", path, err)
	}
	if !info.Mode().IsRegular() || info.Size() < limit {
		return f, nil
	}
	fd := int(f.Fd())
	if err := unix.Flock(fd, unix.LOCK_EX); err != nil {
		return f, fmt.Errorf("locking %s to rotate it: %w", path, err)
	}
	next, err := rotateLocked(info, path, owned)
	if err != nil {
		_ = unix.Flock(fd, unix.LOCK_UN)
		return f, err
	}
	// Closing the full file's descriptor releases its lock.
	f.Close()
	return next, nil
}

// rotateLocked is rotate's work once it holds the full file's lock: info is
// that file's. It renames path over path.1 when path still names that file,
// then opens path. path.1 is never opened: the rename replaces whatever is
// there, a link included, rather than following it.
func rotateLocked(info os.FileInfo, path string, owned func(os.FileInfo) bool) (*os.File, error) {
	named, err := os.Lstat(path)
	switch {
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return nil, fmt.Errorf("inspecting %s: %w", path, err)
	case err == nil && os.SameFile(info, named):
		if err := os.Rename(path, path+".1"); err != nil {
			return nil, fmt.Errorf("rotating %s: %w", path, err)
		}
	}
	return open(path, owned)
}
