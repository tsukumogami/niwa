package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// worktreeVerdictDeadline bounds one worktree's verdict. It equals the
// removal gate's budget but is its own variable, so the two can change
// apart, and a test can shorten it.
var worktreeVerdictDeadline = 30 * time.Second

// worktreeVerdict asks the removal rule about one active worktree before a
// non-forced removal deletes it. It returns either the SweptWorktree the
// caller passes to worktree.DestroySession as both git invoker and remover,
// or, with swept nil, the reason the worktree stays: the text of its first
// kept line after the worktree's name. A nil swept always comes with a
// non-empty reason. done releases the rule's environment and is never nil;
// the caller calls it once DestroySession has returned.
//
// The kept lines go to w in the rule's form, "niwa: kept <worktree>:
// repository check: <evidence>", or "niwa: kept <worktree>: <reason>" when
// the verdict was never reached. The worktree is named by its path relative
// to its instance, so the name reportKeptUnit caps at 80 characters keeps
// the part that tells two worktrees apart.
//
// The workspace configuration is read from the workspace root, never from
// inside the instance when the instance has a root above it: the
// instance's parent when that is a workspace root listing the instance, and
// the instance itself only in the single-instance layout. Anything else
// keeps. The helper calls no removal gate, reads no session facts and lists
// no processes: the caller's own event is the liveness verdict.
func worktreeVerdict(w io.Writer, instanceRoot string, st worktree.SessionLifecycleState, baseline map[string]string, deadline time.Duration) (swept *removal.SweptWorktree, done func(), keptReason string) {
	done = func() {}
	name := worktreeKeptName(instanceRoot, st.WorktreePath)
	keep := func(reason string) (*removal.SweptWorktree, func(), string) {
		reportKeptUnit(w, removalpass.KeptUnit{Name: name, Reason: reason})
		return nil, done, reason
	}

	root, ok := verdictWorkspaceRoot(instanceRoot)
	if !ok {
		return keep("the instance's workspace root can't be found")
	}
	cfg, cfgErr := sessionlist.LoadWorkspaceConfig(root)
	var settingsErr *config.RemovalSettingsError
	if errors.As(cfgErr, &settingsErr) {
		return keep("the workspace's removal settings are invalid")
	}
	if cfgErr != nil {
		return keep("the workspace configuration can't be read: " + cfgErr.Error())
	}

	env := removalpass.NewRemovalEnv(root, enginebase.HomeDir(), os.Getenv("PATH"))
	policy := removalpass.RemovalPolicy(cfg, env)
	ctx, cancel := context.WithTimeout(context.Background(), deadline)
	defer cancel()
	q := removal.WorktreeQuery{
		Instance: instanceRoot,
		WorkTree: st.WorktreePath,
		Branch:   st.EffectiveBranchName(),
	}
	if baseline != nil {
		q.Baseline = worktree.BaselineMatcher(ctx, st.WorktreePath, baseline)
	}
	s, verdict := env.EvaluateWorktree(ctx, q, policy)
	if ctx.Err() != nil {
		env.Close()
		return keep(fmt.Sprintf("the worktree's verdict timed out after %s", deadline))
	}
	if s == nil || verdict.Kind != removal.Reap {
		env.Close()
		lines := removalpass.KeptUnitLines(name, verdict)
		for _, k := range lines {
			reportKeptUnit(w, k)
		}
		first := lines[0]
		if first.Reason != "" {
			return nil, done, first.Reason
		}
		return nil, done, fmt.Sprintf("%s check: %s", first.Check.Name, first.Check.Evidence)
	}
	return s, env.Close, ""
}

// worktreeKeptName names a worktree in a kept line: its path relative to
// the instance (".niwa/worktrees/<dir>"), compared with links resolved when
// the two are spelled differently, or the path as recorded when it isn't
// under the instance.
func worktreeKeptName(instanceRoot, worktreePath string) string {
	for _, pair := range [][2]string{
		{filepath.Clean(instanceRoot), filepath.Clean(worktreePath)},
		{resolvePathForCompare(instanceRoot), resolvePathForCompare(worktreePath)},
	} {
		rel, err := filepath.Rel(pair[0], pair[1])
		if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return filepath.ToSlash(rel)
		}
	}
	return worktreePath
}

// verdictWorkspaceRoot finds the workspace root whose configuration judges
// the instance's worktrees. The parent is checked first: when it is a
// workspace root and lists this instance (links resolved), it is the root,
// and nothing inside the instance is read. Otherwise the instance is its
// own root only in the single-instance layout, a workspace root whose
// instance.json names it an instance. The order matters:
// IsSingleInstanceLayout holds for any ordinary child instance, so asked
// first it would take a configuration planted inside one.
func verdictWorkspaceRoot(instanceRoot string) (string, bool) {
	inst := filepath.Clean(instanceRoot)
	parent := filepath.Dir(inst)
	if parent != inst && workspace.IsWorkspaceRoot(parent) {
		if instances, err := workspace.EnumerateInstances(parent); err == nil {
			want := resolvePathForCompare(inst)
			for _, c := range instances {
				if resolvePathForCompare(c) == want {
					return parent, true
				}
			}
		}
	}
	if workspace.IsWorkspaceRoot(inst) && workspace.IsSingleInstanceLayout(inst) {
		return inst, true
	}
	return "", false
}

// recordedFingerprints is the baseline a session record holds for the
// verdict: its ignored-file fingerprints, nil when it has none.
func recordedFingerprints(st worktree.SessionLifecycleState) map[string]string {
	if st.IgnoredFingerprints == nil {
		return nil
	}
	return st.IgnoredFingerprints.Files
}
