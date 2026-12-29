package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A staged review's record holds no session id when the capture after its
// launch missed. niwa can't prove which session Claude Code lists in the
// instance is then the review's: a person can start one there with the
// review's own saved options. So niwa watch discard stops and removes none. It
// keeps the review while any session is listed there, names each one, and says
// what its job directory holds, since removing a session by hand deletes that
// directory with nothing asking about its work. Once none is listed, discard
// goes on through the rest of its checks and steps.

const noSessionID = "its record holds no session id"

// unrecordedNote says before the question that no session goes with the review.
const unrecordedNote = noSessionID + ", and Claude Code lists no session in its instance"

// withoutSessionID reports whether rec is a review whose session id isn't
// known. A document session's record is never one: discardWhy refuses it.
func withoutSessionID(rec watch.StagedRecord) bool {
	return !rec.IsDocument() && rec.SessionID == ""
}

// findUnrecordedSessions refuses each review in rows whose record holds no
// session id while a session is listed in its instance, so the list and the
// answer name it before anything is asked.
func (r *discardRun) findUnrecordedSessions(root string, rows []discardRow) {
	var ctx context.Context
	for i := range rows {
		row := &rows[i]
		if row.refused.Reason != "" || !withoutSessionID(row.rec) {
			continue
		}
		if ctx == nil {
			cc := newClaudeCalls(root)
			defer cc.Close()
			ctx = removalpass.WithClaudeCalls(r.cmd.Context(), cc)
		}
		row.refused = keptForListedSessions(ctx, root, row.rec)
		if row.refused.Reason == "" && r.cmd != nil {
			fmt.Fprintf(r.cmd.ErrOrStderr(), "niwa watch: warning: %s (handle %s): %s, so discard can't ask whether another program has that session open\n",
				stagedLabel(row.rec), safeText(row.handle), noSessionID)
		}
	}
}

// keptForListedSessions is why a review whose record holds no session id is
// kept: a session is listed in its instance or below it, stopped ones
// included, or the listing couldn't be read in full.
func keptForListedSessions(ctx context.Context, root string, rec watch.StagedRecord) removalpass.KeepWhy {
	sessions, unread := sessionsInReview(ctx, rec)
	if unread != "" {
		return removalpass.FailedWhy(noSessionID + ", and " + unread)
	}
	if len(sessions) == 0 {
		return removalpass.KeepWhy{}
	}
	named, wayOut := sessionsAtStake(root, rec.InstancePath, sessions)
	return removalpass.HeldWhy(noSessionID + ", and niwa can't prove which session Claude Code lists in its instance is the review's: " + named + "; " + wayOut + ", then run discard again")
}

// sessionsInReview is every session Claude Code lists in the review's
// instance or below it, stopped ones included. unread is why niwa can't tell,
// empty when it can: the listing can't be read in full, or it has a session
// with no directory niwa can place, which could be in the instance.
func sessionsInReview(ctx context.Context, rec watch.StagedRecord) (sessions []removalpass.ClaudeSessionRow, unread string) {
	rows, err := removalpass.ListClaudeSessionsFunc(ctx)
	if err != nil {
		return nil, "Claude Code's sessions could not be listed: " + removal.ScrubEvidence(err.Error(), 400)
	}
	for _, row := range rows {
		if !filepath.IsAbs(row.Cwd) {
			return nil, "Claude Code lists session " + listedID(row) + " with no directory niwa can read, so it may be the review's"
		}
		if err := removalpass.UnplacedDirectory(row.Cwd, rec.InstancePath); err != nil {
			return nil, "Claude Code lists session " + listedID(row) + " in a directory niwa can't resolve, so it may be the review's (" + removal.ScrubEvidence(err.Error(), 400) + ")"
		}
	}
	return removalpass.SessionsRootedAtInstance(rows, rec.InstancePath, ""), ""
}

// listedID names a listed session by its id, or by its short id when the
// listing gives none.
func listedID(row removalpass.ClaudeSessionRow) string {
	if row.SessionID == "" {
		return safeText(row.ID)
	}
	return safeText(row.SessionID)
}

// sessionsAtStake names each session with its job directory and what niwa
// found in it, and gives the way to remove them by hand. Claude Code deletes
// a removed session's job directory and asks about nothing in it, so where
// one holds work, or niwa couldn't tell, the way out is to save that first.
func sessionsAtStake(root, instance string, sessions []removalpass.ClaudeSessionRow) (named, wayOut string) {
	var names, save []string
	for _, s := range sessions {
		dir, problem := jobDirProblem(root, instance, s)
		found := problem
		switch {
		case problem != "":
			save = append(save, dir)
		case dir == "":
			dir, found = "no job directory", "nothing to lose there"
		default:
			found = "no unpushed work found there"
		}
		names = append(names, "session "+listedID(s)+" ("+dir+": "+found+")")
	}
	them := "that session"
	if len(sessions) > 1 {
		them = "those sessions"
	}
	wayOut = "remove " + them + " in Claude Code's agent view"
	if len(save) > 0 {
		wayOut = "removing a session in Claude Code's agent view deletes its job directory, so first save what you want to keep from " +
			strings.Join(save, " and ") + ", and only after that " + wayOut
	}
	return strings.Join(names, "; "), wayOut
}

// jobDirProblem is the job directory s would lose with its removal, as text to
// print, and what is wrong with deleting it: the work the removal rule finds
// there, or why niwa couldn't tell. Both are empty when there is no directory;
// only problem is empty when the directory holds nothing the rule keeps.
func jobDirProblem(root, instance string, s removalpass.ClaudeSessionRow) (dir, problem string) {
	const unknown = "niwa couldn't check it for unpushed work: "
	jobsRoot, err := passJobsRoot()
	if err != nil {
		return "its job directory", unknown + removal.ScrubEvidence(removalpass.JobsRootReason(err), 400)
	}
	entries, err := os.ReadDir(jobsRoot)
	if errors.Is(err, fs.ErrNotExist) {
		return "", ""
	}
	if err != nil {
		return "its job directory in " + safeText(jobsRoot), unknown + removalpass.ErrText(err)
	}
	// The directory is named by the session id, or by a leading slice of it.
	var found []string
	for _, e := range entries {
		if name := e.Name(); name == s.ID || (len(name) >= 8 && strings.HasPrefix(s.SessionID, name)) {
			found = append(found, filepath.Join(jobsRoot, name))
		}
	}
	switch {
	case len(found) == 0 && workspace.ValidSessionID(s.SessionID):
		return "", ""
	case len(found) == 0:
		return "its job directory in " + safeText(jobsRoot), unknown + "Claude Code lists it with no session id niwa can use"
	case len(found) > 1:
		return safeText(strings.Join(found, " and ")), unknown + "more than one directory matches the session"
	}
	checks := judgeListedJobDir(root, instance, s, found[0])
	if len(checks) == 0 {
		return safeText(found[0]), ""
	}
	held, _ := removal.ChecksHeldFailed(checks)
	lines := make([]string, len(checks))
	for i, c := range checks {
		lines[i] = removal.ScrubEvidence(c.Evidence, 400)
	}
	if held {
		return safeText(found[0]), "it holds work: " + strings.Join(lines, "; ")
	}
	return safeText(found[0]), unknown + strings.Join(lines, "; ")
}

// judgeListedJobDir asks the removal rule about the job directory of s alone,
// as cleanup and destroy do, and returns every check that keeps it. It takes
// off the label those commands print, since discard's line already names the
// session and the directory. It reads the job directory and changes nothing
// in it.
func judgeListedJobDir(root, instance string, s removalpass.ClaudeSessionRow, jobDir string) []removal.Check {
	env := removalpass.NewRemovalEnv(root, enginebase.HomeDir(), os.Getenv("PATH"))
	defer env.Close()
	j := removalpass.DoomedJobDir{Session: s, Dir: jobDir}
	checks := judgeJobDirsAlone(context.Background(), env, root, instance, []removalpass.DoomedJobDir{j}).Checks
	for i := range checks {
		checks[i].Evidence = strings.TrimPrefix(checks[i].Evidence, j.Label())
	}
	return checks
}

// noteLeftJobDirs records, for the result of a review whose record holds no
// session id, the job directories of sessions that ran in its instance. No
// session Claude Code lists owns them, so discard leaves them alone.
func (d *discarder) noteLeftJobDirs(rec watch.StagedRecord) {
	if jobsRoot, err := passJobsRoot(); err == nil {
		d.leftJobDirs = jobDirsOfInstance(jobsRoot, rec.InstancePath)
	}
}

// reportLeftJobDirs names the directories noteLeftJobDirs found, on the line a
// person reads and in the review's result.
func (r *discardRun) reportLeftJobDirs(rec watch.StagedRecord, dirs []string, res *clidoc.WatchDiscardReview) {
	if len(dirs) == 0 {
		return
	}
	for _, dir := range dirs {
		res.LeftJobDirs = append(res.LeftJobDirs, safeText(dir))
	}
	r.say(rec, "left in place, with nothing in it checked or deleted: job directory "+strings.Join(res.LeftJobDirs, ", ")+
		", of a session that ran in its instance and Claude Code no longer lists")
}
