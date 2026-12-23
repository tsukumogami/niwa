package removalpass

import (
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// MappingNamesInstance reports whether the mapping's instance_path is the
// instance, symlinks resolved. The path is same-user writable, so anything
// that isn't an absolute path to that very directory names another instance.
func MappingNamesInstance(m workspace.SessionMapping, instance string) bool {
	if m.InstancePath == "" || !filepath.IsAbs(m.InstancePath) {
		return false
	}
	resolved, err := filepath.EvalSymlinks(m.InstancePath)
	return err == nil && resolved == instance
}
