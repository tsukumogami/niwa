package cli

import (
	"errors"
	"io/fs"
	"os"
	"slices"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// otherSessionsWhy is why the review's instance is kept for a session other
// than the review's own:
//
//   - one running in it under any id, or mapped to it and running anywhere;
//   - one mapped to it that Claude Code still lists, stopped;
//   - a mapping, or a running session, whose path niwa can't resolve and that
//     may be there;
//   - a session record that can't be read, when no readable one names it.
//
// It is the reading destroy and the reap make (removalpass.PreflightKept, sessionStep), so
// discard never removes an instance either would keep for a session. A session
// store or a listing that can't be read keeps too. An instance that is gone
// holds no session.
//
// A review whose record holds no session id has no session of its own to
// leave out, so every mapping that names its instance counts, the review's
// included. The sessions listed in the instance keep it before this is asked
// (keptForListedSessions).
func (d *discarder) otherSessionsWhy(rec watch.StagedRecord) removalpass.KeepWhy {
	if _, err := os.Lstat(rec.InstancePath); errors.Is(err, fs.ErrNotExist) {
		return removalpass.KeepWhy{}
	}
	mappings, unread, err := workspace.ReadSessionStore(d.root)
	if err != nil {
		return removalpass.FailedWhy("the workspace's session records can't be read: " + removal.ScrubEvidence(err.Error(), 400))
	}
	rows, err := removalpass.ListClaudeSessionsFunc(d.ctx)
	if err != nil {
		return removalpass.FailedWhy("Claude Code's sessions could not be listed: " + removal.ScrubEvidence(err.Error(), 400))
	}
	// Mappings are read back under the root's own path, which the record may
	// spell through a link.
	instance, err := workspace.PathUnderRoot(d.root, rec.InstancePath)
	if err != nil {
		return removalpass.FailedWhy("its instance's path can't be resolved: " + removal.ScrubEvidence(err.Error(), 400))
	}
	// Asked while the review's own mapping is still in the list: it names the
	// instance, and a record that can't be read says nothing about an instance
	// a readable one names.
	unreadWhy := removalpass.UnreadMayName(mappings, unread, instance)
	if !withoutSessionID(rec) {
		mappings = slices.DeleteFunc(mappings, func(m workspace.SessionMapping) bool { return m.SessionID == rec.SessionID })
		rows = slices.DeleteFunc(slices.Clone(rows), func(r removalpass.ClaudeSessionRow) bool { return r.SessionID == rec.SessionID })
	}
	if why := removalpass.UnplacedMapping(mappings, rec.InstancePath); why != "" {
		return removalpass.FailedWhy(removal.ScrubEvidence(why, 400))
	}
	if unreadWhy != "" {
		return removalpass.FailedWhy(removal.ScrubEvidence(unreadWhy, 400))
	}
	owners := removalpass.ClaudeOwners(mappings, []string{instance})
	if why := removalpass.RunningHereWhy(rows, rec.InstancePath, owners); why.Reason != "" {
		why.Reason = removal.ScrubEvidence(why.Reason, 400)
		return why
	}
	stopped := slices.DeleteFunc(slices.Clone(rows), func(r removalpass.ClaudeSessionRow) bool {
		return !slices.ContainsFunc(owners, func(m workspace.SessionMapping) bool { return m.SessionID == r.SessionID })
	})
	if len(stopped) == 0 {
		return removalpass.KeepWhy{}
	}
	named, wayOut := sessionsAtStake(d.root, rec.InstancePath, stopped)
	return removalpass.HeldWhy("niwa's session records name its instance for another session Claude Code still lists, stopped: " + named + "; " + wayOut + ", then run discard again")
}
