package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The check that decides whether one instance may be deleted, in the two
// parts niwa destroy and niwa reset both run: what still needs the instance
// (refuseStillNeeded), then what work it holds (judgeInstanceWork). Both
// commands delete the same directory, so both ask the same questions through
// this one copy, each worded for its own verb.

// refuseStillNeeded refuses while something still needs the instance: a
// running session, a wake niwa owes one or gave up on, or the workspace's
// [session.before_remove] command, which is asked under destroy's step for
// either verb, so a command that branches on the step answers both alike. Each
// reason is printed to w, and so is what resolving that command's secrets warns
// of, also when nothing keeps the instance. With force the reasons are printed
// as overridden and nothing is refused.
func refuseStillNeeded(w io.Writer, v removalpass.InstanceVerb, workspaceRoot, instanceDir string, list removalpass.ClaudeSessionLister, force bool) error {
	kept := destroyPreflight(w, workspaceRoot, []string{instanceDir}, removalpass.RemoveStepDestroy, list)
	if len(kept) == 0 {
		return nil
	}
	reportDestroyKept(w, kept, force)
	if force {
		return nil
	}
	answers := make([]string, 0, len(kept))
	for _, k := range kept {
		answers = append(answers, k.Answer)
	}
	answer := removalpass.CombineAnswers(answers...)
	// A keep that holds nothing (the listing or the gate couldn't answer)
	// points at running the command again, not at --force. Neither answer names
	// --force for reset: its caller adds that line to both, unless the session
	// records would make a forced reset refuse too (resetRefused).
	// An owed wake may still be there then, and only a forced destroy goes past
	// it, so owedWakeWay names that in place of the --force line, for destroy too.
	way := ""
	owed := wakesOwed(kept[0])
	if len(owed) > 0 {
		way = "; " + owedWakeWay(workspaceRoot, []string{instanceDir}, owed)
		if kept[0].GateUnasked {
			way += "; --force doesn't ask the workspace's own check either; repair the file first to get that answer"
		}
	} else if v == removalpass.VerbDestroy && kept[0].Damaged != "" {
		way = damagedForceWay(kept[0])
	}
	if answer == clidoc.AnswerCouldNotCheck {
		first := kept[0].Items[0]
		next := "; run niwa " + v.Cmd + " again" + way
		if repairable(owed) {
			next = way
		}
		return removalpass.WithAnswer(fmt.Errorf("nothing was %s: a check couldn't run: %s%s", v.Past, removal.ScrubEvidence(first.Reason, removalpass.CheckEvidenceMax(first.Check)), next), answer)
	}
	again := fmt.Errorf("nothing was %s; once nothing needs it, run niwa %s again", v.Past, v.Cmd)
	if v == verbReset || way != "" {
		return removalpass.WithAnswer(fmt.Errorf("%w%s", again, way), answer)
	}
	return removalpass.WithAnswer(fmt.Errorf("%w, or use --force to %s it anyway", again, v.Cmd), answer)
}

// damagedForceWay is the way past a damaged session record that may name the
// instance of k: a destroy of this one, and what goes with it.
func damagedForceWay(k removalpass.DestroyKept) string {
	name := filepath.Base(k.Instance)
	cmd, ok := removalpass.DestroyPasteCommand(name, "--force")
	if !ok {
		cmd = "niwa destroy --force, naming the instance,"
	}
	way := "; " + cmd + " removes this one instance anyway, with unpushed work in it and its sessions"
	if k.GateUnasked {
		way += ", and without asking the workspace's own check; repair the file first to get that answer"
	}
	return way
}

// instanceWork is what judgeInstanceWork found in an instance it let go: the
// creation time its state records, the items a release let go, as a document
// lists them and as the removal record holds them, and what --force waives.
type instanceWork struct {
	created      time.Time
	released     []clidoc.Released
	releasedRels []release.Release
	waived       []release.Waived
	// letGo are the commits only a clone's logs hold that the rule let go,
	// for the removal record.
	letGo []release.LetGo
	// judgment is the rule's verdict, for the second look (lookAgain).
	judgment handJudgment
}

// lookAgain is the second look at the instance, the last thing destroy and
// reset do before the first removal: what arrived since the judgment and
// would have kept the instance then refuses for v now. With force it refuses
// on none of it and adds it to what is waived. What a release or the rule
// lets go in a repository that arrived is added to what the removal record
// lists.
func (j *instanceWork) lookAgain(ctx context.Context, v removalpass.InstanceVerb, instanceDir string, force bool) error {
	late := j.judgment.lookAgain(ctx)
	refusal := lateRefusal(instanceDir, late).forVerb(v, filepath.Base(instanceDir))
	if !refusal.empty() {
		if !force {
			return &handRefusalError{refusal: refusal, tty: IsStdinTTY()}
		}
		j.waived = append(j.waived, refusal.waived()...)
	}
	j.released = append(j.released, removalpass.ReleasedDocs(late.Released)...)
	j.releasedRels = append(j.releasedRels, late.Released...)
	j.letGo = append(j.letGo, late.LetGo...)
	return nil
}

// judgeInstanceWork scans the instance and runs the removal rule's checks
// over it, and refuses, for v, while it holds work that isn't safe to lose or
// a check couldn't run. worktrees are the instance's linked worktrees and
// jobs the session job directories the command deletes with it. With force it
// refuses on none of it and returns it all as waived.
func judgeInstanceWork(ctx context.Context, w io.Writer, v removalpass.InstanceVerb, workspaceRoot, instanceDir string, worktrees *removalpass.DestroyWorktrees, jobs []removalpass.DoomedJobDir, force bool) (instanceWork, error) {
	var j instanceWork
	// The scan starts git only through the removal pass's command
	// builder, from its own removal environment: the filtered PATH, the
	// fixed environment and overrides, and the configuration check again
	// right before each status. Each remote is read the way the pass
	// reads a proof remote, in no repository against the repository's
	// own remote.<name>.url, and a commit the repository lacks is
	// fetched into a scratch store, never into the repository; a remote
	// that can't be read keeps. Before its first git call the scan runs
	// the removal walk over the instance and the configuration check on
	// every repository the walk finds; a flagged repository, or one the
	// walk keeps, gets no further git call and is listed as loss naming
	// the key or the walk's reason, and every submodule and nested
	// repository is read with its own status.
	scanEnv := removalpass.NewRemovalEnv(workspaceRoot, enginebase.HomeDir(), os.Getenv("PATH"))
	defer scanEnv.Close()
	// A forced destroy runs the whole scan under one deadline: a git
	// call that hangs (a held lock, a stuck filesystem, a remote that
	// never answers) must not keep --force from removing the instance.
	scanCtx := ctx
	if force {
		var cancel context.CancelFunc
		scanCtx, cancel = context.WithTimeout(ctx, removalpass.DestroyForceScanDeadline)
		defer cancel()
	}
	// The instance's releases, read once under the lock and bound to
	// the creation time its state records. One that can't be read is
	// no release, so the scan lists what it finds.
	var releases release.Set
	if c, err := removal.InstanceCreated(instanceDir); err == nil {
		j.created = c
		releases = release.Load(enginebase.HomeDir(), workspaceRoot, filepath.Base(instanceDir), j.created)
	}
	res := removalpass.RunDestroyScan(scanCtx, scanEnv, workspaceRoot, instanceDir, worktrees, releases, force)
	judging := res.Judging
	if judging != nil && judging != worktrees {
		defer judging.Close()
	}
	scan, findings, scanErr := res.Scan, res.Findings, res.Err
	if scanErr != nil && !force {
		return j, answerOr(scanErr, clidoc.AnswerCouldNotCheck)
	}
	if scanErr != nil {
		// --force removes what it can't read too. It can't list it, so
		// it waives the scan itself, and the rule's own keeps with it.
		fmt.Fprintf(w, "niwa: warning: the scan of instance %s couldn't finish, so --force removes it without listing what it lets go\n",
			removal.ScrubEvidence(filepath.Base(instanceDir), 80))
		var judged []string
		if judging != nil {
			judged = removalpass.JudgedWorktreePaths(judging.Found)
		}
		// The rule gets its own budget: the scan's deadline may be spent.
		j.judgment = judgeByHand(ctx, scanEnv, workspaceRoot, instanceDir, j.created, releases, judged, jobs)
		verdict := j.judgment.verdict
		j.released, j.releasedRels = handReleased(workspace.InstanceScan{}, verdict)
		j.letGo = verdict.LetGo
		j.waived = newHandRefusal(filepath.Base(instanceDir), workspace.InstanceScan{}, verdict).waived()
		j.waived = append(j.waived, release.Waived{
			Check:    forcedScanCheck,
			Evidence: removal.ScrubEvidence(scanErr.Error(), 400),
		})
	} else {
		// The removal rule's checks that reap makes of the same instance
		// and the scan doesn't: a local tag, an ignored file the
		// workspace marks unique, a file outside every repository, an
		// edit an index flag hides, a review clone's own commit. The
		// scan's findings and the rule's keeps are one refusal.
		j.judgment = judgeByHand(ctx, scanEnv, workspaceRoot, instanceDir, j.created, releases, removalpass.JudgedWorktreePaths(judging.Found), jobs)
		verdict := j.judgment.verdict

		// A released item is let go by the scan or by the rule's
		// repository check, each once.
		j.released, j.releasedRels = handReleased(scan, verdict)
		j.letGo = verdict.LetGo

		refusal := newHandRefusal(scan.InstanceName, scan, verdict).
			withWorktrees(findings, judging.Listed).
			forVerb(v, filepath.Base(instanceDir))
		if !refusal.empty() {
			if force {
				j.waived = refusal.waived()
			} else {
				// Mark the untracked files the person's own git status
				// doesn't show, and where that can't be checked, why. It
				// reads only, and changes nothing the scan counts.
				marked := []workspace.InstanceScan{refusal.scan}
				markDestroyHidden(ctx, scanEnv, marked)
				refusal.scan = marked[0]
				// Released items (printReleased) are reported, and their
				// removal record written, only when the destroy goes
				// ahead: a refused destroy lets nothing go. Held work is
				// never confirmed past by typing the instance name: the
				// refusal names what keeps it, and the next step for each.
				return j, &handRefusalError{refusal: refusal, tty: IsStdinTTY()}
			}
		}
	}
	return j, nil
}

// printReleased prints a line for each item a release let go, once the
// removal goes ahead.
func (j instanceWork) printReleased(w io.Writer) {
	for _, r := range j.released {
		fmt.Fprintln(w, cleanupReleasedLine("lets go", r))
	}
}
