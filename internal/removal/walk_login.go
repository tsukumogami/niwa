package removal

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// The login check's walk has one rule: a folder that looks like a git store is
// either read or refused. A removal's walk goes by isGitDir and scanGitDir.

// walkLogins walks an instance for the login check.
func walkLogins(ctx context.Context, instance string) found {
	u := Unit{InstancePath: instance}
	w := newWalker(ctx, u, Policy{})
	w.everyStore = true
	w.walk(u, Policy{})
	w.scanNamed()
	w.resolve()
	return *w.f
}

// lookAtInstance looks at the instance's own folder, d, as at any other.
func (w *walker) lookAtInstance(d fs.DirEntry) {
	info, err := d.Info()
	if err != nil {
		w.unread(w.instance, err)
		return
	}
	w.lookForStore(w.instance, info)
}

// lookForStore records dir, a folder outside any git directory, when it looks
// like a store and has settings to read, and refuses what is left of one. The
// walk goes on into it either way, since a work tree can look like one too.
func (w *walker) lookForStore(dir string, info fs.FileInfo) {
	if w.recorded(info) {
		return
	}
	looks, err := w.looksLikeStore(dir)
	left := false
	switch {
	case err != nil:
	case looks:
		looks, err = w.hasSettings(dir)
	default:
		left, err = w.leftOfStore(dir, 2)
	}
	switch {
	case err != nil:
		w.unread(dir, err)
	case looks && dir == w.instance:
		// The walk goes through the rest of the instance itself.
		w.add(foundRepo{GitDir: dir, Common: dir, Structural: true, gitInfo: info})
		w.scanWorktrees(dir)
	case looks:
		w.addGitDir(dir, "", info, true)
	case left:
		w.incomplete(dir)
	}
}

// incomplete keeps the unit for dir, which is what is left of a store.
func (w *walker) incomplete(dir string) {
	label := w.f.label(dir)
	w.f.keep(label, "unreadable git file: "+label+" is an incomplete git directory")
}

// recorded reports whether the walk already has the git directory or worktree
// admin directory info describes.
func (w *walker) recorded(info fs.FileInfo) bool {
	return slices.ContainsFunc(w.f.repos, func(r foundRepo) bool { return r.gitInfo != nil && os.SameFile(r.gitInfo, info) }) ||
		slices.ContainsFunc(w.f.admins, func(a adminDir) bool { return os.SameFile(a.info, info) })
}

// scanStores records every store in the git directory or worktree admin
// directory dir, at any depth, and the worktrees of each. Below a store's own
// refs, logs and objects, where a branch can have any name, only a whole store
// counts. Something named .git in a .git folder is a store, such as that of a
// repository kept in hooks, or it is refused.
func (w *walker) scanStores(dir string) {
	w.scanWorktrees(dir)
	_ = filepath.WalkDir(dir, w.storeVisitor(dir))
}

// storeVisitor judges one entry of scanStores' walk of dir.
func (w *walker) storeVisitor(dir string) fs.WalkDirFunc {
	stores := map[string]bool{dir: true}
	return func(path string, d fs.DirEntry, err error) error {
		if ctxErr := w.ctx.Err(); ctxErr != nil {
			return ctxErr // whoever asked for the walk asks ctx too
		}
		past := func() error {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		below := belowOwn(stores, path)
		if err != nil {
			// git tidies up below its own folders, so one that is gone there is
			// passed over. A store that was found isn't.
			if !below || !errors.Is(err, fs.ErrNotExist) {
				w.unread(path, err)
			}
			return past()
		}
		if path == dir {
			return nil
		}
		parent := filepath.Dir(path)
		dotGit := gitEntryOf(d.Name()) == gitEntryExact && w.inDotGit(parent)
		if dotGit {
			store := false
			if d.IsDir() {
				if store, err = w.looksLikeStore(path); store {
					store, err = w.hasSettings(path)
				}
			}
			if err != nil {
				w.unread(path, err)
				return past()
			}
			if !store {
				label := w.f.label(path)
				w.f.keep(label, "unreadable git file: "+label+" is inside a git directory")
				return past()
			}
		}
		if stores[parent] && d.Name() == "modules" && !w.realDir(path) {
			return past()
		}
		part := partOfStore(stores, path)
		rel, err := filepath.Rel(dir, parent)
		if err != nil {
			w.unread(path, err)
			return past()
		}
		inModules := strings.Contains("/"+filepath.ToSlash(rel)+"/", "/modules/")
		link := d.Type()&fs.ModeSymlink != 0
		if !d.IsDir() && !link {
			return nil
		}
		look := w.looksLikeStore
		if below && !dotGit { // no branch is named .git
			look = w.isWholeStore
		}
		looks, err := look(path)
		left := false
		if err == nil && !looks && !below {
			// Under the modules/ of the innermost store every config is a
			// store's. Elsewhere in it other programs keep a config of their own.
			parts := 1
			if part == "modules" {
				parts = 0
			}
			left, err = w.leftOfStore(path, parts)
		}
		switch {
		case err != nil:
			w.unread(path, err)
			return past()
		case link && (looks || left || part == "modules"):
			label := w.f.label(path)
			w.f.keep(label, "unreadable git file: "+label+" is a symlink")
		case left:
			w.incomplete(path)
		case looks:
			info, err := d.Info()
			if err != nil {
				w.unread(path, err)
				return past()
			}
			stores[path] = true
			w.add(foundRepo{GitDir: path, Common: path, Structural: true, InModules: inModules, gitInfo: info})
			w.scanWorktrees(path)
			return nil
		}
		if stores[parent] && d.Name() == "worktrees" {
			return past() // scanWorktrees goes through it
		}
		return nil
	}
}

// partOfStore is the entry of the innermost of stores that path is or lies in.
// In its modules/ only stores and the folders that lead to them belong. Anywhere
// else git has its own files, such as its hooks.
func partOfStore(stores map[string]bool, path string) string {
	for {
		parent := filepath.Dir(path)
		if stores[parent] || parent == path {
			return filepath.Base(path)
		}
		path = parent
	}
}

// belowOwn reports whether path is below the refs, logs or objects of the
// innermost of stores, where git keeps its own files, and isn't a store itself.
func belowOwn(stores map[string]bool, path string) bool {
	if stores[path] || stores[filepath.Dir(path)] {
		return false
	}
	switch partOfStore(stores, path) {
	case "refs", "logs", "objects":
		return true
	}
	return false
}

// inDotGit reports whether dir is a .git folder of the instance or lies in one.
// The instance's walk doesn't go in there; in any other store it judges a .git
// itself.
func (w *walker) inDotGit(dir string) bool {
	return strings.Contains("/"+w.f.label(dir)+"/", "/.git/")
}

// unread records a path the walk couldn't read.
func (w *walker) unread(path string, err error) {
	label := w.f.label(path)
	w.f.errs = append(w.f.errs, Check{Paths: []string{label}, Class: KeepCouldNotCheck, Evidence: fmt.Sprintf("unreadable: %s: %s", label, errText(err))})
}

// looksLikeStore reports whether dir has the parts git asks of a git directory,
// each in any form, a link included: HEAD, and either objects and refs or a
// commondir file that says where they are. git may still not use it, and then
// whoever reads it is told so.
func (w *walker) looksLikeStore(dir string) (bool, error) {
	if head, err := w.isThere(dir, "HEAD"); err != nil || !head {
		return false, err
	}
	if common, err := w.isThere(dir, "commondir"); err != nil || common {
		return common, err
	}
	if objects, err := w.isThere(dir, "objects"); err != nil || !objects {
		return false, err
	}
	return w.isThere(dir, "refs")
}

// hasSettings reports whether dir, which looks like a store, has a config, or a
// commondir file that says where one is. A test fixture may have neither.
func (w *walker) hasSettings(dir string) (bool, error) {
	if config, err := w.isThere(dir, "config"); err != nil || config {
		return config, err
	}
	return w.isThere(dir, "commondir")
}

// isWholeStore reports whether dir has every part of a store: HEAD, a config, and
// objects and refs as folders or links to folders. Branches can be named after
// some of them, and one named commondir says nothing about a store.
func (w *walker) isWholeStore(dir string) (bool, error) {
	for _, name := range []string{"HEAD", "config"} {
		if there, err := w.isThere(dir, name); err != nil || !there {
			return false, err
		}
	}
	for _, name := range []string{"objects", "refs"} {
		if info, err := os.Stat(filepath.Join(dir, name)); err != nil || !info.IsDir() {
			return false, unlessGone(err)
		}
	}
	return true, nil
}

// leftOfStore reports whether dir, which doesn't look like a store, has a
// config that may be one's: a file or link of that name beside at least parts of
// HEAD, objects and refs.
func (w *walker) leftOfStore(dir string, parts int) (bool, error) {
	if config, err := w.isThere(dir, "config"); err != nil || !config {
		return false, err
	}
	if info, err := os.Lstat(filepath.Join(dir, "config")); err != nil || info.IsDir() {
		return false, unlessGone(err)
	}
	for _, name := range []string{"HEAD", "objects", "refs"} {
		there, err := w.isThere(dir, name)
		if err != nil {
			return false, err
		}
		if there {
			parts--
		}
	}
	return parts <= 0, nil
}

// isThere reports whether dir has an entry of that name, in any form. In the
// instance's own folder an empty file doesn't count: a session's sandbox can
// leave empty files there.
func (w *walker) isThere(dir, name string) (bool, error) {
	info, err := os.Lstat(filepath.Join(dir, name))
	if err != nil {
		return false, unlessGone(err)
	}
	return dir != w.instance || !info.Mode().IsRegular() || info.Size() > 0, nil
}

// unlessGone is err, or nil when err only says that nothing is there.
func unlessGone(err error) error {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil
	}
	return err
}
