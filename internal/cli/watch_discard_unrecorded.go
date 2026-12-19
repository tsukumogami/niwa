package cli

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/jobstate"
	"github.com/tsukumogami/niwa/internal/removal"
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
			defer cc.close()
			ctx = withClaudeCalls(r.cmd.Context(), cc)
		}
		row.refused = keptForListedSessions(ctx, root, row.rec)
	}
}

// keptForListedSessions is why a review whose record holds no session id is
// kept: a session is listed in its instance or below it, stopped ones
// included, or the listing couldn't be read in full.
func keptForListedSessions(ctx context.Context, root string, rec watch.StagedRecord) keepWhy {
	sessions, why := sessionsInReview(ctx, rec)
	if why.Reason != "" || len(sessions) == 0 {
		return why
	}
	named, wayOut := sessionsAtStake(root, rec.InstancePath, sessions)
	return heldWhy(noSessionID + ", and niwa can't prove which session Claude Code lists in its instance is the review's: " + named + "; " + wayOut + ", then run discard again")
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
			return nil, failedWhy(noSessionID + ", and Claude Code lists session " + listedID(row) + " with no directory niwa can read, so it may be the review's")
		}
	}
	return sessionsRootedAtInstance(rows, rec.InstancePath, ""), keepWhy{}
}

// listedID names a listed session by its id, or by its short id when the
// listing gives none.
func listedID(row claudeSessionRow) string {
	if row.SessionID == "" {
		return safeText(row.ID)
	}
	return safeText(row.SessionID)
}

// sessionsAtStake names each session with its job directory and what niwa
// found in it, and gives the way to remove them by hand. Claude Code deletes
// a removed session's job directory and asks about nothing in it, so where
// one holds work, or niwa couldn't tell, the way out is to save that first.
func sessionsAtStake(root, instance string, sessions []claudeSessionRow) (named, wayOut string) {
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
	wayOut = "remove " + them + " in claude agents"
	if len(save) > 0 {
		wayOut = "removing a session in claude agents deletes its job directory, so first save what you want to keep from " +
			strings.Join(save, " and ") + ", and only after that " + wayOut
	}
	return strings.Join(names, "; "), wayOut
}

// jobDirProblem is the job directory s would lose with its removal, as text to
// print, and what is wrong with deleting it: the work the removal rule finds
// there, or why niwa couldn't tell. Both are empty when there is no directory,
// and problem alone when it holds nothing the rule keeps.
func jobDirProblem(root, instance string, s claudeSessionRow) (dir, problem string) {
	const unknown = "niwa couldn't check it for unpushed work: "
	jobsRoot, err := passJobsRoot()
	if err != nil {
		return "its job directory", unknown + removal.ScrubEvidence(jobsRootReason(err), 400)
	}
	entries, err := os.ReadDir(jobsRoot)
	if errors.Is(err, fs.ErrNotExist) {
		return "", ""
	}
	if err != nil {
		return "its job directory in " + safeText(jobsRoot), unknown + errText(err)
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
	checks, err := judgeListedJobDir(root, instance, found[0])
	if err != nil {
		return safeText(found[0]), unknown + errText(err)
	}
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

// judgeListedJobDir asks the removal rule about one job directory alone and
// returns every check that keeps it. An empty directory stands in for the
// instance, so no finding about the instance is mixed in and a check that
// couldn't run counts. instance is read only for a keep record, next to which
// the rule counts job scratch as unique. It reads the job directory and
// changes nothing in it.
func judgeListedJobDir(root, instance, jobDir string) ([]removal.Check, error) {
	empty, err := os.MkdirTemp("", "niwa-discard-")
	if err != nil {
		return nil, err
	}
	defer os.Remove(empty)
	cfg, cfgErr := loadWorkspaceConfig(root)
	env := newRemovalEnv(root, userHomeDir(), os.Getenv("PATH"))
	defer env.Close()
	policy := removalPolicy(cfg, env)
	policy.ConfigError = cfgErr
	policy.Now = time.Now()
	if _, err := os.Lstat(filepath.Join(instance, filepath.FromSlash(removal.KeepRecordPath))); !errors.Is(err, fs.ErrNotExist) {
		policy.JobScratchUnique = true
	}
	ctx, cancel := context.WithTimeout(context.Background(), passDeadline)
	defer cancel()
	return removal.EvaluateHand(ctx, removal.Unit{Name: filepath.Base(instance), InstancePath: empty, JobDir: jobDir}, policy).Checks, nil
}

// jobDirsOfInstance is every job directory whose session ran in the instance
// or below it. An entry whose state can't be read names no directory and is
// passed over.
func jobDirsOfInstance(jobsRoot, instance string) []string {
	entries, err := os.ReadDir(jobsRoot)
	if err != nil {
		return nil
	}
	var dirs []string
	for _, e := range entries {
		dir := filepath.Join(jobsRoot, e.Name())
		if js, ok := jobstate.Decode(filepath.Join(dir, "state.json")); ok && rootedAt(js.Cwd, instance) {
			dirs = append(dirs, dir)
		}
	}
	return dirs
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
