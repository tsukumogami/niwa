package removalpass

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/reviewhead"
	"github.com/tsukumogami/niwa/internal/sessionhold"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// RollbackUnit is what a caller outside the pass tells the removal rule
// about an instance it is about to destroy: a failed dispatch's rollback,
// the watch's discard of a staged review, or the watch's failed-stage
// rollback. The caller knows the session's liveness itself, so the rule is
// given that verdict rather than a claude agents listing.
type RollbackUnit struct {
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
	// DiscardedDirs are the instance-relative paths of folders that hold
	// nothing to save (removal.Unit.DiscardedDirs).
	DiscardedDirs []string
	// JustCreated says the caller made the instance in this same run. Only a
	// caller that did may set it, once its create has succeeded, or has failed
	// after it made the directory itself (CreateOptions.RemoveOnFailure): no
	// earlier session can be recorded for such an instance, so a damaged
	// session store (storeDamaged) doesn't keep it, and no program can have a
	// session of it open, so neither the holder records nor Claude Code's are
	// asked. Without it, every error reading the store keeps.
	JustCreated bool
	// RegisteredOnly asks HeldByProgram in place of OpenHold: only a hold a
	// program registered on the instance keeps it, not a process that has its
	// session open. It is for a command a person gives for one instance, and for
	// a staging that failed and takes back the instance it made itself. The field
	// of the same name on OpenQuestion asks about holds on the sessions too.
	RegisteredOnly bool
}

// Label is the unit's name for the kept line.
func (u RollbackUnit) Label() string {
	if u.Name != "" {
		return u.Name
	}
	return filepath.Base(u.InstancePath)
}

// JudgeByRule asks the removal rule about u and returns its verdict, or in
// unasked why the rule couldn't be asked, which keeps. An instance that isn't
// on disk reads as Reap with no check. It writes and removes nothing, so a
// caller can ask it before its first step. It asks who has a session of the
// instance open (OpenHold) before the rule and again after it, each time with a
// read of its own; u's JustCreated and RegisteredOnly change that. It takes no
// lock: the answer about registered holds is good only while the caller has the
// instance's lock, and the one about processes only for the moment. jobsRoot
// resolves Claude Code's jobs root, once, and without one no session can be told
// to be closed. Warnings of the reads go to warn. Every git call runs under ctx,
// and an instance is kept when ctx ends first.
func JudgeByRule(ctx context.Context, workspaceRoot string, u RollbackUnit, jobsRoot func() (string, error), warn io.Writer) (verdict removal.Verdict, unasked string) {
	keep := func(reason string) (removal.Verdict, string) { return removal.Verdict{}, reason }

	if _, err := os.Lstat(u.InstancePath); errors.Is(err, fs.ErrNotExist) {
		return removal.Verdict{Kind: removal.Reap}, ""
	} else if err != nil {
		return keep("its instance can't be read: " + err.Error())
	}
	jobsRoot = sync.OnceValues(jobsRoot)
	hold := func() KeepWhy {
		switch {
		case u.JustCreated:
			return KeepWhy{}
		case u.RegisteredOnly:
			return HeldByProgram(workspaceRoot, u.InstancePath, time.Now())
		}
		jobsDir, err := jobsRoot()
		if err != nil {
			jobsDir = ""
		}
		return OpenHold(OpenQuestion{Root: workspaceRoot, Instance: u.InstancePath, JobsDir: jobsDir, Now: time.Now()})
	}
	// Whether a session is open that can't be told here is asked again after the
	// rule, so the rule's own reasons, which may say what is wrong, come first.
	if why := hold(); why.Reason != "" && !strings.HasPrefix(why.Reason, sessionhold.ReasonOpenElsewhereUnknown) {
		return removal.Verdict{Kind: removal.Keep, Checks: []removal.Check{holdCheck(why)}}, ""
	}

	cfg, cfgErr := sessionlist.LoadWorkspaceConfig(workspaceRoot)
	if RemovalSettingsInvalid(warn, cfgErr) {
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
	jobsRootDir, jobsErr := jobsRoot()
	if jobsErr != nil {
		jobsRootDir = ""
	}
	jobsDir, jobDir := "", ""
	if u.SessionID != "" {
		if jobsErr != nil {
			return keep(JobsRootReason(jobsErr))
		}
		jobsDir, jobDir = jobsRootDir, JobDirFor(jobsRootDir, u.SessionID)
	}

	ctx, cancel := context.WithTimeout(ctx, PassDeadline)
	defer cancel()
	// One clock reading for the facts and the rule, as a pass takes one. The
	// sessions are every dispatch mapping naming the instance, not only the
	// session the caller holds, so every path finds the same sessions.
	now := time.Now()
	var sessions []removal.SessionFacts
	if !u.JustCreated || !storeDamaged(workspaceRoot) {
		var read bool
		sessions, read = UnitSessionFactsFunc(ctx, workspaceRoot, u.InstancePath, jobsRootDir, now, warn)
		if !read {
			return keep("its sessions' facts could not be read")
		}
	}
	env := NewRemovalEnv(workspaceRoot, enginebase.HomeDir(), os.Getenv("PATH"), removal.WithContext(ctx))
	defer env.Close()
	policy := RemovalPolicy(cfg, env)
	policy.JobsRoot = jobsDir
	policy.Now = now
	policy.Processes = ListProcessesFunc(ctx, env)
	policy.Processes.Attribute([]string{u.InstancePath}, nil)

	unit := removal.Unit{
		Name:           u.Label(),
		InstancePath:   u.InstancePath,
		Liveness:       u.Liveness,
		LivenessReason: u.LivenessReason,
		JobDir:         jobDir,
		SessionID:      u.SessionID,
		Sessions:       sessions,
		Discarded:      u.Discarded,
		DiscardedDirs:  u.DiscardedDirs,
	}
	// A review instance's pull-request clone is judged against the heads
	// niwa watch recorded for it, never skipped: the pull request's own
	// commits don't keep the instance and a reviewer's commit does. A
	// review with no record keeps on its clone, the refused and setup-failed
	// launch rollbacks included.
	unit.ReviewHeads, unit.ReviewHeadsErr = LoadReviewHeads(workspaceRoot, u.InstancePath)
	verdict = judgeByRuleFunc(ctx, unit, policy)
	// Judging takes a while, and a program can have opened a session of the
	// instance meanwhile.
	if why := hold(); why.Reason != "" {
		verdict = keptByHold(verdict, why)
	}
	return verdict, ""
}

// judgeByRuleFunc is the rule JudgeByRule judges with; a test swaps it for a
// verdict the rule doesn't give there. It isn't EvaluateFunc, which only the
// passes judge with: swapping that one changes nothing here.
var judgeByRuleFunc = removal.Evaluate

// keptByHold is the verdict v once why keeps the instance too. One that let the
// instance go keeps for the hold alone. One that kept it says so beside its other
// checks, since a caller may set those aside, and trims nothing any more.
func keptByHold(v removal.Verdict, why KeepWhy) removal.Verdict {
	if v.Kind == removal.Reap {
		v = removal.Verdict{}
	}
	v.Kind, v.Trim = removal.Keep, nil
	v.Checks = append(v.Checks, holdCheck(why))
	return v
}

// storeDamaged reports whether the session store of workspaceRoot is there and
// can't be read, as when a file is in the folder's place. It is false when
// the workspace's configuration folder is missing or being replaced, and when
// the store or a record goes through a link niwa doesn't follow.
func storeDamaged(workspaceRoot string) bool {
	_, err := workspace.ListSessionMappings(workspaceRoot)
	return err != nil && !config.StoreUnread(err)
}

// RecordLeftoversLetGo writes the removal record of the leftover commits a
// removal of the instance lets go, and returns its name. With none it writes
// nothing and returns "". The caller removes nothing on an error.
func RecordLeftoversLetGo(workspaceRoot, instancePath string, letGo []release.LetGo) (string, error) {
	if len(letGo) == 0 {
		return "", nil
	}
	// An instance with no creation time that can be read is recorded without.
	created, _ := removal.InstanceCreated(instancePath)
	name, err := WriteRemovalRecord(workspaceRoot, release.Removal{
		Instance:      filepath.Base(instancePath),
		Created:       created,
		WorkspaceRoot: workspaceRoot,
		RemovedAt:     time.Now(),
		LetGo:         letGo,
	}, instancePath)
	if err != nil {
		return "", fmt.Errorf(RemovalRecordUnwritten+": the removal record of the commits let go couldn't be written: %w", err)
	}
	return name, nil
}

// LoadReviewHeads reads the review-head record of the instance at
// instancePath from niwa's host store, bound to the creation time its state
// records, for the removal rule's Unit. An instance that isn't a review
// instance has none. A review instance whose record, or creation time,
// can't be read gets the reason back, which keeps it.
func LoadReviewHeads(workspaceRoot, instancePath string) ([]removal.ReviewHead, string) {
	if !workspace.IsReviewInstance(instancePath) {
		return nil, ""
	}
	created, err := removal.InstanceCreated(instancePath)
	if err != nil {
		return nil, reviewhead.ErrUnreadable.Error() + ": the instance's creation time can't be read: " + err.Error()
	}
	heads, err := reviewhead.Load(enginebase.HomeDir(), workspaceRoot, filepath.Base(instancePath), created)
	if err != nil {
		return nil, err.Error()
	}
	out := make([]removal.ReviewHead, 0, len(heads))
	for _, h := range heads {
		out = append(out, removal.ReviewHead{Repo: h.Repo, Commit: h.Commit})
	}
	return out, ""
}
