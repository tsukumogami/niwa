package config

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// PrevSuffix names the directory a config snapshot swap moves the current
// snapshot to while the new one takes its place: <dir> becomes <dir>.prev,
// staging becomes <dir>, and <dir>.prev is removed.
const PrevSuffix = ".prev"

// restoreNoticeOut receives the line RestoreInterruptedSwap's callers print
// when they restore a snapshot. Tests point it elsewhere.
var restoreNoticeOut io.Writer = os.Stderr

// RestoreInterruptedSwap undoes a snapshot swap that stopped between its two
// renames: dir is missing and dir.prev is the only copy of the snapshot. It
// renames dir.prev back to dir and reports true. In every other state it
// changes nothing and reports false: dir exists (any dir.prev is then a
// leftover the swap removes itself), dir.prev is missing, or dir.prev is not a
// real directory (a symlink is never followed or moved).
//
// It never deletes anything, so calling it from a path that only reads, such
// as Discover, is safe. It can't tell a dead swap from one another process is
// still doing, so every caller holds the directory's snapshot lock (see
// AcquireSnapshotLock): a live swap holds the same lock, and the caller only
// gets here once that swap has finished or its process has died.
func RestoreInterruptedSwap(dir string) (bool, error) {
	if _, err := os.Lstat(dir); err == nil {
		return false, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	prev := dir + PrevSuffix
	info, err := os.Lstat(prev)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if !info.IsDir() {
		return false, nil
	}
	if err := os.Rename(prev, dir); err != nil {
		return false, fmt.Errorf("restore %s from %s: %w", dir, prev, err)
	}
	return true, nil
}

// ConfigAsideError returns an error, wrapping ErrConfigAside, when configDir is
// there without a workspace config and configDir.prev is beside it. Which of
// the two a workspace should go on with is for a person to say, so the message
// names both and gives no command. It returns nil in every other state, one it
// can't read included.
//
// A swap in another process passes through states that can look like this one,
// so the refresh and discovery hold the directory's snapshot lock when they ask.
// Two callers in internal/workspace ask without it, since an error given in the
// middle of a swap does no harm there: ValidateInstanceDir is meant to refuse a
// workspace root, and an instance has no swaps; ClassifyCwd asks only once
// Discover has already failed with ErrConfigAside.
func ConfigAsideError(configDir string) error {
	if _, err := os.Lstat(configDir); err != nil {
		return nil
	}
	if _, err := os.Stat(filepath.Join(configDir, ConfigFile)); !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
		return nil
	}
	prev := configDir + PrevSuffix
	if _, err := os.Lstat(prev); err != nil {
		return nil
	}
	return fmt.Errorf("%w: %s has no %s, and %s is beside it. Look at what both folders hold and compare them before anything is moved, then decide which one to keep",
		ErrConfigAside, configDir, ConfigFile, prev)
}

// RestoredSwapNotice describes a snapshot RestoreInterruptedSwap put back.
func RestoredSwapNotice(dir string) string {
	return fmt.Sprintf("restored %s from %s%s, left by a config refresh that was interrupted mid-swap", dir, dir, PrevSuffix)
}

// ReportRestoredSwap prints RestoredSwapNotice on stderr, for callers with no
// reporter of their own.
func ReportRestoredSwap(dir string) {
	fmt.Fprintf(restoreNoticeOut, "niwa: %s\n", RestoredSwapNotice(dir))
}
