package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/reviewhead"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// rollbackUnit is the unit keptByRule asks about.
type rollbackUnit = removalpass.RollbackUnit

// keptByRule asks the removal rule about u before its caller destroys the
// instance, and reports whether the instance must stay. A kept instance gets
// one line on w in the pass's form, "niwa: kept <name>: <check> check:
// <evidence>", or with the reason the rule couldn't be asked; the caller then
// removes nothing.
//
// It reuses the pass's pieces and adds no rule of its own: the workspace
// configuration and its removal policy, the rule's environment (closed
// before it returns), the process listing, the jobs root and
// removal.Evaluate, whose first keeping check is the one named.
//
// Only a positive "no such file" on the instance path skips the rule and
// lets the caller destroy as before: there is nothing on disk to lose. Any
// other reason the rule can't be asked keeps: the instance path can't be
// read, the workspace's removal settings are invalid, the configuration
// can't be loaded, or the jobs root a session's job directory sits under
// can't be resolved.
//
// The rule runs under its own deadline, not the caller's context: a rollback
// that runs because its command was interrupted still gets a verdict rather
// than a keep from a walk the cancellation stopped.
//
// A caller told false destroys the instance next, so the leftover commits the
// rule lets go are recorded here first, and a record that can't be written
// keeps the instance. The record stays when the destroy then fails, since
// part of the instance may be gone.
func keptByRule(w io.Writer, workspaceRoot string, u rollbackUnit) bool {
	kept := keptUnitsByRule(workspaceRoot, u)
	for _, k := range kept {
		reportKeptUnit(w, k)
	}
	return len(kept) > 0
}

// keptUnitsByRule is keptByRule for a caller that words the kept line itself: it
// prints nothing and returns what kept the instance, the first keeping check
// first, or nothing when the caller may destroy it.
func keptUnitsByRule(workspaceRoot string, u rollbackUnit) []removalpass.KeptUnit {
	name := u.Label()
	verdict, unasked := judgeByRule(workspaceRoot, u)
	if unasked != "" {
		return []removalpass.KeptUnit{{Name: name, Reason: unasked}}
	}
	if verdict.Kind == removal.Reap {
		if _, err := removalpass.RecordLeftoversLetGo(workspaceRoot, u.InstancePath, verdict.LetGo); err != nil {
			return []removalpass.KeptUnit{{Name: name, Reason: err.Error()}}
		}
		return nil
	}
	return removalpass.KeptUnitLines(name, verdict)
}

// keptWhys is what kept an instance, each reason cleaned as reportKeptUnit
// prints it, for a caller's own line.
func keptWhys(kept []removalpass.KeptUnit) string {
	whys := make([]string, len(kept))
	for i, k := range kept {
		if k.Reason == "" {
			whys[i] = removalpass.KeptCheckLine(k.Check)
		} else {
			whys[i] = removal.ScrubEvidence(k.Reason, 400)
		}
	}
	return strings.Join(whys, "; ")
}

// keepFailedCreate is the CreateOptions.KeepOnFailure of the workspace at
// workspaceRoot: it asks the removal rule about the folder of a create that
// failed, which no session was ever given. When the folder goes, the leftover
// commits the rule lets go are recorded first (keptUnitsByRule); for one that
// stays whatever the rule says, nothing is recorded.
func keepFailedCreate(workspaceRoot string) func(instanceRoot string, stays bool) string {
	return func(instanceRoot string, stays bool) string {
		u := rollbackUnit{
			InstancePath: instanceRoot,
			Liveness:     removal.LivenessGone,
			NoSession:    true,
		}
		if !stays {
			return keptWhys(keptUnitsByRule(workspaceRoot, u))
		}
		verdict, unasked := judgeByRule(workspaceRoot, u)
		if unasked != "" {
			return keptWhys([]removalpass.KeptUnit{{Reason: unasked}})
		}
		if verdict.Kind == removal.Reap {
			return ""
		}
		return keptWhys(removalpass.KeptUnitLines(u.Label(), verdict))
	}
}

// branchesStillThere reports whether every one of released is a branch that is
// still at the commit it was released at. A delete that failed or was cut short
// can have deleted the branch all the same. Anything else, a read that fails
// among it, is false.
func branchesStillThere(instanceRoot string, released []release.Release) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, r := range released {
		if r.Item.Kind != release.KindBranch {
			return false
		}
		out, err := worktree.StdGitInvoker{}.CommandContext(ctx, "-C", filepath.Join(instanceRoot, filepath.FromSlash(r.Item.Repo)),
			"rev-parse", "--verify", "--quiet", "refs/heads/"+r.Item.Name).Output()
		if err != nil || strings.TrimSpace(string(out)) != r.Commit {
			return false
		}
	}
	return true
}

// judgeByRule is the question keptByRule asks, without its lines
// (removalpass.JudgeByRule).
func judgeByRule(workspaceRoot string, u rollbackUnit) (verdict removal.Verdict, unasked string) {
	return removalpass.JudgeByRule(workspaceRoot, u, passJobsRoot, reapStderr)
}

// withdrawKeptReviewTrust withdraws the Claude trust grants a review
// instance's state records once the removal rule has kept the instance the
// watch would have destroyed. The destroy would have withdrawn them; a kept
// review instance holds the PR's content and must not stay trusted while it
// waits for a later reap. The warnings pass removal.ScrubEvidence on their
// way to stderr, as a destroy's do (realDestroyInstance).
func withdrawKeptReviewTrust(instancePath string) {
	w := removalpass.NewScrubLineWriter(os.Stderr, 400)
	defer w.Flush()
	workspace.WithdrawClaudeTrust(instancePath,
		workspace.WithDestroyReporter(workspace.NewWarningReporter(w)))
}

// instanceRemovedClause ends the error of a dispatch that fails with its
// rollback armed. The error is built before the rollback runs, so it says
// what the rollback normally does; when the removal rule keeps the instance
// instead, the rollback puts instanceKeptClause in its place
// (keptInstanceError).
const (
	instanceRemovedClause = "the instance was removed"
	instanceKeptClause    = "the instance was kept"
)

// keptInstanceError is a failed dispatch's error after its rollback kept
// the instance: the text says the instance was kept where it said it was
// removed. Only the last occurrence is replaced, the clause the dispatch
// wrote; an embedded error's text before it is left as it was. It unwraps to
// the original, so errors.Is and errors.As see through it.
type keptInstanceError struct{ err error }

func (e keptInstanceError) Error() string {
	s := e.err.Error()
	i := strings.LastIndex(s, instanceRemovedClause)
	if i < 0 {
		return s
	}
	return s[:i] + instanceKeptClause + s[i+len(instanceRemovedClause):]
}

func (e keptInstanceError) Unwrap() error { return e.err }

// withKeptInstance is err as the rollback that kept the instance leaves it:
// an error that says the instance was removed now says it was kept, and any
// other error is returned as it is.
func withKeptInstance(err error) error {
	if err == nil || !strings.Contains(err.Error(), instanceRemovedClause) {
		return err
	}
	return keptInstanceError{err}
}

// recordReviewHeadFunc is the seam over recordReviewHead, so a test can make
// the write fail.
var recordReviewHeadFunc = recordReviewHead

// recordReviewHead adds sha, the pull-request head niwa watch is about to
// fetch into the review instance at instancePath, to the instance's
// review-head record, bound to the creation time its state records. Every
// head already recorded stays. Its error stops the stage or continuation
// before the fetch.
func recordReviewHead(workspaceRoot, instancePath, sha string) error {
	created, err := removal.InstanceCreated(instancePath)
	if err != nil {
		return fmt.Errorf("recording the PR head for the removal rule: the instance's creation time can't be read: %w", err)
	}
	h := reviewhead.Head{Repo: watch.DefaultCloneRelDir, Commit: sha}
	if err := reviewhead.Add(enginebase.HomeDir(), workspaceRoot, filepath.Base(instancePath), created, h); err != nil {
		return fmt.Errorf("recording the PR head for the removal rule: %w", err)
	}
	return nil
}
