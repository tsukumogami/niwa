package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strconv"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// How the listings and lifecycle commands show a session's hold. They only
// look: a hold ends when the session or a person decides it has, so none of
// them clears one. Only reap and destroy remove it, with the session.

// sessionHold reads the hold of sessionID under root for display, with who
// set it when the hold records that. It returns nil when the session has no
// hold. A hold record that is there but can't be
// read comes back marked unreadable with no reason or time, since a record
// that fails its checks isn't shown.
func sessionHold(root, sessionID string) *clidoc.HeldForPerson {
	if root == "" || !workspace.ValidSessionID(sessionID) {
		return nil
	}
	hold, err := readHoldFunc(root, sessionID)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if errors.Is(err, workspace.ErrLaunchStoreRefused) {
			// Nothing is known of a record there, only of the directory.
			return &clidoc.HeldForPerson{Unreadable: true, Refused: err.Error()}
		}
		return &clidoc.HeldForPerson{Unreadable: true}
	}
	out := &clidoc.HeldForPerson{SetAt: hold.SetAt.UTC().Format(time.RFC3339), Attribution: hold.Attribution}
	if reason, ok := clidoc.Clean(hold.Reason); ok {
		out.Reason = reason
	} else {
		out.Unreadable = true
		out.SetAt = ""
		out.Attribution = nil
	}
	return out
}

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
	return phrase + ": " + strconv.Quote(sanitizeRemovalGateText(h.Reason, workspace.MaxHoldReasonBytes))
}

// holdLiftText names both ways to lift a hold, for the lines that report one.
func holdLiftText(sessionID string) string {
	return fmt.Sprintf("The session lifts it with niwa wait clear; a person lifts it with niwa wait clear --session %s.", sessionID)
}
