package plugin

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
)

// EmbeddedTreeDifferences compares the plugin tree at root, on disk, with the
// tree this binary embeds, and lists every way the two differ. An empty list
// means root holds exactly the embedded tree.
//
// The embedded tree is the reference because nothing outside the running
// binary can change it. A copy on disk, a manifest or a hash written next to
// it can be rewritten by whoever can write the copy, and a dispatched worker
// can write its own instance, where apply extracts niwa's tree.
//
// No link is followed and none is accepted: root itself and every directory
// the embed holds must be real directories, every embedded file a regular
// file with the same bytes, no execute bit and no second hard link. Anything on disk the embed lacks, of any kind, is
// a difference, since a plugin loader would read an added skill or hook as
// readily as an edited one. An entry that can't be read is a difference too:
// a tree nothing can vouch for doesn't pass.
//
// Each entry is a path relative to root, with forward slashes, followed by
// what is wrong with it. The list is sorted by path.
func EmbeddedTreeDifferences(root string) []string {
	var diffs []string
	add := func(rel, what string) { diffs = append(diffs, rel+" "+what) }

	info, err := os.Lstat(root)
	switch {
	case err != nil:
		return []string{". can't be read: " + err.Error()}
	case info.Mode()&fs.ModeSymlink != 0:
		return []string{". is a link"}
	case !info.IsDir():
		return []string{". is not a directory"}
	}

	want := make(map[string]bool)
	walkErr := fs.WalkDir(pluginFS, pluginSourceRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := relToSourceRoot(p)
		if rel == "." {
			return nil
		}
		want[rel] = true
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			if os.IsNotExist(err) {
				add(rel, "is missing")
			} else {
				add(rel, "can't be read")
			}
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			add(rel, "is a link")
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if !info.IsDir() {
				add(rel, "is not a directory")
				return fs.SkipDir
			}
			return nil
		}
		if !info.Mode().IsRegular() {
			add(rel, "is not a regular file")
			return nil
		}
		// The embedded tree holds no executable file and MaterializeTo
		// writes none (a umask only takes bits away), so an execute bit is
		// a change, one that could let a loader run the file as a hook.
		if info.Mode().Perm()&0o111 != 0 {
			add(rel, "is executable")
		}
		// MaterializeTo writes every file new, so it has one name. A second
		// hard link is another path to the same bytes, one a process outside
		// the tree could rewrite after this comparison passed.
		if st, ok := info.Sys().(*syscall.Stat_t); ok && uint64(st.Nlink) > 1 {
			add(rel, "has another hard link")
		}
		embedded, err := pluginFS.ReadFile(p)
		if err != nil {
			return err
		}
		onDisk, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			add(rel, "can't be read")
			return nil
		}
		if !bytes.Equal(embedded, onDisk) {
			add(rel, "was changed")
		}
		return nil
	})
	if walkErr != nil {
		// The embedded tree is part of the binary; failing to walk it is a
		// build-time fault, and a tree that can't be compared doesn't pass.
		return []string{". can't be compared with the embedded tree: " + walkErr.Error()}
	}

	// Then what's on disk that the embed lacks. A directory whose entries
	// can't be listed could hide one, so it is a difference too; WalkDir
	// reports that as a second call for the directory, with the error.
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		rel := "."
		if p != root {
			r, relErr := filepath.Rel(root, p)
			if relErr != nil {
				return nil
			}
			rel = filepath.ToSlash(r)
		}
		if err != nil {
			add(rel, "can't be listed")
			return nil
		}
		if rel != "." && !want[rel] {
			add(rel, "is not part of niwa's own plugin")
			if d.IsDir() {
				return fs.SkipDir
			}
		}
		return nil
	})

	sort.Strings(diffs)
	return diffs
}

// relToSourceRoot turns a path inside pluginFS into one relative to the
// plugin tree's root, with forward slashes. fs.WalkDir from pluginSourceRoot
// only yields that root and paths below it.
func relToSourceRoot(p string) string {
	if p == pluginSourceRoot {
		return "."
	}
	return strings.TrimPrefix(p, pluginSourceRoot+"/")
}
