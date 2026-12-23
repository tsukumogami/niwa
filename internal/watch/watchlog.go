package watch

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// WatchLogMax is the size past which a scheduled pass rotates watch.log.
const WatchLogMax = 1 << 20

// WatchLogPath is the log the launchd and cron units append a scheduled
// pass's output to, ~/.niwa/w-<key>/watch.log.
func WatchLogPath(home, workspaceRoot string) string {
	return filepath.Join(hostdir.WorkspaceDir(home, workspaceRoot), "watch.log")
}

// RotateWatchLog renames watch.log to watch.log.1, replacing an earlier one,
// when it is a regular file over WatchLogMax. It reports whether it rotated.
//
// The scheduler opened watch.log before the pass started, so the rotating
// pass keeps writing into watch.log.1 until it exits and the next pass opens
// a fresh watch.log; the two stay a little over 2 MiB together. Only a
// scheduled pass holding the pass lock calls it, so two passes never rotate
// at once and a skipped pass never does. Anything but a regular file at
// either path (a symlink, a directory) is left alone.
func RotateWatchLog(home, workspaceRoot string) (bool, error) {
	path := WatchLogPath(home, workspaceRoot)
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("inspecting %s: %w", path, err)
	}
	if !info.Mode().IsRegular() || info.Size() <= WatchLogMax {
		return false, nil
	}
	old := path + ".1"
	if oi, err := os.Lstat(old); err == nil && !oi.Mode().IsRegular() {
		return false, fmt.Errorf("%s is not a regular file; not rotating %s", old, path)
	}
	if err := os.Rename(path, old); err != nil {
		return false, fmt.Errorf("rotating %s: %w", path, err)
	}
	return true, nil
}
