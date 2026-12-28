package watch

import (
	"fmt"
	"os"
	"path/filepath"
)

// BuildCacheRelDir is the folder (relative to the instance root) a staged
// session's Go build cache is in. The launch settings name it as BuildCacheEnv, and
// discarding the session lets the files in it go, since a build can make them
// again (removal.Unit.DiscardedDirs says what in it still keeps an instance).
const BuildCacheRelDir = "go-build-cache"

// BuildCacheEnv is the variable that tells go where its build cache is.
const BuildCacheEnv = "GOCACHE"

// BuildCacheDir is the absolute path of the build cache of the session in the
// instance at instancePath.
func BuildCacheDir(instancePath string) string {
	return filepath.Join(instancePath, BuildCacheRelDir)
}

// MakeBuildCacheDir makes the build cache folder of a session being staged.
// Anything already at the path is an error: niwa didn't make it, and a discard
// would let a folder there go.
func MakeBuildCacheDir(instancePath string) error {
	if err := os.Mkdir(BuildCacheDir(instancePath), 0o755); err != nil {
		return fmt.Errorf("making the session's Go build cache: %w", err)
	}
	return nil
}
