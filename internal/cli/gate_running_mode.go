package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/gaterecord"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The gate hook sees the permission mode a session is in on every call it is
// run for, so it keeps the last one, for dispatch to hold the session's
// workers to (internal/dispatchmode). Recording comes after the verdict is
// printed and never changes it, and it never holds a call past
// afterVerdictLimit.

// afterVerdictLimit is how long the hook waits for the writes it gives to
// writeAfterVerdict, all of them together. The verdict log isn't among them:
// it is written before them, waits for no lock and has no limit. The limit has
// to stay above the time the store waits for its lock (runningModeLockWait, in
// the workspace package): a call that doesn't get the lock still has to mark
// the change it missed.
var afterVerdictLimit = 100 * time.Millisecond

// recordRunningMode writes the record. A variable so a test can fail it or
// slow it down.
var recordRunningMode = workspace.RecordRunningMode

// seenMode is one tool call's session and the permission mode it was in.
type seenMode struct {
	root, sessionID, mode string
	at                    time.Time
}

// seenMode is what this call shows of its session's permission mode. ok is
// false for a call that shows none worth keeping: a session in no dispatched
// instance, a payload with no mode, and a subagent's or teammate's call,
// which can run in a mode of its own.
func (g *gateContext) seenMode(p gatePayload) (seen seenMode, ok bool) {
	if !g.inInst || !g.marker || p.PermissionMode == "" || p.HasAgentID {
		return seenMode{}, false
	}
	mode := p.PermissionMode
	if !slices.Contains(config.DispatchPermissionModes, mode) {
		mode = workspace.RunningModeUnrecognized
	}
	return seenMode{root: g.root, sessionID: p.SessionID, mode: mode, at: g.started}, true
}

// keepAfterVerdict writes what a call leaves behind: the mode it showed, if it
// showed one, and its step's entry in the session's record, if it has one. It
// returns once both are done or the limit has passed. A failure is ignored:
// where it can, the store marks the mode it couldn't change, and an entry that
// wasn't written is a gap in the record.
func keepAfterVerdict(seen <-chan seenMode, step *gaterecord.Entry) {
	var writes []func()
	select {
	case s := <-seen:
		record := recordRunningMode
		writes = append(writes, func() { _ = record(s.root, s.sessionID, s.mode, s.at) })
	default:
	}
	if step != nil {
		dir := gaterecord.Dir(gateRecordHome())
		writes = append(writes, func() { gaterecord.AppendWithin(gateRecordLimit, dir, *step) })
	}
	writeAfterVerdict(writes...)
}

// writeAfterVerdict starts writes side by side and returns once they are done
// or afterVerdictLimit has passed, however many there are. Side by side, one
// that waits for a lock takes no time from another. One that panics counts as
// done.
func writeAfterVerdict(writes ...func()) {
	limit := time.After(afterVerdictLimit)
	done := make(chan struct{}, len(writes))
	for _, write := range writes {
		go func() {
			defer func() {
				_ = recover()
				done <- struct{}{}
			}()
			write()
		}()
	}
	for range writes {
		select {
		case <-done:
		case <-limit:
			return
		}
	}
}

// hasAgentID reports whether a payload's top level may name a subagent. Any
// key that could be agent_id counts, whatever its case and value, since a
// call that may be a subagent's says nothing certain about its session.
func hasAgentID(top map[string]json.RawMessage) bool {
	for key := range top {
		if strings.EqualFold(key, "agent_id") {
			return true
		}
	}
	return false
}
