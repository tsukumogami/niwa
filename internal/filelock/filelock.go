// Package filelock holds niwa's advisory file locks and the path
// canonicalization their names are derived from.
//
// It is a leaf: it imports no niwa package, so both internal/workspace and
// internal/mirror can use it without one importing the other. Workspace keeps
// thin wrappers so its callers did not change when the code moved here.
package filelock

import (
	"errors"
	"fmt"
	"path/filepath"
)

// ErrLockHeld is returned by TryFileLock when another holder has the lock, and
// by WaitFileLock when the wait runs out. The error that wraps it names the
// holder, as read from the lock file with every control character removed, or
// "another niwa command" when the holder has not written its line yet.
var ErrLockHeld = errors.New("lock is held")

// ErrLockUnsupported is returned by TryFileLock and WaitFileLock on a platform
// without flock. Callers decide what an unlockable platform means for them;
// nothing is substituted for the lock.
var ErrLockUnsupported = errors.New("file locking is not supported on this platform")

// CanonicalPath returns p made absolute, cleaned, with every symlink along it
// resolved and in the letter case the file system stores, where the file
// system finds a name in any case. So every spelling of one directory has one
// canonical path, and two paths name one directory when theirs are equal. A
// path that no longer exists (an instance already removed) is resolved as far
// as its nearest existing ancestor, with the rest rejoined as given, so the
// answer for a path stays the same after the path is deleted.
//
// It never fails: a part it can't read stays as it was given. A caller that
// must not act on such a path uses ResolvePath.
func CanonicalPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	p = filepath.Clean(p)
	for d, rest := p, ""; ; {
		if resolved, err := filepath.EvalSymlinks(d); err == nil {
			if named, err := caseOnDisk(resolved); err == nil {
				resolved = named
			}
			return filepath.Join(resolved, rest)
		}
		parent := filepath.Dir(d)
		if parent == d {
			return p
		}
		rest = filepath.Join(filepath.Base(d), rest)
		d = parent
	}
}

// ResolvePath is CanonicalPath for a path that must exist and resolve whole:
// any part that is missing or can't be read is an error, never a path left as
// it was given.
func ResolvePath(p string) (string, error) {
	if p == "" {
		return "", errors.New("the path is empty")
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	named, err := caseOnDisk(resolved)
	if err != nil {
		return "", fmt.Errorf("reading how the file system names %s: %w", resolved, err)
	}
	return named, nil
}
