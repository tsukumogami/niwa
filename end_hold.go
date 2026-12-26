package niwa

import (
	"context"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// EndHoldOptions names a registered session its program is done with. All
// three are the registration's.
type EndHoldOptions struct {
	InstancePath, SessionID string
	Holder                  Holder
}

// EndHold ends a program's hold on a session's instance, in this process or a
// later one. The session can't be started again, and niwa's next removal pass
// takes the instance when its ordinary rules let it: work that isn't pushed
// still keeps it. The call itself deletes no instance.
//
// The program ends the session's process first. niwa looks for itself, and
// refuses while a process works in the instance, while one that works elsewhere
// is recorded by Claude Code as the session's, and when it can't tell. It can't
// find a process that left the instance and that Claude Code records under
// another session's id.
//
// After an error the call can be made again. Ending a hold that has ended
// already is no error while the instance is there.
//
// The reasons of its error are inside-agent-session, caller-unplaced,
// request-invalid, session-id-invalid, session-not-registered, instance-gone,
// session-running, state-unknown, instance-locked and failed.
func EndHold(ctx context.Context, opts EndHoldOptions) error {
	if err := endHold(ctx, opts); err != nil {
		return newError(err)
	}
	return nil
}

func endHold(ctx context.Context, opts EndHoldOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := refuseInsideAgent(); err != nil {
		return err
	}
	if !filepath.IsAbs(opts.InstancePath) {
		return invalid("InstancePath isn't an absolute path")
	}
	path := filepath.Clean(opts.InstancePath)
	root := workspace.CanonicalPath(filepath.Dir(path))
	return launchreg.EndHold(ctx, launchreg.Release{
		Root:      root,
		Instance:  filepath.Join(root, filepath.Base(path)),
		SessionID: opts.SessionID,
		Program:   opts.Holder.Program,
		CopyID:    opts.Holder.CopyID,
		ClaudeDir: claudeDir(),
	})
}
