package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// getwdFunc reads the working directory. A variable so a test can hand a
// command one that can't be resolved.
var getwdFunc = os.Getwd

// resolvedCwd is the working directory a command finds its workspace from,
// resolved whole (workspace.ResolvePath). Destroy and reap (its --verdict-only
// question included) call it, and so does every command that takes its root
// through sessionWorkspaceRoot: stop, cleanup and retire among them. The path
// is settled once, where the command takes it in: a shell sitting in a linked
// or differently cased spelling of the workspace gives the same root as its
// real path does.
//
// A directory that can't be resolved is an error. Guessing at it could match
// no session to an instance that has one, which reads as safe to remove.
func resolvedCwd() (string, error) {
	cwd, err := getwdFunc()
	if err != nil {
		return "", fmt.Errorf("getting working directory: %w", err)
	}
	resolved, err := workspace.ResolvePath(cwd)
	if err != nil {
		return "", fmt.Errorf("could not resolve the working directory: %w", err)
	}
	return resolved, nil
}

// unplacedRunningSession is why instancePath can't be called free of running
// sessions, "" when it can: rows holds a running session whose directory is
// there but can't be resolved, and whose path goes through the instance's
// name. A directory that is gone is no such case; it is placed by what is left
// of its path.
func unplacedRunningSession(rows []claudeSessionRow, instancePath string) string {
	for _, r := range rows {
		if !r.running() {
			continue
		}
		if err := unplacedDirectory(r.Cwd, instancePath); err != nil {
			return fmt.Sprintf("could not resolve the directory a running Claude session works in, so niwa can't tell whether it is in this instance (%v)", err)
		}
	}
	return ""
}

// unplacedDirectory returns the error that stops niwa resolving dir, a listed
// session's directory, when dir may be in the instance: one of its path
// elements is the instance's name. It is nil for a directory that resolves,
// that is gone, or whose path doesn't hold that name.
func unplacedDirectory(dir, instancePath string) error {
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
