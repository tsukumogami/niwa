package removalpass

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// UnplacedRunningSession is why instancePath can't be called free of running
// sessions, "" when it can: rows holds a running session whose directory is
// there but can't be resolved, and whose path goes through the instance's
// name. A directory that is gone is no such case; it is placed by what is left
// of its path.
func UnplacedRunningSession(rows []ClaudeSessionRow, instancePath string) string {
	for _, r := range rows {
		if !r.Running() {
			continue
		}
		if err := UnplacedDirectory(r.Cwd, instancePath); err != nil {
			return fmt.Sprintf("could not resolve the directory a running Claude session works in, so niwa can't tell whether it is in this instance (%v)", err)
		}
	}
	return ""
}

// UnplacedDirectory returns the error that stops niwa resolving dir, a listed
// session's directory, when dir may be in the instance: one of its path
// elements is the instance's name. It is nil for a directory that resolves,
// that is gone, or whose path doesn't hold that name.
func UnplacedDirectory(dir, instancePath string) error {
	if !filepath.IsAbs(dir) {
		return nil
	}
	name, named := filepath.Base(instancePath), false
	for _, part := range strings.Split(filepath.Clean(dir), string(os.PathSeparator)) {
		named = named || strings.EqualFold(part, name)
	}
	if !named {
		return nil
	}
	if _, err := workspace.ResolvePath(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
