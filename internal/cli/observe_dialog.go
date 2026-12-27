package cli

import (
	"time"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe"
)

// dialogRefusal is the observer's last look before it stops m's session: at
// the dialog the act is for, in the listing row and transcript s holds, which
// retask read again right before, and in the records Claude Code keeps. It
// refuses unless the session still stands on that very dialog.
//
// Claude Code has no stop that holds only while a dialog stands, so an answer
// can still arrive between this look and the stop. With no terminal attached
// nobody answers in one, which is why an attached one refuses a permission
// prompt's act. The search for one comes first, since it is the slowest read.
func dialogRefusal(m observe.Marker, req observe.UnstickRequest, s workerSnapshot) error {
	refuse := func(why observe.DecisionReason, detail string) error {
		return &retaskHookRefusal{Reason: string(why), Detail: detail}
	}
	if req.Class == observe.ClassPermissionPrompt {
		switch found, err := attachProcessFunc(s.View.ShortID); {
		case err != nil:
			return refuse(observe.WhyTerminalAttached, errAttachSearch.Error())
		case found:
			return refuse(observe.WhyTerminalAttached, "a claude attach process for the session is running")
		}
	}
	home := enginebase.HomeDir()
	why := observe.StillStands(req, observe.PromptSources{
		WaitingFor:  s.Row.WaitingFor,
		PID:         s.Row.PID,
		Session:     m.SessionID,
		Recorded:    m.Recorded(),
		Transcript:  s.Transcript,
		JobsDir:     jobsDirFor(home),
		SessionsDir: statusRecordsDirFor(home),
		Started:     processStart(s.Row.PID),
	})
	if why == "" {
		return nil
	}
	return refuse(why, "the observer looked at the dialog again right before the stop")
}

// processStart is when process pid started, zero when niwa can't tell.
func processStart(pid int) time.Time {
	info, err := callerplace.ReadProc(pid)
	if err != nil {
		return time.Time{}
	}
	at, ok := callerplace.ProcStartWall(info.Start)
	if !ok {
		return time.Time{}
	}
	return at
}
