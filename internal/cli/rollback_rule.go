package cli

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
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
	// NotWork, when set, is the repositories the rule reads as holding none
	// of the person's work (removal.Policy.NotWork). A command a person runs
	// to remove the instance sets it, as niwa destroy leaves out the same
	// clone, and so does the rollback of a review launch Claude Code refused,
	// which never produced a session. Any other failed stage's rollback keeps
	// judging a review's pull-request clone, so the instance stays for
	// inspection.
	NotWork []string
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
func keptByRule(w io.Writer, workspaceRoot string, u rollbackUnit) bool {
	name := u.Name
	if name == "" {
		name = filepath.Base(u.InstancePath)
	}
	keep := func(reason string) bool {
		reportKeptUnit(w, keptUnit{Name: name, Reason: reason})
		return true
	}

	if _, err := os.Lstat(u.InstancePath); errors.Is(err, fs.ErrNotExist) {
		return false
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
	policy.NotWork = u.NotWork
	policy.Now = now
	policy.Processes = listProcessesFunc(ctx, env)
	policy.Processes.Attribute([]string{u.InstancePath}, nil)

	verdict := removal.Evaluate(ctx, removal.Unit{
		Name:           name,
		InstancePath:   u.InstancePath,
		Liveness:       u.Liveness,
		LivenessReason: u.LivenessReason,
		JobDir:         jobDir,
		Sessions:       sessions,
	}, policy)
	if verdict.Kind == removal.Reap {
		return false
	}
	for _, k := range keptUnitLines(name, verdict) {
		reportKeptUnit(w, k)
	}
	return true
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
