package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/testhook"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The one removal question: can this instance go, and if not, what keeps it?
//
// niwa destroy (unforced), niwa cleanup and niwa reap --verdict-only each
// answer it. They share the stages and the words, so a fixture one of them
// refuses is refused by the others for the same named reasons. The sharing
// is of the stages' own code (preflightKept, runDestroyScan, the rule), not
// of one wrapper: destroy and cleanup also prompt, take the instance lock and
// act on a verdict, which a wrapper around the question would have to know
// about, so each keeps its own flow and
// TestQuestionDestroyAndCleanupAgreeOnTheSameFixtures pins that they agree.
//
// The stages run in this order, except in niwa reap --verdict-only
// (askQuestion): there the walk that finds the linked worktrees follows stage
// 2, since the rule needs their paths, and stage 5 then runs beside the rest
// of stages 3 and 4. The items print in the order the answer gathers them,
// which is not the same:
//
//  1. the running-session listing;
//  2. the workspace's before_remove command (the gate), asked once, and told
//     the sessions ended when stage 1 and the process listing say so;
//  3. the linked-worktree scan, and
//  4. the instance scan, with the forge's findings;
//  5. the rule's checks: the hand rule's, or with liveness on, the whole
//     rule's.
//
// The verdict's checks list the rule's checks first, in the rule's own
// order, and then the question's: gate, session, the scan items (each
// repository's, with its forge items, before the linked worktrees') and, for
// an instance another command holds the lock of, a lone lock item.
//
// Every reason is an item: the check that made it, its paths, its evidence
// and whether it holds something (held) or couldn't be checked
// (could-not-check). The answer is the items' answer together, held beating
// could-not-check, and removed when there are none.

// questionItems is the named items an instance's refusal holds beyond the
// rule's own checks: what the scan found in its repositories and what the
// linked-worktree scan found. A loss about a branch's forge state (a pull
// request that merged or closed without its commits landing, or one niwa
// couldn't verify) is a forge item; the rest is a scan item.
func (r *handRefusal) questionItems() []removal.Check {
	var items []removal.Check
	scrub := func(s string) string { return removal.ScrubEvidence(s, verdictEvidenceMax) }
	for _, repo := range r.scan.Repos {
		if repo.Skipped != "" {
			items = append(items, removal.Check{
				Name:     removal.CheckScan,
				Paths:    []string{repo.Name},
				Items:    []removal.CheckItem{{Repo: repo.Name, Kind: string(workspace.LossScanError)}},
				Evidence: scrub(repo.Name + ": " + repo.Skipped),
				Class:    removal.KeepCouldNotCheck,
			})
		}
		for _, l := range repo.Losses {
			name := removal.CheckScan
			if l.Kind == workspace.LossUnlanded || l.Kind == workspace.LossUnverified {
				name = removal.CheckForge
			}
			class := removal.KeepHeld
			if l.Kind.CouldNotCheck() {
				class = removal.KeepCouldNotCheck
			}
			one := workspace.InstanceScan{Repos: []workspace.RepoScan{{Name: repo.Name, Losses: []workspace.Loss{l}}}}
			lines := one.LossLines()
			evidence := repo.Name
			if len(lines) > 0 {
				evidence = lines[0]
			}
			items = append(items, removal.Check{
				Name:     name,
				Paths:    []string{repo.Name},
				Items:    []removal.CheckItem{{Repo: repo.Name, Kind: string(l.Kind), Branch: l.Branch}},
				Evidence: scrub(evidence),
				Class:    class,
			})
		}
	}
	for _, f := range r.worktrees {
		class := removal.KeepHeld
		if strings.HasPrefix(f.Skipped, worktreeStatusUnread) || f.Skipped == "" {
			class = removal.KeepCouldNotCheck
		}
		evidence := f.Name + ": " + f.Skipped
		if f.Skipped == "" {
			evidence = f.Name + ": " + cleanupScanErrorDetail
		}
		items = append(items, removal.Check{
			Name:     removal.CheckScan,
			Paths:    []string{f.Name},
			Items:    []removal.CheckItem{{Repo: f.Name, Kind: string(worktreeKind(f))}},
			Evidence: scrub(evidence),
			Class:    class,
		})
	}
	return items
}

// worktreeKind is the scan kind of a linked worktree's finding. A finding
// built without one (a status that couldn't be read) is a scan error.
func worktreeKind(f workspace.RepoScan) workspace.LossKind {
	if f.Kind == "" {
		return workspace.LossScanError
	}
	return f.Kind
}

// preflightChecks is the preflight's reasons as items: the gate's and the
// session listing's, each with its own answer.
func preflightChecks(kept []destroyKept) []removal.Check {
	var items []removal.Check
	for _, k := range kept {
		for _, it := range k.Items {
			class := removal.KeepHeld
			if it.Answer == clidoc.AnswerCouldNotCheck {
				class = removal.KeepCouldNotCheck
			}
			items = append(items, removal.Check{
				Name:     it.Check,
				Evidence: removal.ScrubEvidence(it.Reason, checkEvidenceMax(it.Check)),
				Sessions: it.Sessions,
				Class:    class,
			})
		}
	}
	return items
}

// lockCheck is the item for an instance another niwa command holds the
// lock of: the question never takes the lock, so it can't say what the
// instance holds while it is changed.
func lockCheck(holder string) removal.Check {
	evidence := "the instance is being changed"
	if holder != "" {
		evidence += " (" + removal.ScrubEvidence(holder, 120) + ")"
	}
	return removal.Check{Name: removal.CheckLock, Evidence: evidence, Class: removal.KeepCouldNotCheck}
}

// readInstanceLock reads the instance's lock without taking it. held is
// true when another process holds it; err means the lock couldn't be read,
// which keeps the unit the same way.
func readInstanceLock(instancePath string) (held bool, holder string, err error) {
	held, holder, err = workspace.ProbeFileLock(workspace.InstanceLockPath(userHomeDir(), instancePath))
	if errors.Is(err, workspace.ErrLockUnsupported) {
		return false, "", nil
	}
	return held, holder, err
}

// onceWriter passes each distinct write on to w once. A verdict-only pass
// builds a gate per unit, and each one's secrets warn of the same thing.
type onceWriter struct {
	w    io.Writer
	seen map[string]bool
}

func (o *onceWriter) Write(p []byte) (int, error) {
	if o.seen[string(p)] {
		return len(p), nil
	}
	if o.seen == nil {
		o.seen = map[string]bool{}
	}
	o.seen[string(p)] = true
	return o.w.Write(p)
}

// askQuestion runs the question's stages 1 to 5 on one unit of a verdict-only
// pass and returns the rule's verdict with every item the other stages found
// added to its checks. A verdict that keeps for any item is a keep. The
// preflight, stages 1 and 2, runs first. The walk for linked worktrees follows
// and gives the rule their paths. Then the scan and the rule run at once:
// neither uses what the other finds, both only read the instance, and one after
// the other they don't fit in the time of a large instance on a busy host. What
// they share, a.env and its caches, has to be safe for both at once. The
// deadline of the pass's context ends a stage the way it ends the rule: the
// caller reads ctx's error after, and a unit it cut short is never answered
// removed.
func (a *passActor) askQuestion(t passUnit, unit removal.Unit) removal.Verdict {
	dir := t.InstancePath
	var preflight []removal.Check
	listing := func(context.Context) ([]claudeSessionRow, error) { return a.claudeListing() }
	run := preflightRun{
		root: a.root,
		dirs: []string{dir},
		// The step name destroy's preflight asks the gate under. Cleanup's
		// own gate uses the same step (see newRemovalGate in cleanup.go), so
		// one before_remove command sees one step for all three routes.
		step: removeStepDestroy,
		list: listing,
		// The pass's own jobs directory and process listing, so the question
		// takes no second one.
		jobsRoot:  func() (string, error) { return a.jobsDir, nil },
		processes: func() *removal.Listing { return a.policy.Processes },
		out:       a.gateWarnings,
	}
	if d, ok := a.ctx.Deadline(); ok {
		run.deadline = d
	}
	preflight = preflightChecks(preflightKept(run))
	// What ran out of time, when it isn't the rule's to name. A unit whose
	// time ends in the preflight (the session listing and the before_remove
	// command) names the gate, since the rule would otherwise name its first
	// check. One whose scan was cut short names the scan, set once both have
	// ended.
	var ranOut removal.CheckName
	if a.ctx.Err() != nil {
		ranOut = removal.CheckGate
	}

	// The scan's goroutine alone writes scanItems and scanCut; nothing else
	// touches them until scan.Wait() returns.
	var scanItems []removal.Check
	var scanCut bool // the unit's time ended before the scan did
	var scan sync.WaitGroup
	policy := a.policy
	// Empty rather than nil, which means a caller that judges no worktree:
	// it stands when the time is already up and the walk below doesn't run.
	policy.JudgedWorktrees = []string{}
	if a.ctx.Err() == nil {
		worktrees := newDestroyWorktrees(a.ctx, a.root, dir, false)
		defer worktrees.close()
		// The worktrees unitPolicy would name, from the walk just made for
		// the scan rather than the same walk again: on an instance of a few
		// hundred thousand files each one takes seconds.
		policy.JudgedWorktrees = judgedWorktreePaths(worktrees.found)
		scan.Go(func() {
			res := runDestroyScan(a.ctx, a.env, a.root, dir, worktrees, unit.Releases, false,
				workspace.WithForge(a.lookups.forge(filepath.Base(dir), func() string { return a.env.GitHubToken(a.ctx) })))
			scanCut = a.ctx.Err() != nil
			if res.judging != nil && res.judging != worktrees {
				defer res.judging.close()
			}
			if res.err != nil {
				scanItems = append(scanItems, removal.Check{
					Name:     removal.CheckScan,
					Evidence: removal.ScrubEvidence(res.err.Error(), verdictEvidenceMax),
					Class:    removal.KeepCouldNotCheck,
				})
			} else if res.judging != nil {
				scanItems = newHandRefusal(filepath.Base(dir), res.scan, removal.Verdict{}).
					withWorktrees(res.findings, res.judging.listed).questionItems()
			}
		})
	}

	// Only the test build may wait for the scan here.
	testhook.RemovalBeforeRule(scan.Wait)
	verdict := evaluateFunc(a.ctx, unit, policy)
	scan.Wait()
	// A unit whose scan was cut short names the scan, whether or not the rule
	// was cut short too.
	if ranOut == "" && scanCut {
		ranOut = removal.CheckScan
	}
	if ranOut != "" {
		verdict.OutOfTime = ranOut
	}
	extra := append(preflight, scanItems...)
	if len(extra) == 0 {
		return verdict
	}
	if verdict.Kind == removal.Reap {
		verdict.Kind = removal.Keep
	}
	verdict.Checks = append(append([]removal.Check{}, verdict.Checks...), extra...)
	return verdict
}

// describeItems is a one-line account of items, for a test's failure message.
func describeItems(checks []removal.Check) string {
	var parts []string
	for _, c := range checks {
		parts = append(parts, fmt.Sprintf("%s(%t)", c.Name, c.Held()))
	}
	return strings.Join(parts, ",")
}
