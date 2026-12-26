package workspace

import (
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
)

// InstanceRoot is the instance whose root path names. The library's calls
// that take an instance ask it first, so they agree on which paths name one.
//
// Anything else is refused with the reason not-instance-root: a relative
// path, which is never resolved against the working directory, a directory
// inside an instance, a workspace's root, and a path where no instance is. A
// path that reaches the root through a symlink, or in another letter case on
// a disk that ignores case, names the instance, and the answer holds the path
// as InstanceLockPath reads it.
//
// It reads no file of the workspace, starts no program and takes no lock.
func InstanceRoot(path string) (FoundInstance, error) {
	if !filepath.IsAbs(path) {
		return FoundInstance{}, enginebase.Refuse(clidoc.ReasonNotInstanceRoot, "the instance %q isn't an absolute path", path)
	}
	canonical, err := ResolvePath(path)
	if err != nil {
		return FoundInstance{}, enginebase.Refuse(clidoc.ReasonNotInstanceRoot, "no instance is at %s: %v", path, err)
	}
	found, ok, err := FindInstance(canonical)
	if err != nil {
		return FoundInstance{}, enginebase.Refuse(clidoc.ReasonNotInstanceRoot, "no instance is at %s: %v", path, err)
	}
	if !ok {
		return FoundInstance{}, enginebase.Refuse(clidoc.ReasonNotInstanceRoot, "no instance is at %s", path)
	}
	if found.Instance != canonical {
		return FoundInstance{}, enginebase.Refuse(clidoc.ReasonNotInstanceRoot, "%s is inside the instance %s and isn't its root", path, found.Instance)
	}
	return found, nil
}
