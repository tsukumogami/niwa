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

// removeDestroyedRegistryEntries takes out of the machine config every
// registry entry whose root is the workspace root a destroy just removed, and
// no other. canonRoot is the root's canonical path, taken before the root was
// removed. It does nothing while the root is still on disk, so a destroy that
// kept the root keeps its entries too.
//
// Several names can point at one root (an init and an apply under different
// names, or a path through a symlink), so every name whose root matches goes.
// A stored root matches when it cleans to the destroyed root or canonicalizes
// to it.
//
// The workspace is already gone when this runs, so a failure here is a
// warning that says how to finish the job, never a failed destroy.
func removeDestroyedRegistryEntries(errOut io.Writer, root, canonRoot string) {
	if _, err := os.Lstat(root); !errors.Is(err, fs.ErrNotExist) {
		return
	}
	path, err := config.GlobalConfigPath()
	if err != nil {
		fmt.Fprintf(errOut, "warning: could not find the niwa config to remove the workspace's registry entry: %v\n", err)
		return
	}
	clean := filepath.Clean(root)
	res, err := config.RemoveRegistryEntriesFrom(path, func(_ string, e config.RegistryEntry) bool {
		if e.Root == "" {
			return false
		}
		return filepath.Clean(e.Root) == clean || filelock.CanonicalPath(e.Root) == canonRoot
	})
	if err != nil {
		fmt.Fprintf(errOut, "warning: the workspace is gone but its registry entry is still in %s: %v; remove it with niwa config unset registry <name>\n", path, err)
		return
	}
	for _, name := range res.Removed {
		fmt.Fprintf(errOut, "Removed registry entry: %s\n", name)
	}
	if res.Reformatted {
		fmt.Fprintf(errOut, "note: %s was written again from its parsed keys, so its comments and layout were not kept\n", path)
	}
}
