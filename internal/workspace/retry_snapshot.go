package workspace

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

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
// repository directories. A failed run is compared with it to name what is
// still different once niwa's own writes are taken back (retryWrites); it is
// never written back.
type retrySnapshot struct {
	root string
	// repoDirs are the repository directories the configuration or the state
	// lists. Neither the snapshot nor changed looks inside one.
	repoDirs map[string]bool
	entries  map[string]retrySnapshotEntry
}

// retrySnapshotEntry is one recorded path: its mode, and the content of a
// regular file or the target of a symlink.
type retrySnapshotEntry struct {
	mode   fs.FileMode
	data   []byte
	target string
	// sum is the hash of a regular file's content when only that was kept
	// (forgetContent). Such an entry can be compared and not written back.
	sum *[sha256.Size]byte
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

// changed names every path outside the repository directories that isn't what
// the snapshot recorded, relative to root, quoted, with what happened to it.
// A directory that was added or removed is named once, without what is in it.
func (s *retrySnapshot) changed() []string {
	var named []string
	var last string
	name := func(path, what string) {
		last = path
		rel, err := filepath.Rel(s.root, path)
		if err != nil {
			rel = path
		}
		named = append(named, fmt.Sprintf("%q (%s)", rel, what))
	}
	// gone holds each recorded path that isn't there any more, or is of
	// another kind, so what was below it isn't named too.
	gone := map[string]bool{}
	_ = filepath.WalkDir(s.root, func(path string, d fs.DirEntry, err error) error {
		if path == s.root && err == nil {
			return nil
		}
		if s.repoDirs[path] {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if err != nil {
			// Without a listing, nothing below path can be called removed.
			// The walk has already been here once for a directory, which may
			// have been named as changed.
			gone[path] = true
			if path != last {
				name(path, "can't be read")
			}
			return nil
		}
		was, recorded := s.entries[path]
		if !recorded {
			name(path, "added")
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		now, err := readRetryEntry(path)
		switch {
		case err != nil:
			name(path, "can't be read")
		case now == nil:
			// Deleted since the listing; the loop below names it.
		case !now.same(&was):
			name(path, "changed")
			if now.mode.Type() != was.mode.Type() {
				gone[path] = true
				if d.IsDir() {
					return filepath.SkipDir
				}
			}
		}
		return nil
	})

	paths := make([]string, 0, len(s.entries))
	for p := range s.entries {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		if gone[p] {
			continue
		}
		if gone[filepath.Dir(p)] {
			gone[p] = true
			continue
		}
		if _, err := os.Lstat(p); errors.Is(err, fs.ErrNotExist) {
			gone[p] = true
			name(p, "removed")
		}
	}
	return named
}

// snapshotMode is the part of a recorded mode os.Chmod sets.
func snapshotMode(m fs.FileMode) fs.FileMode {
	return m & (fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky)
}

// put makes path what e records, when it isn't already. The caller has
// removed anything at path of another kind.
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
	// A socket, pipe or device is recorded only so its removal can be named.
	return nil
}

// keptPathsNamed is how many paths a failed retry's error names before it
// gives a count: a setup script can leave hundreds.
const keptPathsNamed = 20

// listKeptPaths is the text naming kept, the first keptPathsNamed of them and
// how many more there are.
func listKeptPaths(kept []string) string {
	if len(kept) <= keptPathsNamed {
		return strings.Join(kept, ", ")
	}
	return fmt.Sprintf("%s, and %d more", strings.Join(kept[:keptPathsNamed], ", "), len(kept)-keptPathsNamed)
}

// restoreFailedRetry takes back what a retry whose pipeline failed did, and
// returns the paths outside the repository directories that are still not
// what they were before the run, each named with what happened to it.
//
// cloneTargets maps each repository directory the run cloned into to what was
// there before the run: one that was there, empty, is emptied, one the run made
// goes, each with any file somebody added meanwhile, and any other is left alone. A target whose
// group directory isn't a real directory any more, a symlink included, is left
// alone, so nothing is removed through a link. Then writes takes back what
// niwa's own steps wrote outside the repository directories, the group
// directories they made included, and what differs from snap after that is
// something else's, or something niwa can't account for, and stays.
func restoreFailedRetry(snap *retrySnapshot, writes *retryWrites, cloneTargets map[string]cloneTarget) (kept []string, err error) {
	for dir, target := range cloneTargets {
		fi, err := os.Lstat(filepath.Dir(dir))
		if err != nil || !fi.IsDir() {
			continue
		}
		target.clear(dir)
	}
	if uerr := writes.undo(); uerr != nil {
		err = fmt.Errorf("restoring the instance's files: %w", uerr)
	}
	return snap.changed(), err
}
