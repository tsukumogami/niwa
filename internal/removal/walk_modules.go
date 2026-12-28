package removal

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/tsukumogami/niwa/internal/submodulefolder"
)

// maxStoreConfigBytes caps the config files read to tell git's from another
// program's.
const maxStoreConfigBytes = 1 << 20

// scanModules records every submodule store under the modules/ of gitDir, a git
// directory or a worktree admin directory, whether or not a submodule is checked
// out from it. A store can lie at any depth, since a submodule's name may hold a
// slash, and directly in another submodule's store. What is left of a store
// (leftOfModule says what counts, and leftBelowLogs below a store's logs and
// objects), and what can't be read, keeps the unit.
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
			// have to be there.
			whole, err = isFile(path, "config")
		}
		left := false
		switch {
		case err != nil || whole:
		case !below:
			left, err = leftOfModule(path, inStore)
		case partOfStore(stores, path) != "refs":
			// Below a store's refs git's own listing of them reports what is
			// left of another, and that keeps the unit. Below its logs and
			// objects nothing else would.
			left, err = leftBelowLogs(path)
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
			return past() // scanWorktrees goes through a usable repository's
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

// leftBelowLogs reports whether dir, a folder below the logs or objects of a store,
// is what is left of another store. A branch may be named after any part of a
// store, and then git keeps a log under that name, so a part counts by what it
// holds: a HEAD, a config, or a file where git keeps objects, that isn't a log. An
// empty file may be a log. A part that is a link, or can't be read, is an error.
func leftBelowLogs(dir string) (bool, error) {
	for _, name := range []string{"HEAD", "config"} {
		if other, err := notALog(filepath.Join(dir, name)); err != nil || other {
			return other, err
		}
	}
	objects := filepath.Join(dir, "objects")
	folders, err := entriesOf(objects)
	if err != nil {
		return false, err
	}
	for _, folder := range folders {
		if name := folder.Name(); name != "pack" && !looseFolder.MatchString(name) {
			continue
		}
		files, err := entriesOf(filepath.Join(objects, folder.Name()))
		if err != nil {
			return false, err
		}
		for _, file := range files {
			if other, err := notALog(filepath.Join(objects, folder.Name(), file.Name())); err != nil || other {
				return other, err
			}
		}
	}
	return false, nil
}

// looseFolder matches the folders git keeps loose objects in.
var looseFolder = regexp.MustCompile(`^[0-9a-f]{2}$`)

// looseFile matches the name of a loose object in its folder: the rest of an id of
// 40 digits or of 64.
var looseFile = regexp.MustCompile(`^(?:[0-9a-f]{38}|[0-9a-f]{62})$`)

// logStart matches the start of a line in git's logs: the commit ids before and
// after a change, of 40 digits or of 64.
var logStart = regexp.MustCompile(`^(?:[0-9a-f]{40} [0-9a-f]{40}|[0-9a-f]{64} [0-9a-f]{64}) `)

// startsLikeLog reports whether b starts as one of git's logs does.
func startsLikeLog(b []byte) bool {
	return logStart.Match(b)
}

// entriesOf lists the folder dir, or nothing when it is a file or gone. A link is an
// error.
func entriesOf(dir string) ([]fs.DirEntry, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, unlessGone(err)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return nil, findingf("%s is a symlink", filepath.Base(dir))
	}
	if !info.IsDir() {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	return entries, unlessGone(err)
}

// notALog reports whether there is a file at path that holds something and doesn't
// start as one of git's logs does. A link is an error, as is anything else that is
// neither a file nor a folder.
func notALog(path string) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil || info.IsDir() {
		return false, unlessGone(err)
	}
	fd, err := retryEINTR(func() (int, error) { return unix.Open(path, readOpenFlags, 0) })
	if err != nil {
		return false, unlessGone(openError(filepath.Base(path), err))
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	if info, err = f.Stat(); err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, findingf("%s is not a regular file", filepath.Base(path))
	}
	// Two commit ids of 64 digits, each with the space after it.
	b, err := io.ReadAll(io.LimitReader(f, 2*(64+1)))
	return err == nil && len(b) > 0 && !startsLikeLog(b), err
}

// holdsObjects reports whether dir is a folder of git objects: git makes a pack/
// and an info/ in each, and puts loose objects in folders beside them. A submodule
// may be named objects, or objects/pack, so one that is a git directory itself
// doesn't count. Nor does a pack/ or info/ with nothing but folders in it, which only
// leads to one named objects/pack/b: the walk judges those folders by themselves.
// One named objects/ab holds no file named as a loose object is.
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
		if whole, err := gitDirAt(sub); err != nil {
			return false, err
		} else if whole {
			continue
		}
		entries, err := entriesOf(sub)
		if err != nil {
			return false, err
		}
		if len(entries) == 0 || slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return !e.IsDir() }) {
			return true, nil
		}
	}
	folders, err := entriesOf(dir)
	if err != nil {
		return false, err
	}
	for _, folder := range folders {
		if !folder.IsDir() || !looseFolder.MatchString(folder.Name()) {
			continue
		}
		files, err := entriesOf(filepath.Join(dir, folder.Name()))
		if err != nil {
			return false, err
		}
		for _, file := range files {
			if file.Type().IsRegular() && looseFile.MatchString(file.Name()) {
				return true, nil
			}
		}
	}
	return false, nil
}

// shownName is submodulefolder.ShownName.
func shownName(name string) string { return submodulefolder.ShownName(name) }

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
