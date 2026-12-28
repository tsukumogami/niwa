package launchreg

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Ending says whose hold to end.
type Ending struct {
	Root string
	// Instance is directly under Root. Nothing has to be there.
	Instance  string
	SessionID string
	// Program and CopyID have to be the registration's.
	Program, CopyID string
	// ClaudeDir is where Claude Code keeps its data, "" when it can't be told.
	ClaudeDir string
}

// ListProcesses lists the person's processes. Tests replace it.
var ListProcesses = func(ctx context.Context, root string) *removal.Listing {
	return removal.NewProcessEnv(os.Getenv("PATH"), root).ListProcesses(ctx)
}

// EndHold ends the hold a program has on an instance, or a registration of its
// that never finished. It refuses while a process of the session runs, or when
// that can't be told. A hold that has ended already is no error.
//
// The end is written whether or not the instance's folder is there, since a
// folder on a disk that isn't mounted comes back. The lock is keyed by the
// instance's path and kept in the home folder, so it can be taken without the
// folder too. A registration of the session elsewhere needs that same lock.
func EndHold(ctx context.Context, e Ending) error {
	if !workspace.ValidSessionID(e.SessionID) {
		return enginebase.Refuse(clidoc.ReasonSessionIDInvalid, "the session id isn't a lowercase UUID")
	}
	if err := CheckHolder(e.Program, e.CopyID); err != nil {
		return err
	}
	unlock, err := instancelock.TryFunc(e.Instance, instancelock.Holder("end-hold"))
	if err != nil {
		return err
	}
	defer unlock()

	h, err := ReadHolder(e.Root, e.SessionID)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return enginebase.Refuse(clidoc.ReasonSessionUnknown, "no program has registered session %s", e.SessionID)
	case err != nil:
		return unreadable(e.SessionID, err)
	case h.Program != e.Program || h.CopyID != e.CopyID:
		return enginebase.Refuse(clidoc.ReasonHeldByProgram, "session %s is registered to another program, or to another copy of this one", e.SessionID)
	case h.Instance != e.Instance:
		return enginebase.Refuse(clidoc.ReasonSessionUnknown, "session %s is registered in another instance", e.SessionID)
	case h.ReleasedAt != nil:
		return nil
	}
	if err := RefuseRunning(ctx, e.Root, e.Instance, e.SessionID, e.ClaudeDir); err != nil {
		return err
	}
	return writeEnd(e.Root, h)
}

// writeEnd writes that the hold h has ended. The caller has the lock of h's
// instance.
func writeEnd(root string, h HolderRecord) error {
	at := time.Now().UTC()
	h.ReleasedAt = &at
	if err := replaceRecord(root, h); err != nil {
		return fmt.Errorf("writing that the hold has ended: %w", err)
	}
	return nil
}

// EndAnyHold ends the hold on a session whoever has it, for a person whose
// program is gone. root is canonical. A record that can't be read is removed,
// since nothing can be written into it. instance is where the session is, as
// far as a readable record or the session mapping says, and may be empty. The
// caller has asked the person, naming what is ended.
func EndAnyHold(ctx context.Context, root, instance, sessionID, claudeDir string) error {
	if instance != "" {
		unlock, err := instancelock.Take(instance, "hold end")
		if err != nil {
			return err
		}
		defer unlock()
	}
	h, err := ReadHolder(root, sessionID)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return enginebase.Refuse(clidoc.ReasonSessionUnknown, "no program holds session %s any more", sessionID)
	case err == nil && h.Instance != instance:
		return fmt.Errorf("session %s was registered in another instance meanwhile; run the command again", sessionID)
	case err == nil && h.ReleasedAt != nil:
		return nil
	}
	if running := RefuseRunning(ctx, root, instance, sessionID, claudeDir); running != nil {
		return running
	}
	if err == nil {
		return writeEnd(root, h)
	}
	return removeRecord(root, sessionID)
}

// RefuseRunning refuses while a process works in the instance, or one that
// works elsewhere is recorded by Claude Code as the session's, and when that
// can't be told. Such a process isn't found when it left the instance and
// Claude Code records it under another session's id.
func RefuseRunning(ctx context.Context, root, instance, sessionID, claudeDir string) error {
	unknown := func(what string, err error) error {
		// A call that was given up says so, and not that niwa can't tell.
		if ended := ctx.Err(); ended != nil {
			return ended
		}
		return enginebase.Refuse(clidoc.ReasonStateUnknown, "niwa can't tell whether a process of session %s runs: %s: %v", sessionID, what, err)
	}
	if !filepath.IsAbs(claudeDir) {
		return unknown("finding Claude Code's records", errors.New("the folder Claude Code keeps its data in can't be told"))
	}
	procs := ListProcesses(ctx, root)
	if procs == nil {
		return unknown("listing the processes", errors.New("there is no list"))
	}
	if procs.Err != nil {
		return unknown("listing the processes", procs.Err)
	}
	if instance != "" {
		if in := procs.CwdWithin(instance); len(in) > 0 {
			return enginebase.Refuse(clidoc.ReasonSessionRunning, "process %d works in %s; end it first", in[0].PID, instance)
		}
	}
	sessions := filepath.Join(claudeDir, "sessions")
	var unread error
	for _, p := range procs.Procs {
		id, err := callerplace.ProcessSession(sessions, p.PID)
		if err != nil && unread == nil {
			unread = err
		}
		if id == sessionID {
			return enginebase.Refuse(clidoc.ReasonSessionRunning, "process %d runs session %s; end it first", p.PID, sessionID)
		}
	}
	if unread != nil {
		return unknown("reading a running process's record", unread)
	}
	return ctx.Err()
}
