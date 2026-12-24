package workspace

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/tsukumogami/niwa/internal/config"
)

// retrySnapshotLimit caps the bytes a retry's snapshot of the instance holds:
// the content of every regular file and the target of every symlink outside
// the repository directories. A retry whose snapshot would hold more stops
// before it changes anything. It is a variable so a test can lower it.
var retrySnapshotLimit int64 = 64 << 20

// errRetrySnapshotTooLarge is the error a retry stops with when its snapshot
// would pass retrySnapshotLimit.
var errRetrySnapshotTooLarge = errors.New("the instance's files outside its repositories are too large to snapshot before a retry")

// retrySnapshot is what a retry records of an instance before its pipeline
// runs: every directory, regular file and symlink under root outside the
// repository directories, so a failed run can put the instance back.
type retrySnapshot struct {
	root string
	// repoDirs are the repository directories the configuration or the state
	// lists. The snapshot never reads below one, and a restore never
	// touches one.
	repoDirs map[string]bool
	entries  map[string]retrySnapshotEntry
}

// retrySnapshotEntry is one recorded path: its mode, and the content of a
// regular file or the target of a symlink.
type retrySnapshotEntry struct {
	mode   fs.FileMode
	data   []byte
	target string
}

// retryRepoDirs returns the directory of every repository the configuration
// or the state lists, under every group the configuration declares or a
// repository entry names. The state records no group, so a name is taken to
// live under each group; that only keeps more of the instance out of the
// snapshot, never less.
func retryRepoDirs(cfg *config.WorkspaceConfig, state *InstanceState, root string) map[string]bool {
	groups := map[string]bool{}
	names := map[string]bool{}
	for g := range cfg.Groups {
		groups[g] = true
	}
	for name, r := range cfg.Repos {
		names[name] = true
		if r.Group != "" {
			groups[r.Group] = true
		}
	}
	if state != nil {
		for name := range state.Repos {
			names[name] = true
		}
	}
	dirs := make(map[string]bool, len(groups)*len(names))
	for g := range groups {
		for name := range names {
			dirs[filepath.Join(root, g, name)] = true
		}
	}
	return dirs
}

// takeRetrySnapshot records every directory, regular file and symlink under
// root outside repoDirs. A symlink is recorded as a link and never followed.
// It returns errRetrySnapshotTooLarge, having changed nothing, when the
// content it would hold passes retrySnapshotLimit.
func takeRetrySnapshot(root string, repoDirs map[string]bool) (*retrySnapshot, error) {
	root = filepath.Clean(root)
	s := &retrySnapshot{root: root, repoDirs: repoDirs, entries: map[string]retrySnapshotEntry{}}
	var total int64
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root {
			return nil
		}
		if repoDirs[path] {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		e := retrySnapshotEntry{mode: info.Mode()}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			e.target = target
			total += int64(len(target))
		case info.Mode().IsRegular():
			total += info.Size()
			if total > retrySnapshotLimit {
				return errRetrySnapshotTooLarge
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			e.data = data
		}
		if total > retrySnapshotLimit {
			return errRetrySnapshotTooLarge
		}
		s.entries[path] = e
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

// holdsRepository reports whether dir is a repository directory or holds one.
func (s *retrySnapshot) holdsRepository(dir string) bool {
	for repoDir := range s.repoDirs {
		if pathUnder(dir, repoDir) {
			return true
		}
	}
	return false
}

// restore puts root back as the snapshot recorded it, outside the repository
// directories. It first removes every path the snapshot doesn't have, and
// every path whose kind changed, without following a symlink: what the run
// created goes, a directory along with what is in it unless a repository
// directory is below it. It then puts back every recorded directory, file
// and link: a missing directory is made, a file whose content or mode
// differs is written afresh byte for byte with its mode, and a link whose
// target differs is made again. A path that already matches is left alone.
// It returns every error it met and goes on past each one.
func (s *retrySnapshot) restore() error {
	var errs []error
	walkErr := filepath.WalkDir(s.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			errs = append(errs, err)
			if d != nil && d.IsDir() && path != s.root {
				return filepath.SkipDir
			}
			return nil
		}
		if path == s.root {
			return nil
		}
		if s.repoDirs[path] {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if was, ok := s.entries[path]; ok && was.mode.Type() == d.Type() {
			return nil
		}
		if d.IsDir() && s.holdsRepository(path) {
			return nil
		}
		if err := os.RemoveAll(path); err != nil {
			errs = append(errs, err)
		}
		if d.IsDir() {
			return filepath.SkipDir
		}
		return nil
	})
	if walkErr != nil {
		errs = append(errs, walkErr)
	}

	paths := make([]string, 0, len(s.entries))
	for p := range s.entries {
		paths = append(paths, p)
	}
	// A directory sorts before every path below it, so it is back before
	// anything is put in it.
	sort.Strings(paths)
	for _, p := range paths {
		if err := s.entries[p].put(p); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// snapshotMode is the part of a recorded mode os.Chmod sets.
func snapshotMode(m fs.FileMode) fs.FileMode {
	return m & (fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky)
}

// put makes path what e records, when it isn't already. restore's first
// pass has removed anything at path of another kind.
func (e retrySnapshotEntry) put(path string) error {
	fi, err := os.Lstat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	exists := err == nil
	switch {
	case e.mode.IsDir():
		if !exists {
			if err := os.Mkdir(path, snapshotMode(e.mode)); err != nil {
				return err
			}
		} else if fi.Mode() == e.mode {
			return nil
		}
		return os.Chmod(path, snapshotMode(e.mode))
	case e.mode&fs.ModeSymlink != 0:
		if exists {
			if target, err := os.Readlink(path); err == nil && target == e.target {
				return nil
			}
			if err := os.Remove(path); err != nil {
				return err
			}
		}
		return os.Symlink(e.target, path)
	case e.mode.IsRegular():
		if exists && fi.Mode() == e.mode {
			if data, err := os.ReadFile(path); err == nil && bytes.Equal(data, e.data) {
				return nil
			}
		}
		if exists {
			if err := os.Remove(path); err != nil {
				return err
			}
		}
		// O_EXCL: the path was just cleared, so the write never goes through
		// a link someone put there since.
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, snapshotMode(e.mode))
		if err != nil {
			return err
		}
		_, werr := f.Write(e.data)
		cerr := f.Close()
		if werr != nil {
			return werr
		}
		if cerr != nil {
			return cerr
		}
		return os.Chmod(path, snapshotMode(e.mode))
	}
	// A socket, pipe or device is recorded only so the first pass leaves it.
	return nil
}

// restoreFailedRetry puts the instance back after a retry's pipeline failed.
// cloneTargets maps each repository directory the run cloned into to what was
// there before the run: one that was there, empty, is emptied, one the run made
// goes, each with any file somebody added meanwhile, and any other is left alone. A target whose
// group directory isn't a real directory any more, a symlink included, is left
// alone, so nothing is removed through a link. Then the snapshot puts back the
// files outside the repository directories.
//
// restore never removes a group directory itself, since holdsRepository
// matches every one. So last, each group directory the snapshot didn't
// record, which the run made (the pipeline makes every group it classifies,
// not only the retried repository's), goes when it is empty. A group that
// was there before the run is in the snapshot and stays.
func restoreFailedRetry(snap *retrySnapshot, cloneTargets map[string]cloneTarget) error {
	for dir, target := range cloneTargets {
		fi, err := os.Lstat(filepath.Dir(dir))
		if err != nil || !fi.IsDir() {
			continue
		}
		target.clear(dir)
	}
	var restoreErr error
	if err := snap.restore(); err != nil {
		restoreErr = fmt.Errorf("restoring the instance's files: %w", err)
	}
	groups := map[string]bool{}
	for dir := range snap.repoDirs {
		groups[filepath.Dir(dir)] = true
	}
	for group := range groups {
		if _, recorded := snap.entries[group]; recorded {
			continue
		}
		fi, err := os.Lstat(group)
		if err != nil || !fi.IsDir() {
			continue
		}
		// os.Remove takes only an empty directory, so one still holding
		// anything stays, and that error is expected.
		_ = os.Remove(group)
	}
	return restoreErr
}
