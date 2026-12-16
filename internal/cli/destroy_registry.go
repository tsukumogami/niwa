package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/filelock"
)

// destroyedRegistryEntries picks out the registry entries a whole-workspace
// destroy takes with it: every name whose root is the workspace root, and no
// other. Several names can point at one root (an init and an apply under
// different names, a path through a symlink), so every one that matches goes.
//
// It is made by registryEntriesFor before the root is removed and used by
// remove after, for two reasons. Some names resolve to the root only while it
// exists: a stored root that is itself a symlink to the workspace dangles once
// the workspace is gone, so its canonical path has to be taken first. And the
// entries must outlive the root: destroyRemoveSchedule, which runs before the
// root goes, looks the workspace's registry name up.
type destroyedRegistryEntries struct {
	root      string
	cleanRoot string
	canonRoot string
	// before holds the root each matching name had when the destroy started.
	before map[string]string
}

// registryEntriesFor records which entries point at root, reading the config
// now, while root still exists. A config it can't read records nothing; the
// matching after the removal still runs.
func registryEntriesFor(root string) destroyedRegistryEntries {
	d := destroyedRegistryEntries{
		root:      root,
		cleanRoot: filepath.Clean(root),
		canonRoot: filelock.CanonicalPath(root),
		before:    map[string]string{},
	}
	path, err := config.GlobalConfigPath()
	if err != nil {
		return d
	}
	cfg, err := config.LoadGlobalConfigFrom(path)
	if err != nil {
		return d
	}
	for name, e := range cfg.Registry {
		if d.points(e.Root) {
			d.before[name] = e.Root
		}
	}
	return d
}

// points reports whether a stored root names the workspace root: it cleans to
// it, or canonicalizes to it.
func (d destroyedRegistryEntries) points(stored string) bool {
	if stored == "" {
		return false
	}
	return filepath.Clean(stored) == d.cleanRoot || filelock.CanonicalPath(stored) == d.canonRoot
}

// match keeps a name that pointed at the root when the destroy started and
// still holds the same root, or one that points at it now.
func (d destroyedRegistryEntries) match(name string, e config.RegistryEntry) bool {
	if was, ok := d.before[name]; ok && was == e.Root {
		return true
	}
	return d.points(e.Root)
}

// remove takes the matching entries out of the machine config once the root
// is gone. It does nothing while the root is still on disk, so a destroy that
// kept the root keeps its entries too.
//
// The workspace is already gone when this runs, so a failure here is a
// warning that says how to finish the job, never a failed destroy.
func (d destroyedRegistryEntries) remove(errOut io.Writer) {
	if _, err := os.Lstat(d.root); !errors.Is(err, fs.ErrNotExist) {
		return
	}
	path, err := config.GlobalConfigPath()
	if err != nil {
		fmt.Fprintf(errOut, "warning: could not find the niwa config to remove the workspace's registry entry: %v\n", err)
		return
	}
	res, err := config.RemoveRegistryEntriesFrom(path, d.match)
	if err != nil {
		fmt.Fprintf(errOut, "warning: the workspace is gone but its registry entry is still in %s: %v; remove it with niwa config unset registry <name>\n", path, err)
		return
	}
	for _, name := range res.Removed {
		fmt.Fprintf(errOut, "Removed registry entry: %s\n", name)
	}
	printReformattedNote(errOut, path, res)
}

// printReformattedNote tells the user when a registry removal had to write
// the config again from its parsed keys, losing its comments and layout.
func printReformattedNote(w io.Writer, path string, res config.RegistryRemoval) {
	if res.Reformatted {
		fmt.Fprintf(w, "note: %s was written again from its parsed keys, so its comments and layout were not kept\n", path)
	}
}
