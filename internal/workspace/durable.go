// Package workspace, file durable.go: decides whether the commits a local
// branch (or a detached HEAD) carries would survive deleting the clone.
//
// Local bookkeeping can't answer that. A branch's upstream setting says
// nothing about where its content went: a squash merge lands the content on
// the default branch as a new commit, so the branch never becomes an ancestor
// of it, and a remote-tracking ref can outlive the remote branch it mirrors.
// The test here asks the remote instead, at scan time, and treats a commit as
// durable only when one of these holds:
//
//  1. It is an ancestor of a remote's default branch (after refreshing that
//     branch with a bounded fetch).
//  2. Its changes are already on the default branch by content: merging the
//     branch into some first-parent default-branch commit since the fork
//     changes nothing (`git merge-tree --write-tree`). This is what recognises
//     a squash merge, and it keeps recognising it after the default branch
//     moves on.
//  3. It is contained in a remote branch that exists right now (`git
//     ls-remote`), and the forge says no merged or closed pull request has that
//     branch as its head. A merged PR's head branch is about to be deleted, so
//     only test 2 can pass its commits; that is what catches commits pushed
//     after the merge.
//  4. It is the tip of a local branch, and a merged pull request holds that
//     exact commit (merged_pull.go).
//
// Anything else is at risk, and so is every case where a check couldn't run
// (remote unreachable, forge unavailable, git too old for merge-tree): the
// finding names the branch and the reason, and never passes silently.
package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tsukumogami/niwa/internal/release"
)

// HeadPRState is a forge's answer about the pull requests whose head is a
// given branch.
type HeadPRState int

const (
	// HeadPRNone: no pull request has ever used this branch as its head.
	HeadPRNone HeadPRState = iota + 1
	// HeadPROpen: an open pull request uses this branch as its head, so the
	// forge keeps the branch at least until that PR is resolved.
	HeadPROpen
	// HeadPRMerged: a merged pull request used this branch as its head and no
	// open one does. The branch is due for deletion.
	HeadPRMerged
	// HeadPRClosed: only closed, unmerged pull requests used this branch. An
	// abandoned branch; nothing keeps it.
	HeadPRClosed
)

// HeadPR is a forge's answer for one head branch. Number is the pull request
// the state refers to (0 for HeadPRNone).
//
// Fork is set when the branch lives in a fork and the answer comes from the
// parent repository's pull requests. An open pull request then keeps the
// branch only when its head holds the local commits, which the forge can't
// judge: it lists the open pull requests' heads in Open, and the scan
// compares them with the tip.
type HeadPR struct {
	State  HeadPRState
	Number int
	Fork   bool
	Open   []OpenPull
}

// OpenPull is an open pull request and the commit its head is at.
type OpenPull struct {
	Number  int
	HeadSHA string
}

// Forge looks up pull requests by head branch and by commit. Implementations
// talk to a forge's API; ScanInstance only asks for repositories on github.com.
type Forge interface {
	HeadPR(ctx context.Context, owner, repo, branch string) (HeadPR, error)
	// CommitPulls is every pull request owner/repo names for the commit sha,
	// none when it doesn't know the commit. An answer that may be missing one
	// is an error.
	CommitPulls(ctx context.Context, owner, repo, sha string) ([]CommitPull, error)
}

// ErrForgeStopped is what a Forge returns for a question it didn't send, or
// whose answer was the one that made it stop: a refusal that covers every
// question, or a limit of the caller's. It is no answer about the branch, so
// the branch is unverified. A caller that says why it stopped once for
// everything it covers returns this alone; one that doesn't wraps it, with the
// reason after its words.
var ErrForgeStopped = errors.New("niwa had stopped asking GitHub")

// ScanOption configures ScanInstance and ScanInstancesParallel.
type ScanOption func(*scanConfig)

type scanConfig struct {
	forge          Forge
	networkTimeout time.Duration

	// releases are the instance's releases (WithReleases); the zero set
	// releases nothing.
	releases release.Set
	// releasesFor, when set (WithReleasesFor), gives each scanned directory
	// its own releases, read when its scan starts.
	releasesFor func(dir string) release.Set

	// git builds every git call the scan makes, the git version read
	// included: nothing in the scan starts git any other way. It is the only
	// field of its kind here.
	git GitCommandFunc
	// caseTwins, when set, drops from a status's untracked paths the ones
	// that are a tracked file under a name whose case differs only on disk.
	caseTwins CaseTwinFunc
	// recheck, when set (WithRecheck), checks a repository again after each
	// call that can start a program its configuration names.
	recheck RecheckFunc
	// walk, when set (WithRepositoryWalk), names the repositories the scan
	// reads in place of its own search for .git directories. It is not a
	// builder: it returns no command.
	walk RepositoryWalkFunc
	// liveDefaults is set when the builder came from WithGitCommand: a
	// remote's default branch is then judged only at the commit ls-remote
	// read from the remote itself, never at the local remote-tracking ref,
	// and a commit the repository lacks comes in through fetch, never by a
	// fetch into the repository.
	liveDefaults bool
	// fetch brings commits from a remote into a scratch store and returns
	// the store's objects directory (WithRemoteFetch). It is not a builder:
	// it starts its own git and returns no command.
	fetch RemoteFetchFunc
	// remoteReads, when set, holds the answers of this pass's ls-remote
	// calls, each under the key remoteKey names for the call: the exact URL
	// it reaches and its arguments.
	remoteReads *RemoteReadCache
	remoteKey   RemoteKeyFunc
	// objectEnv is what a repository's later calls add to their environment
	// once fetch filled stores for it: GIT_ALTERNATE_OBJECT_DIRECTORIES
	// naming those stores.
	objectEnv []string
	// mergeTree is this scan's own read of whether git has merge-tree
	// --write-tree, made once through git.
	mergeTree *mergeTreeProbe
	// slots, when set, is the instance's bound on concurrent work: a
	// repository's scan holds one, and its branch judgments and merge
	// processes take the ones no other repository holds (judgeEach).
	slots chan struct{}
	// content is this scan's answers to whether a tip landed on a default
	// branch by content, shared by every repository the scan reads.
	content *contentMemo
	// ctx, when set (WithContext), is what every git call of the scan runs
	// under, the network calls' own timeouts inside it: when it ends, the
	// calls in flight are killed and the ones after it fail, so the scan
	// returns with what it couldn't read listed as unread.
	ctx context.Context
}

// WithContext makes every git call of the scan end when ctx does. Without
// it the calls run to completion, the network calls under their timeout.
func WithContext(ctx context.Context) ScanOption {
	return func(c *scanConfig) { c.ctx = ctx }
}

// baseContext is the context the scan's git calls start from.
func (c scanConfig) baseContext() context.Context {
	if c.ctx != nil {
		return c.ctx
	}
	return context.Background()
}

// RemoteFetchFunc brings the history of ids from the remote named remote of
// the repository at dir into a scratch store outside that repository, and
// returns the store's objects directory. An error means nothing was brought
// in, and the scan judges nothing landed on that remote's default branch.
type RemoteFetchFunc func(ctx context.Context, dir, remote string, ids []string) (string, error)

// WithRemoteFetch gives a scan made WithGitCommand its way to read a
// remote's default branch when the repository lacks the commit the remote
// names: fn fetches it into a scratch store, and the scan's later calls in
// that repository read the store's objects as alternates. Without it, such a
// remote's default branch is never judged.
func WithRemoteFetch(fn RemoteFetchFunc) ScanOption {
	return func(c *scanConfig) { c.fetch = fn }
}

// RemoteReadCache holds the answers a removal pass's scans got from their
// ls-remote calls, so the scan of every instance after the first that names
// the same remote reads it from here rather than from the network. It lives
// as long as the value does: the caller makes one per pass. Only answers are
// kept: a call that failed or timed out is made again by the next scan that
// needs it, as it was before the cache.
type RemoteReadCache struct {
	mu  sync.Mutex
	out map[string]string
}

// NewRemoteReadCache is an empty cache, for one pass.
func NewRemoteReadCache() *RemoteReadCache {
	return &RemoteReadCache{out: map[string]string{}}
}

func (c *RemoteReadCache) get(key string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out, ok := c.out[key]
	return out, ok
}

func (c *RemoteReadCache) put(key, out string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.out[key] = out
}

// RemoteKeyFunc names the call a scan's ls-remote at dir makes: the exact URL
// it reaches and the arguments it passes, the same for two calls only when
// they ask the same remote the same question. ok is false when it can't name
// it; the call then runs uncached.
type RemoteKeyFunc func(ctx context.Context, dir string, args []string) (key string, ok bool)

// WithRemoteReadCache keeps the scan's ls-remote answers in c, under the key
// key names for each call, and answers a call from c when it holds one.
func WithRemoteReadCache(c *RemoteReadCache, key RemoteKeyFunc) ScanOption {
	return func(cfg *scanConfig) {
		if c != nil && key != nil {
			cfg.remoteReads, cfg.remoteKey = c, key
		}
	}
}

// CaseTwinFunc drops from untracked, the paths a status printed as untracked
// in the work tree at workTree (a directory with a trailing slash), the ones
// that are a tracked file, from the index paths tracked, under a name whose
// case differs only on disk. It returns what is left.
type CaseTwinFunc func(workTree string, tracked, untracked []string) []string

// WithCaseTwins gives a scan made WithGitCommand its way to tell a tracked
// file whose case differs only on disk from an untracked one. A builder that
// makes status ignore core.ignorecase needs it: without, such a file is
// listed as untracked. An index the scan can't read drops nothing.
func WithCaseTwins(fn CaseTwinFunc) ScanOption {
	return func(c *scanConfig) { c.caseTwins = fn }
}

// RecheckFunc checks the repository of the working tree at dir again, right
// after a git call there has ended. call is its subcommand, status or
// merge-tree. An error means the call may have run a program.
type RecheckFunc func(ctx context.Context, dir, call string) error

// WithRecheck makes the scan run fn after every status and merge-tree it
// starts, one that failed included, unless it failed because the scan's
// context ended. An error from fn takes the place of what the call printed,
// and the scan treats it as it does a call the builder refused, which lists
// the repository as at risk. A key written between the builder's own check
// and the call is seen only by a read after it.
func WithRecheck(fn RecheckFunc) ScanOption {
	return func(c *scanConfig) { c.recheck = fn }
}

// GitCommandFunc builds one git call the scan makes: git run in the working
// tree at dir with args as its arguments, env added to the environment the
// builder gives it, and ctx's end stopping it. An error means the call isn't
// started, and the scan treats the check it was for as one that couldn't
// run, which lists the repository as at risk.
type GitCommandFunc func(ctx context.Context, dir string, env []string, args ...string) (*exec.Cmd, error)

// WithGitCommand makes the scan start every git call through fn. Without
// it the scan starts no git at all and lists every repository as at risk. fn
// adds --ignore-submodules=all and --untracked-files=all to every status and
// --no-show-signature to every log-family call itself, so the scan doesn't
// pass them. A nil fn refuses every call, as no WithGitCommand does. The
// removal builder also passes core.ignorecase=false to every status, so a
// caller using it should pass WithCaseTwins too; without it a tracked file
// whose case differs only on disk is listed as untracked, which keeps the
// instance rather than losing work.
func WithGitCommand(fn GitCommandFunc) ScanOption {
	return func(c *scanConfig) {
		if fn == nil {
			fn = refuseGitCommand
		}
		c.git = fn
		c.liveDefaults = true
	}
}

// WalkedRepository is one repository a walk of the instance found, before
// the scan's first git call: a work tree the scan reads with its own status,
// or one it runs no git call in.
type WalkedRepository struct {
	// Name is its path relative to the instance.
	Name string
	// WorkTree is the work tree the scan reads; empty when Reason is set.
	WorkTree string
	// Reason, when set, is why the scan runs no git call in it, a key that
	// names a program named, for one. The scan lists it as a scan-error loss.
	Reason string
}

// RepositoryWalkFunc walks the instance at instanceDir and runs the
// configuration check on every repository it finds, and returns each one:
// the clones, submodules, gitlinks and other nested repositories, and every
// finding of the walk's own as a repository with a reason.
type RepositoryWalkFunc func(ctx context.Context, instanceDir string) []WalkedRepository

// WithRepositoryWalk makes the scan run fn over the instance before its
// first git call and read exactly the work trees fn hands it, each with its
// own status, in place of its own search for .git directories. Every
// repository fn gives a reason for is listed as a scan-error loss carrying
// that reason, and the scan runs no git call in it.
func WithRepositoryWalk(fn RepositoryWalkFunc) ScanOption {
	return func(c *scanConfig) { c.walk = fn }
}

// refuseGitCommand is the builder a scan has when its caller hands it none,
// or hands WithGitCommand a nil one: it refuses every call, so git never
// runs and every repository is listed as at risk.
func refuseGitCommand(context.Context, string, []string, ...string) (*exec.Cmd, error) {
	return nil, errors.New("the scan was given no git command builder")
}

// DefaultScanNetworkTimeout bounds each network operation the scan makes: one
// ls-remote and one fetch per remote, each forge lookup, and the read and the
// fetch of a merged pull request's head.
const DefaultScanNetworkTimeout = 20 * time.Second

// WithForge lets the scan ask a forge whether a remote branch's pull request
// merged. Without one, a branch whose commits live only on a remote branch is
// reported as unverified: the scan can't tell whether that branch is about to
// be deleted.
func WithForge(f Forge) ScanOption {
	return func(c *scanConfig) { c.forge = f }
}

// WithReleases lets the scan honour the instance's releases: a branch whose
// commits aren't durable, but that a release made for its current tip
// covers, is listed in RepoScan.Released instead of as a loss. The caller
// loads the set from niwa's host store; the scan reads nothing else for it
// and makes no forge call because of it.
func WithReleases(s release.Set) ScanOption {
	return func(c *scanConfig) { c.releases = s }
}

// WithReleasesFor is WithReleases for a scan of many instances: fn gives the
// releases of the instance at the directory it is called with, once, as that
// instance's scan starts. It replaces any set WithReleases gave.
func WithReleasesFor(fn func(dir string) release.Set) ScanOption {
	return func(c *scanConfig) { c.releasesFor = fn }
}

// WithNetworkTimeout overrides DefaultScanNetworkTimeout.
func WithNetworkTimeout(d time.Duration) ScanOption {
	return func(c *scanConfig) { c.networkTimeout = d }
}

func newScanConfig(opts []ScanOption) scanConfig {
	c := scanConfig{networkTimeout: DefaultScanNetworkTimeout, git: refuseGitCommand, mergeTree: &mergeTreeProbe{}, content: &contentMemo{}}
	for _, o := range opts {
		o(&c)
	}
	return c
}

// remoteInfo is what the scan learned about one remote of a repo.
type remoteInfo struct {
	name   string
	rawURL string // remote.<name>.url as configured, before insteadOf rewriting

	// defaultBranch is the remote's default branch name ("" if unknown), and
	// defaultRef the local remote-tracking ref holding it, when that ref
	// exists locally.
	defaultBranch string
	defaultRef    string

	// heads maps each branch that exists on the remote right now to its sha.
	// nil when ls-remote failed; lsErr then says why.
	heads map[string]string
	lsErr error

	// refreshErr is set when the default branch couldn't be fetched, so the
	// local copy of it may be behind the remote.
	refreshErr error

	// objects is the scratch store's objects directory the default branch's
	// commit was fetched into, under liveDefaults; "" when none was needed.
	objects string
}

// withFetchedObjects is cfg for a repository's calls after its remotes were
// read: when any remote's default branch was fetched into a scratch store,
// every later call names those stores as alternates, so the commit reads
// without its objects being written into the repository.
func (c scanConfig) withFetchedObjects(remotes []*remoteInfo) scanConfig {
	var dirs []string
	for _, r := range remotes {
		if r.objects != "" {
			dirs = append(dirs, r.objects)
		}
	}
	if len(dirs) > 0 {
		c.objectEnv = []string{"GIT_ALTERNATE_OBJECT_DIRECTORIES=" + strings.Join(dirs, string(os.PathListSeparator))}
	}
	return c
}

// liveDefault sets r's default ref, under liveDefaults, to the commit the
// remote's default branch names right now, as ls-remote read it from the
// remote itself, and never to the local remote-tracking ref, which only says
// what the remote held at the last fetch. A remote that couldn't be read, or
// lists no default branch, gets no default ref, so nothing is judged landed
// on it. A commit the repository lacks is fetched into a scratch store
// through cfg.fetch; a fetch that can't run leaves no default ref and the
// reason on refreshErr.
func liveDefault(cfg scanConfig, dir string, r *remoteInfo) {
	if r.lsErr != nil {
		r.refreshErr = r.lsErr
		return
	}
	if r.defaultBranch == "" {
		r.defaultBranch = localDefaultBranch(cfg, dir, r.name)
	}
	sha, live := r.heads[r.defaultBranch]
	if r.defaultBranch == "" || !live {
		return
	}
	if !hasCommit(cfg, dir, sha) {
		if cfg.fetch == nil {
			r.refreshErr = errors.New("the scan has no scratch store to fetch it into")
			return
		}
		ctx, cancel := context.WithTimeout(cfg.baseContext(), cfg.networkTimeout)
		defer cancel()
		objects, err := cfg.fetch(ctx, dir, r.name, []string{sha})
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				// A killed process reports only "signal: killed"; the bound
				// is what the person can act on.
				// What the fetch says about the mirror stays.
				var noted interface{ MirrorNote() string }
				about := ""
				if errors.As(err, &noted) {
					about = noted.MirrorNote()
				}
				err = fmt.Errorf("fetching from %s timed out after %s%s", r.name, cfg.networkTimeout, about)
			}
			r.refreshErr = err
			return
		}
		r.objects = objects
	}
	r.defaultRef = sha
}

// repoRemotes queries every remote of the repo at dir: lists its live
// branches, learns its default branch, and refreshes the local copy of that
// default branch. Per-remote failures are recorded on the remoteInfo, not
// returned; the error return is for failing to list the remotes at all.
func repoRemotes(dir string, cfg scanConfig) ([]*remoteInfo, error) {
	out, err := gitOutput(cfg, dir, "remote")
	if err != nil {
		return nil, err
	}
	var remotes []*remoteInfo
	for _, name := range strings.Fields(out) {
		r := &remoteInfo{name: name}
		if u, err := gitOutput(cfg, dir, "config", "--get", "remote."+name+".url"); err == nil {
			r.rawURL = strings.TrimSpace(u)
		}
		r.heads, r.defaultBranch, r.lsErr = lsRemote(cfg, dir, name)
		if cfg.liveDefaults {
			liveDefault(cfg, dir, r)
			remotes = append(remotes, r)
			continue
		}
		if r.defaultBranch == "" {
			r.defaultBranch = localDefaultBranch(cfg, dir, name)
		}
		if r.lsErr == nil && r.defaultBranch != "" {
			if _, live := r.heads[r.defaultBranch]; live {
				r.refreshErr = fetchDefault(cfg, dir, name, r.defaultBranch)
			}
		} else if r.lsErr != nil {
			r.refreshErr = r.lsErr
		}
		if r.defaultBranch != "" {
			ref := "refs/remotes/" + name + "/" + r.defaultBranch
			if _, err := gitOutput(cfg, dir, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); err == nil {
				r.defaultRef = ref
			}
		}
		remotes = append(remotes, r)
	}
	return remotes, nil
}

// lsRemote lists the remote's branches and its HEAD symref in one call.
func lsRemote(cfg scanConfig, dir, remote string) (map[string]string, string, error) {
	out, err := gitNetwork(cfg, dir, "ls-remote", "--symref", remote, "HEAD", "refs/heads/*")
	if err != nil {
		return nil, "", err
	}
	heads := map[string]string{}
	def := ""
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "ref: ") {
			// "ref: refs/heads/main\tHEAD"
			fields := strings.Fields(strings.TrimPrefix(line, "ref: "))
			if len(fields) == 2 && fields[1] == "HEAD" {
				def = strings.TrimPrefix(fields[0], "refs/heads/")
			}
			continue
		}
		sha, ref, ok := strings.Cut(line, "\t")
		if !ok || !strings.HasPrefix(ref, "refs/heads/") {
			continue
		}
		heads[strings.TrimPrefix(ref, "refs/heads/")] = sha
	}
	return heads, def, nil
}

// localDefaultBranch reads refs/remotes/<remote>/HEAD, the remote's default
// branch as of the last clone or `git remote set-head`.
func localDefaultBranch(cfg scanConfig, dir, remote string) string {
	out, err := gitOutput(cfg, dir, "symbolic-ref", "--quiet", "refs/remotes/"+remote+"/HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(out), "refs/remotes/"+remote+"/")
}

// fetchDefault updates the remote-tracking ref for the remote's default
// branch, and nothing else. Without it, a pull request merged on the forge but
// not yet fetched would look unmerged.
func fetchDefault(cfg scanConfig, dir, remote, branch string) error {
	refspec := "+refs/heads/" + branch + ":refs/remotes/" + remote + "/" + branch
	_, err := gitNetwork(cfg, dir, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", remote, refspec)
	return err
}

// branchVerdict is the outcome of judging one tip.
type branchVerdict struct {
	durable bool
	kind    LossKind
	reason  string
	// merged is the pull request a durable branch's commits are in, when
	// that is what makes them durable.
	merged mergedAnswer
}

// judgeTip decides whether the commits reachable from tip survive deleting
// this clone. branch is the local branch name ("" for a detached HEAD) and
// upstream its configured upstream ("<remote>/<branch>" short form, or "").
func judgeTip(ctx context.Context, dir, tip, branch, upstream string, remotes []*remoteInfo, cfg scanConfig) branchVerdict {
	var defaults []*remoteInfo
	for _, r := range remotes {
		if r.defaultRef != "" {
			defaults = append(defaults, r)
		}
	}

	// 1. Landed by ancestry.
	for _, r := range defaults {
		if isAncestor(cfg, dir, tip, r.defaultRef) {
			return branchVerdict{durable: true}
		}
	}

	// 2. Landed by content. A merge-tree refused before it ran, or
	// after by the second read, lists the branch with the refusal.
	mergeTreeOK := cfg.mergeTreeSupported(dir)
	if mergeTreeOK {
		for _, r := range defaults {
			landed, err := landedByContent(cfg, dir, tip, r.defaultRef)
			if err != nil {
				return branchVerdict{kind: LossScanError, reason: fmt.Sprintf("checking whether the commits landed on %s failed: %v", r.name, err)}
			}
			if landed {
				return branchVerdict{durable: true}
			}
		}
	}

	// 3. Held by a live remote branch the forge vouches for.
	var notes []string
	unverified := false
	homes := liveHomes(cfg, dir, tip, branch, upstream, remotes)
	for _, h := range homes {
		res := vouch(ctx, h, dir, tip, cfg)
		if res.durable {
			return branchVerdict{durable: true}
		}
		notes = append(notes, res.note)
		unverified = unverified || res.unverified
	}

	// 4. In a merged pull request. Asked last, and only for a branch. The
	// proof ends with a question to origin, so one that has just failed to
	// answer is spared it, and the finding says that it failed.
	var merged mergedAnswer
	originFailed := slices.ContainsFunc(remotes, func(r *remoteInfo) bool { return r.name == mergedRemote && r.lsErr != nil })
	if branch != "" && !originFailed {
		merged = mergedPull(ctx, dir, tip, cfg)
		if merged.pull != 0 {
			return branchVerdict{durable: true, merged: merged}
		}
	}

	// At risk. Say how much and why.
	v := branchVerdict{}
	count := countUnlanded(cfg, dir, tip, defaults, mergeTreeOK)
	if count.refused != nil {
		// Not only an inexact count: the configuration names a program, or
		// can't be read, and the merge-tree may have run it. A release answers
		// for the commits, not for that.
		return branchVerdict{kind: LossScanError, reason: fmt.Sprintf("counting the commits not on %s failed: %v", describeDefaults(defaults), count.refused)}
	}
	unlanded := count.text()
	where := describeDefaults(defaults)
	if len(homes) > 0 {
		// On a live remote branch, but nothing vouches for it surviving.
		v.kind = LossUnlanded
		if unverified {
			v.kind = LossUnverified
		}
		v.reason = merged.explain(fmt.Sprintf("%s not on %s; %s", unlanded, where, strings.Join(notes, "; ")), "")
	} else {
		var final bool
		v.kind, v.reason, final = whyNoHome(cfg, dir, tip, branch, upstream, remotes, unlanded, where)
		v.reason = merged.explain(v.reason, pushedNotMatched(branch, upstream))
		if final {
			// A verdict that says what couldn't be checked and gives no
			// count has nothing a caveat would add.
			return v
		}
	}

	var caveats []string
	if why := notCompared(remotes); len(defaults) == 0 && why != "" {
		// The count is of every commit no default branch was there to take
		// off, so it says nothing. The kind stays: the commits are as much
		// at risk as before.
		if rest, ok := strings.CutPrefix(v.reason, fmt.Sprintf("%s not on %s", unlanded, where)); ok {
			// "them" was the commits just counted.
			v.reason = why + strings.Replace(rest, "holds them", "holds its commits", 1)
		} else {
			// The count is of what another remote, one that can't be
			// reached, isn't known to have.
			caveats = append(caveats, why)
		}
	} else {
		for _, r := range remotes {
			if r.refreshErr != nil && r.lsErr == nil {
				caveats = append(caveats, fmt.Sprintf("couldn't refresh %s/%s: %s", r.name, r.defaultBranch, oneLine(r.refreshErr)))
			}
		}
		if len(defaults) == 0 {
			caveats = append(caveats, "no remote default branch found to compare against")
		}
	}
	if !mergeTreeOK {
		caveats = append(caveats, "git is older than 2.38, so a squash merge can't be recognised")
	}
	if len(caveats) > 0 {
		v.reason += " (" + strings.Join(caveats, "; ") + ")"
	}
	return v
}

// notCompared names the default branches that are there and couldn't be
// fetched, each with why, and is "" when there is none.
func notCompared(remotes []*remoteInfo) string {
	var out []string
	for _, r := range remotes {
		if r.refreshErr != nil && r.lsErr == nil {
			out = append(out, fmt.Sprintf("couldn't compare with %s/%s: %s", r.name, r.defaultBranch, oneLine(r.refreshErr)))
		}
	}
	return strings.Join(out, "; ")
}

// liveHome is a remote branch that exists right now and contains the tip.
type liveHome struct {
	remote *remoteInfo
	branch string
}

// liveHomes returns the remote branches that exist on the remote right now
// and contain tip. Candidates are the branch's own name, its upstream, and any
// remote-tracking ref already containing it; each only counts if ls-remote
// lists it and the tip is an ancestor of the sha ls-remote reported, which
// must be present locally. A tip with local commits beyond the live sha has
// unpushed work and gets no home.
func liveHomes(cfg scanConfig, dir, tip, branch, upstream string, remotes []*remoteInfo) []liveHome {
	var homes []liveHome
	for _, r := range remotes {
		if r.heads == nil {
			continue
		}
		cands := map[string]bool{}
		if branch != "" {
			cands[branch] = true
		}
		if up, ok := strings.CutPrefix(upstream, r.name+"/"); ok {
			cands[up] = true
		}
		if out, err := gitOutput(cfg, dir, "for-each-ref", "--format=%(refname)", "--contains", tip, "refs/remotes/"+r.name+"/"); err == nil {
			for _, ref := range strings.Fields(out) {
				name := strings.TrimPrefix(ref, "refs/remotes/"+r.name+"/")
				if name != "HEAD" {
					cands[name] = true
				}
			}
		}
		names := make([]string, 0, len(cands))
		for n := range cands {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			sha, live := r.heads[n]
			if !live || n == r.defaultBranch {
				continue
			}
			if isAncestor(cfg, dir, tip, sha) {
				homes = append(homes, liveHome{remote: r, branch: n})
			}
		}
	}
	return homes
}

// vouchResult is the forge's verdict on one live remote branch.
type vouchResult struct {
	durable    bool
	unverified bool   // the forge couldn't be asked, or couldn't answer
	note       string // why the branch can't be relied on, when !durable
}

// vouch asks the forge whether a live remote branch will survive: it will when
// no merged or closed PR has the branch as its head. For a branch in a fork,
// an open PR in the parent keeps it only when its head is, or contains, tip.
func vouch(ctx context.Context, h liveHome, dir, tip string, cfg scanConfig) vouchResult {
	label := h.remote.name + "/" + h.branch
	unknown := func(format string, a ...any) vouchResult {
		return vouchResult{unverified: true, note: fmt.Sprintf(format, a...)}
	}
	owner, repo, ok := githubOwnerRepo(h.remote.rawURL)
	if !ok {
		return unknown("pushed to %s, but %s isn't a GitHub remote, so whether its PR merged (leaving the branch due for deletion) couldn't be checked", label, h.remote.name)
	}
	if cfg.forge == nil {
		return unknown("pushed to %s, but no GitHub client was available to check whether its PR merged", label)
	}
	// The cause carries the bound in the words ranOut puts in the reason.
	lctx, cancel := context.WithTimeoutCause(ctx, cfg.networkTimeout, fmt.Errorf("timed out after %s", cfg.networkTimeout))
	defer cancel()
	pr, err := cfg.forge.HeadPR(lctx, owner, repo, h.branch)
	if errors.Is(err, ErrForgeStopped) {
		return unknown("pushed to %s, but its PR state on GitHub wasn't checked", label)
	}
	if errors.Is(err, context.DeadlineExceeded) && errors.Is(lctx.Err(), context.DeadlineExceeded) {
		return unknown("pushed to %s, but checking its PR state on GitHub %s", label, ranOut(lctx))
	}
	if err != nil {
		return unknown("pushed to %s, but checking its PR state on GitHub failed: %s", label, oneLine(err))
	}
	switch pr.State {
	case HeadPRNone:
		return vouchResult{durable: true}
	case HeadPROpen:
		if !pr.Fork {
			return vouchResult{durable: true}
		}
		return vouchForkOpen(h, dir, tip, label, pr, cfg)
	case HeadPRMerged:
		return vouchResult{note: fmt.Sprintf("its PR #%d merged, so %s is due for deletion, and these commits aren't in what merged", pr.Number, label)}
	case HeadPRClosed:
		return vouchResult{note: fmt.Sprintf("its PR #%d was closed without merging, so nothing keeps %s", pr.Number, label)}
	default:
		return unknown("pushed to %s, but GitHub gave no usable PR state", label)
	}
}

// vouchForkOpen judges the open pull requests a fork's branch has in its
// parent. The branch survives while one of them has a head that is tip or
// contains it: the live branch holds tip, so a pull request at the live
// branch's own commit does, and one at another commit does when tip is its
// ancestor. A head this clone doesn't have can't be compared, which is a check
// that couldn't run; when every head is here and none holds tip, the commits
// were never proposed.
func vouchForkOpen(h liveHome, dir, tip, label string, pr HeadPR, cfg scanConfig) vouchResult {
	live := h.remote.heads[h.branch]
	missing := 0
	for _, p := range pr.Open {
		if p.HeadSHA == "" {
			missing++
			continue
		}
		if live != "" && strings.EqualFold(p.HeadSHA, live) {
			return vouchResult{durable: true}
		}
		if !hasCommit(cfg, dir, p.HeadSHA) {
			missing++
			continue
		}
		if isAncestor(cfg, dir, tip, p.HeadSHA) {
			return vouchResult{durable: true}
		}
	}
	if missing > 0 {
		return vouchResult{unverified: true, note: fmt.Sprintf("pushed to %s, but whether its open PR #%d holds these commits couldn't be checked: that PR's head isn't in this clone", label, pr.Number)}
	}
	return vouchResult{note: fmt.Sprintf("its open PR #%d doesn't contain these commits, so nothing keeps them on %s", pr.Number, label)}
}

// whyNoHome explains a tip that no live remote branch holds. final is true
// for a verdict that is complete as returned: a tip niwa couldn't place
// because a remote couldn't be read, which says what couldn't be checked and
// counts no commits. judgeTip takes "<unlanded> not on <where>" off the front
// of a reason and rewrites "holds them" when nothing could be compared, so a
// change to either phrase here has to be made there too.
func whyNoHome(cfg scanConfig, dir, tip, branch, upstream string, remotes []*remoteInfo, unlanded, where string) (kind LossKind, reason string, final bool) {
	base := fmt.Sprintf("%s not on %s", unlanded, where)

	var unreachable, unreachableNames []string
	for _, r := range remotes {
		if r.lsErr != nil {
			unreachable = append(unreachable, fmt.Sprintf("couldn't reach %s: %s", r.name, oneLine(r.lsErr)))
			unreachableNames = append(unreachableNames, r.name)
		}
	}

	// Pushed once, then the remote branch moved or vanished?
	for _, r := range remotes {
		if r.heads == nil {
			continue
		}
		// Names this tip was pushed under: its upstream on this remote, and
		// its own name when a remote-tracking ref for it exists locally.
		var names []string
		if up, ok := strings.CutPrefix(upstream, r.name+"/"); ok {
			names = append(names, up)
		}
		if branch != "" {
			if _, err := gitOutput(cfg, dir, "rev-parse", "--verify", "--quiet", "refs/remotes/"+r.name+"/"+branch); err == nil {
				names = append(names, branch)
			} else if _, live := r.heads[branch]; live {
				names = append(names, branch)
			}
		}
		for _, n := range names {
			sha, live := r.heads[n]
			if live {
				if isAncestor(cfg, dir, sha, tip) {
					ahead := countRange(cfg, dir, sha, tip)
					if ahead == 0 {
						// The tip is the remote branch's own commit, so nothing is
						// unpushed: what's missing is a default branch to compare it
						// with, because it couldn't be read.
						why := "the remote's default branch couldn't be read"
						if r.refreshErr != nil {
							why = oneLine(r.refreshErr)
						}
						return LossUnverified, fmt.Sprintf("couldn't compare with %s/%s: %s", r.name, n, why), true
					}
					return LossUnpushedCommits, fmt.Sprintf("%s; %s beyond %s/%s not pushed", base, commits(ahead), r.name, n) + pushedNotMatched(branch, upstream), false
				}
				if !hasCommit(cfg, dir, sha) {
					why := "it has newer history this clone hasn't fetched, so what it holds couldn't be checked"
					if r.refreshErr != nil {
						why = oneLine(r.refreshErr) + "; it has newer history this clone hasn't fetched"
					}
					return LossUnverified, fmt.Sprintf("couldn't compare with %s/%s: %s", r.name, n, why), true
				}
				return LossUnpushedCommits, fmt.Sprintf("%s; %s/%s has diverged from this branch", base, r.name, n) + pushedNotMatched(branch, upstream), false
			}
			return LossUnpushedCommits, fmt.Sprintf("%s; %s/%s no longer exists on the remote", base, r.name, n) + pushedNotMatched(branch, upstream), false
		}
	}

	if len(unreachable) > 0 {
		// The remote's branches couldn't be listed. A tip a remote-tracking
		// ref of that remote contains was on the remote when last fetched, so
		// all that's missing is a current look: a check that couldn't run. A
		// tip none of them contains has no known copy there, which is work at
		// risk whether or not the remote can be reached.
		if trackedOn(cfg, dir, tip, unreachableNames) {
			return LossUnverified, strings.Join(unreachable, "; "), true
		}
		args := []string{"rev-list", "--count", tip, "--not"}
		for _, n := range unreachableNames {
			args = append(args, "--remotes="+n)
		}
		n := 0
		if out, err := gitOutput(cfg, dir, args...); err == nil {
			n, _ = strconv.Atoi(strings.TrimSpace(out))
		}
		short := tip
		if len(short) > 7 {
			short = short[:7]
		}
		return LossLocalOnlyBranch, fmt.Sprintf("%s not known to be on %s (tip %s); %s", commits(n), strings.Join(unreachableNames, " or "), short, strings.Join(unreachable, "; ")), false
	}
	return LossLocalOnlyBranch, base + "; no remote branch holds them", false
}

// trackedOn reports whether a remote-tracking ref of one of the named remotes
// contains tip.
func trackedOn(cfg scanConfig, dir, tip string, names []string) bool {
	for _, name := range names {
		out, err := gitOutput(cfg, dir, "for-each-ref", "--format=%(refname)", "--contains", tip, "refs/remotes/"+name+"/")
		if err == nil && strings.TrimSpace(out) != "" {
			return true
		}
	}
	return false
}

// pushedNotMatched is what a finding adds for a branch a remote held, one
// with an upstream configured, whose commits the remote branch no longer
// holds and the default branch doesn't hold by ancestry or content: the
// shape of a commit a squash merge landed after later commits rewrote the
// same lines, when no merged pull request could be shown to hold it. It names
// the release route for that one branch. A branch with no upstream, and a
// detached HEAD, get nothing: nothing says they were ever pushed.
func pushedNotMatched(branch, upstream string) string {
	if branch == "" || upstream == "" {
		return ""
	}
	return fmt.Sprintf("; pushed but not matched by content: if a merged pull request holds these commits, release branch %s with niwa release add", branch)
}

// landedByContent reports whether every change tip carries relative to its
// merge base with def is already on def. For the tip of def and each
// first-parent commit of def since the merge base that touches a path the
// branch changed, it merges tip into that commit with `git merge-tree
// --write-tree`; a clean merge whose tree equals the commit's own tree means
// the branch adds nothing to a state def actually reached.
//
// Checking earlier first-parent commits, not just the tip, is what keeps a
// squash merge recognisable after def later edits or reverts the same lines.
// A conflict, an error, or a different tree all mean "not proven landed".
// A merge-tree the builder refuses to start, as when the configuration
// check right before it finds a key that names a program, ends the check
// with that refusal as the error, so the caller can name it. So does one the
// check after it refuses.
//
// The answer depends only on the repository's objects, tip and def, so a scan
// asks it once per working tree, tip and default commit: branches that share
// history (a branch and its rebased or renamed copies, and countUnlanded's
// walk down each of them) reach the same pairs again. An answer that came
// with an error isn't remembered, so a refusal is met again by the next ask.
func landedByContent(cfg scanConfig, dir, tip, def string) (bool, error) {
	key := contentKey{dir: dir, tip: tip, def: def}
	if landed, ok := cfg.content.get(key); ok {
		return landed, nil
	}
	landed, err := landedByContentOnce(cfg, dir, tip, def)
	if err == nil {
		cfg.content.put(key, landed)
	}
	return landed, err
}

// landedByContentOnce is landedByContent without the memo. With a git that
// has `merge-tree --stdin` (git 2.40 and later) it reads every candidate's
// tree with one rev-parse and merges tip into them mergeChunk at a time,
// rather than starting two processes per candidate; a batch that can't run,
// or whose output doesn't parse, is answered one candidate at a time, as an
// older git is. Either way the answer is the same: whether some candidate
// merges cleanly to its own tree.
func landedByContentOnce(cfg scanConfig, dir, tip, def string) (bool, error) {
	cands, done := contentCandidates(cfg, dir, tip, def)
	if done != nil {
		return *done, nil
	}
	if cfg.mergeTreeBatchSupported(dir) {
		landed, ok, err := landedByContentBatch(cfg, dir, tip, cands)
		if ok {
			return landed, err
		}
	}
	return landedByContentEach(cfg, dir, tip, cands)
}

// contentCandidates is the default-branch commits landedByContent merges tip
// into: def itself and each first-parent commit of def since the merge base
// that touches a path the branch changed. done is set when the answer is
// known without a merge: false when the merge base or the branch's paths
// can't be read, true when the branch changes nothing.
func contentCandidates(cfg scanConfig, dir, tip, def string) (cands []string, done *bool) {
	no, yes := false, true
	mbOut, err := gitOutput(cfg, dir, "merge-base", def, tip)
	if err != nil {
		return nil, &no
	}
	mb := strings.TrimSpace(mbOut)
	pathsOut, err := gitOutput(cfg, dir, "diff", "--name-only", "--no-renames", "-z", mb, tip)
	if err != nil {
		return nil, &no
	}
	var paths []string
	for _, p := range strings.Split(pathsOut, "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		// The branch's tree equals the merge base's, which def contains.
		return nil, &yes
	}

	cands = []string{def}
	args := []string{"rev-list", "--first-parent", "--max-count=500", mb + ".." + def}
	if len(paths) <= 1000 {
		args = append(args, "--")
		args = append(args, paths...)
	}
	if out, err := gitOutputEnv(cfg, dir, []string{"GIT_LITERAL_PATHSPECS=1"}, args...); err == nil {
		cands = append(cands, strings.Fields(out)...)
	}
	return cands, nil
}

// landedByContentBatch is the candidates' check in few git calls: one
// rev-parse of every candidate's tree and `merge-tree --stdin` merging tip into
// each, in order. ok is false when the batch couldn't answer (a tree that can't
// be read, a merge git gave up on, output that doesn't parse): the caller then
// asks one candidate at a time, which skips such a candidate and goes on. A
// merge-tree refused before or after it ran ends the check with that refusal,
// as it does one candidate at a time.
func landedByContentBatch(cfg scanConfig, dir, tip string, cands []string) (landed, ok bool, err error) {
	res, ok, err := landedByContentMany(cfg, dir, []contentAsk{{tip: tip, cands: cands}})
	if err != nil || !ok {
		return false, ok, err
	}
	return res[0], true, nil
}

// contentAsk is one content question for landedByContentMany: whether tip
// merges cleanly to its own tree into any of cands.
type contentAsk struct {
	tip   string
	cands []string
}

// landedByContentMany answers every ask with the same git calls
// landedByContentBatch makes for one: a rev-parse of every candidate's tree,
// each named once, and `merge-tree --stdin` over every ask's merges in turn
// (runMerges). Each answer is the one landedByContentBatch gives its ask
// alone: a merge's result depends only on its two commits. ok is false when the
// batch couldn't answer, for the same reasons; the caller then asks each one
// candidate at a time.
func landedByContentMany(cfg scanConfig, dir string, asks []contentAsk) (landed []bool, ok bool, err error) {
	var order []string
	seen := map[string]bool{}
	for _, a := range asks {
		for _, c := range a.cands {
			if !seen[c] {
				seen[c] = true
				order = append(order, c)
			}
		}
	}
	treeArgs := make([]string, 0, len(order)+1)
	treeArgs = append(treeArgs, "rev-parse")
	for _, c := range order {
		treeArgs = append(treeArgs, c+"^{tree}")
	}
	treesOut, err := gitOutput(cfg, dir, treeArgs...)
	if err != nil {
		return nil, false, nil
	}
	treeList := strings.Fields(treesOut)
	if len(treeList) != len(order) {
		return nil, false, nil
	}
	trees := make(map[string]string, len(order))
	for i, c := range order {
		trees[c] = treeList[i]
	}
	merges := make([]string, 0, len(order))
	for _, a := range asks {
		for _, c := range a.cands {
			merges = append(merges, c+" "+a.tip+"\n")
		}
	}
	results, ok, err := runMerges(cfg, dir, merges)
	if err != nil || !ok {
		return nil, ok, err
	}
	landed = make([]bool, len(asks))
	k := 0
	for i, a := range asks {
		for _, c := range a.cands {
			r := results[k]
			k++
			if r.clean && r.tree == trees[c] {
				landed[i] = true
			}
		}
	}
	return landed, true, nil
}

// mergeChunk is how many merges runMerges gives one `merge-tree --stdin`. A
// merge writes the objects of the tree it makes, each its own file, and on a
// busy host the process spends several times its CPU time waiting for that, so
// a branch with eighty candidates in one process can hold its repository's
// scan for twenty seconds. Starting a process costs little beside eight
// merges.
const mergeChunk = 8

// runMerges makes the merge each line of merges asks for ("<commit>
// <commit>\n") and returns their results in the same order. The lines go to
// `merge-tree --stdin` mergeChunk at a time, and the chunks are spread over
// the instance's idle slots the way a repository's branches are (judgeEach),
// so the scan never runs more at once than its slots allow. A merge's result
// depends only on its two commits, so which process made it changes nothing.
// ok is false when any chunk couldn't answer, and no result is used then. The
// error is a merge-tree's refusal. When several are refused, it is one that
// ran, if any did, since only that one says a program may have run.
func runMerges(cfg scanConfig, dir string, merges []string) (results []mergeTreeResult, ok bool, err error) {
	chunks := slices.Collect(slices.Chunk(merges, mergeChunk))
	parts := make([][]mergeTreeResult, len(chunks))
	errs := make([]error, len(chunks))
	judgeEach(cfg, len(chunks), func(i int) {
		out, err := gitOutputInput(cfg, dir, strings.Join(chunks[i], ""), "merge-tree", "--stdin", "--no-messages")
		if err != nil {
			errs[i] = err
			return
		}
		res, parsed := parseMergeTreeStdin(out)
		if !parsed || len(res) != len(chunks[i]) {
			errs[i] = errMergeOutput
			return
		}
		parts[i] = res
	})
	var first error
	for _, e := range errs {
		var refused *notStarted
		if !errors.As(e, &refused) {
			continue
		}
		if refused.ran {
			return nil, true, e
		}
		if first == nil {
			first = e
		}
	}
	if first != nil {
		return nil, true, first
	}
	if errors.Join(errs...) != nil {
		return nil, false, nil
	}
	return slices.Concat(parts...), true, nil
}

// errMergeOutput is a merge-tree run whose output doesn't hold one result
// for each merge it was given.
var errMergeOutput = errors.New("merge-tree's output doesn't match its input")

// mergeTreeResult is one merge of a `merge-tree --stdin` run: whether it was
// clean and the tree it wrote.
type mergeTreeResult struct {
	clean bool
	tree  string
}

// parseMergeTreeStdin reads the output of `git merge-tree --stdin
// --no-messages`: for each input line, a status field ("1" clean, "0"
// conflicted), the written tree, a field per conflicted entry, and an empty
// field ending the merge, every field ended by a NUL. ok is false when the
// output doesn't have that shape.
func parseMergeTreeStdin(out string) (results []mergeTreeResult, ok bool) {
	fields := strings.Split(out, "\x00")
	// The output ends with a NUL, so the last field is empty.
	if len(fields) == 0 || fields[len(fields)-1] != "" {
		return nil, false
	}
	fields = fields[:len(fields)-1]
	for i := 0; i < len(fields); {
		if i+1 >= len(fields) {
			return nil, false
		}
		status, tree := fields[i], fields[i+1]
		if (status != "0" && status != "1") || !isHexID(tree) {
			return nil, false
		}
		i += 2
		for i < len(fields) && fields[i] != "" {
			i++ // a conflicted entry
		}
		if i >= len(fields) {
			return nil, false
		}
		i++ // the empty field ending this merge
		results = append(results, mergeTreeResult{clean: status == "1", tree: tree})
	}
	return results, true
}

// ParseMergeTreeStdin is parseMergeTreeStdin for a caller outside the
// scan: each merge's clean status and written tree, in input order.
func ParseMergeTreeStdin(out string) (clean []bool, trees []string, ok bool) {
	results, ok := parseMergeTreeStdin(out)
	if !ok {
		return nil, nil, false
	}
	for _, r := range results {
		clean = append(clean, r.clean)
		trees = append(trees, r.tree)
	}
	return clean, trees, true
}

// isHexID reports whether s looks like a full object id.
func isHexID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, r := range s {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return false
		}
	}
	return true
}

// landedByContentEach is the candidates' check one candidate at a time: a
// rev-parse of its tree and a merge-tree for each, stopping at the first that
// merges cleanly to its own tree.
func landedByContentEach(cfg scanConfig, dir, tip string, cands []string) (bool, error) {
	for _, c := range cands {
		treeOut, err := gitOutput(cfg, dir, "rev-parse", c+"^{tree}")
		if err != nil {
			continue
		}
		merged, err := gitOutput(cfg, dir, "merge-tree", "--write-tree", "--no-messages", c, tip)
		var refused *notStarted
		if errors.As(err, &refused) {
			return false, err
		}
		if err != nil {
			continue // conflict (exit 1) or error: not proven here
		}
		first, _, _ := strings.Cut(merged, "\n")
		if strings.TrimSpace(first) == strings.TrimSpace(treeOut) {
			return true, nil
		}
	}
	return false, nil
}

func isAncestor(cfg scanConfig, dir, a, b string) bool {
	_, err := gitOutput(cfg, dir, "merge-base", "--is-ancestor", a, b)
	return err == nil
}

func hasCommit(cfg scanConfig, dir, sha string) bool {
	_, err := gitOutput(cfg, dir, "cat-file", "-e", sha+"^{commit}")
	return err == nil
}

// countUnlanded counts the commits on tip that haven't landed on a default
// branch. After a squash merge the branch's own commits never become
// ancestors of the default branch, so counting by ancestry would include the
// ones that did land. When merge-tree is available, the newest commit on the
// branch's first-parent line whose content has landed is found, and only the
// commits after it are counted.
//
// The count only says how much of the branch is at risk; whether the branch
// is at risk was settled before it is asked. So the walk is bounded: it asks
// at most maxWalkMerges merges for one tip, the newest commits first, and a
// walk that reaches the bound before it finds a landed commit gives a lower
// bound, the tip and every commit it found not landed, marked as one.
func countUnlanded(cfg scanConfig, dir, tip string, defaults []*remoteInfo, mergeTreeOK bool) unlandedCount {
	n := countNotOn(cfg, dir, tip, defaults)
	if !mergeTreeOK || n == 0 {
		return unlandedCount{n: n}
	}
	args := []string{"rev-list", "--first-parent", "--max-count=50", tip}
	if len(defaults) > 0 {
		args = append(args, "--not")
		for _, r := range defaults {
			args = append(args, r.defaultRef)
		}
	}
	out, err := gitOutput(cfg, dir, args...)
	if err != nil {
		return unlandedCount{n: n}
	}
	walk := strings.Fields(out)
	if len(walk) > 0 {
		walk = walk[1:]
	}
	budget := maxWalkMerges
	for start := 0; start < len(walk); start += walkChunk {
		chunk := walk[start:min(start+walkChunk, len(walk))]
		first, answered, refused := firstLanded(cfg, dir, chunk, defaults, &budget)
		switch {
		case refused != nil:
			return unlandedCount{n: n, refused: refused}
		case first >= 0:
			return unlandedCount{n: countRange(cfg, dir, chunk[first], tip)}
		case answered < len(chunk):
			// The bound cut the walk short: the tip and every commit the
			// walk found not landed are still owed, and maybe more.
			return unlandedCount{n: start + answered + 1, atLeast: true}
		}
	}
	return unlandedCount{n: n}
}

// unlandedCount is countUnlanded's answer: n commits, or at least n when the
// walk's bound cut it short. refused is the error of a merge-tree refused
// before or after it ran, which ends the walk.
type unlandedCount struct {
	n       int
	atLeast bool
	refused error
}

// text is the count as a finding says it.
func (u unlandedCount) text() string {
	if u.atLeast {
		return "at least " + commits(u.n)
	}
	return commits(u.n)
}

// maxWalkMerges bounds the merges countUnlanded's walk asks for one tip. A
// commit's check merges it into the default branch and into each of the
// default branch's commits since their merge base that touch the commit's
// paths, so a branch forked long ago can cost a hundred merges a commit, and
// a clone with dozens of such branches spends most of its scan here. The
// bound decides only how exact the count is: the branch was already found
// not landed, and a walk that reaches the bound says "at least".
var maxWalkMerges = 64

// walkChunk is how many commits of the walk are asked together: one
// rev-parse and one runMerges for all of them, rather than two per commit.
const walkChunk = 8

// firstLanded is the index in chunk of the first commit whose content has
// landed on some default, -1 when none has. answered is how many of chunk's
// leading commits it answered before the merges left in budget ran out, all
// of them when it didn't. refused is the error of a merge-tree refused before
// or after it ran. Each commit's answer is landedByContent's: the same candidates,
// remembered in the same memo, merged by one runMerges for the whole chunk
// where git has `merge-tree --stdin`, and one commit at a time otherwise or
// when the batch can't answer.
func firstLanded(cfg scanConfig, dir string, chunk []string, defaults []*remoteInfo, budget *int) (first, answered int, refused error) {
	type ask struct {
		key   contentKey
		cands []string
	}
	answers := make([][]bool, len(chunk)) // per commit, per default
	var asks []ask
	var where [][2]int // asks[i] answers answers[where[i][0]][where[i][1]]
	answered = len(chunk)
prep:
	for i, c := range chunk {
		answers[i] = make([]bool, len(defaults))
		var pending []ask
		var at [][2]int
		need := 0
		for j, r := range defaults {
			key := contentKey{dir: dir, tip: c, def: r.defaultRef}
			if landed, ok := cfg.content.get(key); ok {
				answers[i][j] = landed
				continue
			}
			cands, done := contentCandidates(cfg, dir, c, r.defaultRef)
			if done != nil {
				answers[i][j] = *done
				cfg.content.put(key, *done)
				continue
			}
			pending = append(pending, ask{key: key, cands: cands})
			at = append(at, [2]int{i, j})
			need += len(cands)
		}
		if need > *budget {
			answered = i
			break prep
		}
		*budget -= need
		asks = append(asks, pending...)
		where = append(where, at...)
	}

	landed := make([]bool, len(asks))
	batched := false
	if len(asks) > 0 && cfg.mergeTreeBatchSupported(dir) {
		many := make([]contentAsk, len(asks))
		for k, a := range asks {
			many[k] = contentAsk{tip: a.key.tip, cands: a.cands}
		}
		res, ok, err := landedByContentMany(cfg, dir, many)
		var refusedErr *notStarted
		if errors.As(err, &refusedErr) {
			return -1, 0, err
		}
		if ok {
			copy(landed, res)
			batched = true
		}
	}
	if !batched {
		for k, a := range asks {
			l, err := landedByContentEach(cfg, dir, a.key.tip, a.cands)
			var refusedErr *notStarted
			if errors.As(err, &refusedErr) {
				return -1, 0, err
			}
			landed[k] = l
		}
	}
	for k, a := range asks {
		cfg.content.put(a.key, landed[k])
		answers[where[k][0]][where[k][1]] = landed[k]
	}
	for i := 0; i < answered; i++ {
		for _, l := range answers[i] {
			if l {
				return i, answered, nil
			}
		}
	}
	return -1, answered, nil
}

// countNotOn counts the commits reachable from tip and from none of the
// default branches.
func countNotOn(cfg scanConfig, dir, tip string, defaults []*remoteInfo) int {
	args := []string{"rev-list", "--count", tip, "--not"}
	for _, r := range defaults {
		args = append(args, r.defaultRef)
	}
	if len(defaults) == 0 {
		// With no default branch to compare against, count against what the
		// remotes are known to hold, never the branch's whole history.
		args = append(args, "--remotes")
	}
	out, err := gitOutput(cfg, dir, args...)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(out))
	return n
}

func countRange(cfg scanConfig, dir, from, to string) int {
	out, err := gitOutput(cfg, dir, "rev-list", "--count", from+".."+to)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(out))
	return n
}

func describeDefaults(defaults []*remoteInfo) string {
	if len(defaults) == 0 {
		return "any remote default branch"
	}
	var names []string
	for _, r := range defaults {
		names = append(names, r.name+"/"+r.defaultBranch)
	}
	return strings.Join(names, " or ")
}

func commits(n int) string {
	if n == 1 {
		return "1 commit"
	}
	return fmt.Sprintf("%d commits", n)
}

func oneLine(err error) string {
	s := strings.TrimSpace(err.Error())
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}

// githubOwnerRepo returns owner and repo when rawURL names a repository on
// github.com, in any of git's URL forms.
func githubOwnerRepo(rawURL string) (owner, repo string, ok bool) {
	if rawURL == "" || strings.HasPrefix(rawURL, "file://") || strings.HasPrefix(rawURL, "/") || strings.HasPrefix(rawURL, ".") {
		return "", "", false
	}
	s, err := parseRemoteURLToSource(rawURL)
	if err != nil || s.Host != "" || s.Owner == "" || s.Repo == "" {
		return "", "", false
	}
	return s.Owner, s.Repo, true
}

// gitNetwork runs a git command that talks to a remote, built by the scan's
// builder, bounded by the scan's network timeout, with credential prompts
// disabled so it fails instead of waiting for input. The error carries git's
// stderr so a finding can say what went wrong. An ls-remote the pass's
// RemoteReadCache already answered isn't made again.
func gitNetwork(cfg scanConfig, dir string, args ...string) (string, error) {
	if cfg.remoteReads == nil || len(args) == 0 || args[0] != "ls-remote" {
		return gitNetworkCall(cfg, dir, args...)
	}
	key, ok := cfg.remoteKey(cfg.baseContext(), dir, args)
	if !ok {
		return gitNetworkCall(cfg, dir, args...)
	}
	if out, ok := cfg.remoteReads.get(key); ok {
		return out, nil
	}
	out, err := gitNetworkCall(cfg, dir, args...)
	if err == nil {
		cfg.remoteReads.put(key, out)
	}
	return out, err
}

// ranOut says how the time of a pull request lookup under ctx ran out: "timed
// out after 10s" for its own bound, and what the caller's limit says of itself
// when that one ended first, since the lookup had less than its own bound then.
func ranOut(ctx context.Context) string {
	if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.DeadlineExceeded) {
		return cause.Error()
	}
	return "timed out"
}

// gitNetworkCall is gitNetwork's call itself, under the network timeout.
func gitNetworkCall(cfg scanConfig, dir string, args ...string) (string, error) {
	timeout := cfg.networkTimeout
	ctx, cancel := context.WithTimeout(cfg.baseContext(), timeout)
	defer cancel()
	cmd, err := cfg.git(ctx, dir, []string{"GIT_TERMINAL_PROMPT=0"}, args...)
	if err != nil {
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("git %s timed out after %s", args[0], timeout)
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", fmt.Errorf("git %s: %s", args[0], msg)
		}
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return stdout.String(), nil
}

// gitOutputEnv is gitOutput with extra environment variables, which the
// scan's builder adds to the environment it gives the call, after them the
// repository's objectEnv.
func gitOutputEnv(cfg scanConfig, dir string, env []string, args ...string) (string, error) {
	return gitOutputFull(cfg, dir, env, nil, args...)
}

// gitOutputInput is gitOutput with stdin as the call's standard input.
func gitOutputInput(cfg scanConfig, dir, stdin string, args ...string) (string, error) {
	return gitOutputFull(cfg, dir, nil, strings.NewReader(stdin), args...)
}

// gitOutputFull is gitOutputEnv with a standard input, nil for none.
func gitOutputFull(cfg scanConfig, dir string, env []string, stdin io.Reader, args ...string) (string, error) {
	env = append(append([]string(nil), env...), cfg.objectEnv...)
	cmd, err := cfg.git(cfg.baseContext(), dir, env, args...)
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), &notStarted{err: err})
	}
	if stdin != nil {
		cmd.Stdin = stdin
	}
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = io.Discard
	runErr := cmd.Run()
	// A call that failed because the scan's time ended says so itself.
	if cfg.recheck != nil && (args[0] == "status" || args[0] == "merge-tree") &&
		(runErr == nil || cfg.baseContext().Err() == nil) {
		if err := cfg.recheck(cfg.baseContext(), dir, args[0]); err != nil {
			return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), &notStarted{err: err, ran: true})
		}
	}
	if runErr != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), runErr)
	}
	return stdout.String(), nil
}

// notStarted is the error of a git call the scan's builder refused to build,
// so git never ran: a configuration check that now names a program, for one.
// A call whose repository the check after it (WithRecheck) refuses gets the
// same error with ran set: git did run, its answer can't be used either, and
// it may have run a program, so no caller may drop it.
type notStarted struct {
	err error
	ran bool
}

func (n *notStarted) Error() string { return n.err.Error() }
func (n *notStarted) Unwrap() error { return n.err }

// supportsMergeTree, when set, answers in place of the scan's own version
// read. Tests set it to exercise the old-git path; nothing else does.
var supportsMergeTree func() bool

// contentEachOnly, when set, makes every content check ask one candidate at
// a time even where git has merge-tree --stdin. Tests set it to compare the
// two ways of asking; nothing else does.
var contentEachOnly bool

// mergeTreeProbe is one scan's answer to whether its git has `git merge-tree
// --write-tree` (git 2.38 and later), and whether it has `--stdin` too (git
// 2.40 and later), read once per scan.
type mergeTreeProbe struct {
	once  sync.Once
	ok    bool
	stdin bool
}

// mergeTreeBatchSupported reports whether the scan's git has merge-tree
// --stdin, read with mergeTreeSupported's one version read.
func (c scanConfig) mergeTreeBatchSupported(dir string) bool {
	if contentEachOnly || supportsMergeTree != nil || c.mergeTree == nil {
		return false
	}
	return c.mergeTreeSupported(dir) && c.mergeTree.stdin
}

// contentKey is one content question of a scan: whether tip has landed on
// def by content, in the working tree at dir.
type contentKey struct{ dir, tip, def string }

// contentMemo is one scan's answers to its content questions.
type contentMemo struct {
	mu      sync.Mutex
	answers map[contentKey]bool
}

func (m *contentMemo) get(k contentKey) (landed, ok bool) {
	if m == nil {
		return false, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	landed, ok = m.answers[k]
	return landed, ok
}

func (m *contentMemo) put(k contentKey, landed bool) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.answers == nil {
		m.answers = map[contentKey]bool{}
	}
	m.answers[k] = landed
}

// mergeTreeSupported reports whether the scan's git has merge-tree
// --write-tree. The first call reads `git version` through the scan's
// builder, in dir; a read that fails or doesn't parse counts as an older git,
// so a squash merge isn't recognised and the branch is listed.
func (c scanConfig) mergeTreeSupported(dir string) bool {
	if supportsMergeTree != nil {
		return supportsMergeTree()
	}
	if c.mergeTree == nil {
		return false
	}
	c.mergeTree.once.Do(func() {
		out, err := gitOutput(c, dir, "version")
		if err != nil {
			return
		}
		major, minor, ok := parseGitVersion(out)
		c.mergeTree.ok = ok && (major > 2 || (major == 2 && minor >= 38))
		c.mergeTree.stdin = ok && (major > 2 || (major == 2 && minor >= 40))
	})
	return c.mergeTree.ok
}

// parseGitVersion reads "git version 2.43.0" (with any vendor suffix, such as
// " (Apple Git-146)") into its major and minor numbers.
func parseGitVersion(s string) (major, minor int, ok bool) {
	fields := strings.Fields(s)
	if len(fields) < 3 {
		return 0, 0, false
	}
	parts := strings.SplitN(fields[2], ".", 3)
	if len(parts) < 2 {
		return 0, 0, false
	}
	var err1, err2 error
	major, err1 = strconv.Atoi(parts[0])
	minor, err2 = strconv.Atoi(parts[1])
	return major, minor, err1 == nil && err2 == nil
}
