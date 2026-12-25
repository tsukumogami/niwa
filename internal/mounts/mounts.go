// Package mounts says whether something is mounted in a directory. niwa asks
// before it deletes a tree: the files under a mount point may belong to another
// place, and a folder mounted from the same filesystem looks like any other to a
// walk that compares device numbers.
package mounts

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// list returns the mount points this process sees, as absolute paths.
var list = systemList

// SetListForTest makes l the list of mounts, so a test can name a mount
// without making one, which takes root. It returns a function that puts the
// previous list back. Only tests call it, and a test here holds that.
func SetListForTest(l func() ([]string, error)) (restore func()) {
	old := list
	list = l
	return func() { list = old }
}

// MountedError is a mount point at the directory asked about or below it.
type MountedError struct {
	Path string
}

func (e *MountedError) Error() string {
	return "unmount " + e.Path + " first: it is a mount point, and the files under it may belong to another place"
}

// UnreadError means the mounts couldn't be read, so whether one lies in Dir is
// unknown. It doesn't unwrap to Err: a list that is missing would then read as
// a directory that is gone.
type UnreadError struct {
	Dir string
	Err error
}

func (e *UnreadError) Error() string {
	return "whether something is mounted in " + e.Dir + " is unknown: " + e.Err.Error()
}

// Under is nil when no mount point is dir or lies below it. Otherwise it is a
// *MountedError, or an *UnreadError when that can't be told. A dir that can't
// be resolved is neither: its error is returned as it is, so a caller can tell
// a directory that is gone with fs.ErrNotExist.
//
// It answers for this moment only. A mount made afterwards isn't seen.
func Under(dir string) error {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	if real, err = filepath.Abs(real); err != nil {
		return err
	}
	points, err := list()
	if err != nil {
		return &UnreadError{Dir: dir, Err: err}
	}
	// Every system has at least its root mounted.
	if len(points) == 0 {
		return &UnreadError{Dir: dir, Err: errors.New("the list of mounts is empty")}
	}
	for _, p := range points {
		if !filepath.IsAbs(p) {
			return &UnreadError{Dir: dir, Err: fmt.Errorf("the list of mounts names %q, which is no absolute path", p)}
		}
	}
	below := strings.TrimSuffix(real, "/") + "/"
	for _, p := range points {
		if p == real || strings.HasPrefix(p, below) {
			return &MountedError{Path: p}
		}
	}
	if mountOf == nil {
		return nil
	}
	return underOtherSpelling(dir, real, points)
}

// underOtherSpelling finds a mount point whose path reaches real by another
// spelling, by comparing directories instead of names. macOS needs it: its
// volumes usually ignore case, and it may list a mount below /Users with
// /System/Volumes/Data in front.
func underOtherSpelling(dir, real string, points []string) error {
	self, err := os.Stat(real)
	if err != nil {
		return err
	}
	own, err := mountOf(real)
	if err != nil {
		return &UnreadError{Dir: dir, Err: err}
	}
	if isDir(own, self) {
		return &MountedError{Path: own}
	}
	for _, p := range points {
		// The mount point itself isn't looked at, since a network mount whose
		// server is gone would block. mountOf has answered for it above.
		for at := filepath.Clean(p); at != "/"; {
			at = filepath.Dir(at)
			if isDir(at, self) {
				return &MountedError{Path: p}
			}
		}
	}
	return nil
}

// isDir reports whether path is the directory self describes. One that can't be
// looked at isn't: self was, a moment ago.
func isDir(path string, self os.FileInfo) bool {
	info, err := os.Stat(path)
	return err == nil && os.SameFile(info, self)
}
