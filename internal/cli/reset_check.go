package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/clidoc"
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
// It runs under the instance's lock, which the caller holds. The worktrees it
// returns are the ones it judged, for the caller to read again right before
// it deletes; the caller closes them.
func checkReset(ctx context.Context, w io.Writer, workspaceRoot, instanceDir string, cc *claudeCalls) (*destroyWorktrees, instanceWork, error) {
	// A removal that stopped leaves staged remains reset doesn't finish: the
	// instance is kept, naming the command that does.
	if reason := stagedRemainsReason(instanceDir); reason != "" {
		return nil, instanceWork{}, withAnswer(fmt.Errorf("nothing was reset: %s", reason), clidoc.AnswerCouldNotCheck)
	}
	if err := refuseStillNeeded(w, verbReset, workspaceRoot, instanceDir, listClaudeSessionsOnce(cc), false); err != nil {
		return nil, instanceWork{}, err
	}
	worktrees := newDestroyWorktrees(ctx, workspaceRoot, instanceDir, false)
	worktrees.verb = verbReset
	work, err := judgeInstanceWork(ctx, w, verbReset, workspaceRoot, instanceDir, worktrees, nil, false)
	if err != nil {
		worktrees.close()
		return nil, instanceWork{}, err
	}
	return worktrees, work, nil
}

// resetRefused adds the way to force to a refusal of the check an unforced
// reset runs.
func resetRefused(instanceDir string, err error) error {
	return fmt.Errorf("%w\n%s", err, resetForceLine(filepath.Base(instanceDir)))
}

// resetForceLine is the line naming --force for the instance directory name:
// the command, or, when the name can't be pasted as it is, the subcommand and
// a note that no command is printed.
func resetForceLine(name string) string {
	const lead = "--force resets the instance anyway: it ends the sessions running in it, refusing if it can't, then deletes what it holds; from the workspace root: "
	if cmd, ok := instancePasteCommand("niwa reset", name, "--force"); ok {
		return lead + cmd
	}
	return lead + "niwa reset --force, naming the instance; " + noCommandNote
}

// sessionsRunningIn lists Claude Code's sessions now and reads which run in the
// instance, as the preflight does (instanceSessions).
func sessionsRunningIn(ctx context.Context, workspaceRoot, instanceDir string) ([]runningSession, []preflightItem) {
	mappings, _, err := workspace.ReadSessionStore(workspaceRoot)
	return instanceSessions(mappings, err, filepath.Clean(instanceDir), func() ([]claudeSessionRow, error) {
		return listClaudeSessionsFunc(ctx)
	})
}

// recheckReset is what an unforced reset reads again after the flip to
// removing and before its first removal: the worktrees it judged, and whether
// a session runs in the instance now.
func recheckReset(ctx context.Context, workspaceRoot, instanceDir string, worktrees *destroyWorktrees) error {
	if err := worktrees.recheck(ctx); err != nil {
		return answerOr(fmt.Errorf("nothing was reset: %w", err), clidoc.AnswerCouldNotCheck)
	}
	if _, items := sessionsRunningIn(ctx, workspaceRoot, instanceDir); len(items) > 0 {
		return withAnswer(fmt.Errorf("nothing was reset: %s", items[0].Reason), items[0].Answer)
	}
	return nil
}

// endResetSessions ends every session the preflight would find running in the
// instance (instanceSessions, so none when no Claude session is mapped to it),
// for a forced reset that is about to delete it: a session left running would
// work on in a directory that is gone. Each is stopped as niwa stop stops one, and the stop
// counts once Claude Code's listing shows it and the session's process has
// exited. The caller holds the instance's lock.
//
// Any reading or stop that fails is an error, and the caller deletes nothing.
// So is a running session that is the caller's own, since ending it would end
// this reset with it.
func endResetSessions(ctx context.Context, w io.Writer, workspaceRoot, instanceDir string, place attribution.Attribution) error {
	name := filepath.Base(instanceDir)
	refuse := func(err error) error {
		return fmt.Errorf("nothing was reset: --force ends the sessions running in an instance before it deletes anything, and that couldn't be done: %w; run it again once that is dealt with", err)
	}

	running, items := sessionsRunningIn(ctx, workspaceRoot, instanceDir)
	for _, it := range items {
		if it.Answer == clidoc.AnswerCouldNotCheck {
			return refuse(errors.New(it.Reason))
		}
	}
	if len(running) == 0 {
		return nil
	}
	own, err := resetCallerInside(workspaceRoot, instanceDir, running, place)
	if err != nil {
		return refuse(err)
	}
	if own {
		return fmt.Errorf("nothing was reset: this runs in a session of instance %s, and --force would end that session, and this command with it, before the instance is recreated; run it from outside the instance's sessions", sanitizeRemovalGateText(name, 80))
	}

	for _, r := range running {
		c := r.candidate(workspaceRoot, instanceDir)
		spec, err := stoppableSession(c, name)
		if err != nil {
			return refuse(err)
		}
		if _, err := stopSessionLocked(ctx, c, spec, name); err != nil {
			return refuse(err)
		}
		fmt.Fprintf(w, "niwa: --force ended session %s (short id %s), which was running in %s\n", c.SessionID, c.ShortID, sanitizeRemovalGateText(name, 80))
	}
	return nil
}

// resetCallerInside reports whether the caller is one of the instance's
// sessions: one running in it, or one a mapping names for it, since a session
// resumed under a new id is still placed by the id its mapping records.
func resetCallerInside(workspaceRoot, instanceDir string, running []runningSession, place attribution.Attribution) (bool, error) {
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
	for _, m := range claudeOwners(mappings, []string{instanceDir}) {
		if m.SessionID == place.Session {
			return true, nil
		}
	}
	return false, nil
}
