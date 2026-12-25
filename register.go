package niwa

import (
	"context"
	"os"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchreg"
)

// RegisterOptions names the session a prepared instance is for and who holds
// it.
type RegisterOptions struct {
	// SessionID is a lowercase UUID the program chose.
	SessionID string
	Holder    Holder
}

// Holder names the program that keeps a session's process. It proves nothing
// and grants nothing.
type Holder struct {
	// Program is the program's name, 1 to 64 letters, digits or any of
	// . _ : / @ -.
	Program string
	// CopyID is one installed copy of the program, the same across its
	// restarts and updates, 1 to 64 printable ASCII characters. Don't use a
	// path.
	CopyID string
}

// Registration is a session niwa keeps the instance of. It's only useful in the
// process that got it.
type Registration struct {
	// DispatchID is the id niwa's records know the session by.
	DispatchID, SessionID, InstancePath string
	// Warnings is empty during the trial.
	Warnings []string

	made *prepared
}

// RegisterSession ties the program's session to the instance and holds it: from
// then on no removal takes the instance until a person ends the hold.
//
// Registering the same session for the same instance and holder again returns
// the same registration. After an error the same instance can be registered
// again, unless the reason is instance-gone: such an instance can't be repaired,
// so prepare another and register that.
//
// The reasons of its error are session-id-invalid, holder-name-invalid,
// instance-gone, session-id-in-use, instance-in-use, state-unknown,
// concurrency and failed.
func RegisterSession(ctx context.Context, inst *PreparedInstance, opts RegisterOptions) (*Registration, error) {
	if err := ctx.Err(); err != nil {
		return nil, newError(err)
	}
	if inst == nil || inst.made == nil {
		return nil, newError(enginebase.Refuse("instance-gone", "the instance isn't one PrepareInstance returned in this process"))
	}
	p := inst.made
	// Claude Code reads a relative folder from wherever it starts, so niwa
	// can't tell which conversations it has.
	claudeDir := ""
	if !claudeconfig.IgnoredRelative(os.Getenv) {
		claudeDir = claudeconfig.Dir(enginebase.HomeDir(), os.Getenv)
	}
	held, err := launchreg.Register(launchreg.Held{
		Root:       p.root,
		Instance:   p.path,
		SessionID:  opts.SessionID,
		DispatchID: p.dispatchID,
		CallerKey:  p.callerKey,
		Program:    opts.Holder.Program,
		CopyID:     opts.Holder.CopyID,
		PreparedAt: p.at,
		MCPServers: p.mcpServers,
		Launch:     p.launch,
		ClaudeDir:  claudeDir,
	})
	if err != nil {
		return nil, newError(err)
	}
	return &Registration{DispatchID: held.DispatchID, SessionID: held.SessionID, InstancePath: held.Instance, made: p}, nil
}
