package removal

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// reviewWalk is the pull request's clone in a review instance. Its own .git
// is walked with the rest of the instance and its files after that. Among the
// files only an entry named .git makes a repository: a directory with a git
// directory's structure is walked like any other, unless a .git file names it.
type reviewWalk struct {
	clone string // under the instance, in the form the walk was given
	// found is whether the walk reached the clone, and dev the device it is on.
	found bool
	dev   uint64
}

// walkReview walks a review instance but for the files of the pull request's
// clone. walkCloneFiles goes on from it.
func walkReview(ctx context.Context, instance, clone string) *walker {
	u := Unit{InstancePath: instance}
	w := newWalker(ctx, u, Policy{})
	w.review = &reviewWalk{clone: filepath.Join(instance, clone)}
	w.walk(u, Policy{})
	w.scanNamed()
	w.matchSightings()
	w.sightings = nil
	for i := range w.f.admins {
		a := &w.f.admins[i]
		switch {
		case a.reached:
		case w.workTreeInClone(a):
			// Its work tree is among the files, but its own configuration is
			// here, so it is judged here, and matched once the files are read.
			if w.adminCommonInside(a) {
				w.f.repos = append(w.f.repos, foundRepo{GitDir: a.Path, Common: a.Common, Linked: true, gitInfo: a.info})
			}
		default:
			w.unreachedAdmin(a)
			// Nothing reached it, but it is settled here, so walkCloneFiles
			// doesn't return it. A .git file in the clone that names it is
			// refused.
			a.reached = true
		}
	}
	w.nameRepos()
	return w
}

// leave is what the walk does at the clone: it reads the clone's own .git and
// goes no further.
func (r *reviewWalk) leave(w *walker, rootDir string, dev uint64) error {
	r.found, r.dev = true, dev
	path := filepath.Join(r.clone, ".git")
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return filepath.SkipDir
	}
	var d fs.DirEntry
	if err == nil {
		d = fs.FileInfoToDirEntry(info)
	}
	if err := w.visitor(rootDir, dev)(path, d, err); err != nil && err != filepath.SkipDir {
		return err
	}
	return filepath.SkipDir
}

// walkCloneFiles walks the files of the pull request's clone and matches the
// repositories in them. known is how many worktree admin directories the walk
// had found before it, and unmatched are those of them that still have no work
// tree. They aren't the files' doing, so once the files were all read the
// caller passes each to unreachedAdmin and refuses for what that finds as for
// the rest of the instance.
func (w *walker) walkCloneFiles() (unmatched []*adminDir) {
	known := len(w.f.admins)
	if w.review.found {
		own := filepath.Join(w.review.clone, ".git")
		visit := w.visitor(w.review.clone, w.review.dev)
		w.walkDir(w.review.clone, func(path string, d fs.DirEntry, err error) error {
			if path == own {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			return visit(path, d, err)
		})
	}
	w.scanNamed()
	w.matchSightings()
	for i := range w.f.admins {
		a := &w.f.admins[i]
		switch {
		case a.reached:
		case i < known:
			unmatched = append(unmatched, a)
		default:
			w.unreachedAdmin(a)
		}
	}
	w.nameRepos()
	return unmatched
}

// inClone reports whether path, in either form of the instance, is in the pull
// request's clone.
func (w *walker) inClone(path string) bool {
	rel, ok := w.f.instanceRel(path)
	clone, ok2 := w.f.instanceRel(w.review.clone)
	return ok && ok2 && within(rel, clone)
}

// workTreeInClone reports whether a worktree admin directory names a work tree
// in the pull request's clone. One whose file can't be read doesn't.
func (w *walker) workTreeInClone(a *adminDir) bool {
	b, err := readCapped(filepath.Join(a.Path, "gitdir"), maxGitFileBytes)
	line, ok := oneLine(b)
	return err == nil && ok && line != "" && w.inClone(filepath.Dir(resolveFrom(a.Path, line)))
}

// scanNamed records and scans the git directories in the clone that the walk
// goes past and a .git file names, as the walk does with one anywhere else.
// The outermost goes first, so one under another's modules/ is recorded once.
func (w *walker) scanNamed() {
	var dirs []string
	for _, s := range w.sightings {
		if w.inClone(s.common) && isGitDir(s.common) {
			dirs = append(dirs, s.common)
		}
	}
	slices.SortStableFunc(dirs, func(a, b string) int { return len(a) - len(b) })
	for _, dir := range dirs {
		info, err := os.Lstat(dir)
		if err != nil {
			continue // matchSightings says that it isn't there
		}
		if !slices.ContainsFunc(w.f.repos, func(r foundRepo) bool { return r.gitInfo != nil && os.SameFile(r.gitInfo, info) }) {
			w.addGitDir(dir, "", info, true)
		}
	}
}
