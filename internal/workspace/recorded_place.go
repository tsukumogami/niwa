package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// The state records a managed file under the path the apply was given. The
// same file can be recorded through a link and written at the real path, and
// a link can have moved since the record was made. So what decides whether a
// recorded file is deleted compares the places the paths name.

// recordedPlace returns the place path names: its folder with every link
// resolved, and its last name as given, because removing a path that is a
// link removes the link and not what it leads to. Where folders are missing,
// the nearest existing one is resolved and the rest rejoined, so a deleted
// file still has a place. It is an error when a link on the way leads nowhere
// or a folder can't be read: then nothing says where path leads.
func recordedPlace(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	dir, rest := filepath.Dir(abs), filepath.Base(abs)
	for {
		resolved, err := ResolvePath(dir)
		if err == nil {
			return filepath.Join(resolved, rest), nil
		}
		// Only a folder that isn't there lets the one above it answer. A
		// link that leads nowhere is there, and so is a folder niwa may not
		// look into.
		if _, statErr := os.Lstat(dir); !isMissing(statErr) || filepath.Dir(dir) == dir {
			return "", err
		}
		dir, rest = filepath.Dir(dir), filepath.Join(filepath.Base(dir), rest)
	}
}

// isMissing reports whether err says nothing is at a path, a file where one of
// its folders should be included.
func isMissing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// placeSet holds the places of a set of files.
type placeSet struct {
	paths map[string]bool
	infos []fs.FileInfo
}

func newPlaceSet() *placeSet {
	return &placeSet{paths: map[string]bool{}}
}

// add puts path's place in the set. The path goes in as given too, so a file
// whose place can't be told is still found under its own spelling. Where path
// is a link, the file it leads to is held too: that's the one a write through
// path changed.
func (s *placeSet) add(path string) {
	s.paths[filepath.Clean(path)] = true
	place, err := recordedPlace(path)
	if err != nil {
		return
	}
	s.paths[place] = true
	for _, stat := range []func(string) (fs.FileInfo, error){os.Lstat, os.Stat} {
		if info, err := stat(place); err == nil {
			s.infos = append(s.infos, info)
		}
	}
}

// has looks path up as it is given and resolves nothing: the caller asks for
// the recorded path, for its recordedPlace, or for both.
func (s *placeSet) has(path string) bool {
	return s.paths[filepath.Clean(path)]
}

// hasFile reports whether info is one of the set's files. It finds a file the
// set holds under a name in another letter case, where the file system takes
// both for one file.
func (s *placeSet) hasFile(info fs.FileInfo) bool {
	for _, other := range s.infos {
		if os.SameFile(info, other) {
			return true
		}
	}
	return false
}

// recordsOf returns the records of prior that name the file at path, under any
// spelling. It doesn't open the file, which may be one niwa can't read.
func recordsOf(prior []ManagedFile, path string) []ManagedFile {
	file := newPlaceSet()
	file.add(path)
	var records []ManagedFile
	for _, mf := range prior {
		place, err := recordedPlace(mf.Path)
		if file.has(mf.Path) || err == nil && file.has(place) {
			records = append(records, mf)
		}
	}
	return records
}

// staleFiles sorts the recorded files that a run neither wrote nor refused to
// write.
type staleFiles struct {
	// remove holds the places of the files to delete.
	remove []string
	// outside holds the recorded paths that lead out of the instance.
	outside []string
	// unknown holds the records whose place can't be told, and why.
	unknown []unknownPlace
}

type unknownPlace struct {
	file ManagedFile
	err  error
}

func (u unknownPlace) String() string {
	return fmt.Sprintf("%s (%v)", u.file.Path, u.err)
}

// sortStaleFiles decides what becomes of each of recorded that isn't in keep.
// Only a file whose place lies in the instance is to be deleted. When the
// instance's own place can't be told, no file's can.
func sortStaleFiles(instanceRoot string, recorded []ManagedFile, keep *placeSet) staleFiles {
	var stale staleFiles
	root, rootErr := ResolvePath(instanceRoot)
	for _, mf := range recorded {
		if keep.has(mf.Path) {
			continue
		}
		place, err := recordedPlace(mf.Path)
		if err == nil {
			err = rootErr
		}
		if err != nil {
			stale.unknown = append(stale.unknown, unknownPlace{mf, err})
			continue
		}
		if keep.has(place) {
			continue
		}
		if !pathUnder(root, place) {
			stale.outside = append(stale.outside, mf.Path)
			continue
		}
		info, err := os.Lstat(place)
		switch {
		case isMissing(err):
		case err != nil:
			stale.unknown = append(stale.unknown, unknownPlace{mf, err})
		case !keep.hasFile(info):
			stale.remove = append(stale.remove, place)
		}
	}
	return stale
}
