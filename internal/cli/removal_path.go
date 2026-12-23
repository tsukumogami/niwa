package cli

import (
	"fmt"
	"os"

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
