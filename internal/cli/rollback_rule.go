package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/reviewhead"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// rollbackUnit is what a caller outside the pass tells the removal rule
// about an instance it is about to destroy: a failed dispatch's rollback,
// the watch's discard of a staged review, or the watch's failed-stage
// rollback. The caller knows the session's liveness itself, so the rule is
// given that verdict rather than a claude agents listing.
type rollbackUnit struct {
	// Name is the instance's name for the kept line; empty uses the
	// directory's name.
	Name string
	// InstancePath is the instance directory.
	InstancePath string
	// Liveness and LivenessReason are the caller's verdict on the session
	// behind the instance. The rule's process listing still keeps an
	// instance with a live process in it, whatever the caller says.
	Liveness       removal.Liveness
	LivenessReason string
	// SessionID, when set, is the session whose job directory the rule
	// judges with the instance. Empty judges the instance alone and reads no
	// jobs root.
	SessionID string
	// Discarded are the instance-relative paths of files a person asked to
	// discard with the instance (removal.Unit.Discarded).
	Discarded []string
}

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
func keptUnitsByRule(workspaceRoot string, u rollbackUnit) []keptUnit {
	name := u.name()
	verdict, unasked := judgeByRule(workspaceRoot, u)
	if unasked != "" {
		return []keptUnit{{Name: name, Reason: unasked}}
	}
	if verdict.Kind == removal.Reap {
		if _, err := recordLeftoversLetGo(workspaceRoot, u.InstancePath, verdict.LetGo); err != nil {
			return []keptUnit{{Name: name, Reason: err.Error()}}
		}
		return nil
	}
	return keptUnitLines(name, verdict)
}

// keptWhys is what kept an instance, each reason cleaned as reportKeptUnit
// prints it, for a caller's own line.
func keptWhys(kept []keptUnit) string {
	whys := make([]string, len(kept))
	for i, k := range kept {
		if k.Reason == "" {
			whys[i] = keptCheckLine(k.Check)
		} else {
			whys[i] = removal.ScrubEvidence(k.Reason, 400)
		}
	}
	return strings.Join(whys, "; ")
}

// recordLeftoversLetGo writes the removal record of the leftover commits a
// removal of the instance lets go, and returns its name for
// takeBackRemovalRecord. With none it writes nothing and returns "". The
// caller removes nothing on an error.
func recordLeftoversLetGo(workspaceRoot, instancePath string, letGo []release.LetGo) (string, error) {
	if len(letGo) == 0 {
		return "", nil
	}
	// An instance with no creation time that can be read is recorded without.
	created, _ := removal.InstanceCreated(instancePath)
	name, err := writeInstanceRemovalRecord(workspaceRoot, instancePath, created, nil, nil, letGo)
	if err != nil {
		return "", fmt.Errorf(removalRecordUnwritten+": the removal record of the commits let go couldn't be written: %w", err)
	}
	return name, nil
}

// letGoNotIn returns the commits of letGo that listed doesn't hold for the
// same repository.
func letGoNotIn(letGo, listed []release.LetGo) []release.LetGo {
	var out []release.LetGo
	for _, c := range letGo {
		if !slices.ContainsFunc(listed, func(l release.LetGo) bool { return l.Repo == c.Repo && l.Commit == c.Commit }) {
			out = append(out, c)
		}
	}
	return out
}

// A removal record is taken back only while everything it lists is still
// there. Once a removal step that could have deleted any of it has started, the
// record stays, whether or not the step succeeded: a record of something still
// there costs a line in the log, and a missing one hides a loss.
//
// A claude rm is such a step for everything a record can list. It deletes the
// session's job directory, and a worktree Claude Code made for the session,
// with its log and its branch, and it can fail after it deleted some of that.

// claudeRmNeverRan reports whether err, of removeClaudeSessionFunc, is niwa's
// own refusal to start claude rm. After any other error it may have run.
func claudeRmNeverRan(err error) bool {
	var vet *removal.VetError
	var refused *claudeRemovalRefusal
	return errors.As(err, &vet) || errors.As(err, &refused)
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

// name is the unit's name for the kept line.
func (u rollbackUnit) name() string {
	if u.Name != "" {
		return u.Name
	}
	return filepath.Base(u.InstancePath)
}

// judgeByRule is the question keptByRule asks, without its lines: the rule's
// verdict on u, or in unasked why the rule couldn't be asked, which keeps. An
// instance that isn't on disk reads as Reap with no check. It writes and
// removes nothing, so a caller can ask it before its first step.
func judgeByRule(workspaceRoot string, u rollbackUnit) (verdict removal.Verdict, unasked string) {
	keep := func(reason string) (removal.Verdict, string) { return removal.Verdict{}, reason }

	if _, err := os.Lstat(u.InstancePath); errors.Is(err, fs.ErrNotExist) {
		return removal.Verdict{Kind: removal.Reap}, ""
	} else if err != nil {
		return keep("its instance can't be read: " + err.Error())
	}

	cfg, cfgErr := loadWorkspaceConfig(workspaceRoot)
	if removalSettingsInvalid(cfgErr) {
		return keep("the workspace's removal settings are invalid")
	}
	if cfgErr != nil {
		return keep("the workspace configuration can't be read: " + cfgErr.Error())
	}

	// The jobs root serves two reads. A session the caller names has its job
	// directory judged with the instance, and a root that can't be resolved
	// then keeps, as before. The session facts read it only to tell a deleted
	// Claude Code session, so with no session named an unresolved root reads
	// no session as deleted, which can only keep more.
	jobsDir, jobDir, factsJobsDir := "", "", ""
	if root, err := passJobsRoot(); err == nil {
		factsJobsDir = root
	} else if u.SessionID != "" {
		return keep(jobsRootReason(err))
	}
	if u.SessionID != "" {
		jobsDir, jobDir = factsJobsDir, jobDirFor(factsJobsDir, u.SessionID)
	}

	ctx, cancel := context.WithTimeout(context.Background(), passDeadline)
	defer cancel()
	// One clock reading for the facts and the rule, as a pass takes one. The
	// sessions are every dispatch mapping naming the instance, not only the
	// session the caller holds, so every path finds the same sessions.
	now := time.Now()
	sessions, read := unitSessionFactsFunc(ctx, workspaceRoot, u.InstancePath, factsJobsDir, now)
	if !read {
		return keep("its sessions' facts could not be read")
	}
	env := newRemovalEnv(workspaceRoot, userHomeDir(), os.Getenv("PATH"))
	defer env.Close()
	policy := removalPolicy(cfg, env)
	policy.JobsRoot = jobsDir
	policy.Now = now
	policy.Processes = listProcessesFunc(ctx, env)
	policy.Processes.Attribute([]string{u.InstancePath}, nil)

	unit := removal.Unit{
		Name:           u.name(),
		InstancePath:   u.InstancePath,
		Liveness:       u.Liveness,
		LivenessReason: u.LivenessReason,
		JobDir:         jobDir,
		SessionID:      u.SessionID,
		Sessions:       sessions,
		Discarded:      u.Discarded,
	}
	// A review instance's pull-request clone is judged against the heads
	// niwa watch recorded for it, never skipped: the pull request's own
	// commits don't keep the instance and a reviewer's commit does. A
	// review with no record keeps on its clone, the refused and setup-failed
	// launch rollbacks included.
	unit.ReviewHeads, unit.ReviewHeadsErr = loadReviewHeads(workspaceRoot, u.InstancePath)
	return removal.Evaluate(ctx, unit, policy), ""
}

// withdrawKeptReviewTrust withdraws the Claude trust grants a review
// instance's state records once the removal rule has kept the instance the
// watch would have destroyed. The destroy would have withdrawn them; a kept
// review instance holds the PR's content and must not stay trusted while it
// waits for a later reap. The warnings pass removal.ScrubEvidence on their
// way to stderr, as a destroy's do (realDestroyInstance).
func withdrawKeptReviewTrust(instancePath string) {
	w := newScrubLineWriter(os.Stderr, 400)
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

// loadReviewHeads reads the review-head record of the instance at
// instancePath from niwa's host store, bound to the creation time its state
// records, for the removal rule's Unit. An instance that isn't a review
// instance has none. A review instance whose record, or creation time,
// can't be read gets the reason back, which keeps it.
func loadReviewHeads(workspaceRoot, instancePath string) ([]removal.ReviewHead, string) {
	if !workspace.IsReviewInstance(instancePath) {
		return nil, ""
	}
	created, err := removal.InstanceCreated(instancePath)
	if err != nil {
		return nil, reviewhead.ErrUnreadable.Error() + ": the instance's creation time can't be read: " + err.Error()
	}
	heads, err := reviewhead.Load(userHomeDir(), workspaceRoot, filepath.Base(instancePath), created)
	if err != nil {
		return nil, err.Error()
	}
	out := make([]removal.ReviewHead, 0, len(heads))
	for _, h := range heads {
		out = append(out, removal.ReviewHead{Repo: h.Repo, Commit: h.Commit})
	}
	return out, ""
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
	if err := reviewhead.Add(userHomeDir(), workspaceRoot, filepath.Base(instancePath), created, h); err != nil {
		return fmt.Errorf("recording the PR head for the removal rule: %w", err)
	}
	return nil
}
