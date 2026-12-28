package removal

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// maxStoreConfigBytes caps the config files read to tell git's from another
// program's.
const maxStoreConfigBytes = 1 << 20

// scanModules records every submodule store under the modules/ of gitDir, a git
// directory or a worktree admin directory, whether or not a submodule is checked
// out from it. A store can lie at any depth, since a submodule's name may hold a
// slash, and directly in another submodule's store. What is left of a store
// (leftOfModule says what counts), and what can't be read, keeps the unit.
func (w *walker) scanModules(gitDir string) {
	modules := filepath.Join(gitDir, "modules")
	if w.realDir(modules) {
		_ = filepath.WalkDir(modules, w.modulesVisitor(gitDir))
	}
}

// modulesVisitor judges one entry of scanModules' walk.
func (w *walker) modulesVisitor(gitDir string) fs.WalkDirFunc {
	stores := map[string]bool{gitDir: true}
	return func(path string, d fs.DirEntry, err error) error {
		if ctxErr := w.ctx.Err(); ctxErr != nil {
			return ctxErr // every caller of the walk asks ctx too
		}
		past := func() error {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		below := belowOwn(stores, path)
		if err != nil {
			// git tidies up below a store's own folders at any time.
			if !below || !errors.Is(err, fs.ErrNotExist) {
				w.unread(path, err)
			}
			return past()
		}
		inStore := partOfStore(stores, path) != "modules"
		if d.Type()&fs.ModeSymlink != 0 {
			// Never followed. A store has links of its own, as in its hooks.
			if !inStore {
				label := w.f.label(path)
				w.f.keep(label, "unreadable git file: "+shownName(label)+" is a symlink")
			}
			return nil
		}
		parent := filepath.Dir(path)
		if stores[parent] && d.Name() == "modules" && !w.realDir(path) {
			return past()
		}
		if !d.IsDir() {
			return nil
		}
		whole, err := gitDirAt(path)
		if err == nil && whole && below {
			// A branch may be named after any part of a store, so all of them
			// have to be there. What is left of a store can't be told from
			// git's own files here, so leftOfModule isn't asked.
			whole, err = isFile(path, "config")
		}
		left := false
		if err == nil && !whole && !below {
			left, err = leftOfModule(path, inStore)
		}
		if err != nil {
			w.unread(path, err)
			return past()
		}
		switch {
		case whole:
			info, err := d.Info()
			if err != nil {
				w.unread(path, err)
				return past()
			}
			stores[path] = true
			w.add(foundRepo{GitDir: path, Common: path, Structural: true, InModules: true, submodule: true, gitInfo: info})
			w.scanWorktrees(path)
		case left:
			stores[path] = true
			label := w.f.label(path)
			w.f.keep(label, "unreadable git file: "+shownName(label)+" is an incomplete git directory; delete that folder if nothing in it is needed")
		case stores[parent] && d.Name() == "worktrees":
			return past() // scanWorktrees goes through it
		}
		return nil
	}
}

// gitDirAt reports whether dir is a git directory by its structure, as isGitDir
// does, and an error when that can't be told.
func gitDirAt(dir string) (bool, error) {
	if head, err := isFile(dir, "HEAD"); err != nil || !head {
		return false, err
	}
	for _, sub := range []string{"objects", "refs"} {
		info, err := os.Lstat(filepath.Join(dir, sub))
		if err != nil || !info.IsDir() {
			return false, unlessGone(err)
		}
	}
	return true, nil
}

// isFile reports whether dir has a regular file of that name.
func isFile(dir, name string) (bool, error) {
	info, err := os.Lstat(filepath.Join(dir, name))
	if err != nil {
		return false, unlessGone(err)
	}
	return info.Mode().IsRegular(), nil
}

// leftOfModule reports whether dir, which isn't a git directory, is what is left
// of a submodule's store. A folder of git objects there says so anywhere, since
// commits may be recovered from it. Among the folders of a modules/ a HEAD or
// config does too. Inside a store other programs keep a config of their own, so
// there it has to lie beside another part of a store, or be one git wrote.
func leftOfModule(dir string, inStore bool) (bool, error) {
	there := map[string]bool{}
	for _, name := range []string{"HEAD", "config", "objects", "refs"} {
		info, err := os.Lstat(filepath.Join(dir, name))
		if err := unlessGone(err); err != nil {
			return false, err
		}
		folder := name == "objects" || name == "refs"
		there[name] = err == nil && info.IsDir() == folder
	}
	if there["objects"] {
		if objects, err := holdsObjects(filepath.Join(dir, "objects")); err != nil || objects {
			return objects, err
		}
	}
	switch {
	case !inStore:
		return there["HEAD"] || there["config"], nil
	case !there["config"]:
		return false, nil
	case there["HEAD"] || there["objects"] || there["refs"]:
		return true, nil
	}
	b, err := readCapped(filepath.Join(dir, "config"), maxStoreConfigBytes)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		// One too large to read, say, can't be told from git's: it keeps. A
		// link or anything else that is no file isn't one git wrote.
		file, statErr := isFile(dir, "config")
		return file, statErr
	}
	return bytes.Contains(bytes.ToLower(b), []byte("repositoryformatversion")), nil
}

// holdsObjects reports whether dir is a folder of git objects: git makes a pack/
// and an info/ in each. A submodule may be named objects, or objects/pack, so one
// that is a git directory itself doesn't count.
func holdsObjects(dir string) (bool, error) {
	if whole, err := gitDirAt(dir); err != nil || whole {
		return false, err
	}
	for _, name := range []string{"pack", "info"} {
		sub := filepath.Join(dir, name)
		info, err := os.Lstat(sub)
		if err := unlessGone(err); err != nil {
			return false, err
		}
		if err != nil || !info.IsDir() {
			continue
		}
		if whole, err := gitDirAt(sub); err != nil || !whole {
			return err == nil, err
		}
	}
	return false, nil
}

// shownName is a path as a message names it: as it is, or quoted when it holds a
// character that doesn't print. What prints a message drops such characters
// (scrub.ScrubEvidence), and the message would then name, for deletion too, a
// folder that isn't there.
func shownName(name string) string {
	if strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) || r == unicode.ReplacementChar }) {
		return strconv.Quote(name)
	}
	return name
}

// showNames is text with the name of every repository found, and each of paths,
// as shownName gives it. It works on the finished text because the names get into
// it in many places, for a clone as for a submodule.
func (f *found) showNames(text string, paths ...string) string {
	names := slices.Clone(paths)
	for _, r := range f.repos {
		names = append(names, r.Rel)
	}
	names = slices.DeleteFunc(names, func(n string) bool { return shownName(n) == n })
	// A path goes before the folder it is in.
	slices.SortFunc(names, func(a, b string) int { return len(b) - len(a) })
	for _, n := range names {
		text = strings.ReplaceAll(text, n, shownName(n))
	}
	return text
}
