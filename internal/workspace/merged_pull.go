package workspace

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
)

// A branch whose merged pull request holds its commits, when content can't
// show it: somebody else finished the branch, it was squash-merged, and later
// commits rewrote the same lines. The commits are safe on GitHub then, under
// refs/pull/<n>/head, which GitHub keeps after the branch is deleted.
//
// The proof is the commit, never a branch's name, and it has two halves, asked
// in this order:
//
//  1. GitHub, asked about the branch's exact tip, names a merged pull request
//     of the repository origin's URL names, into its default branch.
//  2. After that answer, origin itself is asked what refs/pull/<n>/head is
//     now, and that commit is the tip or has it as an ancestor.
//
// The first half alone isn't enough: GitHub can name a pull request for a
// commit its head doesn't reach. The second alone doesn't say it merged.
// Nothing the clone remembers stands in for either, and every answer that is
// missing, partial or late is no proof. A run that only prints verdicts asks
// the first about a commit once and uses the answer for every instance; the
// second is always asked, and what removes asks both again.

// mergedRemote is the one remote the proof reads: the clone URL's.
const mergedRemote = "origin"

// CommitPull is a pull request a forge names for a commit.
type CommitPull struct {
	Number int
	Merged bool
	// BaseRepo is the "owner/repo" the pull request is in, BaseRef the
	// branch it targets and BaseDefault that repository's default branch.
	BaseRepo    string
	BaseRef     string
	BaseDefault string
}

// MergedBranch is a local branch the scan let go because a merged pull request
// holds its commits.
type MergedBranch struct {
	Branch string
	Commit string
	// Repo is the GitHub repository, "owner/repo", and Pull the number of
	// the pull request in it.
	Repo string
	Pull int
	// dir is the working tree the scan read the branch in.
	dir string
}

// mergedAnswer is what asking about one tip came to.
type mergedAnswer struct {
	// pull is the pull request that holds the tip, 0 without proof, and repo
	// the repository it is in.
	pull int
	repo string
	// note is why there is no proof, when there is something to say: a
	// question that couldn't be asked or answered, or a pull request that
	// comes close. unverified is set for the first kind.
	note       string
	unverified bool
}

// mergedPull asks whether a merged pull request holds tip. An empty answer
// means GitHub names no merged one, or there is nobody to ask: the scan has no
// forge, or origin has no URL, more than one, or one that isn't on GitHub.
// originErr is why origin couldn't be read just now, nil when it could or
// wasn't tried: the proof needs its answer, so GitHub isn't asked then.
func mergedPull(ctx context.Context, dir, tip string, originErr error, cfg scanConfig) mergedAnswer {
	if cfg.forge == nil {
		return mergedAnswer{}
	}
	unknown := func(format string, a ...any) mergedAnswer {
		return mergedAnswer{unverified: true, note: fmt.Sprintf(format, a...)}
	}
	// With more than one URL, what GitHub is asked about and what git reads
	// could be two repositories.
	urls, err := gitOutput(cfg, dir, "config", "--get-all", "remote."+mergedRemote+".url")
	if err != nil && !exitedOne(err) {
		return unknown("whether a merged pull request holds these commits wasn't checked: %s's URL couldn't be read: %s", mergedRemote, oneLine(err))
	}
	if err != nil || strings.Count(strings.TrimSpace(urls), "\n") > 0 {
		return mergedAnswer{}
	}
	owner, name, ok := githubOwnerRepo(strings.TrimSpace(urls))
	if !ok {
		return mergedAnswer{}
	}
	if originErr != nil {
		return unknown("whether a merged pull request holds these commits wasn't checked: %s", couldntReach(mergedRemote, originErr))
	}

	lctx, cancel := context.WithTimeoutCause(ctx, cfg.networkTimeout, fmt.Errorf("timed out after %s", cfg.networkTimeout))
	defer cancel()
	pulls, err := cfg.forge.CommitPulls(lctx, owner, name, tip)
	switch {
	case errors.Is(err, ErrForgeStopped):
		// A forge that says why it stopped says it after the error's words.
		_, why, _ := strings.Cut(oneLine(err), ErrForgeStopped.Error())
		return unknown("whether a merged pull request holds these commits wasn't checked on GitHub%s", why)
	case errors.Is(err, context.DeadlineExceeded) && errors.Is(lctx.Err(), context.DeadlineExceeded):
		return unknown("asking GitHub whether a merged pull request holds these commits %s", ranOut(lctx))
	case err != nil:
		return unknown("asking GitHub whether a merged pull request holds these commits failed: %s", oneLine(err))
	}

	repo := owner + "/" + name
	var answer mergedAnswer
	for _, p := range pulls {
		if !p.Merged {
			continue
		}
		var a mergedAnswer
		switch {
		case !strings.EqualFold(p.BaseRepo, repo):
			a.note = fmt.Sprintf("PR #%d with these commits merged in %s, not in %s", p.Number, p.BaseRepo, repo)
		case p.BaseRef != p.BaseDefault:
			a.note = fmt.Sprintf("PR #%d with these commits merged into %s, not the default branch", p.Number, p.BaseRef)
		default:
			holds, err := pullHolds(dir, tip, p.Number, cfg)
			switch {
			case err != nil:
				a = unknown("PR #%d merged, but whether it still holds these commits couldn't be checked: %s", p.Number, oneLine(err))
			case holds:
				return mergedAnswer{pull: p.Number, repo: repo}
			default:
				a.note = fmt.Sprintf("PR #%d merged, but its head on %s doesn't hold these commits", p.Number, mergedRemote)
			}
		}
		// A check that couldn't run is what a person can act on, so it is
		// told before a pull request that came close.
		if answer.note == "" || (a.unverified && !answer.unverified) {
			answer = a
		}
	}
	return answer
}

// pullHolds reports whether the head pull request number has on origin right
// now is tip or has it as an ancestor. The head is read from origin by this
// call, never from an answer the pass has: the caller has just heard from
// GitHub, and an older listing says nothing about now.
func pullHolds(dir, tip string, number int, cfg scanConfig) (bool, error) {
	ref := fmt.Sprintf("refs/pull/%d/head", number)
	out, err := gitNetworkCall(cfg, dir, "ls-remote", mergedRemote, ref)
	if err != nil {
		return false, err
	}
	head := ""
	for _, line := range strings.Split(out, "\n") {
		// ls-remote matches a pattern against the end of a ref's name too.
		if sha, name, ok := strings.Cut(line, "\t"); ok && name == ref {
			head = sha
		}
	}
	switch head {
	case "":
		return false, nil
	case tip:
		return true, nil
	}
	if !hasCommit(cfg, dir, head) {
		if cfg.fetch == nil {
			return false, errors.New("the scan has no scratch store to fetch it into")
		}
		ctx, cancel := context.WithTimeout(cfg.baseContext(), cfg.networkTimeout)
		defer cancel()
		objects, err := cfg.fetch(ctx, dir, mergedRemote, []string{head})
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return false, fmt.Errorf("fetching from %s timed out after %s", mergedRemote, cfg.networkTimeout)
			}
			return false, err
		}
		cfg.objectEnv = []string{"GIT_ALTERNATE_OBJECT_DIRECTORIES=" + objects}
	}
	_, err = gitOutput(cfg, dir, "merge-base", "--is-ancestor", tip, head)
	if err != nil && !exitedOne(err) {
		return false, err
	}
	return err == nil, nil
}

// exitedOne reports whether err is a git call that ran and exited 1, which for
// `git config --get-all` and `git merge-base --is-ancestor` is the answer no.
// Any other failure is no answer.
func exitedOne(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 1
}

// couldntReach says that remote didn't answer, and why.
func couldntReach(remote string, err error) string {
	return fmt.Sprintf("couldn't reach %s: %s", remote, oneLine(err))
}

// explain puts the answer's note in reason, a branch's finding, in place of
// what the finding says when all that is known is that content didn't match. A
// finding that already says origin couldn't be reached is left as it is.
func (a mergedAnswer) explain(reason, notMatched string) string {
	if a.note == "" || strings.Contains(reason, couldntReach(mergedRemote, errors.New(""))) {
		return reason
	}
	return strings.TrimSuffix(reason, notMatched) + "; " + a.note
}

// RecheckMerged asks once more about every branch scan let go for a merged
// pull request, and returns a finding for each one that isn't proven now. It
// is for right before a removal, which can come long after the scan: opts are
// a scan's, with a forge that has asked nothing yet, since a stored answer
// can't stand in for the last look.
func RecheckMerged(scan InstanceScan, opts ...ScanOption) InstanceScan {
	cfg := newScanConfig(opts)
	cfg.slots = make(chan struct{}, repoScanWorkers)
	cfg.slots <- struct{}{} // this goroutine's
	out := InstanceScan{InstanceName: scan.InstanceName, InstanceDir: scan.InstanceDir}
	for _, r := range scan.Repos {
		losses := make([]*Loss, len(r.Merged))
		judgeEach(cfg, len(r.Merged), func(i int) {
			m := r.Merged[i]
			a := mergedPull(cfg.baseContext(), m.dir, m.Commit, nil, cfg)
			if a.pull != 0 {
				return
			}
			l := &Loss{Kind: LossUnlanded, Branch: m.Branch,
				Detail: fmt.Sprintf("merged PR #%d held these commits when niwa first asked, and that can't be shown any more", m.Pull)}
			if a.unverified {
				l.Kind = LossUnverified
			}
			if a.note != "" {
				l.Detail += ": " + a.note
			}
			losses[i] = l
		})
		found := RepoScan{Name: r.Name}
		for _, l := range slices.DeleteFunc(losses, func(l *Loss) bool { return l == nil }) {
			found.Losses = append(found.Losses, *l)
		}
		if found.HasLoss() {
			out.Repos = append(out.Repos, found)
		}
	}
	return out
}
