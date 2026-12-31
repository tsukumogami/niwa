package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// listClaudeSessionsOnce returns a lister that asks removalpass.ListClaudeSessionsFunc on
// its first call and hands every later call the same answer, error included,
// so the steps of one destroy that share it list Claude Code's sessions at most
// once. The call carries cc, so claude runs from cc's checked empty directory.
func listClaudeSessionsOnce(cc *removalpass.ClaudeCalls) removalpass.ClaudeSessionLister {
	var (
		done bool
		rows []removalpass.ClaudeSessionRow
		err  error
	)
	return func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		if !done {
			done = true
			if cc != nil {
				ctx = removalpass.WithClaudeCalls(ctx, cc)
			}
			rows, err = removalpass.ListClaudeSessionsFunc(ctx)
		}
		return rows, err
	}
}

// newClaudeCalls makes the removalpass.ClaudeCalls for one destroy or retask in the
// workspace at root: the jobs root resolved once through
// removal.ResolveJobsRoot, and, on the first claude call, its own scratch
// directory under ~/.niwa/w-<key>/scratch/. close removes that directory.
func newClaudeCalls(root string) *removalpass.ClaudeCalls {
	home, homeErr := os.UserHomeDir()
	cc := &removalpass.ClaudeCalls{Home: home, Root: root, Owned: true}
	if homeErr != nil {
		cc.JobsErr = fmt.Errorf("the home directory can't be resolved: %v", homeErr)
	} else {
		cc.JobsRoot, cc.JobsErr = removal.ResolveJobsRoot(os.LookupEnv, home)
	}
	return cc
}

// destroyVetRefusal is the error destroy stops with when a job directory
// fails its vet, or the session records that lead to one can't be read: the
// failure's text, bounded, then the way out it names, with its answer.
func destroyVetRefusal(err error) error {
	answer := removalpass.VetAnswer(err)
	if errors.Is(err, errSessionStoreUnread) {
		answer = clidoc.AnswerCouldNotCheck
	}
	return removalpass.WithAnswer(fmt.Errorf("nothing was destroyed: %s%s", removal.ScrubEvidence(err.Error(), 400), removalpass.VetRemedy(err)), answer)
}

// newHandFinisher makes what removes the job directories Claude Code leaves
// behind in the workspace at root, for a destroy. waive is --force. close
// removes the removal environment it runs git in.
func newHandFinisher(cc *removalpass.ClaudeCalls, root string, waive bool) (f *removalpass.JobDirFinisher, close func()) {
	env := removalpass.NewRemovalEnv(root, cc.Home, os.Getenv("PATH"))
	return &removalpass.JobDirFinisher{Calls: cc, WorkspaceRoot: root, Policy: handPolicy(root, env), Waive: waive}, env.Close
}

// destroyLeftSessions is the mapped sessions of instanceDirs that Claude Code
// no longer lists and whose job directory is still there, under the cleaned
// path of the instance each is mapped to. claude rm has nothing to remove
// them by, so destroy removes the directory itself: each one is shown to be
// the session's and vetted here, and the first that fails is the error. So is
// a session store that can't be read (errSessionStoreUnread), since a
// directory left behind would go unseen. A listing that can't be read gives
// none, and removeOwningSessionsListed then leaves the directories and names
// them; a process that uses one is still an error, since the instance goes.
func destroyLeftSessions(ctx context.Context, f *removalpass.JobDirFinisher, instanceDirs []string, list removalpass.ClaudeSessionLister) (map[string][]removalpass.ClaudeSessionRow, error) {
	left := map[string][]removalpass.ClaudeSessionRow{}
	owners, err := owningClaudeMappings(f.WorkspaceRoot, instanceDirs)
	if err != nil {
		return nil, err
	}
	if len(owners) == 0 {
		return left, nil
	}
	rows, err := list(ctx)
	if err != nil {
		return left, f.CheckProcesses(ctx, owners)
	}
	for _, dir := range instanceDirs {
		dir = filepath.Clean(dir)
		found, err := f.LeftSessions(removalpass.ClaudeOwners(owners, []string{dir}), rows)
		if err != nil {
			return nil, err
		}
		// The instance's registered helpers don't keep a directory, and the
		// check reads them from the unit.
		check := *f
		check.Unit = removal.Unit{Name: filepath.Base(dir), InstancePath: dir}
		for _, s := range found {
			if _, err := check.Check(ctx, s); err != nil {
				return nil, err
			}
		}
		left[dir] = found
	}
	return left, nil
}

// refuseRecordsLeftWithRoot refuses to remove the workspace root while a
// session record goes with it that is the last thing leading to a job
// directory: one whose session Claude Code no longer lists. A reap keeps such
// a record when its instance is gone and it couldn't remove the directory. The
// directory isn't judged or removed here; the error names the command that
// does both, and --keep-session for a directory that command keeps too.
// handled are the records whose directories the caller sees to
// itself, and next is the destroy to run after the cleanup. A session store, a
// jobs root or a listing that can't be read refuses too, the listing only once
// a directory is found. A single damaged record doesn't: see damagedRecords.
func refuseRecordsLeftWithRoot(ctx context.Context, f *removalpass.JobDirFinisher, handled []workspace.SessionMapping, list removalpass.ClaudeSessionLister, next string) error {
	unknown := func(err error) error {
		return removalpass.WithAnswer(fmt.Errorf("the workspace was kept: whether a session record in it still leads to a job directory is unknown: %w; run %s again once that is settled, or run %s --keep-session, which removes the workspace and leaves any such directory with nothing leading to it", err, next, next), clidoc.AnswerCouldNotCheck)
	}
	mappings, err := workspace.ListSessionMappings(f.WorkspaceRoot)
	if err != nil {
		return unknown(err)
	}
	var rows []removalpass.ClaudeSessionRow
	listed := false
	for _, m := range mappings {
		isHandled := slices.ContainsFunc(handled, func(h workspace.SessionMapping) bool { return h.SessionID == m.SessionID })
		if isHandled || !removalpass.ObservedAgentMapping(m.Agent) {
			continue
		}
		dir, err := f.Find(m.SessionID)
		if err != nil {
			return unknown(err)
		}
		if dir == "" {
			continue
		}
		if !listed {
			if rows, err = list(ctx); err != nil {
				return unknown(fmt.Errorf("Claude Code's sessions could not be listed, and session %s's job directory %s is still there: %s", m.SessionID, dir, removal.ScrubEvidence(err.Error(), 400)))
			}
			listed = true
		}
		if slices.ContainsFunc(rows, func(r removalpass.ClaudeSessionRow) bool { return r.SessionID == m.SessionID }) {
			continue
		}
		return removalpass.WithAnswer(fmt.Errorf("the workspace was kept: session %s's job directory %s is still there, and only its session record in the workspace leads to it; remove it with niwa cleanup %s, then run %s again, or run %s --keep-session, which removes the workspace and leaves the directory for you to remove by hand", m.SessionID, dir, m.SessionID, next, next), clidoc.AnswerHeld)
	}
	return nil
}

// damagedRecords is why each session record of a workspace that couldn't be
// read or parsed when its removal began couldn't, or why none could. One that
// may name an instance still there has kept the workspace by then
// (removalpass.UnreadMayName); the others go with it, and niwa never removes a job
// directory on such a record's word. report names the directories, since nothing
// else leads to them afterwards.
type damagedRecords []error

// readDamagedRecords reads the damaged session records of the workspace at
// root.
func readDamagedRecords(root string) damagedRecords {
	_, unread, err := workspace.ReadSessionStore(root)
	if err != nil {
		return damagedRecords{err}
	}
	return unread
}

// report prints one line for each record whose session's job directory is
// still there, found by the session id the record's file is named by, and one
// for each where niwa can't tell. Only a record whose session left none prints
// nothing.
func (d damagedRecords) report(out io.Writer, cc *removalpass.ClaudeCalls) {
	f := &removalpass.JobDirFinisher{Calls: cc}
	for _, e := range d {
		why := removal.ScrubEvidence(e.Error(), 400)
		var rec *workspace.UnreadRecordError
		if !errors.As(e, &rec) {
			fmt.Fprintf(out, "niwa: whether a session left a job directory is unknown: %s\n", why)
			continue
		}
		id := strings.TrimSuffix(rec.File, ".json")
		if !workspace.ValidSessionID(id) {
			fmt.Fprintf(out, "niwa: whether a session left a job directory is unknown: its record's file name is no session id, and the record couldn't be read: %s\n", why)
			continue
		}
		dir, err := f.Find(id)
		switch {
		case err != nil:
			fmt.Fprintf(out, "niwa: whether session %s left a job directory is unknown: %s; its session record couldn't be read either: %s\n", id, removal.ScrubEvidence(err.Error(), 400), why)
		case dir != "":
			fmt.Fprintf(out, "niwa: left session %s's job directory %s, because its session record couldn't be read: %s\n", id, dir, why)
		}
	}
}

// destroySessions is the sessions destroy will pass to claude rm: every
// mapped Claude session of instanceDirs that the listing holds, stopped. A
// listing or a session store that can't be read passes no session to claude
// rm, so it gives none; removeOwningSessionsListed reports it.
func destroySessions(ctx context.Context, workspaceRoot string, instanceDirs []string, list removalpass.ClaudeSessionLister) []removalpass.ClaudeSessionRow {
	remove, _ := destroySessionsByInstance(ctx, workspaceRoot, instanceDirs, list)
	return remove
}

// nameSessions names the sessions a destroy of instanceDir removes with it when
// there are several, before anything goes: whoever asked may know of one only.
func nameSessions(w io.Writer, instanceDir string, sessions []removalpass.ClaudeSessionRow) {
	if len(sessions) < 2 {
		return
	}
	names := make([]string, 0, len(sessions))
	for _, s := range sessions {
		names = append(names, otherSession(s.SessionID))
	}
	fmt.Fprintf(w, "niwa: %d sessions use %s, and destroying it removes each of them: %s\n", len(names), removalpass.SanitizeRemovalGateText(filepath.Base(instanceDir), 80), strings.Join(names, ", "))
}

// destroySessionsByInstance is destroySessions, and the same sessions again
// under the cleaned path of the instance each is mapped to. Both come from one
// read of the session store, so every session is under one of instanceDirs. A
// second read for one instance could fail, and an instance whose sessions
// can't be read looks like one that has none.
func destroySessionsByInstance(ctx context.Context, workspaceRoot string, instanceDirs []string, list removalpass.ClaudeSessionLister) ([]removalpass.ClaudeSessionRow, map[string][]removalpass.ClaudeSessionRow) {
	owners, err := owningClaudeMappings(workspaceRoot, instanceDirs)
	if err != nil {
		return nil, nil
	}
	return ownedSessions(ctx, owners, list)
}

// ownedSessions is destroySessionsByInstance for mappings already read.
func ownedSessions(ctx context.Context, owners []workspace.SessionMapping, list removalpass.ClaudeSessionLister) ([]removalpass.ClaudeSessionRow, map[string][]removalpass.ClaudeSessionRow) {
	if len(owners) == 0 {
		return nil, nil
	}
	rows, err := list(ctx)
	if err != nil {
		return nil, nil
	}
	remove, _ := removalpass.ListedRemovals(owners, rows)
	dirs := make(map[string]string, len(owners))
	for _, m := range owners {
		dirs[m.SessionID] = filepath.Clean(m.InstancePath)
	}
	byInstance := map[string][]removalpass.ClaudeSessionRow{}
	for _, s := range remove {
		dir := dirs[s.SessionID]
		byInstance[dir] = append(byInstance[dir], s)
	}
	return remove, byInstance
}

// destroySessionsUnchanged refuses unless the sessions destroy would pass to
// claude rm are still chosen, the ones whose job directories it judged. It
// runs after the last judgment and before the first removal, --force
// included: the mappings are read again and, when a session is to go, Claude
// Code's sessions are listed again too. list is the listing chosen came from.
// Mappings that can't be read refuse too. force, for one instance, lets that
// pass when no session was chosen, as it does the same failure in the preflight.
func destroySessionsUnchanged(ctx context.Context, workspaceRoot string, instanceDirs []string, list removalpass.ClaudeSessionLister, chosen []removalpass.ClaudeSessionRow, force bool) error {
	again := func(list removalpass.ClaudeSessionLister) error {
		owners, err := owningClaudeMappings(workspaceRoot, instanceDirs)
		if err != nil {
			if force && len(chosen) == 0 {
				return nil
			}
			return removalpass.WithAnswer(fmt.Errorf("nothing was destroyed: before the first removal, destroy %w; run niwa destroy again", err), clidoc.AnswerCouldNotCheck)
		}
		now, _ := ownedSessions(ctx, owners, list)
		if !sameSessions(chosen, now) {
			return removalpass.WithAnswer(errors.New("nothing was destroyed: the sessions to remove changed while destroy ran; run niwa destroy again"), clidoc.AnswerHeld)
		}
		return nil
	}
	if err := again(list); err != nil || len(chosen) == 0 {
		return err
	}
	rows, err := removalpass.ListClaudeSessionsFunc(ctx)
	if err != nil {
		return removalpass.WithAnswer(fmt.Errorf("nothing was destroyed: Claude Code's sessions could not be listed again before the first removal: %s; run niwa destroy again", removal.ScrubEvidence(err.Error(), 400)), clidoc.AnswerCouldNotCheck)
	}
	return again(func(context.Context) ([]removalpass.ClaudeSessionRow, error) { return rows, nil })
}

// sameSessions reports whether a and b hold the same sessions under the same
// short ids, in any order. Neither holds a session twice.
func sameSessions(a, b []removalpass.ClaudeSessionRow) bool {
	if len(a) != len(b) {
		return false
	}
	for _, s := range a {
		if !holdsSession(b, s) {
			return false
		}
	}
	return true
}

// holdsSession reports whether rows holds s's session under s's short id.
func holdsSession(rows []removalpass.ClaudeSessionRow, s removalpass.ClaudeSessionRow) bool {
	return slices.ContainsFunc(rows, func(r removalpass.ClaudeSessionRow) bool { return r.SessionID == s.SessionID && r.ID == s.ID })
}

// removeOwningSessions removes the Claude Code background sessions that own
// the given instances, so destroying an instance doesn't leave its session
// listed in the agents view against a directory that no longer exists.
//
// An instance's owners are the sessions the workspace's session store maps to
// it (written by the SessionStart hook and by dispatch). Every mapping that
// names the instance counts, not only the newest: each dispatch into an
// instance writes one, and an older session is just as stale a row once the
// directory is gone. A session started by hand inside an instance has no
// mapping and is never touched.
//
// This lives here rather than in workspace.DestroyInstance because it needs
// the workspace root, for the session store, and because the reaper calls
// DestroyInstance too: the reaper only reclaims an instance once its session
// is already gone, so it has nothing for this step to do.
//
// For each owner:
//   - gone from `claude agents` already: its job directory is removed if it is
//     still there (removeOwningSessionsListed), the workspace's on-reap command
//     runs for it, and its mapping is deleted once that succeeds;
//   - still running (a live process): it is kept, with its mapping, and the
//     line says how to remove it once it stops. destroy never stops a
//     session, and runs no command for one it kept;
//   - otherwise: `claude rm <id>` removes it, then the on-reap command runs
//     and the mapping is deleted once that succeeds. Claude Code keeps the
//     transcript, so the line names the resume command. A failed removal runs
//     no command and keeps the mapping.
//
// A failed or timed-out on-reap run keeps the mapping, and the next reap that
// finds the session gone runs the command again (see removalpass.OnReapStep).
//
// Every other failure is reported and swallowed, the same contract as destroy's
// plugin-record and trust cleanup: by the time this runs the user has asked
// for the instance to go and niwa's unpushed-work check has passed, so a
// leftover session never blocks the teardown. Callers run it before the
// instance directory is removed. Destroying one instance runs it after the
// worktrees inside the instance are removed: they go first, through the
// no-follow walk, so a session is never removed ahead of a worktree removal
// that could still stop the destroy.
func removeOwningSessions(reporter *workspace.Reporter, workspaceRoot string, instanceDirs []string) {
	cc := newClaudeCalls(workspaceRoot)
	defer cc.Close()
	ctx := removalpass.WithClaudeCalls(context.Background(), cc)
	finisher, closeFinisher := newHandFinisher(cc, workspaceRoot, false)
	defer closeFinisher()
	list := listClaudeSessionsOnce(cc)
	chosen := destroySessions(ctx, workspaceRoot, instanceDirs, list)
	_, settle, err := removeOwningSessionsListed(ctx, reporter, workspaceRoot, instanceDirs, list, chosen, finisher, false)
	if err != nil {
		reporter.Warn("%v", err)
	}
	settleRemovedSessions(workspaceRoot, reporter.Writer(), settle, false)
}

// settleRemovedSessions runs the workspace's on-reap command for each session
// whose agent entry is gone and then settles its record: the record is
// deleted once the command succeeds, and a failed command keeps it for the
// next reap. It runs after the instance's directory is removed, on every
// route, so a command that looks at the instance's path sees it gone.
//
// It reports whether a command was started, which is false when the workspace
// declares none. rootGoes is as for removeOwningSessionsListed.
func settleRemovedSessions(workspaceRoot string, out io.Writer, mappings []workspace.SessionMapping, rootGoes bool) bool {
	if len(mappings) == 0 {
		return false
	}
	onReap := removalpass.NewOnReapStep(workspaceRoot, out)
	onReap.RootGoes = rootGoes
	for _, m := range mappings {
		onReap.Settle(m)
	}
	return onReap.Ran
}

// removeOwningSessionsListed is removeOwningSessions reading the sessions
// through list, so a destroy whose preflight already listed them doesn't ask
// Claude Code twice. Each claude rm gets ctx, which carries the removalpass.ClaudeCalls
// it runs with; a failure, the job-directory vet's included, is reported
// with its reason scrubbed and keeps the session and its mapping.
//
// judged is the sessions whose job directories destroy judged. One mapped
// since is kept with its mapping: its job directory goes with it, and nothing
// read what it holds.
//
// A job directory that is still there once the session's agent entry is gone,
// because Claude Code left it or because the entry went earlier, is removed by
// finisher. When it can't be, the error names it and nothing further is
// removed: the caller keeps the instance and the session records, which are
// what still leads to the directory.
//
// The on-reap command and the record's deletion are not run here: the sessions
// whose agent entry is gone are returned in settle, and the caller runs
// settleRemovedSessions once the instance directory is gone.
//
// rootGoes says the workspace root is meant to go after this step (niwa
// destroy --workspace), which would take the kept mappings and the on-reap
// configuration with it. Whether it does go is known only once the root's
// removal has run, so for a running session kept here nothing is said about
// its on-reap command: its id is returned instead, and the caller tells
// each one with reportKeptOnReap once it knows. With it, a session store that
// can't be read is an error; without it, a warning.
func removeOwningSessionsListed(ctx context.Context, reporter *workspace.Reporter, workspaceRoot string, instanceDirs []string, list removalpass.ClaudeSessionLister, judged []removalpass.ClaudeSessionRow, finisher *removalpass.JobDirFinisher, rootGoes bool) (keptRunning []string, settle []workspace.SessionMapping, err error) {
	owners, err := owningClaudeMappings(workspaceRoot, instanceDirs)
	if err != nil {
		if rootGoes {
			return nil, nil, err
		}
		reporter.Warn("%v; left any Claude sessions these instances own in place", err)
		return nil, nil, nil
	}
	if len(owners) == 0 {
		return nil, nil, nil
	}

	rows, err := list(ctx)
	if err != nil {
		reporter.Warn("could not check the Claude sessions these instances own (%v); left them in place", err)
		// Only a forced destroy of one instance gets here: the check before
		// any removal refuses every other one on this listing.
		for _, m := range owners {
			dir, err := finisher.Find(m.SessionID)
			if err != nil {
				reporter.Warn("could not look for their job directories (%v)", err)
				break
			}
			if dir != "" {
				reporter.Warn("the job directory of Claude session %s is still at %s", m.SessionID, dir)
			}
		}
		return nil, nil, nil
	}
	byID := make(map[string]removalpass.ClaudeSessionRow, len(rows))
	for _, r := range rows {
		if r.SessionID != "" {
			byID[r.SessionID] = r
		}
	}

	// The on-reap command runs from the workspace root, which outlives the
	// instance directory, after each removal that succeeded and for each
	// session already gone. The mapping is deleted only once it succeeds; a
	// failed run keeps it for the next reap. destroy itself never retries one.
	onReap := removalpass.NewOnReapStep(workspaceRoot, reporter.Writer())
	for _, m := range owners {
		f := *finisher
		f.Unit = removal.Unit{Name: filepath.Base(m.InstancePath), InstancePath: m.InstancePath}
		row, listed := byID[m.SessionID]
		if !listed {
			// Already deleted from the agents view; only the mapping is left,
			// and its job directory when Claude Code didn't take that along.
			row = removalpass.MappedSessionRow(m.SessionID)
			dir, err := f.Find(m.SessionID)
			if err == nil && dir != "" {
				err = f.Remove(ctx, row)
			}
			if err != nil {
				return keptRunning, settle, err
			}
			if dir != "" {
				reporter.Log("removed the job directory of Claude session %s, which was still there with its agent entry gone", row.ID)
			}
			settle = append(settle, m)
			continue
		}
		// The id comes from another program's output and becomes an argv
		// element, so a value that could read as a flag is refused.
		if !watch.IsSafeHandle(row.ID) {
			reporter.Warn("could not remove Claude session %s: claude reported an unusable id %q", m.SessionID, row.ID)
			continue
		}
		if row.Running() {
			reporter.Log("kept Claude session %s: it is still running; stop it with niwa stop %s, then remove it with niwa cleanup %s", row.ID, row.ID, row.ID)
			// The command never runs for a live session. The mapping stays,
			// so a later reap that finds the session removed runs it
			// (removalpass.SettleStoredMapping), unless the workspace root goes with
			// this destroy; stopping first lets destroy run it.
			switch {
			case !onReap.Declared():
			case rootGoes:
				keptRunning = append(keptRunning, row.ID)
			default:
				reportKeptOnReap(reporter, row.ID, false)
			}
			continue
		}
		if !holdsSession(judged, row) {
			reporter.Warn("kept Claude session %s: it was mapped to the instance after destroy read what its sessions hold; niwa cleanup %s removes it", row.ID, row.ID)
			continue
		}
		out, err := removalpass.RemoveClaudeSessionFunc(removalpass.WithRemovalSession(ctx, row.SessionID), row.ID)
		var left *removalpass.JobDirLeftError
		if errors.As(err, &left) {
			if err = f.Finish(ctx, row, left); err != nil {
				return keptRunning, settle, err
			}
			reporter.Log("removed the job directory Claude Code left of session %s", row.ID)
		}
		if removal.VetInUse(err) {
			// A process came to use the job directory after the vet before
			// the first removal. It may still need the instance as well.
			return keptRunning, settle, fmt.Errorf("Claude session %s was kept: %w", row.ID, err)
		}
		if err != nil {
			reporter.Warn("could not remove Claude session %s: %s; niwa cleanup %s retries the removal", row.ID, removal.ScrubEvidence(removalpass.FirstLine(out, err), 400), row.ID)
			continue
		}
		reporter.Log("removed Claude session %s; its transcript is kept: niwa resume %s", row.ID, m.SessionID)
		settle = append(settle, m)
	}
	return keptRunning, settle, nil
}

// reportKeptOnReap tells when the on-reap command runs for a running session
// destroy kept. rootGone is true only once the workspace root has actually
// been removed, taking the session's record and the configuration with it;
// a root that was kept leaves the record for a later reap, as any other
// destroy does.
func reportKeptOnReap(reporter *workspace.Reporter, id string, rootGone bool) {
	if rootGone {
		reporter.Log("on-reap will not run for session %s: its record went with the workspace root; to have destroy run it, stop the session first with niwa stop %s, then destroy", id, id)
		return
	}
	reporter.Log("on-reap runs for session %s at a later niwa reap, once it is removed; to have destroy run it, stop the session first with niwa stop %s, then destroy", id, id)
}

// settleSessionRecord is niwa cleanup's settle of the one session record it
// removes, after the session's agent entry and its instance are gone: the
// workspace's on-reap command runs for it, and the record is deleted once
// that succeeds, as destroy settles each session it removes. It reports
// whether the record is gone afterwards; a record kept for a later reap
// reads false. out takes the command's output and every warning line.
func settleSessionRecord(workspaceRoot string, out io.Writer, m workspace.SessionMapping) bool {
	removalpass.NewOnReapStep(workspaceRoot, out).Settle(m)
	_, err := workspace.ReadSessionMapping(workspaceRoot, m.SessionID)
	return errors.Is(err, fs.ErrNotExist)
}

// owningClaudeMappings returns the Claude session mappings that name one of
// instanceDirs. Mappings for another agent are left out: only Claude Code has
// the background-session row this removes. An error is an errSessionStoreUnread.
func owningClaudeMappings(workspaceRoot string, instanceDirs []string) ([]workspace.SessionMapping, error) {
	mappings, err := workspace.ListSessionMappings(workspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("%w (%s)", errSessionStoreUnread, removal.ScrubEvidence(err.Error(), removalpass.UnitEvidenceMax))
	}
	return removalpass.ClaudeOwners(mappings, instanceDirs), nil
}

// errSessionStoreUnread is why destroy doesn't know which sessions own the
// instances.
var errSessionStoreUnread = errors.New("could not read the session store")

// removalpass.FirstLine returns the first non-empty line of a command's output, falling
// back to the error when the command printed nothing.
// claudeRemovalFailed is, in niwa's own words, why a call to Claude Code's
// removal failed: niwa's job-directory vet, which stopped it before any
// call; niwa's own refusal to make the call; the job directory a call that
// reported success left; or the exit status the call ended with. Claude
// Code's output and error text are never quoted, since either can carry what
// the session held.
func claudeRemovalFailed(err error) string {
	var ve *removal.VetError
	if errors.As(err, &ve) {
		return "niwa's check of its job directory refused it, so Claude Code's removal didn't run: " + removal.ScrubEvidence(ve.Reason, 400)
	}
	var rr *removalpass.ClaudeRemovalRefusal
	if errors.As(err, &rr) {
		return rr.Cause
	}
	var left *removalpass.JobDirLeftError
	if errors.As(err, &left) {
		return left.Error()
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() >= 0 {
		return fmt.Sprintf("Claude Code's removal failed on it, exiting with status %d", ee.ExitCode())
	}
	return "Claude Code's removal failed on it"
}
