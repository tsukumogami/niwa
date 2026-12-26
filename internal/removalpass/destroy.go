package removalpass

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// DestroyForceScanDeadline bounds a forced destroy's whole scan: the
// repositories' reads, the linked worktrees' and what the removal rule's
// verdict reads. It starts from the pass's budget for one unit. A variable so
// a test can shorten it.
var DestroyForceScanDeadline = PassDeadline

// DestroyScanResult is what a destroy's scan of one instance found.
type DestroyScanResult struct {
	Scan     workspace.InstanceScan
	Findings []workspace.RepoScan
	// judging is the set of linked worktrees the scan judged; nil when the
	// scan didn't finish in time to hand it back.
	Judging *DestroyWorktrees
	Err     error
}

// RunDestroyScan scans the instance at instanceDir for unpushed work and
// reads its linked worktrees. Unforced, it runs on the caller's ctx and the
// worktrees are the ones destroy will remove. Forced, it builds its own set
// of worktrees to judge and runs everything under ctx's deadline: every git
// call the scan makes is started on ctx, whatever the scan passes, and a scan
// still running at the deadline is given up on, with its error saying so.
//
// The forge it makes is new and asks GitHub again, so no answer of an earlier
// scan decides a removal. RecheckMerged asks once more right before the first
// deletion. opts come after niwa's own options, and only the verdict-only pass
// gives one, its run's shared forge.
func RunDestroyScan(ctx context.Context, scanEnv *removal.Env, workspaceRoot, instanceDir string, worktrees *DestroyWorktrees, releases release.Set, force bool, opts ...workspace.ScanOption) DestroyScanResult {
	run := func() DestroyScanResult {
		res := DestroyScanResult{Judging: worktrees}
		gitCmd := workspace.GitCommandFunc(scanEnv.ScanCommand)
		fetch := workspace.RemoteFetchFunc(scanEnv.ScanFetch)
		walkOf := func(w workspace.RepositoryWalkFunc) workspace.RepositoryWalkFunc { return w }
		if force {
			// A forced destroy's own worktrees read nothing; a second set,
			// read as an unforced destroy reads them, is what the scan judges.
			res.Judging = NewDestroyWorktrees(ctx, workspaceRoot, instanceDir, false)
			gitCmd = func(_ context.Context, dir string, env []string, args ...string) (*exec.Cmd, error) {
				return scanEnv.ScanCommand(ctx, dir, env, args...)
			}
			fetch = func(_ context.Context, dir, remote string, ids []string) (string, error) {
				return scanEnv.ScanFetch(ctx, dir, remote, ids)
			}
			walkOf = func(w workspace.RepositoryWalkFunc) workspace.RepositoryWalkFunc {
				return func(_ context.Context, dir string) []workspace.WalkedRepository { return w(ctx, dir) }
			}
		}
		scanOpts := []workspace.ScanOption{
			workspace.WithReleases(releases),
			workspace.WithForge(NewDestroyForge(func() string { return scanEnv.GitHubToken(ctx) })),
			// Each linked worktree is read once, through its repository's
			// worktree list, as cleanup reads it: read again as a repository
			// of its own, a detached HEAD a release lets go would still be
			// listed as unpushed work under the worktree's own name.
			workspace.WithRepositoryWalk(walkOf(CleanupScanWalk(DestroyScanWalk(scanEnv), res.Judging.Found))),
			workspace.WithGitCommand(gitCmd),
			workspace.WithRecheck(func(_ context.Context, dir, call string) error {
				return scanEnv.ScanRecheck(ctx, dir, call)
			}),
			workspace.WithCaseTwins(removal.DropCaseTwins),
			workspace.WithRemoteFetch(fetch),
			// A remote two instances share is asked once per pass: the Env
			// is the pass's, and so is its cache.
			workspace.WithRemoteReadCache(scanEnv.ScanRemoteReads(), func(_ context.Context, dir string, args []string) (string, bool) {
				return scanEnv.ScanRemoteKey(ctx, dir, args)
			}),
			// Every git call of the scan ends with ctx, forced or not: a
			// pass's unit whose budget ran out stops scanning there, rather
			// than reading every repository to the end, and is kept with
			// the scan named as what ran out of time.
			workspace.WithContext(ctx),
		}
		scan, err := workspace.ScanInstance(instanceDir, append(append(scanOpts, opts...), ExtraScanOptions...)...)
		res.Scan = scan
		if err != nil {
			res.Err = fmt.Errorf("scanning the instance's repositories: %w", err)
			return res
		}
		res.Findings, res.Err = res.Judging.Scan(ctx)
		if res.Err == nil && ctx.Err() != nil {
			// A call the deadline killed reads as a repository the scan
			// couldn't read, not as an error: the scan as a whole still
			// didn't finish, and a walk cut short may have listed fewer
			// repositories than there are. Forced or not, that is an
			// error, which keeps.
			if force {
				res.Err = scanCutOff(ctx)
			} else {
				res.Err = removal.StepTimedOut(ctx, "the scan")
			}
		}
		return res
	}
	if !force {
		return run()
	}
	done := make(chan DestroyScanResult, 1)
	go func() { done <- run() }()
	select {
	case res := <-done:
		return res
	case <-ctx.Done():
		// Whatever the scan is waiting on, it doesn't hold the destroy.
		// Its worktrees are closed once it returns.
		go func() {
			if res := <-done; res.Judging != nil && res.Judging != worktrees {
				res.Judging.Close()
			}
		}()
		return DestroyScanResult{Err: scanCutOff(ctx)}
	}
}

// scanCutOff is the error of a forced scan ctx's end stopped: its deadline, or
// a caller that gave up.
func scanCutOff(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return removal.StepTimedOut(ctx, "the scan")
	}
	return fmt.Errorf("the scan hit its deadline of %s", DestroyForceScanDeadline)
}

// RecheckMerged asks again about every branch scan let go because a merged pull
// request holds its commits, and returns what isn't proven now: the last look
// of every removal by hand. scanEnv and the forge it makes are new ones, so no
// answer the scan was given is used again. It asks nothing when the scan let no
// branch go this way.
//
// It has PassDeadline for itself, whatever the checks around it have: a GitHub
// that is slow to answer must not leave them less time to find what arrived.
func RecheckMerged(ctx context.Context, scanEnv *removal.Env, scan workspace.InstanceScan) workspace.InstanceScan {
	ctx, cancel := removal.WithLimit(ctx, PassDeadline, removal.LimitStep)
	defer cancel()
	return workspace.RecheckMerged(scan, append([]workspace.ScanOption{
		workspace.WithForge(NewDestroyForge(func() string { return scanEnv.GitHubToken(ctx) })),
		workspace.WithGitCommand(scanEnv.ScanCommand),
		workspace.WithRemoteFetch(scanEnv.ScanFetch),
		workspace.WithContext(ctx),
	}, ExtraScanOptions...)...)
}

// ExtraScanOptions are options a removal's scan and RecheckMerged add after
// their own, so they win.
// Only a test sets it: the scan reaches a GitHub remote by the network, which
// a test can't, so it hands the scan a git builder and a fetch that follow a
// local redirect and a fake forge.
var ExtraScanOptions []workspace.ScanOption

// JudgedWorktreePaths are the instance-relative paths of the worktrees the
// destroy judges itself, for the outside check not to count them again. It
// returns a non-nil slice on purpose, even when none were found: a nil
// Policy.JudgedWorktrees switches the outside check back to reap's
// whole-directory counting of .niwa/worktrees.
func JudgedWorktreePaths(found []removal.Worktree) []string {
	out := []string{}
	for _, w := range found {
		out = append(out, filepath.ToSlash(w.Rel))
	}
	return out
}
