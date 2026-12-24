package cli

import (
	"fmt"
	"path/filepath"
	"strconv"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// How the listings and lifecycle commands show a session's hold. They only
// look: a hold ends when the session or a person decides it has, so none of
// them clears one. Only reap and destroy remove it, with the session.

// holdPhrase says what a hold is, for a line of text. The reason is
// session-written, so it is quoted and escaped as data.
func holdPhrase(root, sessionID string, h *clidoc.HeldForPerson, now time.Time) string {
	if h.Unreadable && h.Refused != "" {
		return "its hold can't be read: " + h.Refused
	}
	if h.Unreadable {
		path := filepath.Join(workspace.HoldDir(root), sessionID+".json")
		return fmt.Sprintf("a hold record is there but can't be read (%s)", path)
	}
	phrase := "it set a hold"
	if at, err := time.Parse(time.RFC3339, h.SetAt); err == nil {
		phrase += fmt.Sprintf(" at %s (%s ago)", h.SetAt, holdAge(at, now))
	}
	return phrase + ": " + strconv.Quote(removalpass.SanitizeRemovalGateText(h.Reason, workspace.MaxHoldReasonBytes))
}

// holdLiftText names both ways to lift a hold, for the lines that report one.
func holdLiftText(sessionID string) string {
	return fmt.Sprintf("The session lifts it with niwa wait clear; a person lifts it with niwa wait clear --session %s.", sessionID)
}
