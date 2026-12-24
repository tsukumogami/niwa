package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/config"
)

// makeRollback is what a niwa workspace make run made after it claimed its
// folder, and so what it takes away when it fails. It removes only what it
// recorded, never the folder's other contents, and it removes nothing in the
// folder once the folder is no longer the directory the run claimed.
type makeRollback struct {
	// root is the folder the run claimed and rootInfo its identity at the
	// claim. madeRoot says the run made it, so the rollback removes it too
	// when nothing else is left in it.
	root     string
	rootInfo fs.FileInfo
	madeRoot bool

	// trees are directories under root the run made, removed with
	// everything in them: .niwa and the instance directory.
	trees []string

	// files are files under root the run wrote, each removed on its own,
	// then each directory between it and root that is left empty.
	files []string

	// registry is set once the run wrote its registry entry.
	registry *registryUndo
}

// addFiles records files the run wrote. One that replaced a file something else
// put there after the claim counts as the run's.
func (r *makeRollback) addFiles(paths ...string) {
	r.files = append(r.files, paths...)
}

// makeTree makes the directory path, records it and returns true. When
// something is there already the run didn't make it, so it isn't recorded.
// Making it here, rather than looking and leaving it to a later step, leaves
// no moment in which something else could make it and have it recorded.
func (r *makeRollback) makeTree(path string) (bool, error) {
	if err := os.Mkdir(path, 0o755); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return false, nil
		}
		return false, err
	}
	r.trees = append(r.trees, path)
	return true, nil
}

// dropTree takes path out of the record, so the rollback leaves whatever is
// there.
func (r *makeRollback) dropTree(path string) {
	r.trees = slices.DeleteFunc(r.trees, func(t string) bool { return t == path })
}

// makeFile makes path as an empty file only the user can read, and records
// it. When something is there already it isn't recorded, as for makeTree.
func (r *makeRollback) makeFile(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil
		}
		return err
	}
	r.files = append(r.files, path)
	return f.Close()
}

// run takes away what the run recorded: the registry entry first, then the
// files, then the directory trees, then root when the run made it and nothing
// is left in it. A removal that fails is a warning on warn and the rollback
// goes on; the refusal the run returns doesn't change.
func (r *makeRollback) run(warn io.Writer) {
	if r.registry != nil {
		if err := r.registry.undo(); err != nil {
			fmt.Fprintf(warn, "warning: could not take the registry entry for %s back out: %v\n", r.registry.name, err)
		}
	}
	if !r.sameRoot() {
		fmt.Fprintf(warn, "warning: %s changed during the run, so nothing in it was removed\n", r.root)
		return
	}
	for _, f := range r.files {
		r.removeFile(f, warn)
	}
	for _, t := range r.trees {
		if !r.under(t) {
			continue
		}
		if err := os.RemoveAll(t); err != nil {
			fmt.Fprintf(warn, "warning: could not remove %s: %v\n", t, err)
		}
	}
	if r.madeRoot && r.sameRoot() {
		// Remove refuses a directory that isn't empty: whatever someone
		// else put in the folder keeps it. That refusal (ENOTEMPTY) matches
		// fs.ErrExist and isn't worth a warning.
		if err := os.Remove(r.root); err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fs.ErrExist) {
			fmt.Fprintf(warn, "warning: could not remove %s: %v\n", r.root, err)
		}
	}
}

// removeFile removes the file at path and then each directory between it and
// root that is left empty, deepest first. A recorded path that is a directory
// is a tree the run delivered whole, and goes with what is in it.
func (r *makeRollback) removeFile(path string, warn io.Writer) {
	if !r.under(path) {
		return
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return
	}
	remove := os.Remove
	if fi.IsDir() {
		remove = os.RemoveAll
	}
	if err := remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(warn, "warning: could not remove %s: %v\n", path, err)
		return
	}
	for dir := filepath.Dir(path); dir != r.root && r.under(dir); dir = filepath.Dir(dir) {
		if err := os.Remove(dir); err != nil {
			return
		}
	}
}

// sameRoot reports whether root is still the directory the run claimed: not
// a symlink, a directory, and the same file it was at the claim.
func (r *makeRollback) sameRoot() bool {
	fi, err := os.Lstat(r.root)
	if err != nil || fi.Mode()&fs.ModeSymlink != 0 || !fi.IsDir() {
		return false
	}
	return r.rootInfo != nil && os.SameFile(fi, r.rootInfo)
}

// under reports whether path is safe to remove: strictly inside root, which
// is still the directory the run claimed, with no symlink and nothing but a
// directory between root and path. path itself may be a symlink; removing
// one removes the link, not what it points at.
func (r *makeRollback) under(path string) bool {
	if !r.sameRoot() {
		return false
	}
	rel, err := filepath.Rel(r.root, filepath.Clean(path))
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	parts := strings.Split(rel, string(filepath.Separator))
	dir := r.root
	for _, p := range parts[:len(parts)-1] {
		dir = filepath.Join(dir, p)
		fi, err := os.Lstat(dir)
		if err != nil || fi.Mode()&fs.ModeSymlink != 0 || !fi.IsDir() {
			return false
		}
	}
	return true
}

// registryUndo is what the run's registry write changed: the registry file's
// bytes before it and after it, and the entry it wrote.
type registryUndo struct {
	path    string
	existed bool
	before  []byte
	written []byte
	name    string
	entry   config.RegistryEntry
}

// undo puts the registry back. When the file still holds exactly what the run
// wrote, it gets its earlier bytes back, or is removed when there was no file
// before. When something else wrote it since, only the run's entry comes out,
// and only while its root and source are still the ones the run wrote. The
// comparison and the write happen under the user config lock, so a write
// another niwa command makes meanwhile can't fall between them.
func (u *registryUndo) undo() error {
	release, err := config.LockGlobalConfig(u.path)
	if err != nil {
		return err
	}
	defer release()
	cur, err := os.ReadFile(u.path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err == nil && u.written != nil && bytes.Equal(cur, u.written) {
		if !u.existed {
			return os.Remove(u.path)
		}
		return replaceRegistryFile(u.path, u.before)
	}
	cfg, err := config.LoadGlobalConfigFrom(u.path)
	if err != nil {
		return err
	}
	e := cfg.LookupWorkspace(u.name)
	if e == nil || filepath.Clean(e.Root) != filepath.Clean(u.entry.Root) || e.Source != u.entry.Source {
		return nil
	}
	delete(cfg.Registry, u.name)
	return config.SaveGlobalConfigTo(u.path, cfg)
}

// replaceRegistryFile puts data at path the way the registry is written: a
// temporary file in the same directory at mode 0o600, renamed over path, so a
// reader sees the old bytes or the new ones and never a part of either.
func replaceRegistryFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.toml")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() {
		tmp.Close()
		os.Remove(tmpPath)
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}
