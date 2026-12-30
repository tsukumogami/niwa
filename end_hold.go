package niwa

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// EndHoldOptions says which hold EndHold ends. Every field is a plain value, so
// a program can end a hold it made before it was restarted.
type EndHoldOptions struct {
	// InstancePath is Registration's.
	InstancePath string
	// SessionID is the registered session's id.
	SessionID string
	// Holder is the one the session was registered with.
	Holder Holder
}

// EndHold ends the hold RegisterSession put on an instance, once the session's
// process has ended. niwa then judges the instance as any other. It removes
// nothing.
//
// A hold that has ended already is a success, so a program that doesn't know
// whether an earlier call got through can call it again. The instance's folder
// needn't be there: the end is recorded all the same, and still counts when the
// folder comes back, as from a disk that wasn't mounted.
//
// It takes the instance's lock and doesn't wait for it: ErrLockHeld matches the
// error, and ErrLockUnsupported on a platform without locks. Any other error is
// an *Error. The reasons are:
//   - session-running: a process of the session runs, or one works in the
//     instance's folder; the message has its process id. End it and call again.
//   - state-unknown: niwa can't tell whether one runs. Call again later.
//   - session-unknown: no program has registered the session in that instance,
//     or its record was cleared away after the hold ended.
//   - hold-unreadable: niwa can't read whether one has.
//   - held-by-program: another program, or another copy, has the session.
//   - not-instance-root: InstancePath isn't a path an instance can have.
//   - request-invalid, session-id-invalid, inside-agent-session (as for
//     PrepareInstance) and failed.
//
// Several goroutines may call it at once.
func EndHold(ctx context.Context, opts EndHoldOptions) error {
	if err := refuseInsideAgent("a hold is ended"); err != nil {
		return newError(err)
	}
	root, instance, err := instancePlace(opts.InstancePath)
	if err != nil {
		return newError(err)
	}
	claudeDir := ""
	if !claudeconfig.IgnoredRelative(os.Getenv) {
		claudeDir = claudeconfig.Dir(enginebase.HomeDir(), os.Getenv)
	}
	if err := launchreg.EndHold(ctx, launchreg.Ending{
		Root:      root,
		Instance:  instance,
		SessionID: opts.SessionID,
		Program:   opts.Holder.Program,
		CopyID:    opts.Holder.CopyID,
		ClaudeDir: claudeDir,
	}); err != nil {
		return lockError(err)
	}
	return nil
}

// instancePlace is the workspace root and the canonical path of the instance at
// path, whether or not anything is there.
func instancePlace(path string) (root, instance string, err error) {
	wrong := func(format string, args ...any) error {
		return enginebase.Refuse(clidoc.ReasonNotInstanceRoot, format, args...)
	}
	if !filepath.IsAbs(path) {
		return "", "", wrong("InstancePath isn't an absolute path")
	}
	instance = workspace.CanonicalPath(path)
	root = filepath.Dir(instance)
	// A read that waits for a refresh, which replaces the whole folder.
	err = config.ReadConfigDir(filepath.Join(root, workspace.StateDir), func(dir *os.Root) error {
		_, err := dir.Stat(workspace.WorkspaceConfigFile)
		return err
	})
	switch {
	case err == nil && workspace.ValidName(filepath.Base(instance)):
		return root, instance, nil
	case err == nil, errors.Is(err, fs.ErrNotExist), errors.Is(err, config.ErrConfigDirMissing), notFolder(root):
		return "", "", wrong("%s isn't directly in a niwa workspace's root folder", path)
	default:
		return "", "", enginebase.Refuse(clidoc.ReasonHoldUnreadable, "niwa can't read the workspace %s is in: %v", path, err)
	}
}

// notFolder reports whether something that isn't a folder is at path.
func notFolder(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
