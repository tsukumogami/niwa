package cli

import (
	"errors"
	"io/fs"
	"os"
	"slices"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// otherSessionsWhy is why the review's instance is kept for a session other
// than the review's own: one running in it under any id, or a mapping or a
// running session whose path niwa can't resolve and that may be there. It is
// the reading destroy and the reap make (preflightKept, runningHereWhy), so
// discard never removes an instance they would keep for a session. A session
// store or a listing that can't be read keeps too. An instance that is gone
// holds no session.
//
// A review whose record holds no session id has no session of its own to
// leave out, and every session listed in its instance already keeps it,
// stopped ones included (keptForListedSessions), so only the mappings are
// read for it here.
func (d *discarder) otherSessionsWhy(rec watch.StagedRecord) keepWhy {
	if _, err := os.Lstat(rec.InstancePath); errors.Is(err, fs.ErrNotExist) {
		return keepWhy{}
	}
	mappings, err := workspace.ListSessionMappings(d.root)
	if err != nil {
		return failedWhy("the workspace's session records can't be read: " + removal.ScrubEvidence(err.Error(), 400))
	}
	if !withoutSessionID(rec) {
		mappings = slices.DeleteFunc(mappings, func(m workspace.SessionMapping) bool { return m.SessionID == rec.SessionID })
	}
	if why := unplacedMapping(mappings, rec.InstancePath); why != "" {
		return failedWhy(removal.ScrubEvidence(why, 400))
	}
	if withoutSessionID(rec) {
		return keepWhy{}
	}
	rows, err := listClaudeSessionsFunc(d.ctx)
	if err != nil {
		return failedWhy("Claude Code's sessions could not be listed: " + removal.ScrubEvidence(err.Error(), 400))
	}
	others := slices.DeleteFunc(slices.Clone(rows), func(r claudeSessionRow) bool { return r.SessionID == rec.SessionID })
	why := runningHereWhy(others, rec.InstancePath, nil)
	why.Reason = removal.ScrubEvidence(why.Reason, 400)
	return why
}
