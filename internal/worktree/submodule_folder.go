package worktree

import (
	"context"
	"errors"
	"fmt"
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
// status, asked to leave submodules out as every check here asks it, says nothing
// of either, nor which files there are ignored: any entry counts. submodules is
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

// maxUnseenNamed is how many of them unseenSubmoduleFiles names.
const maxUnseenNamed = 5

// unseenSubmoduleFiles says what UnseenInSubmodules finds in the worktree at
// path, or "" when that is nothing. A worktree with no submodule costs the one
// read of its index.
func unseenSubmoduleFiles(ctx context.Context, path string, gitInvoker GitInvoker) (string, error) {
	idx, err := gitInvoker.CommandContext(ctx, "-C", path, "ls-files", "-s", "-z").Output()
	if err != nil {
		return "", fmt.Errorf("reading the index of %s: %w", path, err)
	}
	unseen, err := UnseenInSubmodules(path, SubmodulePaths(string(idx)))
	if err != nil {
		return "", fmt.Errorf("reading the submodule folders of %s: %w", path, err)
	}
	if len(unseen) == 0 {
		return "", nil
	}
	more := ""
	if n := len(unseen) - maxUnseenNamed; n > 0 {
		unseen, more = unseen[:maxUnseenNamed], fmt.Sprintf(" and %d more", n)
	}
	for i, p := range unseen {
		unseen[i] = ShownName(p)
	}
	return UnseenLead + ": " + strings.Join(unseen, ", ") + more, nil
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
