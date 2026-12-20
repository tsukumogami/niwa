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
	name := filepath.Base(instancePath)
	for _, r := range rows {
		if !r.running() || !filepath.IsAbs(r.Cwd) {
			continue
		}
		named := false
		for _, part := range strings.Split(filepath.Clean(r.Cwd), string(os.PathSeparator)) {
			named = named || strings.EqualFold(part, name)
		}
		if !named {
			continue
		}
		if _, err := workspace.ResolvePath(r.Cwd); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Sprintf("could not resolve the directory a running Claude session works in, so niwa can't tell whether it is in this instance (%v)", err)
		}
	}
	return ""
}
