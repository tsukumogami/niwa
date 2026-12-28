package workspace

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// ErrLaunchStoreRefused is what errors.Is finds in the error a launch store
// reader or writer returns when niwa won't use the store or one of its
// directories: a symlink, something that isn't a directory, or a directory
// another user owns. Such an error says nothing about any record in the
// directory; its text names the directory and how to clear it, ready to show
// as it is.
var ErrLaunchStoreRefused = errors.New("niwa won't use the launch store directory")

// storeRefusal is a launch store refusal: its text is the message alone, and
// errors.Is matches it to ErrLaunchStoreRefused.
type storeRefusal struct{ msg string }

func (e *storeRefusal) Error() string        { return e.msg }
func (e *storeRefusal) Is(target error) bool { return target == ErrLaunchStoreRefused }

// launchStoreDirs returns the launch store and each directory subs names
// under it, store first, in the order a path to a file in them passes.
func launchStoreDirs(root string, subs []string) []string {
	store := LaunchDir(root)
	dirs := []string{store}
	for _, sub := range subs {
		dirs = append(dirs, filepath.Join(store, sub))
	}
	return dirs
}

// prepareLaunchStore makes the launch store and each directory subs names
// under it (HoldDirName, say, or one another package keeps), for a writer about
// to put a file there. Each must be a real directory the current user
// owns: a symlink, anything that isn't a directory and a directory another
// user owns are refused before anything is made, written or chmodded
// through them. A real directory with a loose mode is made 0700 through
// its own descriptor, so the chmod can't follow a link.
//
// The check and the write that follows it are separate steps, so a store
// swapped for a link between them still isn't caught; #1135 tracks that.
func prepareLaunchStore(root string, subs ...string) error {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return fmt.Errorf("creating the launch store: %w", err)
	}
	for _, dir := range launchStoreDirs(root, subs) {
		if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("creating %s: %w", dir, err)
		}
		if err := makeStoreDirPrivate(dir); err != nil {
			return err
		}
	}
	return nil
}

// checkLaunchStore is prepareLaunchStore's check without the making or the
// chmod, for a read or a removal: it refuses the same symlink, non-directory
// or other owner at the store and at each directory subs names. A directory
// that isn't there ends the check with no error, so the caller's own open
// finds nothing there and says so the usual way.
func checkLaunchStore(root string, subs ...string) error {
	for _, dir := range launchStoreDirs(root, subs) {
		info, err := os.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("checking %s: %w", dir, err)
		}
		if err := refuseStoreDir(dir, info); err != nil {
			return err
		}
	}
	return nil
}

// writeStoreFile writes data to path as a 0600 file, through a temporary file
// beside it and a rename, so a reader finds the old file or the new one. The
// caller has checked the directory.
func writeStoreFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	err = tmp.Chmod(0o600)
	if err == nil {
		_, err = tmp.Write(data)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(name, path)
	}
	return err
}

// readStoreFile reads a file in the launch store the way a reader about to
// act on it must: opened without following a symlink, a regular file of the
// current user with mode 0600, at most max bytes. No file there is an error
// that wraps fs.ErrNotExist.
func readStoreFile(path string, max int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if err := checkOwnerMode(info, 0o600); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("%s is larger than %d bytes", path, max)
	}
	return data, nil
}

// PrepareStoreDirs is prepareLaunchStore, for a directory of the launch store
// another package writes.
func PrepareStoreDirs(root string, subs ...string) error { return prepareLaunchStore(root, subs...) }

// CheckStoreDirs is checkLaunchStore, for a directory of the launch store
// another package reads.
func CheckStoreDirs(root string, subs ...string) error { return checkLaunchStore(root, subs...) }

// LaunchSettingsFile is the settings file of a launch a program composed, in
// the instance's .niwa directory. The removal rules know the name, and the one
// of the temporary file WriteStoreFile writes it through.
const LaunchSettingsFile = "launch-settings.json"

// WriteStoreFile is writeStoreFile, for a package that has prepared the
// directory with PrepareStoreDirs, or that writes LaunchSettingsFile.
func WriteStoreFile(path string, data []byte) error { return writeStoreFile(path, data) }

// ReadStoreFile is readStoreFile, for a package that has checked the directory
// with CheckStoreDirs.
func ReadStoreFile(path string, max int64) ([]byte, error) { return readStoreFile(path, max) }

// makeStoreDirPrivate opens dir without following a link, checks the open
// descriptor as refuseStoreDir does, and makes it 0700 if it isn't.
func makeStoreDirPrivate(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("checking %s: %w", dir, err)
	}
	if err := refuseStoreDir(dir, info); err != nil {
		return err
	}
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("opening %s: %w", dir, err)
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil {
		return fmt.Errorf("checking %s: %w", dir, err)
	}
	if err := refuseStoreDir(dir, info); err != nil {
		return err
	}
	if info.Mode().Perm() != 0o700 {
		if err := f.Chmod(0o700); err != nil {
			return fmt.Errorf("making %s private: %w", dir, err)
		}
	}
	return nil
}

// refuseStoreDir refuses a store directory that is a symlink, isn't a
// directory or belongs to another user, naming it and saying how to clear
// it. The files a link points to stay where they are, and niwa makes a fresh
// private directory on its next write. niwa no longer finds the records left
// behind the link. A removal misses the holder records among them, which keep
// instances, so a caller that prints this about those records says to keep them.
func refuseStoreDir(dir string, info fs.FileInfo) error {
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		return &storeRefusal{fmt.Sprintf("%s is a symbolic link, and niwa won't read or write through it; remove the link, and niwa makes a private directory there on its next write", dir)}
	case !info.IsDir():
		return &storeRefusal{fmt.Sprintf("%s is not a directory; move it aside, and niwa makes a private directory there on its next write", dir)}
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != currentUID() {
		return &storeRefusal{fmt.Sprintf("%s is owned by another user, so niwa won't use it; move it aside, and niwa makes its own there on its next write", dir)}
	}
	return nil
}
