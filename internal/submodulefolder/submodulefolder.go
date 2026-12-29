// Package submodulefolder finds what lies in the folder of a submodule that has no
// repository checked out. git's status says nothing of it. The checks of a whole
// instance and those of one worktree both ask here, so it imports neither.
package submodulefolder

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unicode"
)

// UnseenLead is what a message says before the paths UnseenInSubmodules gives.
const UnseenLead = "content git's status doesn't show, where a submodule has no repository"

// ShownName is a path as a message names it: as it is, or quoted when it holds a
// character that doesn't print. What prints a message drops such characters
// (scrub.ScrubEvidence), and the message would then name, for deletion too, a
// folder that isn't there.
func ShownName(name string) string {
	if strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) || r == unicode.ReplacementChar }) {
		return strconv.Quote(name)
	}
	return name
}

// UnseenInSubmodules is what the working tree at treeDir has where the index
// records a submodule and no repository is checked out: a folder that isn't
// empty, with a trailing slash, or a file or link in the folder's place. git's
// status says nothing of what is in such a folder, nor which files there are
// ignored, so any entry counts. Run with --ignore-submodules=all, as the checks of
// an instance run it, it says nothing of a file or link in its place either. submodules is
// each path the index records as one. A folder with a .git entry is left to the
// search for repositories, which judges what it leads to or keeps the instance
// when it leads nowhere.
func UnseenInSubmodules(treeDir string, submodules []string) ([]string, error) {
	var out []string
	last := ""
	for _, p := range submodules {
		if p == last {
			continue // an unmerged path has an entry for each side
		}
		last = p
		dir := filepath.Join(treeDir, filepath.FromSlash(p))
		info, err := os.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			out = append(out, p)
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		repository := false
		for _, e := range entries {
			repository = repository || e.Name() == ".git"
		}
		if len(entries) > 0 && !repository {
			out = append(out, p+"/")
		}
	}
	return out, nil
}

// SubmodulePaths is the path of each submodule in git ls-files -s -z output,
// "<mode> <object> <stage>\t<path>" per record.
func SubmodulePaths(out string) []string {
	var paths []string
	for _, rec := range strings.Split(out, "\x00") {
		if entry, p, ok := strings.Cut(rec, "\t"); ok && strings.HasPrefix(entry, "160000 ") {
			paths = append(paths, p)
		}
	}
	return paths
}
