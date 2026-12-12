package scheduler

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// NotRegularError is a path remove was asked to delete that isn't a regular
// file: a symlink planted in place of a unit, a directory. It is left alone,
// never followed.
type NotRegularError struct {
	Path string
	Mode fs.FileMode
}

func (e *NotRegularError) Error() string {
	return fmt.Sprintf("left %s alone: it is not a regular file (%s)", e.Path, e.Mode.Type())
}

// RemoveRegular deletes path only when lstat shows a regular file there. A
// missing path is (false, nil); anything else at it is a *NotRegularError and
// stays.
func RemoveRegular(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("inspecting %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return false, &NotRegularError{Path: path, Mode: info.Mode()}
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("removing %s: %w", path, err)
	}
	return true, nil
}

// RemoveRecordFiles deletes the key-directory files a schedule owns
// (RecordFiles), each only when it is a regular file. crontab.bak stays. It
// returns the paths it left alone as errors, joined.
func RemoveRecordFiles(home, key string) error {
	if !ValidKey(key) {
		return nil
	}
	var errs []error
	for _, p := range RecordFiles(home, key) {
		if _, err := RemoveRegular(p); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// writeFileAtomic writes data to path through a temp file in the same
// directory, set to mode before the rename. The rename replaces whatever
// entry is at path, a symlink included, without following it.
func writeFileAtomic(path string, data []byte, mode fs.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*")
	if err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	name := tmp.Name()
	done := false
	defer func() {
		if !done {
			_ = os.Remove(name)
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	done = true
	return nil
}

// ensureKeyDir makes ~/.niwa (0700 when created) and the 0700 key directory.
func ensureKeyDir(home, key string) error {
	if err := os.MkdirAll(filepath.Join(home, ".niwa"), 0o700); err != nil {
		return err
	}
	return hostdir.EnsurePrivateDir(KeyDir(home, key))
}

// writePrivate writes data to name in the key directory at 0600.
func writePrivate(home, key, name string, data []byte) error {
	if err := ensureKeyDir(home, key); err != nil {
		return fmt.Errorf("writing %s: %w", name, err)
	}
	return writeFileAtomic(filepath.Join(KeyDir(home, key), name), data, 0o600)
}

// EnsureLog creates the log a unit appends to at mode 0600 in the 0700 key
// directory, or tightens an existing one to 0600. Anything but a regular file
// at the path is refused, never followed. Install calls it before it arms a
// driver whose unit appends to the log, so the scheduler's redirect opens a
// file that already exists rather than creating one at its umask.
func EnsureLog(home, key string) error {
	if err := ensureKeyDir(home, key); err != nil {
		return fmt.Errorf("creating %s: %w", LogName, err)
	}
	path := LogPath(home, key)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return fmt.Errorf("creating %s: %w", path, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("inspecting %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return &NotRegularError{Path: path, Mode: info.Mode()}
	}
	if info.Mode().Perm() != 0o600 {
		if err := f.Chmod(0o600); err != nil {
			return fmt.Errorf("setting the mode of %s: %w", path, err)
		}
	}
	return nil
}
