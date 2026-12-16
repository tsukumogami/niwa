package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// The user config lock serializes every write to the user's niwa config
// (config.toml under XDG_CONFIG_HOME/niwa, see GlobalConfigPath).
//
// Every writer of that file reads it, changes its own part and renames a new
// copy into place. The rename makes each write whole, but two commands that
// read before either wrote each write back what they read, so the second
// rename throws away the first one's change. The fix is to hold one lock from
// the read to the rename, and to read the file again once the lock is held.
//
// LockGlobalConfig takes an exclusive flock on <config>.lock, a file beside
// the config. The rename replaces config.toml's inode on every write, so the
// lock can't live on the config itself; the lock file is never replaced or
// unlinked, for the same reason the snapshot lock never is (snapshotlock.go).
//
// Who takes it: UpdateGlobalConfigAt, which every read-modify-write of the
// config goes through, RemoveRegistryEntriesFrom, and the workspace make
// registry write and its rollback, which compare the file's bytes and so lock
// it themselves. SaveGlobalConfigTo takes no lock: it is the plain atomic
// write those use under the lock, and a caller that saves a config it read
// earlier, outside the lock, can still lose a change.
//
// Leaf rule: while a process holds the user config lock it takes no other
// lock, and it holds it only across one read, change and rename. The change a
// caller passes in edits the parsed config and does nothing else: no network,
// no clone, no other file. A process may hold a snapshot or instance lock
// while it takes this one; never the reverse.

// globalConfigLockTimeout bounds one acquisition. A writer that runs out of
// time fails with an error saying the config was not changed; it never writes
// unlocked. Short, because the lock is held only for one read and rename. A
// variable so a test can shorten it.
var globalConfigLockTimeout = 10 * time.Second

// Test seams, called with the config's path. globalConfigLockWaitHook runs
// each time an acquisition finds the lock held. globalConfigLockedHook runs
// once the lock is held, before the config is read. Both do nothing in
// production.
var (
	globalConfigLockWaitHook = func(string) {}
	globalConfigLockedHook   = func(string) {}
)

// ErrSkipGlobalConfigWrite, returned by the change UpdateGlobalConfigAt
// applies, leaves the config as it is: nothing is written, and
// UpdateGlobalConfigAt returns nil.
var ErrSkipGlobalConfigWrite = errors.New("no change to write")

// GlobalConfigLockPath returns the lock file guarding the config at path:
// path with ".lock" appended.
func GlobalConfigLockPath(path string) string {
	return filepath.Clean(path) + ".lock"
}

// LockGlobalConfig takes the user config lock for the config at path, waiting
// up to globalConfigLockTimeout for another writer, and returns the release.
// It creates the config's directory when it is missing. See the notes above
// for who takes it and the leaf rule every holder follows.
func LockGlobalConfig(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("creating config directory: %w", err)
	}
	release, err := acquireGlobalConfigLock(path)
	if err != nil {
		return nil, err
	}
	globalConfigLockedHook(path)
	return release, nil
}

// globalConfigLockTimeoutError is the error a writer gets when the bound runs
// out.
func globalConfigLockTimeoutError(path string) error {
	return fmt.Errorf("timed out after %s waiting for the lock %s: another niwa command is writing %s; nothing was changed, so run the command again",
		globalConfigLockTimeout, GlobalConfigLockPath(path), filepath.Clean(path))
}

// UpdateGlobalConfigAt changes the config at path under the user config lock:
// it takes the lock, reads the file as it is now, calls change on what it
// read and writes the result atomically. A missing file reads as an empty
// config. When change returns an error nothing is written; when that error is
// ErrSkipGlobalConfigWrite, UpdateGlobalConfigAt returns nil, and otherwise it
// returns the error unchanged. change must follow the leaf rule above.
//
// Like SaveGlobalConfigTo it re-encodes the parsed config, so it shares that
// function's known loss of comments and keys this build doesn't declare.
func UpdateGlobalConfigAt(path string, change func(*GlobalConfig) error) error {
	release, err := LockGlobalConfig(path)
	if err != nil {
		return err
	}
	defer release()
	cfg, err := LoadGlobalConfigFrom(path)
	if err != nil {
		return err
	}
	if err := change(cfg); err != nil {
		if errors.Is(err, ErrSkipGlobalConfigWrite) {
			return nil
		}
		return err
	}
	return SaveGlobalConfigTo(path, cfg)
}

// UpdateGlobalConfig is UpdateGlobalConfigAt on the config's default path.
func UpdateGlobalConfig(change func(*GlobalConfig) error) error {
	path, err := GlobalConfigPath()
	if err != nil {
		return err
	}
	return UpdateGlobalConfigAt(path, change)
}
