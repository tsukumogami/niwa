package launchreg

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
)

// Release says whose hold to end.
type Release struct {
	Root     string
	Instance string // absolute path, directly under Root

	SessionID string
	// Program and CopyID have to be the registration's.
	Program string
	CopyID  string
	// ClaudeDir is where Claude Code keeps its data, "" when it can't be told.
	ClaudeDir string
}

// listProcesses lists the person's processes. Tests replace it.
var listProcesses = func(ctx context.Context, root string) *removal.Listing {
	return removal.NewProcessEnv(os.Getenv("PATH"), root).ListProcesses(ctx)
}

// EndHold ends the hold a program has on an instance, for good: the session
// can't be started again, and a removal pass judges the folder by the ordinary
// rules. It refuses while a process of the session runs or when that can't be
// told, whatever the program believes. A marker registering didn't write, such
// as a person's, stays and goes on keeping the folder. So does one that can't be
// read, since it may be a person's, and neither is an error.
//
// The record is written before the marker goes. A process that dies in between
// leaves a folder that's still kept, and the same call finishes the work.
func EndHold(ctx context.Context, r Release) error {
	if err := CheckSessionID(r.SessionID); err != nil {
		return err
	}
	if realOwnDir(r.Instance) != nil {
		return gone(r.Instance)
	}
	release, err := Lock(r.Instance, "end-hold")
	if err != nil {
		return err
	}
	defer release()

	h, err := ReadHolder(r.Root, r.SessionID)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return notRegistered(r.SessionID)
	case err != nil:
		return enginebase.Refuse("state-unknown", "niwa can't tell who holds session %s: %v", r.SessionID, err)
	case !h.Finished() || h.Instance != r.Instance:
		return notRegistered(r.SessionID)
	case h.Program != r.Program || h.CopyID != r.CopyID:
		return enginebase.Refuse(clidoc.ReasonSessionNotRegistered, "session %s is registered to another holder", r.SessionID)
	}
	if !h.Released() {
		if err := r.refuseRunning(ctx); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		at := time.Now().UTC()
		h.ReleasedAt = &at
		if err := replaceHolder(r.Root, h); err != nil {
			return err
		}
	}
	return removeHold(r.Instance)
}

// refuseRunning refuses while a process works in the instance, or has a Claude
// Code record that names the session wherever it works. A session's process
// that has moved out of the folder and whose record names another session, as
// after a cleared conversation, isn't found.
func (r Release) refuseRunning(ctx context.Context) error {
	unknown := func(what string, err error) error {
		return enginebase.Refuse("state-unknown", "niwa can't tell whether a process of session %s runs: %s: %v", r.SessionID, what, err)
	}
	if !filepath.IsAbs(r.ClaudeDir) {
		return unknown("finding Claude Code's records", errors.New("the folder Claude Code keeps its data in can't be told"))
	}
	procs := listProcesses(ctx, r.Root)
	if procs == nil {
		return unknown("listing the processes", errors.New("there is no list"))
	}
	if procs.Err != nil {
		return unknown("listing the processes", procs.Err)
	}
	if in := procs.CwdWithin(r.Instance); len(in) > 0 {
		return enginebase.Refuse("session-running", "process %d works in %s; end it first", in[0].PID, r.Instance)
	}
	sessions := filepath.Join(r.ClaudeDir, "sessions")
	for _, p := range procs.Procs {
		id, err := callerplace.ProcessSession(sessions, p.PID)
		if err != nil {
			return unknown("reading a running process's record", err)
		}
		if id == r.SessionID {
			return enginebase.Refuse("session-running", "process %d runs session %s; end it first", p.PID, r.SessionID)
		}
	}
	return nil
}
