package removal

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// Tracked files whose case differs only on disk.
//
// The status reads pass core.ignorecase=false so that a directory named .Git
// or .GIT is not mistaken for a git directory. On a case-insensitive disk that
// has a cost: a tracked file whose name on disk differs from its index entry
// only in case (README.md on disk, Readme.md in the index, as a checkout
// across a case-only rename can leave) is also reported as untracked, though
// it is the tracked file itself. Its content is still judged, because git
// finds the tracked entry through the same case-insensitive lookup and
// compares it as usual.
//
// The reads that carry the override (the rule's status, the re-read, the
// linked-worktree status, and the workspace scan destroy and reset share) each
// drop such an untracked path through DropCaseTwins. A path is dropped only
// when it names the same file on disk as a tracked entry: same name once folded, and os.SameFile on the two lstats. On a case-sensitive disk the two
// names are two files, so nothing is dropped. A directory is dropped only when
// every entry under it is such a file; anything else under it (a file with no
// tracked twin, a .Git directory, an entry that can't be read) keeps it.

// maxCaseFoldEntries bounds the walk of one case-differing directory; a
// directory with more entries is kept.
const maxCaseFoldEntries = 4096

// DropCaseTwins returns untracked without the paths that are a tracked file
// under a name whose case differs only on disk. untracked holds the paths
// git status printed, relative to workTree and slash-separated, a directory
// with a trailing slash; tracked holds every path in the index, as
// git ls-files -z prints them. Only untracked paths are ever passed in, so a
// modified, deleted or renamed entry is never dropped. With no tracked paths
// nothing is dropped, which is also what a caller whose index read failed
// should pass.
func DropCaseTwins(workTree string, tracked, untracked []string) []string {
	if len(tracked) == 0 || len(untracked) == 0 {
		return untracked
	}
	c := newCaseFoldIndex(tracked)
	out := make([]string, 0, len(untracked))
	for _, u := range untracked {
		p := strings.TrimSuffix(u, "/")
		if c.sameAsTracked(workTree, p, p != u) {
			continue
		}
		out = append(out, u)
	}
	return out
}

// dropCaseTwinEntries is DropCaseTwins over status entries: only untracked
// entries are candidates, and an index that wasn't read drops nothing.
func dropCaseTwinEntries(workTree string, entries []statusEntry, index []indexEntry, indexErr error) []statusEntry {
	if indexErr != nil || len(index) == 0 {
		return entries
	}
	var untracked []string
	for _, en := range entries {
		if en.Kind == "untracked" {
			untracked = append(untracked, en.Path)
		}
	}
	if len(untracked) == 0 {
		return entries
	}
	tracked := make([]string, len(index))
	for i, ie := range index {
		tracked[i] = ie.Path
	}
	keep := map[string]bool{}
	for _, u := range DropCaseTwins(workTree, tracked, untracked) {
		keep[u] = true
	}
	out := make([]statusEntry, 0, len(entries))
	for _, en := range entries {
		if en.Kind == "untracked" && !keep[en.Path] {
			continue
		}
		out = append(out, en)
	}
	return out
}

// settleEntries is what git's status printed, less the tracked files whose case
// differs only on disk, with an untracked entry for what the status leaves out
// where a submodule has no repository (workspace.UnseenInSubmodules). Every status
// this package reads goes through it, so that two reads of the same tree compare.
func settleEntries(workTree string, entries []statusEntry, index []indexEntry) ([]statusEntry, error) {
	entries = dropCaseTwinEntries(workTree, entries, index, nil)
	var submodules []string
	for _, ie := range index {
		if ie.Submodule {
			submodules = append(submodules, ie.Path)
		}
	}
	unseen, err := workspace.UnseenInSubmodules(workTree, submodules)
	if err != nil {
		return entries, fmt.Errorf("looking into the submodules' folders: %s", errText(err))
	}
	for _, p := range unseen {
		entries = append(entries, statusEntry{Kind: "untracked", Path: p, Unseen: true})
	}
	return entries, nil
}

// checkoutsAt is the path of each submodule in index whose folder in workTree has a
// .git entry. settleEntries leaves such a folder to the walk, and a snapshot walks
// nothing, so snapshots compare this list: one that is new in it was never judged.
func checkoutsAt(workTree string, index []indexEntry) ([]string, error) {
	var out []string
	for _, ie := range index {
		if !ie.Submodule || slices.Contains(out, ie.Path) {
			continue
		}
		dir := filepath.Join(workTree, filepath.FromSlash(ie.Path))
		if info, err := os.Lstat(dir); err == nil && !info.IsDir() {
			continue // a file or link in the folder's place, which settleEntries lists
		}
		_, err := os.Lstat(filepath.Join(dir, ".git"))
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ENOTDIR) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("looking into the submodule's folder %s: %s", shownName(ie.Path), errText(err))
		}
		out = append(out, ie.Path)
	}
	return out, nil
}

// checkoutDiffs names the .git entry of each submodule of the repository rel that
// is in after and not in before.
func checkoutDiffs(rel string, before, after []string) []string {
	var out []string
	for _, p := range after {
		if slices.Contains(before, p) {
			continue
		}
		if rel != "." && rel != "" {
			p = rel + "/" + p
		}
		out = append(out, shownName(p+"/.git")+" (new)")
	}
	return out
}

// caseFoldIndex maps each tracked path, folded, to its index spellings, and
// each folded directory prefix of a tracked path to true.
type caseFoldIndex struct {
	files map[string][]string
	dirs  map[string]bool
}

func newCaseFoldIndex(tracked []string) caseFoldIndex {
	c := caseFoldIndex{files: map[string][]string{}, dirs: map[string]bool{}}
	for _, tp := range tracked {
		f := strings.ToLower(tp)
		c.files[f] = append(c.files[f], tp)
		for i := strings.LastIndexByte(f, '/'); i > 0; i = strings.LastIndexByte(f[:i], '/') {
			c.dirs[f[:i]] = true
		}
	}
	return c
}

// sameAsTracked reports whether p (relative to workTree, slash-separated, no
// trailing slash) is a tracked file, or a directory holding only tracked
// files, whose name on disk differs from the index only in case.
func (c caseFoldIndex) sameAsTracked(workTree, p string, isDir bool) bool {
	if len(c.files) == 0 {
		return false
	}
	if !isDir {
		return c.sameFile(workTree, p)
	}
	if !c.dirs[strings.ToLower(p)] {
		return false
	}
	root := filepath.Join(workTree, filepath.FromSlash(p))
	n := 0
	ok := true
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			ok = false
			return fs.SkipAll
		}
		if n++; n > maxCaseFoldEntries {
			ok = false
			return fs.SkipAll
		}
		if path == root || d.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(workTree, path)
		if rerr != nil || !c.sameFile(workTree, filepath.ToSlash(rel)) {
			ok = false
			return fs.SkipAll
		}
		return nil
	})
	return err == nil && ok && n > 1
}

// sameFile reports whether the file at p is the file at a tracked entry
// whose name folds to the same, under a name that differs. A p that is
// itself tracked is never a twin.
func (c caseFoldIndex) sameFile(workTree, p string) bool {
	names := c.files[strings.ToLower(p)]
	for _, tp := range names {
		if tp == p {
			return false
		}
	}
	a, err := os.Lstat(filepath.Join(workTree, filepath.FromSlash(p)))
	if err != nil {
		return false
	}
	for _, tp := range names {
		b, err := os.Lstat(filepath.Join(workTree, filepath.FromSlash(tp)))
		if err == nil && os.SameFile(a, b) {
			return true
		}
	}
	return false
}
