package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// ErrConfigDirMissing is what ReadConfigDir returns when there is no config
// directory, and no .prev beside it that a refresh could put in its place. It
// never matches fs.ErrNotExist, which a caller reads as "this one file isn't
// there".
var ErrConfigDirMissing = errors.New("the workspace's configuration folder is missing")

// ErrConfigDirBusy is what ReadConfigDir returns when the config directory
// can't be read as a whole now: a refresh is replacing it and didn't finish
// within the wait, or one stopped part way. It never matches fs.ErrNotExist.
var ErrConfigDirBusy = errors.New("the workspace's configuration folder is being replaced")

// configReadWait is the longest a read waits for a refresh to put the config
// directory back. A refresh only renames while the directory is away, so a
// second is far more than it needs. One read's wait is also below the 1.5 s the
// gate hook allows itself, and small beside the 30 s one removal pass has;
// several reads can each wait this long. A variable so a test can shorten it.
var configReadWait = time.Second

// configReadWaits is a test seam, called with the directory each time a read
// starts to wait for the snapshot lock. See SetConfigReadWaitForTest.
var configReadWaits = func(string) {}

// ReadConfigDir calls read with configDir held open, so that everything read
// takes from it comes from one and the same folder, also while a refresh
// replaces it. A usual read takes no lock.
//
// When configDir is missing, was replaced during the read, or is an unfinished
// one (see unfinishedConfigDir), it waits up to configReadWait for the snapshot
// lock and reads once more while holding it, or without it when it didn't get
// it. After that it gives up with ErrConfigDirMissing or ErrConfigDirBusy.
//
// read may therefore be called twice, and has to start afresh each time. Its
// error is returned as it is when the folder it read was in place all along.
// The names it opens are relative to configDir and may not lead out of it.
//
// A process that holds configDir's snapshot lock calls ReadConfigDirLocked
// instead: this one would wait on it.
func ReadConfigDir(configDir string, read func(dir *os.Root) error) error {
	settled, err := readConfigDirOnce(configDir, read)
	if settled {
		return err
	}
	configReadWaits(configDir)
	return readConfigDirAgain(configDir, configReadWait, read)
}

// ReadConfigDirLocked is ReadConfigDir for a caller that holds configDir's
// snapshot lock. It reads once and never waits.
func ReadConfigDirLocked(configDir string, read func(dir *os.Root) error) error {
	settled, err := readConfigDirOnce(configDir, read)
	if settled {
		return err
	}
	return configDirUnread(configDir)
}

// readConfigDirOnce opens configDir and calls read. settled is false when the
// result can't be relied on, because the folder is missing, is an unfinished
// one, or isn't the one at configDir any more.
func readConfigDirOnce(configDir string, read func(dir *os.Root) error) (settled bool, err error) {
	dir, err := os.OpenRoot(configDir)
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist), err
	}
	defer dir.Close()
	opened, err := dir.Stat(".")
	if err != nil {
		return true, fmt.Errorf("inspecting %s: %w", configDir, err)
	}
	readErr := read(dir)
	if unfinishedConfigDir(configDir, dir) {
		return false, nil
	}
	current, err := os.Stat(configDir)
	if err != nil || !os.SameFile(opened, current) {
		return false, nil
	}
	return true, readErr
}

// unfinishedConfigDir reports whether the open config directory holds no
// workspace config while configDir.prev is beside it. A refresh only ever puts
// a finished folder in place, so one that holds its workspace config is
// finished, whatever is beside it.
func unfinishedConfigDir(configDir string, dir *os.Root) bool {
	if _, err := dir.Stat(ConfigFile); !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	return configPrevPresent(configDir)
}

func configPrevPresent(configDir string) bool {
	_, err := os.Lstat(filepath.Clean(configDir) + PrevSuffix)
	return err == nil
}

// configDirUnread is the error for a configDir that couldn't be read while no
// refresh was running.
func configDirUnread(configDir string) error {
	if _, err := os.Lstat(configDir); errors.Is(err, fs.ErrNotExist) && !configPrevPresent(configDir) {
		return fmt.Errorf("%w: %s", ErrConfigDirMissing, configDir)
	}
	return fmt.Errorf("%w: %s", ErrConfigDirBusy, configDir)
}

// AtPath returns err with path as the file it names. A read through the open
// folder ReadConfigDir gives names the file relative to that folder.
func AtPath(err error, path string) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		reason := pathErr.Err
		// The os package has no value to compare os.Root's refusal of a link
		// with, so its text is what is left to go by.
		if reason.Error() == "path escapes from parent" {
			reason = ErrLinkNotFollowed
		}
		return &fs.PathError{Op: "open", Path: path, Err: reason}
	}
	return err
}

// ErrLinkNotFollowed is why a name in the config directory can't be read when
// it goes through a link os.Root doesn't follow. AtPath puts it in place of
// os.Root's own error. What to do comes before the rule, since some lines are
// cut.
var ErrLinkNotFollowed = errors.New("it goes through a link niwa doesn't follow: replace the link with a copy of what it points to, then run the command again (niwa follows no link that is absolute or leads out of the workspace's configuration folder)")

// StoreUnread reports whether err, from reading a folder of records in the
// config directory or one of its records, is about a directory that is missing
// or being replaced, or about a link niwa doesn't follow. It is false for every
// other error: one record that is missing or damaged, and a folder of records
// that is there and can't be read, as with a file in its place.
func StoreUnread(err error) bool {
	return ConfigDirUnread(err) || errors.Is(err, ErrLinkNotFollowed)
}

// ConfigDirUnread reports whether err is ReadConfigDir finding no config
// directory it can read. Each such read may have waited up to configReadWait,
// so a loop that reads record after record ends at the first one.
func ConfigDirUnread(err error) bool {
	return errors.Is(err, ErrConfigDirMissing) || errors.Is(err, ErrConfigDirBusy)
}
