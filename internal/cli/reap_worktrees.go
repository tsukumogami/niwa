package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionhold"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// sweepHookWorktrees is the backstop for the SubagentStop hook: it removes
// worktrees niwa's WorktreeCreate hook made that are still active, unchanged
// (worktree.WorktreeUnchanged), and whose Claude Code session has ended. That
// covers a subagent that ended without a SubagentStop, such as an interrupted
// run, and a session that entered a worktree and never left it.
//
// How a session counts as ended depends on what the hook recorded; see
// hookSessionEnded. A worktree made for a session that had a Claude Code job
// entry is kept for as long as that entry is listed under jobsDir, however
// idle its transcript: a held background worker is still resumable. Any other
// goes by its transcript (claudeSessionEnded). Either way the record must be
// older than the reap idle grace (NIWA_REAP_IDLE_GRACE, 24h by default), and
// a record without the hook's marker or a base commit is left alone.
//
// Before removing one it asks the workspace's pre-removal command, with step
// worktree-sweep and the recorded Claude session id; a refusal keeps the
// worktree for this pass and prints the gate's line.
//
// A worktree whose own Claude Code session is open in another program stays,
// and so does one niwa can't tell that about (worktreeOpen). It is asked before
// the worktree is evaluated, with one read of Claude Code's records for the
// whole sweep, and again with a new read right before the removal.
//
// A record whose worktree path fails worktree.ValidateRecordFields, or
// isn't, as text and with no link followed below the instance root, the
// path the walk finds the worktree at, keeps the worktree with a line naming
// it, and no git call or read is made at that path.
//
// Before any other git call in a worktree whose session has ended, the
// sweep walks the instance and runs the program-naming configuration check
// on every repository it finds under the worktree, its own and each
// submodule, gitlink and nested repository (removal.EvaluateSweptWorktree);
// a key that names a program, a read that fails or a walk rule's keep keeps
// the worktree with a line naming it. The evaluation records the worktree's
// HEAD and per-worktree refs. Every git call after it, the unchanged check's
// and DestroySession's, is built by the removal package's gitCommand, and
// every status runs after the configuration check again, with
// --ignore-submodules=all and --untracked-files=all.
//
// The destroy is DestroySession without force, so its attach-lock and dirty
// guards still apply on top of the unchanged check. Unlike the hook's
// teardown it doesn't release an attach lock first: it acts for no agent, so
// a held lock is someone else's and keeps the worktree. DestroySession
// removes the worktree through the evaluation's remover, with no git
// worktree remove or prune: right before the removal it reads HEAD and the
// per-worktree refs again, and any change keeps the worktree with "changed
// during the pass: ref <name>"; it runs the configuration check once more;
// then the no-follow walk removes the work tree and the admin directory, and
// stops, with the path named, on anything it won't remove. A removal that
// stops leaves the session record Active, so the next sweep tries again. It
// returns how many worktrees it removed; keeps and failures are reported on
// stderr and skipped.
func sweepHookWorktrees(workspaceRoot, jobsDir string, now time.Time, stderr io.Writer) int {
	return sweepWorkspaceWorktrees(workspaceRoot, jobsDir, now, stderr, &removalpass.AskBudget{Limit: sweepRequestLimit})
}

// sweepBeforeLaunch is sweepHookWorktrees in front of a launch. While free
// disk is under the launch floor it asks GitHub nothing, so a launch refused
// or deferred for low disk sends no pull request lookups. The finished
// worktrees still go, since that frees disk. A branch only a pull request
// could prove merged stays, and no later sweep looks at it, since its worktree
// is gone.
//
// A launch with --skip-admission goes ahead under the floor, so its sweep
// asks. One the sweep itself brings over the floor goes ahead too, with those
// branches kept: each branch is judged as its worktree goes, before the sweep
// can know how much disk it will have freed.
func sweepBeforeLaunch(workspaceRoot string, skipAdmission ...bool) {
	budget := &removalpass.AskBudget{Limit: sweepRequestLimit}
	skipped := len(skipAdmission) > 0 && skipAdmission[0]
	if !skipped && underLaunchFloor(workspaceRoot) {
		budget.Stop = removalpass.LookupsOff
	}
	sweepWorkspaceWorktrees(workspaceRoot, defaultJobsDir(), time.Now(), os.Stderr, budget)
}

func sweepWorkspaceWorktrees(workspaceRoot, jobsDir string, now time.Time, stderr io.Writer, budget *removalpass.AskBudget) int {
	instances, err := workspace.EnumerateInstances(workspaceRoot)
	if err != nil {
		return 0
	}
	if workspace.IsSingleInstanceLayout(workspaceRoot) {
		instances = append(instances, workspaceRoot)
	}
	return sweepHookWorktreesIn(workspaceRoot, instances, jobsDir, now, stderr, budget)
}

// sweepHookWorktreesIn is sweepHookWorktrees over a given list of instances.
// One budget covers the whole sweep, so a refusal that covers every question
// stops the proofs after it too: the caller's when it gives one, and otherwise
// a new one with the sweep's own limit.
func sweepHookWorktreesIn(workspaceRoot string, instances []string, jobsDir string, now time.Time, stderr io.Writer, given ...*removalpass.AskBudget) int {
	budget := &removalpass.AskBudget{Limit: sweepRequestLimit}
	if len(given) > 0 {
		budget = given[0]
	}
	grace := sessionlist.ReapIdleGrace(idleGraceWarning)
	ctx := context.Background()
	// One gate per sweep, so the whole sweep shares one time budget, as each
	// reap pass does.
	gate := removalpass.NewRemovalGate(workspaceRoot, removeStepWorktreeSweep, stderr)
	// The removal environment every git call of the sweep runs in, made
	// once, for the first worktree whose session has ended.
	var env *removal.Env
	open := removalpass.NewOpenRecords(workspaceRoot, jobsDir)
	// worktreeOpen reports whether the session st's worktree was made for is open
	// in a program niwa didn't start, or that can't be told, after a line that
	// says so. It asks about that session alone, since another session of the
	// instance doesn't keep this worktree. No records is a new read.
	worktreeOpen := func(instance string, st worktree.SessionLifecycleState, records *removalpass.OpenRecords) bool {
		why := removalpass.FailedWhy(sessionhold.ReasonOpenElsewhereUnknown + ": its record doesn't say which Claude Code session made it; once nobody uses that session, " +
			"a person can run niwa worktree destroy " + st.SessionID + " from inside its instance")
		if id := worktreeSession(st); id != "" {
			why = removalpass.OpenHold(removalpass.OpenQuestion{
				Root: workspaceRoot, Instance: instance, JobsDir: jobsDir, NamedOnly: true, Now: time.Now(), Records: records,
				Sessions: []removalpass.OpenSession{{ID: id}},
			})
		}
		if why.Reason == "" {
			return false
		}
		fmt.Fprintf(stderr, "niwa: kept worktree %s: %s: %s\n",
			removal.ScrubEvidence(st.WorktreePath, 400), removalpass.KeptWord(why.Answer), removal.ScrubEvidence(why.Reason, 400))
		return true
	}
	var live liveReads
	removed := 0
	// letGo releases the lock of the instance the sweep is at, if it took it.
	letGo := func() {}
	defer func() { letGo() }()
	for _, instance := range instances {
		letGo()
		letGo = func() {}
		locked := false
		// An opted-out instance's worktrees aren't niwa's to tear down, as
		// on WorktreeRemove and SubagentStop.
		if state, err := workspace.LoadState(instance); err == nil && state.NoWorktreeDelegation {
			continue
		}
		states, err := worktree.ListSessionLifecycleStates(filepathJoinSessions(instance))
		if err != nil {
			continue
		}
		for _, st := range states {
			if st.Status != worktree.SessionStatusActive || st.CreatedBy != worktree.CreatedByWorktreeHook {
				continue
			}
			if !hookSessionEnded(st, jobsDir, now, grace) {
				continue
			}
			// The lock is taken for the first worktree that may go, so an
			// instance with none is left out of it. While a program that hosts
			// Claude Code holds a session in the instance, or registers one,
			// every worktree in it stays.
			if !locked {
				release, err := instancelock.Take(instance, "worktree sweep")
				if err != nil {
					fmt.Fprintf(stderr, "niwa: kept the worktrees of %s: %s: %s; the next reap tries again\n",
						removal.ScrubEvidence(filepath.Base(instance), 80), removalpass.KeptWord(clidoc.AnswerCouldNotCheck), removal.ScrubEvidence(instancelock.Reason(err), 200))
					break
				}
				letGo, locked = release, true
				if why := removalpass.ProtectedWhy(workspaceRoot, instance); why.Reason != "" {
					fmt.Fprintf(stderr, "niwa: kept the worktrees of %s: %s: %s\n",
						removal.ScrubEvidence(filepath.Base(instance), 80), removalpass.KeptWord(why.Answer), removal.ScrubEvidence(why.Reason, removalpass.GateReasonMax))
					break
				}
				if why := programHoldFunc(workspaceRoot, instance, ""); why.Reason != "" {
					fmt.Fprintf(stderr, "niwa: kept the worktrees of %s: %s: %s\n",
						removal.ScrubEvidence(filepath.Base(instance), 80), removalpass.KeptWord(why.Answer), removal.ScrubEvidence(why.Reason, 400))
					break
				}
			}
			// The record's fields are checked first, the check DestroySession
			// makes, so a worktree path outside the instance's worktrees
			// directory or a branch name git would misread keeps the worktree
			// before anything is read at that path. The worktree path is read
			// from the instance's session record and the reasons can quote it,
			// so both pass removal.ScrubEvidence.
			if err := worktree.ValidateRecordFields(instance, st.WorktreePath, st.EffectiveBranchName()); err != nil {
				// A record field that names a path outside the instance or a
				// branch git would misread is something found.
				fmt.Fprintf(stderr, "niwa: kept worktree %s: %s: %s\n",
					removal.ScrubEvidence(st.WorktreePath, 400), removalpass.KeptWord(clidoc.AnswerHeld), removal.ScrubEvidence(err.Error(), 400))
				continue
			}
			if worktreeOpen(instance, st, open) {
				continue
			}
			if env == nil {
				env = removalpass.NewRemovalEnv(workspaceRoot, enginebase.HomeDir(), os.Getenv("PATH"))
				defer env.Close()
			}
			// The walk and the configuration check on every repository
			// under the worktree come before any other git call there, and
			// the evaluation takes the record's path only as the walk's own
			// spelling of the worktree, inside the instance as text.
			swept, keep := env.EvaluateSweptWorktree(ctx, instance, st.WorktreePath)
			if keep != "" {
				// EvaluateSweptWorktree says why but not whether it found
				// something, so this line carries no answer word.
				fmt.Fprintf(stderr, "niwa: kept worktree %s: %s\n",
					removal.ScrubEvidence(st.WorktreePath, 400), removal.ScrubEvidence(keep, 400))
				continue
			}
			unchanged, why, err := worktree.WorktreeUnchanged(ctx, st, swept)
			if err != nil || !unchanged {
				// Say why the worktree stays, so a keep is never silent: a
				// check that failed, the reason WorktreeUnchanged gave, or that
				// it gave none. The error and the reason can quote the worktree
				// path, so they pass the scrub like the other keep lines. This
				// only reports; the worktree is kept in every case.
				switch {
				case err != nil:
					fmt.Fprintf(stderr, "niwa: kept worktree %s: %s: check failed: %s\n",
						removal.ScrubEvidence(st.WorktreePath, 400), removalpass.KeptWord(clidoc.AnswerCouldNotCheck), removal.ScrubEvidence(err.Error(), 400))
				case why != "":
					fmt.Fprintf(stderr, "niwa: kept worktree %s: %s: %s\n",
						removal.ScrubEvidence(st.WorktreePath, 400), removalpass.KeptWord(clidoc.AnswerHeld), removal.ScrubEvidence(why, 400))
				default:
					fmt.Fprintf(stderr, "niwa: kept worktree %s: %s: no reason given\n",
						removal.ScrubEvidence(st.WorktreePath, 400), removalpass.KeptWord(clidoc.AnswerCouldNotCheck))
				}
				continue
			}
			var ids []string
			if st.ClaudeSessionID != "" {
				ids = []string{st.ClaudeSessionID}
			}
			if !gate.Ask(st.WorktreePath, ids) {
				continue
			}
			// The checks and the pre-removal command take a while, and a
			// program can have opened the session meanwhile.
			if worktreeOpen(instance, st, nil) {
				continue
			}
			// The branch goes only on worktreeBranchProver's proof, as in
			// `niwa worktree destroy`. git's error text can quote the
			// worktree too.
			prover, closeProver := newWorktreeBranchProver(ctx, instance, st.Repo)
			if prover.forge != nil {
				prover.forge = underBudget(prover.forge, budget)
			}
			ended, err := worktree.DestroySessionProving(ctx, instance, st.SessionID, swept, swept, prover)
			if err != nil || ended.BranchWarning != "" {
				prover.takeBack(stderr)
			}
			live.add(prover.liveRead())
			closeProver()
			if err != nil {
				fmt.Fprintf(stderr, "niwa: warning: removing unchanged worktree %s: %s\n",
					removal.ScrubEvidence(st.WorktreePath, 400), removal.ScrubEvidence(err.Error(), 400))
				continue
			}
			fmt.Fprintf(stderr, "niwa: removed unchanged worktree %s: the Claude Code session that asked for it has ended\n",
				removal.ScrubEvidence(st.WorktreePath, 400))
			printKeptBranch(stderr, st, ended.BranchWarning, branchHint(ended, prover))
			removed++
		}
	}
	live.report(stderr)
	switch reason := budget.Stopped(); {
	case reason == "":
	case reason == removalpass.LookupsOff:
		if budget.TurnedAway() {
			fmt.Fprintln(stderr, "niwa: free disk is under the launch floor, so this sweep asked GitHub nothing about pull requests; every branch nothing else proved merged was kept")
		}
	default:
		fmt.Fprintf(stderr, "niwa: %s, so this sweep stopped asking about pull requests; every branch nothing else proved merged was kept\n",
			removal.ScrubEvidence(removalpass.LookupStopText(reason, budget.Limit), 400))
	}
	return removed
}

// liveReads counts a sweep's reads of the default branch from the
// repositories' URLs, so a sweep whose every read failed the same way (the
// network down, a login gone) says so once, after the per-branch lines.
type liveReads struct {
	asked, failed int
	failures      map[string]bool
	failure       string
}

func (l *liveReads) add(asked bool, failure string) {
	if !asked {
		return
	}
	l.asked++
	if failure == "" {
		return
	}
	l.failed++
	if l.failures == nil {
		l.failures = map[string]bool{}
	}
	l.failures[failure] = true
	l.failure = failure
}

// report prints the summary when more than one read was made and all failed
// with the same reason, the URL taken out of it.
func (l *liveReads) report(w io.Writer) {
	if l.asked < 2 || l.failed != l.asked || len(l.failures) != 1 {
		return
	}
	fmt.Fprintf(w, "niwa: the default branch couldn't be read for any of the %d branches this sweep checked, each failing the same way: %s. Every one of them that nothing else proved merged was kept; check the network and the git login for those URLs\n",
		l.asked, removal.ScrubEvidence(l.failure, 400))
}

// worktreeSession is the id of the Claude Code session st's worktree was made
// for, or empty when st doesn't tell. A record written before the hook kept the
// id, or for a payload whose id isn't well-formed, has the transcript alone, and
// Claude Code names that file after the session.
func worktreeSession(st worktree.SessionLifecycleState) string {
	if enginebase.ValidSessionID(st.ClaudeSessionID) {
		return st.ClaudeSessionID
	}
	id := strings.TrimSuffix(filepath.Base(st.ClaudeTranscriptPath), ".jsonl")
	if !enginebase.ValidSessionID(id) {
		return ""
	}
	return id
}

// hookSessionEnded reports whether the Claude Code session that asked for the
// worktree has ended. A record whose hook run found a job entry for a
// well-formed session id is job-keyed: it has ended once the record is at
// least grace old and the jobs directory can be read and lists no entry for
// that session. Its transcript isn't consulted, since a held worker's
// transcript goes quiet while the worker is still resumable. Every other
// record (no job entry at create, a malformed id, or a record from before the
// hook recorded either) goes by claudeSessionEnded.
func hookSessionEnded(st worktree.SessionLifecycleState, jobsDir string, now time.Time, grace time.Duration) bool {
	if st.ClaudeSessionID == "" || st.ClaudeJobListed == nil || !*st.ClaudeJobListed {
		return claudeSessionEnded(st, now, grace)
	}
	created, err := time.Parse(time.RFC3339, st.CreationTime)
	if err != nil || now.Sub(created) < grace {
		return false
	}
	return sessionlist.JobEntryGone(jobsDir, st.ClaudeSessionID)
}

// claudeSessionEnded reports whether the Claude Code session that asked for
// the worktree has ended. The record must be at least grace old, and then its
// transcript must be gone or idle for at least grace. The age floor matters:
// Claude Code may not have written the transcript yet when the hook runs, and
// a missing file alone must never read as an ended session. An empty path, an
// unreadable file or an unparseable creation time is "can't tell", which is
// never ended.
func claudeSessionEnded(st worktree.SessionLifecycleState, now time.Time, grace time.Duration) bool {
	if st.ClaudeTranscriptPath == "" {
		return false
	}
	created, err := time.Parse(time.RFC3339, st.CreationTime)
	if err != nil || now.Sub(created) < grace {
		return false
	}
	info, err := os.Stat(st.ClaudeTranscriptPath)
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	if err != nil {
		return false
	}
	return now.Sub(info.ModTime()) >= grace
}
