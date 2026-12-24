package workspace

import (
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/instancelock"
)

// ErrLockHeld is returned by TryFileLock when another holder has the lock. It
// is filelock.ErrLockHeld, so errors.Is matches either name.
var ErrLockHeld = filelock.ErrLockHeld

// ErrLockUnsupported is returned by TryFileLock on a platform without flock.
// It is filelock.ErrLockUnsupported.
var ErrLockUnsupported = filelock.ErrLockUnsupported

// TryFileLock takes an exclusive advisory lock on path without waiting. The
// lock itself lives in internal/filelock, where internal/mirror can reach it
// without importing this package; see filelock.TryFileLock for the contract.
func TryFileLock(path, holder string) (func(), error) {
	return filelock.TryFileLock(path, holder)
}

// TryFileLockShared takes a shared advisory lock on path without waiting; see
// filelock.TryFileLockShared for the contract.
func TryFileLockShared(path string) (func(), error) {
	return filelock.TryFileLockShared(path)
}

// ProbeFileLock reports whether another holder has the lock at path without
// taking it or writing anything; see filelock.ProbeFileLock for the contract.
func ProbeFileLock(path string) (held bool, holder string, err error) {
	return filelock.ProbeFileLock(path)
}

// TombstoneLockPath returns the workspace's tombstone lock, in niwa's own
// lock directory under home: ~/.niwa/locks/t-<32 hex>.lock, where the hex
// is the 32 digits hostdir.WorkspaceKey puts after its "w-". Recovery of a
// tombstone an older niwa's interrupted pass left takes it exclusively. The
// pass itself no longer renames an instance, so it holds nothing here.
func TombstoneLockPath(home, workspaceRoot string) string {
	key := strings.TrimPrefix(hostdir.WorkspaceKey(workspaceRoot), "w-")
	return filepath.Join(home, ".niwa", "locks", "t-"+key+".lock")
}

// ApplyLockPath returns the workspace's apply lock, in niwa's own lock
// directory under home: ~/.niwa/locks/a-<32 hex>.lock, the hex as in
// TombstoneLockPath. A root niwa apply holds it exclusively for its run, and
// the removal pass's trim tries it, shared and without waiting, before it
// removes any build tree: while an apply holds it the trim removes nothing
// in the workspace.
func ApplyLockPath(home, workspaceRoot string) string {
	key := strings.TrimPrefix(hostdir.WorkspaceKey(workspaceRoot), "w-")
	return filepath.Join(home, ".niwa", "locks", "a-"+key+".lock")
}

// InstanceLockPath returns the per-instance lock file for instancePath; see
// instancelock.Path.
func InstanceLockPath(home, instancePath string) string {
	return instancelock.Path(home, instancePath)
}

// CanonicalPath returns p made absolute, cleaned, with every symlink along it
// resolved and in its on-disk letter case; see filelock.CanonicalPath.
func CanonicalPath(p string) string {
	return filelock.CanonicalPath(p)
}

// ResolvePath is CanonicalPath with an error for a path that is missing or
// can't be read; see filelock.ResolvePath.
func ResolvePath(p string) (string, error) {
	return filelock.ResolvePath(p)
}
