package cli

import (
	"fmt"
	"io"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
)

// tellModeCommand asks c's workspace's mode command about c once, after niwa
// mode set. The request carries niwa's record, which is how a store behind the
// command learns of the switch; without this it learns only when the observer
// or a removal next asks. The answer itself is not used here: it decides
// nothing about the switch, which is already recorded.
//
// A workspace with no mode command starts nothing. A failure is one line on
// warn. An agent's switch skips a command that lists env or secrets: niwa
// would resolve values for it that the agent's own session may not hold.
func tellModeCommand(c sessionlist.Candidate, by attribution.Attribution, warn io.Writer) {
	home := enginebase.HomeDir()
	gate := newAnswerGate(home, removalpass.AnswerActBudget)
	if load := gate.Load(c.WorkspaceRoot); load.Err == nil {
		cmd := load.Cfg.Mode
		if !cmd.Configured() || !by.IsPerson() && len(cmd.Env)+len(cmd.Secrets) > 0 {
			return
		}
	}
	m := observe.Marker{
		SessionID: c.SessionID, DispatchID: c.DispatchID,
		WorkspaceRoot: c.WorkspaceRoot, Instance: c.InstancePath,
	}
	// A session the runner continued goes on under another id, and the store
	// knows it by that one.
	if ids := currentIDs(home, m); ids.Running != "" && ids.Running != c.SessionID {
		m.SessionID, m.RecordedID = ids.Running, c.SessionID
	}
	a := gate.SessionMode(m, nil, time.Now())
	if a.Fail == "" {
		return
	}
	detail := string(a.Fail)
	if a.Detail != "" {
		detail += ": " + a.Detail
	}
	fmt.Fprintf(warn, "niwa: warning: the switch is recorded, but the workspace's mode command couldn't be told (%s); run the same switch again to retry\n", detail)
}
