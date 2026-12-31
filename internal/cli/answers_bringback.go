package cli

import (
	"time"

	"github.com/tsukumogami/niwa/internal/observe"
)

// bringBackMode is for Config.BringBackMode, which observerConfig leaves unset
// until something brings a stopped session back: the workspace's mode command, asked
// about a stopped or stalled session on the pass's budget. The request's
// dialog is null. finalSay picks which kind of command is asked: one of the
// other kind answers not Configured, and so does a workspace with none.
//
// A configuration that can't be read may hold either kind. It is reported
// where a command without final_say is asked, as for a dialog, so it only
// ever keeps down a session the decision would otherwise let through.
func (a *observerAnswers) bringBackMode(m observe.Marker, finalSay bool, now time.Time) observe.ModeAnswer {
	if a.gate == nil {
		a.gate = a.newGate()
	}
	// Not nil, which is the removal rule's call and skips final_say's rules.
	none := &observe.Dialog{}
	if finalSay {
		return a.gate.FinalSayMode(m, none, now)
	}
	if l := a.gate.Load(m.WorkspaceRoot); l.Err == nil && l.Cfg.Mode.FinalSay {
		return observe.ModeAnswer{}
	}
	return a.gate.SessionMode(m, none, now)
}
