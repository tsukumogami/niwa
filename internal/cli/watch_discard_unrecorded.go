package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/jobstate"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A staged review's record holds no session id when the capture after its
// launch missed. niwa watch discard then finds the session in Claude Code's
// listing: the one session in the review's instance whose saved launch
// settings hold the reap key niwa minted for that review alone. It is found
// before the person is asked, so they see which session goes, and the listing
// is read again before each step that touches a session. Nothing found is
// written to the record.

const noSessionID = "its record holds no session id"

// findUnrecordedSessions fills in the session ids of each review in rows
// whose record holds none, and refuses the row when niwa can't tell which
// session is the review's. A review with no session in its instance keeps its
// empty ids. Document sessions are left as they are: discardWhy refuses one
// with no id.
func (r *discardRun) findUnrecordedSessions(root string, rows []discardRow) {
	var ctx context.Context
	for i := range rows {
		row := &rows[i]
		if row.refused.Reason != "" || row.rec.IsDocument() || row.rec.SessionID != "" {
			continue
		}
		if ctx == nil {
			cc := newClaudeCalls(root)
			defer cc.close()
			ctx = withClaudeCalls(r.cmd.Context(), cc)
		}
		row.unrecorded = true
		sessions, why := sessionsInReview(ctx, row.rec)
		if why.Reason != "" {
			row.refused = why
			continue
		}
		if row.rec, row.refused = matchUnrecordedSession(row.rec, sessions); row.rec.SessionID != "" {
			if r.found == nil {
				r.found = map[string]string{}
			}
			r.found[row.handle] = row.rec.SessionID
		}
	}
}

// unrecordedNote says before the question which session goes with a review
// whose record names none; rec holds the ids found.
func unrecordedNote(rec watch.StagedRecord) string {
	if rec.SessionID == "" {
		return noSessionID + ", and Claude Code lists no session in its instance"
	}
	return noSessionID + "; Claude Code lists session " + safeText(rec.SessionID) + " in its instance, which goes with it"
}

// sessionsInReview is every session Claude Code lists in the review's
// instance or below it, stopped ones included. A listing that can't be read
// in full keeps the review, and so does a session listed with no directory
// niwa can place: it could be in the instance.
func sessionsInReview(ctx context.Context, rec watch.StagedRecord) ([]claudeSessionRow, keepWhy) {
	rows, err := listClaudeSessionsFunc(ctx)
	if err != nil {
		return nil, failedWhy(noSessionID + ", and Claude Code's sessions could not be listed: " + removal.ScrubEvidence(err.Error(), 400))
	}
	for _, row := range rows {
		if !filepath.IsAbs(row.Cwd) {
			return nil, failedWhy(noSessionID + ", and Claude Code lists session " + safeText(row.SessionID) + " with no directory niwa can read, so it may be the review's")
		}
	}
	return sessionsRootedAtInstance(rows, rec.InstancePath, ""), keepWhy{}
}

// matchUnrecordedSession returns rec with the ids of the one session in its
// instance, or with none when there is no session there. Two sessions, or one
// whose saved settings don't hold the review's own reap key, as one a person
// started there wouldn't, keep the review.
func matchUnrecordedSession(rec watch.StagedRecord, sessions []claudeSessionRow) (watch.StagedRecord, keepWhy) {
	const wayOut = "; dismiss what you don't need there in claude agents, then run discard again"
	switch len(sessions) {
	case 0:
		rec.ShortID = ""
		return rec, keepWhy{}
	case 1:
	default:
		return rec, failedWhy(fmt.Sprintf("%s, and Claude Code lists %d sessions in its instance, so niwa can't tell which is the review's%s", noSessionID, len(sessions), wayOut))
	}
	s := sessions[0]
	if !workspace.ValidSessionID(s.SessionID) || !watch.IsSafeHandle(s.ID) || (rec.ShortID != "" && rec.ShortID != s.ID) ||
		rec.ReapKey == "" || savedReapKey(defaultJobsDir(), s.SessionID) != rec.ReapKey {
		return rec, failedWhy(noSessionID + ", and niwa can't tell whether session " + safeText(s.SessionID) + ", which Claude Code lists in its instance, is the review's" + wayOut)
	}
	rec.SessionID, rec.ShortID = s.SessionID, s.ID
	return rec, keepWhy{}
}

// sameUnrecordedSession reads the listing again and keeps the review unless
// it still holds in the instance exactly what was found before the question:
// the one session rec now names, or none.
func (d *discarder) sameUnrecordedSession(rec watch.StagedRecord) keepWhy {
	sessions, why := sessionsInReview(d.ctx, rec)
	if why.Reason != "" {
		return why
	}
	if rec.SessionID == "" && len(sessions) == 0 {
		return keepWhy{}
	}
	if len(sessions) == 1 && sessions[0].SessionID == rec.SessionID && sessions[0].ID == rec.ShortID {
		return keepWhy{}
	}
	return failedWhy(noSessionID + ", and the sessions Claude Code lists in its instance changed while discard ran; run discard again")
}

// savedReapKey is the reap key in the --settings document Claude Code saved
// with sessionID's job, or "" when it can't be read or holds none.
func savedReapKey(jobsDir, sessionID string) string {
	opts, err := readSavedOptionsFunc(jobsDir, sessionID)
	if err != nil {
		return ""
	}
	for i, opt := range opts {
		name, value, joined := strings.Cut(opt, "=")
		if name != "--settings" {
			continue
		}
		if !joined {
			if i+1 >= len(opts) {
				return ""
			}
			value = opts[i+1]
		}
		var doc struct {
			Env map[string]string `json:"env"`
		}
		if json.Unmarshal([]byte(value), &doc) != nil {
			return ""
		}
		return doc.Env[config.ReapKeyEnv]
	}
	return ""
}

// jobDirInInstance is a job directory whose session ran in the instance or
// below it, or "" when there is none. An entry whose state can't be read
// names no directory and is passed over; discard deletes none of them.
func jobDirInInstance(jobsRoot, instance string) string {
	entries, err := os.ReadDir(jobsRoot)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		dir := filepath.Join(jobsRoot, e.Name())
		if js, ok := jobstate.Decode(filepath.Join(dir, "state.json")); ok && rootedAt(js.Cwd, instance) {
			return dir
		}
	}
	return ""
}
