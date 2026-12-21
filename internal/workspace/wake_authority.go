package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// A wake-authority marker says that a retask wake put a session's authority
// block at the head of its prompt. The wake writes it just before it runs;
// the instance-root SessionStart hook reads it on a resume and, finding it
// fresh, removes it and adds no block of its own, so a Claude Code build that
// fires the hook on the wake doesn't hand the session the block twice. The
// marker is single-use: whoever removes it first acts on it, and a second
// resume finds nothing. It holds only the time the wake was sent.

// wakeAuthoritySuffix names a session's marker in the session-state
// directory, beside its state and lock files.
const wakeAuthoritySuffix = ".wake-authority"

// maxWakeAuthorityBytes bounds what a marker read takes.
const maxWakeAuthorityBytes = 128

// WakeAuthorityHolder names the wake in the session-state lock file.
const WakeAuthorityHolder = "niwa retask wake"

// WakeAuthorityPath is the path of sessionID's wake-authority marker under
// root. The session id is validated before any path is built from it.
func WakeAuthorityPath(root, sessionID string) (string, error) {
	if !ValidSessionID(sessionID) {
		return "", errors.New("not a session id")
	}
	return filepath.Join(SessionStateDir(root), sessionID+wakeAuthoritySuffix), nil
}

// MarkWakeAuthority records that a wake sent at `at` carried sessionID's
// authority block in its prompt. It writes under the session's state lock,
// which also makes the store's directories 0700, by temp file and rename,
// so a reader sees the old marker or the new one, never part of one.
func MarkWakeAuthority(ctx context.Context, root, sessionID string, at time.Time) error {
	path, err := WakeAuthorityPath(root, sessionID)
	if err != nil {
		return err
	}
	release, err := lockSessionState(ctx, root, sessionID, WakeAuthorityHolder)
	if err != nil {
		return err
	}
	defer release()
	tmp, err := os.CreateTemp(filepath.Dir(path), sessionID+".*.tmp")
	if err != nil {
		return fmt.Errorf("writing the wake marker: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("writing the wake marker: %w", err)
	}
	if _, err := tmp.WriteString(at.UTC().Format(time.RFC3339Nano) + "\n"); err != nil {
		tmp.Close()
		return fmt.Errorf("writing the wake marker: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing the wake marker: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("finalizing the wake marker: %w", err)
	}
	return nil
}

// TakeWakeAuthority consumes sessionID's marker and reports whether it stood
// for a wake sent within window before now. The marker is removed whatever it
// holds, so a stale or unreadable one never acts later. It reports true only
// when this call's removal succeeded: of two readers racing for one marker,
// one acts on it. A symlink is never followed; it is removed and reads as no
// marker. A marker dated a little after now (another clock) counts as fresh
// within the same window.
func TakeWakeAuthority(root, sessionID string, now time.Time, window time.Duration) bool {
	path, err := WakeAuthorityPath(root, sessionID)
	if err != nil {
		return false
	}
	if checkLaunchStore(root, SessionStateDirName) != nil {
		return false
	}
	at, readErr := readWakeAuthority(path)
	if errors.Is(readErr, fs.ErrNotExist) {
		return false
	}
	if err := os.Remove(path); err != nil {
		return false
	}
	if readErr != nil {
		return false
	}
	age := now.Sub(at)
	return age <= window && age >= -window
}

// ClearWakeAuthority removes sessionID's marker, for a launch whose block the
// hook must hand back. A marker already gone is no error.
func ClearWakeAuthority(root, sessionID string) error {
	path, err := WakeAuthorityPath(root, sessionID)
	if err != nil {
		return err
	}
	if err := checkLaunchStore(root, SessionStateDirName); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// readWakeAuthority reads the time a marker holds. A symlink, a file that
// isn't regular and a body that isn't one time are errors other than
// fs.ErrNotExist.
func readWakeAuthority(path string) (time.Time, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return time.Time{}, err
		}
		return time.Time{}, fmt.Errorf("opening the wake marker: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return time.Time{}, err
	}
	if !info.Mode().IsRegular() {
		return time.Time{}, errors.New("the wake marker is not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxWakeAuthorityBytes+1))
	if err != nil {
		return time.Time{}, err
	}
	if len(data) > maxWakeAuthorityBytes {
		return time.Time{}, errors.New("the wake marker is too long")
	}
	return time.Parse(time.RFC3339Nano, strings.TrimSpace(string(data)))
}
