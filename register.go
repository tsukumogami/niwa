package niwa

import (
	"context"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchreg"
)

// Holder says which program holds a session. Both names are 1 to 64 ASCII
// letters, digits or any of . _ - and are recorded and shown to people, so put
// nothing secret in one.
type Holder struct {
	// Program is the program's name.
	Program string
	// CopyID says which running copy or installation of the program it is. The
	// program chooses it and needs the same one to end the hold. With one it
	// doesn't know after a restart, only a person can end the hold.
	CopyID string
}

// RegisterOptions says which session RegisterSession registers, and for whom.
type RegisterOptions struct {
	// SessionID is the id the session will have, a lowercase UUID the program
	// makes. Nothing has to run under it yet.
	SessionID string
	// Holder is the program that will start the session.
	Holder Holder
}

// Registration is a session registered in its instance.
type Registration struct {
	// DispatchID is niwa's id for this launch, a lowercase version 4 UUID.
	DispatchID string
	// SessionID is the session's id, as it was given.
	SessionID string
	// InstancePath is the instance's folder. EndHold takes it.
	InstancePath string

	// of is what ComposeLaunch needs and no field shows. It is nil in a value
	// RegisterSession didn't return.
	of *registered
}

// RegisterSession ties a session to the instance made for it and holds the
// instance: until EndHold, niwa's removal passes leave it whole and its commands
// refuse to remove it. inst is what PrepareInstance returned, in this process.
// Call it before the session starts.
//
// Calling it again with the same instance, session and holder succeeds and
// leaves the hold as it is. A session whose hold was ended, or
// whose instance is gone, can be registered again by the same holder, in another
// instance too.
//
// An error means that this call left no lasting hold. The record that makes the
// hold is the last one it writes, and nothing after that can fail the call. An
// error of an earlier write, or of that one, is followed by taking back what was
// written, and a hold the session had from an earlier call stays as it was. The
// one exception is the reason hold-unsettled: niwa couldn't make sure of that.
// Then call RegisterSession again, or end the hold with EndHold. A call that
// failed or whose process was killed can also leave the record of a registration
// that didn't finish, which keeps the instance for the wait an instance without
// a session has and no longer. The same holder can register the session again
// after it, in another instance too, unless ComposeLaunch has written the records
// of its launch: a launched session stays in its instance.
//
// It takes the instance's lock, and the one of the instance the session was
// registered in before, and waits for neither: ErrLockHeld matches the error,
// and the call can be made again. ErrLockUnsupported matches it on a platform
// without locks. Any other error is an *Error. The reasons are
// instance-not-prepared, request-invalid, session-id-invalid,
// inside-agent-session (as for PrepareInstance), instance-gone (it isn't there,
// or another instance is at its path), instance-removing (its removal has begun),
// held-by-program (the session is another holder's, or is held in another
// instance, or the instance holds another session), session-in-use (niwa started
// a session with the id, or ComposeLaunch wrote the records of its launch in
// another instance), instance-used (ComposeLaunch wrote the records of
// another session's launch in the instance, so prepare a new one),
// hold-unreadable, hold-unsettled and failed, which it also gives when a record
// that says which session was launched can't be read.
//
// Once ctx has ended nothing is written; after the first write the call runs to
// its end. Several goroutines may call it at once.
func RegisterSession(ctx context.Context, inst *PreparedInstance, opts RegisterOptions) (*Registration, error) {
	if inst == nil || inst.made == nil {
		return nil, newError(enginebase.Refuse(clidoc.ReasonInstanceNotPrepared, "the instance isn't one PrepareInstance returned in this process; if your program was restarted, prepare another instance and use a new session id, and end the hold on the earlier session once you're done with it"))
	}
	if err := refuseInsideAgent("a session is registered"); err != nil {
		return nil, newError(err)
	}
	m := inst.made
	if err := launchreg.Register(ctx, launchreg.Registering{
		Root:       m.root,
		Instance:   m.path,
		SessionID:  opts.SessionID,
		DispatchID: m.dispatchID,
		CallerKey:  m.callerKey,
		Agent:      string(agent.AgentClaude),
		Program:    opts.Holder.Program,
		CopyID:     opts.Holder.CopyID,

		SessionName:  m.launch.record.SessionName,
		DispatchMode: m.launch.record.DispatchMode,
	}); err != nil {
		return nil, lockError(err)
	}
	return &Registration{DispatchID: m.dispatchID, SessionID: opts.SessionID, InstancePath: m.path,
		of: &registered{made: m, sessionID: opts.SessionID, program: opts.Holder.Program}}, nil
}
