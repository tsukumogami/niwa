package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// checkReset is an unforced reset's check of the instance, the one an
// unforced destroy runs: a running session or the pre-removal command keeps
// it (refuseStillNeeded), and so does work that isn't safe to lose or a check
// that couldn't run (judgeInstanceWork). Reset keeps the session records and
// passes nothing to claude rm, as destroy --keep-session does, so no
// session's job directory is at stake.
//
// The check doesn't read which commit a repository records for a submodule. A
// changed submodule pointer with nothing else to lose is let go, as destroy
// lets it go; the submodule's own repository is judged like any other.
//
// It runs under the instance's lock, which the caller holds, before reset
// refreshes the config, so an instance that must be kept is refused with
// nothing changed. What the refresh gives time for is judged again after it
// (judgeReset), so the work found here is not returned. The pre-removal
// command is asked here only, since a command that acts must not run twice for
// one reset: it is the one configured before the refresh, and a refresh that
// adds or changes it counts from the next removal.
func checkReset(ctx context.Context, w io.Writer, workspaceRoot, instanceDir string, cc *removalpass.ClaudeCalls) error {
	// A removal that stopped leaves staged remains reset doesn't finish: the
	// instance is kept, naming the command that does.
	if reason := removalpass.StagedRemainsReason(instanceDir); reason != "" {
		return removalpass.WithAnswer(fmt.Errorf("nothing was reset: %s", reason), clidoc.AnswerCouldNotCheck)
	}
	if err := refuseStillNeeded(w, verbReset, workspaceRoot, instanceDir, listClaudeSessionsOnce(cc), false); err != nil {
		return err
	}
	worktrees, _, err := judgeReset(ctx, w, workspaceRoot, instanceDir)
	if err != nil {
		return err
	}
	worktrees.Close()
	return nil
}

// judgeReset judges the work in the instance for an unforced reset, with a
// fresh reading of its worktrees and repositories. The worktrees it returns
// are the ones it judged, for the caller to read again right before it
// deletes; the caller closes them.
//
// It first refuses while a Claude Code process of the instance is running. One
// that is there now could commit after its repository is judged and exit before the
// last read (recheckReset), and nothing would show it. For the same reason an
// unforced reset never waits for a process: the judgment would age meanwhile.
func judgeReset(ctx context.Context, w io.Writer, workspaceRoot, instanceDir string) (*removalpass.DestroyWorktrees, instanceWork, error) {
	if err := checkClaudeExited(ctx, workspaceRoot, instanceDir, 0); err != nil {
		return nil, instanceWork{}, answerOr(fmt.Errorf("nothing was reset: %w", err), clidoc.AnswerCouldNotCheck)
	}
	worktrees := removalpass.NewDestroyWorktrees(ctx, workspaceRoot, instanceDir, false)
	worktrees.Verb = verbReset
	work, err := judgeInstanceWork(ctx, w, verbReset, workspaceRoot, instanceDir, worktrees, nil, false)
	if err != nil {
		worktrees.Close()
		return nil, instanceWork{}, err
	}
	return worktrees, work, nil
}

// resetRefused adds the way to force to a refusal of the check an unforced
// reset runs. While the session records can't be read, or one that may name the
// instance can't be read or placed, a forced reset refuses too, so the refusal
// is left as it is. The same goes for an instance niwa owes a wake, and for one
// a listed session without a session record was started for: the refusal says how
// a person ends that one.
func resetRefused(ctx context.Context, workspaceRoot, instanceDir string, err error) error {
	if mappings, unread, serr := workspace.ReadSessionStore(workspaceRoot); serr != nil || removalpass.UnownedWhy(mappings, unread, instanceDir) != "" {
		return err
	}
	if len(removalpass.OwedWakeItems(workspaceRoot, instanceDir)) > 0 {
		return err
	}
	if removalpass.UnrecordedSessionWhy(ctx, workspaceRoot, instanceDir) != "" {
		return err
	}
	return fmt.Errorf("%w\n%s", err, resetForceLine(filepath.Base(instanceDir)))
}

// resetForceLine is the line naming --force for the instance directory name:
// the command, or, when the name can't be pasted as it is, the subcommand and
// a note that no command is printed.
func resetForceLine(name string) string {
	const lead = "--force resets the instance anyway: it ends the sessions running in it, refusing if it can't, then deletes what it holds; from the workspace root: "
	if cmd, ok := removalpass.InstancePasteCommand("niwa reset", name, "--force"); ok {
		return lead + cmd
	}
	return lead + "niwa reset --force, naming the instance; " + removalpass.NoCommandNote
}

// sessionsRunningIn lists Claude Code's sessions now and reads which run in the
// instance, as the preflight does (removalpass.InstanceSessions).
func sessionsRunningIn(ctx context.Context, workspaceRoot, instanceDir string) ([]removalpass.RunningSession, []removalpass.PreflightItem) {
	mappings, unread, err := workspace.ReadSessionStore(workspaceRoot)
	return removalpass.InstanceSessions(mappings, unread, err, filepath.Clean(instanceDir), func() ([]removalpass.ClaudeSessionRow, error) {
		return removalpass.ListClaudeSessionsFunc(ctx)
	})
}

// recheckReset is what an unforced reset reads again after the flip to
// removing and before its first removal: the worktrees it judged, whether a
// session runs in the instance now, and whether a stopped one's process still
// does.
func recheckReset(ctx context.Context, workspaceRoot, instanceDir string, worktrees *removalpass.DestroyWorktrees) error {
	if err := worktrees.Recheck(ctx); err != nil {
		return answerOr(fmt.Errorf("nothing was reset: %w", err), clidoc.AnswerCouldNotCheck)
	}
	if why := removalpass.UnrecordedSessionWhy(ctx, workspaceRoot, instanceDir); why != "" {
		return removalpass.WithAnswer(fmt.Errorf("nothing was reset: %s", why), clidoc.AnswerCouldNotCheck)
	}
	if _, items := sessionsRunningIn(ctx, workspaceRoot, instanceDir); len(items) > 0 {
		return removalpass.WithAnswer(fmt.Errorf("nothing was reset: %s", items[0].Reason), items[0].Answer)
	}
	if err := checkClaudeExited(ctx, workspaceRoot, instanceDir, 0); err != nil {
		return answerOr(fmt.Errorf("nothing was reset: %w", err), clidoc.AnswerCouldNotCheck)
	}
	return nil
}

// checkClaudeExited is an error when a Claude Code process of one of the
// instance's sessions is running, or when that can't be read. It looks again
// every retaskSettlePoll until wait has passed; with no wait it looks once.
//
// Claude Code's session listing drops a stopped session's pid and status while
// its process may still be writing, so the listing alone can't say that
// nothing of a session is left: a reset run again after a stop that didn't
// settle would find no running session. So the processes themselves are read:
// one that runs Claude Code with its working directory in the instance
// (claudeProcessIn), and one anywhere else whose Claude Code record names a
// session of the instance (sessionProcess). A process the session started and
// left behind, such as a background shell, isn't one.
//
// Like the listing of running sessions (removalpass.InstanceSessions), it reads nothing
// for an instance no Claude session is mapped to, once every session record
// that might name the instance could be read.
func checkClaudeExited(ctx context.Context, workspaceRoot, instanceDir string, wait time.Duration) error {
	mappings, unread, err := workspace.ReadSessionStore(workspaceRoot)
	if err != nil {
		return fmt.Errorf("could not read the session store (%w)", err)
	}
	if why := removalpass.UnreadMayName(mappings, unread, instanceDir); why != "" {
		return removalpass.WithAnswer(errors.New(why), clidoc.AnswerCouldNotCheck)
	}
	owners := removalpass.ClaudeOwners(mappings, []string{filepath.Clean(instanceDir)})
	if len(owners) == 0 {
		return nil
	}
	env := removal.NewProcessEnv(os.Getenv("PATH"), workspaceRoot)
	deadline := time.Now().Add(wait)
	for {
		procs := removalpass.ListProcessesFunc(ctx, env)
		if procs == nil {
			return errors.New("could not list the running processes to check that no session's process is left")
		}
		if procs.Err != nil {
			return fmt.Errorf("could not list the running processes to check that no session's process is left (%w)", procs.Err)
		}
		err := claudeProcessIn(procs, instanceDir)
		if err == nil {
			err = sessionProcess(procs, statusRecordsDirFor(enginebase.HomeDir()), owners)
		}
		if err == nil || !time.Now().Before(deadline) || retaskSleep(ctx, retaskSettlePoll) != nil {
			return err
		}
	}
}

// claudeProcessIn is an error naming the first listed process that runs Claude
// Code with its working directory in the instance. A process there that can't
// be read counts, since it can't be told from a session's.
func claudeProcessIn(procs *removal.Listing, instanceDir string) error {
	unread := func(pid int, err error) error {
		return removalpass.WithAnswer(fmt.Errorf("could not read what process %d, working in the instance, runs (%w)", pid, err), clidoc.AnswerCouldNotCheck)
	}
	for _, p := range procs.CwdWithin(instanceDir) {
		info, err := callerplace.ReadProc(p.PID)
		if err != nil {
			return unread(p.PID, err)
		}
		if callerplace.RunsClaude(info) {
			return removalpass.WithAnswer(fmt.Errorf("a Claude Code process (pid %d) is still running in the instance; wait for it to exit, or end it", p.PID), clidoc.AnswerHeld)
		}
		if info.EnvUnreadable && info.Argv0 == "" {
			return unread(p.PID, errors.New("its command line is unreadable"))
		}
	}
	return nil
}

// sessionProcess is an error naming the first listed process whose Claude Code
// record, in sessionsDir, names one of owners. It finds a session that works
// outside its instance: one the SessionStart hook provisioned for runs from
// the workspace root. A live process whose record can't be read counts, since
// it can't be told from a session's; one with no record is no session's.
func sessionProcess(procs *removal.Listing, sessionsDir string, owners []workspace.SessionMapping) error {
	if sessionsDir == "" {
		return removalpass.WithAnswer(errors.New("could not find Claude Code's session records to check that no session's process is left"), clidoc.AnswerCouldNotCheck)
	}
	for _, p := range procs.Procs {
		sid, err := callerplace.ProcessSession(sessionsDir, p.PID)
		if err != nil {
			return removalpass.WithAnswer(fmt.Errorf("could not read which Claude Code session process %d runs (%w)", p.PID, err), clidoc.AnswerCouldNotCheck)
		}
		for _, m := range owners {
			if sid != "" && sid == m.SessionID {
				return removalpass.WithAnswer(fmt.Errorf("the Claude Code process (pid %d) of one of the instance's sessions is still running; wait for it to exit, or end it", p.PID), clidoc.AnswerHeld)
			}
		}
	}
	return nil
}

// forcedResetRefused is a forced reset's refusal while the sessions running in
// the instance can't be ended, or can't be told.
func forcedResetRefused(err error) error {
	return fmt.Errorf("nothing was reset: --force ends the sessions running in an instance before it deletes anything, and that couldn't be done: %w; run it again once that is dealt with", err)
}

// forcedResetRecords refuses a forced reset while a session record that may
// name the instance can't be read. runReset asks before it refreshes the
// config, since the refresh carries over only regular files: a damaged record
// that is a link is gone after it, and endResetSessions would find nothing
// unread.
func forcedResetRecords(workspaceRoot, instanceDir string) error {
	mappings, unread, err := workspace.ReadSessionStore(workspaceRoot)
	if err != nil {
		return removalpass.WithAnswer(forcedResetRefused(fmt.Errorf("could not read the session store (%w)", err)), clidoc.AnswerCouldNotCheck)
	}
	if why := removalpass.UnreadMayName(mappings, unread, instanceDir); why != "" {
		return removalpass.WithAnswer(forcedResetRefused(errors.New(why)), clidoc.AnswerCouldNotCheck)
	}
	return nil
}

// endResetSessions ends every session the preflight would find running in the
// instance (removalpass.InstanceSessions, so none when no Claude session is mapped to it),
// for a forced reset that is about to delete it: a session left running would
// work on in a directory that is gone. Each is stopped as niwa stop stops one, and the stop
// counts once Claude Code's listing shows it and the session's process has
// exited. Whether or not one was listed as running, no Claude Code process may
// be left of the instance's sessions (checkClaudeExited). The caller holds the
// instance's lock.
//
// Any reading or stop that fails is an error, and the caller deletes nothing.
// So is a running session that is the caller's own, since ending it would end
// this reset with it.
func endResetSessions(ctx context.Context, w io.Writer, workspaceRoot, instanceDir string, place attribution.Attribution) error {
	name, refuse := filepath.Base(instanceDir), forcedResetRefused

	if why := removalpass.UnrecordedSessionWhy(ctx, workspaceRoot, instanceDir); why != "" {
		return removalpass.WithAnswer(refuse(errors.New(why)), clidoc.AnswerCouldNotCheck)
	}
	running, items := sessionsRunningIn(ctx, workspaceRoot, instanceDir)
	for _, it := range items {
		if it.Answer == clidoc.AnswerCouldNotCheck {
			return removalpass.WithAnswer(refuse(errors.New(it.Reason)), it.Answer)
		}
	}
	left := func() error {
		if err := checkClaudeExited(ctx, workspaceRoot, instanceDir, retaskSettleBound); err != nil {
			return refuse(err)
		}
		return nil
	}
	if len(running) == 0 {
		return left()
	}
	own, err := resetCallerInside(workspaceRoot, instanceDir, running, place)
	if err != nil {
		return refuse(err)
	}
	if own {
		return fmt.Errorf("nothing was reset: this runs in a session of instance %s, and --force would end that session, and this command with it, before the instance is recreated; run it from outside the instance's sessions", removalpass.SanitizeRemovalGateText(name, 80))
	}

	for _, r := range running {
		c := r.Candidate(workspaceRoot, instanceDir)
		spec, err := stoppableSession(c, name)
		if err != nil {
			return refuse(err)
		}
		if _, err := stopSessionLocked(ctx, c, spec, name); err != nil {
			return refuse(err)
		}
		fmt.Fprintf(w, "niwa: --force ended session %s (short id %s), which was running in %s\n", c.SessionID, c.ShortID, removalpass.SanitizeRemovalGateText(name, 80))
	}
	return left()
}

// resetCallerInside reports whether the caller is one of the instance's
// sessions: one running in it, or one a mapping names for it, since a session
// resumed under a new id is still placed by the id its mapping records.
//
// The records it can't read are left out: a forced reset has refused already
// when one of them may name the instance (forcedResetRecords), and a caller
// running in the instance is in running.
func resetCallerInside(workspaceRoot, instanceDir string, running []removalpass.RunningSession, place attribution.Attribution) (bool, error) {
	if !place.Identified() {
		return false, nil
	}
	for _, r := range running {
		if r.Row.SessionID == place.Session {
			return true, nil
		}
	}
	mappings, _, err := workspace.ReadSessionStore(workspaceRoot)
	if err != nil {
		return false, fmt.Errorf("could not read the session store (%w)", err)
	}
	for _, m := range removalpass.ClaudeOwners(mappings, []string{instanceDir}) {
		if m.SessionID == place.Session {
			return true, nil
		}
	}
	return false, nil
}
