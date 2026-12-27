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

// lookForStore records dir, a folder outside any git directory, when it looks
// like a store, and refuses what is left of one. The walk goes on into it either
// way, since a work tree can look like one too.
func (w *walker) lookForStore(dir string, info fs.FileInfo) {
	if w.recorded(info) {
		return
	}
	looks, err := looksLikeStore(dir)
	left := false
	if err == nil && !looks {
		left, err = leftOfStore(dir, 2)
	}
	switch {
	case err != nil:
		w.unread(dir, err)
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
// directory dir, at any depth, and the worktrees of each. It doesn't go into a
// store's own refs, logs and objects, where a branch can have any name, unless
// that folder is a store itself.
func (w *walker) scanStores(dir string) {
	stores := map[string]bool{dir: true}
	w.scanWorktrees(dir)
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if ctxErr := w.ctx.Err(); ctxErr != nil {
			return ctxErr // whoever asked for the walk asks ctx too
		}
		past := func() error {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if err != nil {
			w.unread(path, err)
			return past()
		}
		if path == dir {
			return nil
		}
		parent := filepath.Dir(path)
		own := false // one of the folders a store has for itself
		if stores[parent] {
			switch d.Name() {
			case "refs", "logs", "objects", "worktrees":
				own = true
			case "modules":
				if !w.realDir(path) {
					return past()
				}
			}
		}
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
		looks, err := looksLikeStore(path)
		left := false
		if err == nil && !looks {
			// Under a modules/ every config is a store's. Elsewhere in a git
			// directory other programs keep a config of their own.
			parts := 1
			if inModules {
				parts = 0
			}
			left, err = leftOfStore(path, parts)
		}
		switch {
		case err != nil:
			w.unread(path, err)
			return past()
		case link && (looks || left || placeOfStore(stores, path)):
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
		if own {
			return past()
		}
		return nil
	})
}

// placeOfStore reports whether path, somewhere in one of stores, is under the
// modules/ of the innermost, where only stores and the folders that lead to them
// belong. Anywhere else in a store git has its own files, such as its hooks.
func placeOfStore(stores map[string]bool, path string) bool {
	for {
		parent := filepath.Dir(path)
		if stores[parent] || parent == path {
			return filepath.Base(path) == "modules"
		}
		path = parent
	}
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
func looksLikeStore(dir string) (bool, error) {
	if head, err := isThere(dir, "HEAD"); err != nil || !head {
		return false, err
	}
	if common, err := isThere(dir, "commondir"); err != nil || common {
		return common, err
	}
	if objects, err := isThere(dir, "objects"); err != nil || !objects {
		return false, err
	}
	return isThere(dir, "refs")
}

// leftOfStore reports whether dir, which doesn't look like a store, has a
// config that may be one's: a file or link of that name beside at least parts of
// HEAD, objects and refs.
func leftOfStore(dir string, parts int) (bool, error) {
	info, err := os.Lstat(filepath.Join(dir, "config"))
	if err != nil {
		return false, unlessGone(err)
	}
	if info.IsDir() {
		return false, nil
	}
	for _, name := range []string{"HEAD", "objects", "refs"} {
		there, err := isThere(dir, name)
		if err != nil {
			return false, err
		}
		if there {
			parts--
		}
	}
	return parts <= 0, nil
}

// isThere reports whether dir has an entry of that name, in any form.
func isThere(dir, name string) (bool, error) {
	_, err := os.Lstat(filepath.Join(dir, name))
	return err == nil, unlessGone(err)
}

// unlessGone is err, or nil when err only says that nothing is there.
func unlessGone(err error) error {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil
	}
	return err
}
