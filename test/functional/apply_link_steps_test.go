package functional

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// iRunFromInstanceThroughALink runs a niwa command from an instance's
// directory, reached through a symbolic link to the workspace root. A shell
// changes into it, as a person would: niwa learns the linked spelling from the
// PWD the shell sets, and a working directory given to the process alone would
// read as the real path.
func iRunFromInstanceThroughALink(ctx context.Context, command, instance string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	link := filepath.Join(s.homeDir, "workspace-link")
	if err := os.Symlink(s.workspaceRoot, link); err != nil && !errors.Is(err, fs.ErrExist) {
		return ctx, fmt.Errorf("linking to the workspace root: %w", err)
	}
	args := strings.Fields(command)
	if len(args) == 0 || args[0] != "niwa" {
		return ctx, fmt.Errorf("%q isn't a niwa command", command)
	}
	args[0] = s.binPath
	shell := []string{"/bin/sh", "-c", `cd "$1" && shift && exec "$@"`, "sh", filepath.Join(link, instance)}
	return ctx, runRecorded(s, s.workspaceRoot, append(shell, args...))
}
