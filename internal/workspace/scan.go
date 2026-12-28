// Package workspace, file scan.go: comprehensive non-pushed-work detector
// used by niwa destroy's workspace-wipe path.
//
// Walks the on-disk tree under each instance dir, finds every git working
// tree (primary repos and linked worktrees), and runs a small set of git
// plumbing commands per tree to detect work that would be lost on a
// `rm -rf <workspace>`. Output is structured (typed Loss records grouped
// per repo per instance) and renderable to human-readable text.
//
// Cost shape: ~3-5 git commands per working tree, parallelized at the
// existing cloneWorkers=8 level. Realistic 15-repo workspace finishes
// in <2 seconds.
package workspace

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/submodulefolder"
)

// LossKind enumerates categories of work that would be lost when the
// containing directory is deleted.
type LossKind string

const (
	// LossWorkingTreeDirty: modified or staged files in the working tree
	// (anything `git status --porcelain` reports except untracked).
	LossWorkingTreeDirty LossKind = "dirty"

	// LossUntracked: files present on disk that git is not tracking.
	// Could be junk or new code; presented as a count to avoid noise.
	LossUntracked LossKind = "untracked"

	// LossUnpushedCommits: branch whose commits were pushed once, but the
	// remote no longer holds them all: there are local commits beyond the
	// remote branch, or the remote branch was deleted or diverged. The
	// branch's content isn't on any remote default branch either.
	LossUnpushedCommits LossKind = "unpushed"

	// LossLocalOnlyBranch: branch whose commits no remote branch holds and
	// no remote default branch contains, by ancestry or by content.
	LossLocalOnlyBranch LossKind = "local-only"

	// LossUnlanded: branch whose commits are on a live remote branch, but
	// that branch's pull request merged or was closed, so the branch is due
	// for deletion, and the commits aren't on the default branch.
	LossUnlanded LossKind = "unlanded"

	// LossUnverified: branch whose durability couldn't be established
	// because a check couldn't run: a remote was unreachable, the forge
	// couldn't be asked, or a remote branch has commits this clone lacks.
	// Treated as at risk; the detail says what couldn't be checked.
	LossUnverified LossKind = "unverified"

	// LossScanError: a git command the scan relies on failed, so this part
	// of the repo couldn't be checked at all. Treated as at risk.
	LossScanError LossKind = "scan-error"

	// LossStash: git stash entries.
	LossStash LossKind = "stash"

	// LossDetachedOrphan: detached HEAD with commits no local branch holds
	// and that aren't durable by the same test branches get.
	LossDetachedOrphan LossKind = "detached"

	// LossExternalWorktree: linked worktree whose path is outside the
	// instance directory we're about to delete. Informational — the
	// worktree's files survive, but its admin entry in the primary
	// repo's .git/worktrees/ will be removed when the instance is
	// wiped, leaving it orphaned-as-a-worktree.
	LossExternalWorktree LossKind = "external-wt"

	// LossHeld: a keeping check of the removal rule, such as a hold marker
	// or a running session, rather than a finding of this scan. The scan
	// never reports it; a hand removal's refusal does, so it is listed here
	// with every other word a refusal's loss kind can carry.
	LossHeld LossKind = "held"
)

// Loss is one finding for one ref-or-state in one repo.
type Loss struct {
	Kind   LossKind
	Branch string // branch name; "" for stash/dirty/untracked
	Detail string // human summary: "3 modified", "2 commits", "1 stash"
	Path   string // worktree path if not the primary working tree

	// Files are the paths a dirty or untracked finding counted, relative to
	// its working tree's root; empty for every other kind.
	Files []string
	// Unseen marks an untracked finding whose Files git's status says nothing
	// of (submodulefolder.UnseenInSubmodules).
	Unseen bool
	// Commits are the commits a finding about a branch or a detached HEAD
	// is for, newest first, set only by a scan WithCommits. Some may have
	// landed by content.
	Commits []Commit
	// Hidden are the Files the person's own `git status` doesn't show,
	// because only their per-user ignore file ignores them: the scan reads
	// status without that file, so such a file still counts. The scan never
	// sets it; a caller that asked git with the person's ignore file does
	// (MarkHidden).
	Hidden []string
	// HiddenUnchecked is why asking which Files the person's own ignore
	// file hides couldn't be done, one line; empty when it was asked, or
	// never asked. Set only by MarkHidden.
	HiddenUnchecked string
}

// Commit is one commit of a Loss.
type Commit struct {
	ID, Subject string
}

// RepoScan groups Losses for one repo (a primary working tree plus any
// linked worktrees). When the scanner couldn't enumerate the repo at
// all (broken .git, permission error), Skipped is set and Losses is
// empty — callers should treat Skipped as "we don't know what's in
// here, treat as dirty."
type RepoScan struct {
	Name    string // path relative to the instance dir
	Losses  []Loss
	Skipped string // non-empty if the scan failed; treat as dirty

	// Kind is the kind of finding a Skipped entry is, for a linked
	// worktree's finding (dirty for changes its status lists, scan-error
	// for one it can't read or won't remove on its own). Empty for a
	// repository's Skipped, which is always scan-error.
	Kind LossKind

	// Released are the items the scan would have listed as losses but that
	// a release made for their current commit lets go (WithReleases). A
	// released item is never also a loss.
	Released []release.Release
}

// HasLoss reports whether this repo has any findings (loss or unknown).
func (r RepoScan) HasLoss() bool {
	return len(r.Losses) > 0 || r.Skipped != ""
}

// InstanceScan groups RepoScans for one instance.
type InstanceScan struct {
	InstanceName string
	InstanceDir  string
	Repos        []RepoScan
}

// HasLoss reports whether any repo in this instance has a finding.
func (s InstanceScan) HasLoss() bool {
	for _, r := range s.Repos {
		if r.HasLoss() {
			return true
		}
	}
	return false
}

// ScanInstance walks instanceDir, finds every git working tree (primary
// repos and linked worktrees those repos own), and runs the loss
// detector on each. Per-repo errors are captured in RepoScan.Skipped
// rather than aborting the scan.
//
// Skips paths matching <instanceDir>/.niwa (workspace metadata) since
// that's not a git repo and contains files we expect to delete.
//
// The scan contacts each repo's remotes (ls-remote, and a fetch of the
// default branch) and, through WithForge, the forge. See durable.go for the
// test a branch has to pass. Every git call it makes, the git version read
// included, is built by the builder WithGitCommand hands it; given none, it
// starts no git and lists every repository as at risk. Given
// WithRepositoryWalk, the walk runs before the first git call, in place of
// the search for .git directories.
func ScanInstance(instanceDir string, opts ...ScanOption) (InstanceScan, error) {
	cfg := newScanConfig(opts)
	state, err := LoadState(instanceDir)
	scan := InstanceScan{InstanceDir: instanceDir}
	if err != nil {
		// Orphan instance dir — treat as dirty so the user is asked
		// before wiping it.
		scan.InstanceName = filepath.Base(instanceDir)
		scan.Repos = []RepoScan{{
			Name:    filepath.Base(instanceDir),
			Skipped: fmt.Sprintf("loading instance state: %v", err),
		}}
		return scan, nil
	}
	if cfg.releasesFor != nil {
		cfg.releases = cfg.releasesFor(instanceDir)
	}
	return scanTree(instanceDir, state.InstanceName, cfg)
}

// ScanDirectory is ScanInstance for a directory with no instance record: an
// unlisted directory under a workspace root. It reads no state file, so it
// never lists the directory as an orphan instance, and goes straight to the
// repositories in it. name is what the scan calls the directory; it has no
// releases unless WithReleases gives some.
func ScanDirectory(dir, name string, opts ...ScanOption) (InstanceScan, error) {
	cfg := newScanConfig(opts)
	if cfg.releasesFor != nil {
		cfg.releases = cfg.releasesFor(dir)
	}
	return scanTree(dir, name, cfg)
}

// scanTree is the scan of instanceDir once the caller has its name and its
// configuration.
func scanTree(instanceDir, name string, cfg scanConfig) (InstanceScan, error) {
	var err error
	scan := InstanceScan{InstanceDir: instanceDir, InstanceName: name}

	// With a walk, it runs before any git call and names every repository
	// the scan reads, submodules and nested repositories each on their own;
	// one it gives a reason for is listed with that reason and gets no git
	// call here.
	var primaries []string
	var walked []RepoScan
	if cfg.walk != nil {
		primaries, walked = fromWalk(cfg.walk(cfg.baseContext(), instanceDir))
	} else {
		primaries, err = findPrimaryRepos(instanceDir)
		if err != nil {
			return scan, fmt.Errorf("walking %s: %w", instanceDir, err)
		}
	}

	// Repos are scanned concurrently: each one waits on its remotes, so a
	// serial scan of a many-repo instance would stack those round trips.
	// The same slots bound the branch judgments a repository hands out
	// (scanBranches), so the instance never runs more than repoScanWorkers
	// at once in all.
	scan.Repos = make([]RepoScan, len(primaries))
	cfg.slots = make(chan struct{}, repoScanWorkers)
	var wg sync.WaitGroup
	for i, primary := range primaries {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cfg.slots <- struct{}{}
			defer func() { <-cfg.slots }()
			scan.Repos[i] = scanRepo(instanceDir, primary, cfg)
		}()
	}
	wg.Wait()
	scan.Repos = append(scan.Repos, walked...)
	sort.Slice(scan.Repos, func(i, j int) bool {
		return scan.Repos[i].Name < scan.Repos[j].Name
	})
	return scan, nil
}

// fromWalk splits what a walk returned into the work trees the scan reads
// and a RepoScan for each repository it gives a reason for, every reason a
// scan-error loss under that repository's name. An entry with neither a
// reason nor a work tree is listed too, rather than passed as clean.
func fromWalk(repos []WalkedRepository) (primaries []string, listed []RepoScan) {
	at := map[string]int{}
	for _, r := range repos {
		if r.Reason == "" && r.WorkTree != "" {
			primaries = append(primaries, r.WorkTree)
			continue
		}
		reason := r.Reason
		if reason == "" {
			reason = "the walk gave no work tree to read"
		}
		i, ok := at[r.Name]
		if !ok {
			i = len(listed)
			at[r.Name] = i
			listed = append(listed, RepoScan{Name: r.Name})
		}
		listed[i].Losses = append(listed[i].Losses, Loss{Kind: LossScanError, Detail: reason})
	}
	return primaries, listed
}

// findPrimaryRepos walks instanceDir looking for primary git working
// trees (directories that contain a `.git` subdirectory). Skips niwa-
// owned metadata at <instanceDir>/.niwa to avoid re-entering session
// worktrees as primaries — those are linked worktrees of repos we'll
// also discover, and `git worktree list` handles them.
//
// Returns absolute paths to each primary's working-tree root.
func findPrimaryRepos(instanceDir string) ([]string, error) {
	var primaries []string
	skipDir := filepath.Join(instanceDir, ".niwa")
	err := filepath.Walk(instanceDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			// Surface unreadable subtrees but don't fail the whole walk.
			return filepath.SkipDir
		}
		if !info.IsDir() {
			return nil
		}
		if path == skipDir || strings.HasPrefix(path, skipDir+string(filepath.Separator)) {
			return filepath.SkipDir
		}
		gitPath := filepath.Join(path, ".git")
		if st, err := os.Stat(gitPath); err == nil && st.IsDir() {
			primaries = append(primaries, path)
			return filepath.SkipDir
		}
		return nil
	})
	return primaries, err
}

// repoScanWorkers bounds how many repos of one instance are scanned at once,
// and with them how many branch judgments and merge processes run at once: a
// repository's branches are judged, and a branch's merges made, on the slots
// other repositories aren't using.
const repoScanWorkers = 4

// worktreeEntry is one working tree from `git worktree list --porcelain`.
type worktreeEntry struct {
	path   string
	branch string // checked-out branch, short name; "" when detached
}

// scanRepo runs the loss detector against a single primary working tree
// and any linked worktrees the repo owns. Returns one RepoScan per
// primary repo; linked-worktree losses are folded into the same
// RepoScan with Loss.Path set to the worktree's path.
//
// Working-tree state (uncommitted and untracked files, a detached HEAD) is
// checked in every working tree. Branches and stashes belong to the repo, not
// to a working tree, so they are checked once; a branch finding carries the
// path of the worktree that has the branch checked out, if any.
func scanRepo(instanceDir, primary string, cfg scanConfig) RepoScan {
	// Resolve the instance root and the primary once, up front. `git worktree
	// list` reports every path with its symlinks already resolved, while these
	// two are spelled however the caller and the directory walk produced them.
	// Left unresolved, the two spellings of the same location never compare
	// equal: the primary is not recognised among its own worktrees (so it gets
	// scanned twice and every loss in it is double-reported), every worktree
	// inside the instance is called external, and the relative paths in the
	// output degenerate into long "../.." escapes. Resolving both sides is what
	// makes the comparisons below mean what they say.
	root := resolveForCompare(instanceDir)
	primary = resolveForCompare(primary)

	rel, err := filepath.Rel(root, primary)
	if err != nil {
		rel = primary
	}
	scan := RepoScan{Name: rel}

	relPath := func(tree string) string {
		if tree == primary {
			return ""
		}
		if r, err := filepath.Rel(root, tree); err == nil {
			return r
		}
		return tree
	}

	// Working trees to inspect: the primary plus any linked worktrees
	// the repo's gitdir knows about.
	trees := []string{primary}
	branchPath := map[string]string{} // branch -> relative path of its worktree
	wts, listErr := listWorktrees(cfg, primary)
	if listErr != nil {
		// Couldn't enumerate worktrees, so any linked worktree inside the
		// instance goes unchecked.
		scan.Losses = append(scan.Losses, Loss{
			Kind:   LossScanError,
			Detail: fmt.Sprintf("worktree enumeration failed: %v", listErr),
		})
	}
	for i, wt := range wts {
		// For a submodule git's first entry is the repository's own git
		// directory, not its working tree.
		own := i == 0 && isGitDirOf(cfg, primary, wt.path)
		wt.path = resolveForCompare(wt.path)
		if wt.path == primary || own {
			if wt.branch != "" {
				branchPath[wt.branch] = ""
			}
			continue
		}
		// Differentiate worktrees inside the instance (will be deleted
		// outright) from those outside (only their admin entry is lost).
		if isInside(root, wt.path) {
			trees = append(trees, wt.path)
			if wt.branch != "" {
				branchPath[wt.branch] = relPath(wt.path)
			}
		} else {
			scan.Losses = append(scan.Losses, Loss{
				Kind:   LossExternalWorktree,
				Path:   wt.path,
				Detail: "linked worktree outside instance",
			})
		}
	}

	remotes, remoteErr := repoRemotes(primary, cfg)
	cfg = cfg.withFetchedObjects(remotes)
	if remoteErr != nil {
		scan.Losses = append(scan.Losses, Loss{
			Kind:   LossScanError,
			Detail: fmt.Sprintf("listing remotes failed: %v", remoteErr),
		})
	}

	// For each working tree (primary + included linked), collect losses. A
	// detached release names a worktree by its path inside the instance:
	// the repository's own path for the primary.
	for _, tree := range trees {
		name := filepath.ToSlash(rel)
		if p := relPath(tree); p != "" {
			name = filepath.ToSlash(p)
		}
		losses, released := scanWorkingTree(tree, relPath(tree), filepath.ToSlash(rel), name, nestedTrees(tree, trees), remotes, cfg)
		scan.Losses = append(scan.Losses, losses...)
		scan.Released = append(scan.Released, released...)
	}

	// Branches and stashes, once per repo.
	branchLosses, released := scanBranches(primary, filepath.ToSlash(rel), remotes, branchPath, cfg)
	scan.Losses = append(scan.Losses, branchLosses...)
	scan.Released = append(scan.Released, released...)
	if n, err := scanStashes(cfg, primary); err != nil {
		scan.Losses = append(scan.Losses, Loss{Kind: LossScanError, Detail: fmt.Sprintf("listing stashes failed: %v", err)})
	} else if n > 0 {
		scan.Losses = append(scan.Losses, Loss{
			Kind:   LossStash,
			Detail: stashEntries(n),
		})
	}
	return scan
}

// nestedTrees is, for the working tree tree, every other tree of trees (one
// repository's working trees, resolved) inside it, as the untracked entry
// git's status writes for it from tree: its slash path relative to tree with
// a trailing slash, since git lists a directory holding a .git file as one
// entry and never reads into it. Only an entry exactly naming such a tree is
// matched, so a file beside it, or under it in another directory, still
// counts.
func nestedTrees(tree string, trees []string) map[string]bool {
	var out map[string]bool
	for _, t := range trees {
		if t == tree || !isInside(tree, t) {
			continue
		}
		rel, err := filepath.Rel(tree, t)
		if err != nil || rel == "." {
			continue
		}
		if out == nil {
			out = map[string]bool{}
		}
		out[filepath.ToSlash(rel)+"/"] = true
	}
	return out
}

// scanWorkingTree runs the per-working-tree checks for a single working tree
// (primary or linked worktree). treePath is "" for the primary; for linked
// worktrees it is the path relative to the instance dir. A check that can't
// run is reported as LossScanError rather than skipped, so a broken or
// unreadable tree never reads as clean. repo is the repository's slash path
// inside the instance and name the worktree's, as a detached release names
// them: a detached HEAD a release covers at its current commit comes back
// among the released items instead of as a loss. nested is the untracked
// entries, as git writes them, that are other working trees of the same
// repository inside this one (nestedTrees): each is scanned as a tree of its
// own, so it isn't an untracked file of this one.
func scanWorkingTree(treeDir, treePath, repo, name string, nested map[string]bool, remotes []*remoteInfo, cfg scanConfig) ([]Loss, []release.Release) {
	var losses []Loss
	var released []release.Release

	// 1. status --porcelain: dirty + untracked.
	dirty, untracked, err := scanStatus(cfg, treeDir)
	if len(nested) > 0 {
		kept := untracked[:0]
		for _, u := range untracked {
			if !nested[u] {
				kept = append(kept, u)
			}
		}
		untracked = kept
	}
	if err != nil {
		losses = append(losses, Loss{
			Kind:   LossScanError,
			Detail: fmt.Sprintf("git status failed: %v", err),
			Path:   treePath,
		})
	}
	if len(dirty) > 0 {
		losses = append(losses, Loss{
			Kind:   LossWorkingTreeDirty,
			Detail: fmt.Sprintf("%d modified or staged", len(dirty)),
			Path:   treePath,
			Files:  dirty,
		})
	}
	if len(untracked) > 0 {
		losses = append(losses, Loss{
			Kind:   LossUntracked,
			Detail: fmt.Sprintf("%d untracked", len(untracked)),
			Path:   treePath,
			Files:  untracked,
		})
	}
	unseen, err := scanUnseen(cfg, treeDir)
	if err != nil {
		losses = append(losses, Loss{
			Kind:   LossScanError,
			Detail: fmt.Sprintf("looking into the submodules' folders failed: %v", err),
			Path:   treePath,
		})
	}
	if len(unseen) > 0 {
		shown := make([]string, len(unseen))
		for i, p := range unseen {
			shown[i] = submodulefolder.ShownName(p)
		}
		losses = append(losses, Loss{
			Kind:   LossUntracked,
			Detail: submodulefolder.UnseenLead + ": " + someFiles(shown),
			Path:   treePath,
			Files:  unseen,
			Unseen: true,
		})
	}

	// 2. Detached HEAD holding commits no local branch has.
	if loss, rel, err := scanDetachedOrphan(treeDir, repo, name, remotes, cfg); err != nil {
		losses = append(losses, Loss{
			Kind:   LossScanError,
			Detail: fmt.Sprintf("checking detached HEAD failed: %v", err),
			Path:   treePath,
		})
	} else if loss != nil {
		loss.Path = treePath
		losses = append(losses, *loss)
	} else if rel != nil {
		released = append(released, *rel)
	}

	return losses, released
}

// scanStatus parses `git status --porcelain=v1 -z` output into the paths of
// modified or staged entries and of untracked files, each relative to the
// working tree's root, as git wrote them. A rename or copy entry is one
// entry, under its new path. The builder adds the rest of the status's flags:
// a builder from WithGitCommand adds --ignore-submodules=all and
// --untracked-files=all, so git never starts a status of its own inside a
// submodule and every untracked file is listed, and the plain builder asks
// for untracked files explicitly, so a repo's status.showUntrackedFiles=no
// can't hide them.
func scanStatus(cfg scanConfig, treeDir string) (dirty, untracked []string, err error) {
	out, err := gitOutput(cfg, treeDir, "status", "--porcelain=v1", "-z")
	if err != nil {
		return nil, nil, err
	}
	dirty, untracked, err = parsePorcelainV1Z(out)
	if err != nil || len(untracked) == 0 {
		return dirty, untracked, err
	}
	// A tracked file whose case differs only on disk is no untracked file.
	// An index that can't be read drops nothing.
	if cfg.caseTwins == nil {
		return dirty, untracked, nil
	}
	if idx, ierr := gitOutput(cfg, treeDir, "ls-files", "-z"); ierr == nil {
		untracked = cfg.caseTwins(treeDir, parseTrackedPaths(idx), untracked)
	}
	return dirty, untracked, nil
}

// scanUnseen is submodulefolder.UnseenInSubmodules with the submodules git lists in the index.
func scanUnseen(cfg scanConfig, treeDir string) ([]string, error) {
	idx, err := gitOutput(cfg, treeDir, "ls-files", "-s", "-z")
	if err != nil {
		return nil, err
	}
	return submodulefolder.UnseenInSubmodules(treeDir, submodulefolder.SubmodulePaths(idx))
}

// parsePorcelainV1Z splits `git status --porcelain=v1 -z` output: each entry
// is "XY <path>" ended by NUL, and a rename or copy (X or Y of R or C) is
// followed by one more NUL-ended field, the original path, which is skipped.
func parsePorcelainV1Z(out string) (dirty, untracked []string, err error) {
	fields := strings.Split(out, "\x00")
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if f == "" {
			continue
		}
		if len(f) < 4 || f[2] != ' ' {
			return nil, nil, fmt.Errorf("git status wrote an entry that does not parse: %q", f)
		}
		xy, path := f[:2], f[3:]
		if xy == "??" {
			untracked = append(untracked, path)
			continue
		}
		dirty = append(dirty, path)
		if strings.ContainsAny(xy, "RC") {
			i++
		}
	}
	return dirty, untracked, nil
}

// scanBranches judges every local branch with judgeTip and reports the ones
// whose commits aren't durable. branchPath maps a checked-out branch to the
// relative path of its worktree, so the finding points at it. repo is the
// repository's slash path inside the instance: a branch that isn't durable
// but that a release made for its current tip covers (WithReleases) is
// returned among the released items instead of as a loss. The release is
// asked only after judgeTip, so a branch that is durable anyway is never
// listed as released.
func scanBranches(dir, repo string, remotes []*remoteInfo, branchPath map[string]string, cfg scanConfig) ([]Loss, []release.Release) {
	const fmtSpec = "%(refname:short)|%(objectname)|%(upstream:short)"
	out, err := gitOutput(cfg, dir, "for-each-ref", "--format="+fmtSpec, "refs/heads")
	if err != nil {
		return []Loss{{Kind: LossScanError, Detail: fmt.Sprintf("listing branches failed: %v", err)}}, nil
	}
	type branchLine struct{ branch, tip, upstream string }
	var lines []branchLine
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "|", 3)
		if len(parts) != 3 {
			continue
		}
		lines = append(lines, branchLine{parts[0], parts[1], parts[2]})
	}
	verdicts := make([]branchVerdict, len(lines))
	judgeEach(cfg, len(lines), func(i int) {
		l := lines[i]
		verdicts[i] = judgeTip(cfg.baseContext(), dir, l.tip, l.branch, l.upstream, remotes, cfg)
	})

	var losses []Loss
	var released []release.Release
	for i, l := range lines {
		branch, tip, v := l.branch, l.tip, verdicts[i]
		if v.durable {
			continue
		}
		// A scan-error verdict means the check couldn't run, not that the
		// commits are at risk; a release doesn't answer that.
		if v.kind != LossScanError {
			if r, ok := cfg.releases.Applies(repo, release.Item{Repo: repo, Kind: release.KindBranch, Name: branch}, tip); ok {
				released = append(released, r)
				continue
			}
		}
		losses = append(losses, withCommits(cfg, dir, tip, remotes, Loss{
			Kind:   v.kind,
			Branch: branch,
			Detail: v.reason,
			Path:   branchPath[branch],
		}))
	}
	return losses, released
}

// judgeEach runs judge(i) for every i below n. The calling goroutine holds
// one of the instance's slots (cfg.slots) and judges in it; each further
// judgment runs at once in a slot no other repository is using, and when
// none is free, in the caller's own, in order. So a repository with many
// branches spreads them over the slots the instance's other repositories
// leave idle, without the instance ever running more than its slots allow.
// Taking a slot never blocks, so judge may call judgeEach again (runMerges
// does): a caller that holds a slot never waits for another one.
// Every verdict is the one judge gives alone: only when each is asked
// changes. A scan with no slots (a repository scanned on its own) judges in
// order.
func judgeEach(cfg scanConfig, n int, judge func(i int)) {
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		if cfg.slots != nil && i < n-1 {
			select {
			case cfg.slots <- struct{}{}:
				wg.Add(1)
				go func() {
					defer wg.Done()
					defer func() { <-cfg.slots }()
					judge(i)
				}()
				continue
			default:
			}
		}
		judge(i)
	}
	wg.Wait()
}

// scanStashes returns the count of `git stash list` entries. A builder from
// WithGitCommand adds --no-show-signature, so no signature check runs.
func scanStashes(cfg scanConfig, treeDir string) (int, error) {
	out, err := gitOutput(cfg, treeDir, "stash", "list")
	if err != nil {
		return 0, err
	}
	if strings.TrimSpace(out) == "" {
		return 0, nil
	}
	return strings.Count(strings.TrimRight(out, "\n"), "\n") + 1, nil
}

// scanDetachedOrphan checks a detached HEAD. Commits a local branch also
// holds are judged with that branch; otherwise HEAD is judged like a branch
// tip. Returns nil when HEAD is on a branch or its commits are durable. A
// HEAD that isn't durable but that a detached release of the worktree name,
// in repository repo, covers at its current commit (WithReleases) comes back
// as that release instead of a loss; the release is asked only after
// judgeTip, so a durable HEAD is never listed as released.
func scanDetachedOrphan(treeDir, repo, name string, remotes []*remoteInfo, cfg scanConfig) (*Loss, *release.Release, error) {
	// Is HEAD detached? `symbolic-ref -q HEAD` exits 1 when detached.
	if _, err := gitOutput(cfg, treeDir, "symbolic-ref", "-q", "HEAD"); err == nil {
		return nil, nil, nil // on a branch
	}
	headOut, err := gitOutput(cfg, treeDir, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return nil, nil, err
	}
	head := strings.TrimSpace(headOut)
	out, err := gitOutput(cfg, treeDir, "rev-list", "--count", head, "--not", "--branches")
	if err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(out) == "0" {
		return nil, nil, nil
	}
	v := judgeTip(cfg.baseContext(), treeDir, head, "", "", remotes, cfg)
	if v.durable {
		return nil, nil, nil
	}
	if v.kind != LossScanError && repo != "" && name != "" {
		if r, ok := cfg.releases.Applies(repo, release.Item{Repo: repo, Kind: release.KindDetached, Name: name}, head); ok {
			return nil, &r, nil
		}
	}
	l := withCommits(cfg, treeDir, head, remotes, Loss{Kind: LossDetachedOrphan, Detail: v.reason})
	return &l, nil, nil
}

// isGitDirOf reports whether path is, on disk, the git directory of the working
// tree at tree. It asks git only when path isn't the tree itself.
func isGitDirOf(cfg scanConfig, tree, path string) bool {
	if resolveForCompare(path) == tree {
		return false
	}
	out, err := gitOutput(cfg, tree, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return false
	}
	gitDir, err := os.Lstat(strings.TrimSuffix(out, "\n"))
	if err != nil {
		return false
	}
	listed, err := os.Lstat(path)
	return err == nil && os.SameFile(listed, gitDir)
}

// listWorktrees parses `git worktree list --porcelain` and returns every
// worktree the repo knows about (including the primary) with its checked-out
// branch.
func listWorktrees(cfg scanConfig, primary string) ([]worktreeEntry, error) {
	out, err := gitOutput(cfg, primary, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	return parseWorktreeList(out), nil
}

// parseWorktreeList reads the output of `git worktree list --porcelain`.
func parseWorktreeList(out string) []worktreeEntry {
	var entries []worktreeEntry
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			entries = append(entries, worktreeEntry{path: strings.TrimPrefix(line, "worktree ")})
		case strings.HasPrefix(line, "branch ") && len(entries) > 0:
			entries[len(entries)-1].branch = strings.TrimPrefix(strings.TrimPrefix(line, "branch "), "refs/heads/")
		}
	}
	return entries
}

// gitOutput runs git in treeDir with args, built by the scan's builder, and
// returns stdout. Combined stderr is dropped; non-zero exit produces an error
// wrapping the exit code, and a call the builder refuses an error carrying
// the builder's reason.
func gitOutput(cfg scanConfig, treeDir string, args ...string) (string, error) {
	return gitOutputEnv(cfg, treeDir, nil, args...)
}

// isInside reports whether candidate is at or under root. Mixed absolute and
// relative inputs are fine: both sides go through resolveForCompare first.
func isInside(root, candidate string) bool {
	rel, err := filepath.Rel(resolveForCompare(root), resolveForCompare(candidate))
	if err != nil {
		return false
	}
	return !strings.HasPrefix(rel, "..") && rel != ".."
}

// resolveForCompare returns path in a form safe to compare against another
// path put through the same function: absolute, symlink-resolved, cleaned.
// Resolving matters because paths reaching this package come from two sources
// that spell the same location differently -- git resolves symlinks, callers
// and directory walks do not.
//
// It degrades rather than failing. A path that cannot be made absolute, or one
// that no longer exists on disk (a worktree git still holds an admin entry
// for), comes back in the best form reached so far, which leaves the caller's
// comparison no worse off than before resolution was attempted.
func resolveForCompare(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return abs
	}
	return filepath.Clean(resolved)
}

// ScanInstancesParallel scans multiple instances in parallel, bounded
// by `workers` concurrent goroutines. The result preserves the input
// order. Per-instance errors are captured in InstanceScan.Repos[*].Skipped
// rather than aborting the whole batch.
//
// `workers` defaults to 8 (mirroring cloneWorkers in apply.go) when 0 is
// passed.
func ScanInstancesParallel(workspaceRoot string, instanceDirs []string, workers int, opts ...ScanOption) ([]InstanceScan, error) {
	if workers <= 0 {
		workers = 8
	}
	if len(instanceDirs) < workers {
		workers = len(instanceDirs)
	}
	if workers == 0 {
		return nil, nil
	}

	type job struct {
		idx int
		dir string
	}
	type result struct {
		idx  int
		scan InstanceScan
		err  error
	}

	jobs := make(chan job, len(instanceDirs))
	results := make(chan result, len(instanceDirs))
	var wg sync.WaitGroup

	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				s, err := ScanInstance(j.dir, opts...)
				results <- result{idx: j.idx, scan: s, err: err}
			}
		}()
	}
	for i, d := range instanceDirs {
		jobs <- job{idx: i, dir: d}
	}
	close(jobs)
	wg.Wait()
	close(results)

	scans := make([]InstanceScan, len(instanceDirs))
	var firstErr error
	for r := range results {
		if r.err != nil && firstErr == nil {
			firstErr = r.err
		}
		scans[r.idx] = r.scan
	}
	return scans, firstErr
}

// FormatScans writes a human-readable rendering of the scans to w. The
// output groups losses per instance, then per repo, with worktrees
// nested under their primary repo. Instances with no losses appear
// with a "(clean)" tag so the user can confirm the scan saw them.
//
// workspaceName is shown in the closing prompt line; pass the
// EffectiveConfigName-derived string from the caller.
func FormatScans(scans []InstanceScan, w io.Writer, workspaceName string) {
	losing := 0
	for _, s := range scans {
		if s.HasLoss() {
			losing++
		}
	}
	if losing == 0 {
		if len(scans) == 1 {
			fmt.Fprintln(w, "No unpushed work detected.")
		} else {
			fmt.Fprintln(w, "No unpushed work detected across instances.")
		}
		return
	}

	if losing == 1 {
		fmt.Fprintln(w, "The following instance has unpushed work:")
	} else {
		fmt.Fprintln(w, "The following instances have unpushed work:")
	}
	fmt.Fprintln(w)
	for _, s := range scans {
		if !s.HasLoss() {
			fmt.Fprintf(w, "  %s (clean)\n", s.InstanceName)
			continue
		}
		fmt.Fprintf(w, "  %s:\n", s.InstanceName)
		for _, r := range s.Repos {
			if r.Skipped != "" {
				fmt.Fprintf(w, "    %s: %s\n", r.Name, r.Skipped)
				continue
			}
			if len(r.Losses) == 0 {
				continue
			}
			fmt.Fprintf(w, "    %s:\n", r.Name)
			// Group losses by Path so worktrees appear nested.
			byPath := map[string][]Loss{}
			var pathOrder []string
			for _, loss := range r.Losses {
				if _, ok := byPath[loss.Path]; !ok {
					pathOrder = append(pathOrder, loss.Path)
				}
				byPath[loss.Path] = append(byPath[loss.Path], loss)
			}
			sort.Strings(pathOrder)
			for _, p := range pathOrder {
				if p != "" {
					fmt.Fprintf(w, "      worktree at %s:\n", p)
				}
				for _, loss := range byPath[p] {
					prefix := "        "
					if p == "" {
						prefix = "      "
					}
					if loss.Branch != "" {
						fmt.Fprintf(w, "%s%s: %s — %s\n", prefix, loss.Kind, loss.Branch, loss.Detail)
					} else {
						fmt.Fprintf(w, "%s%s: %s\n", prefix, loss.Kind, loss.Detail)
					}
				}
			}
		}
	}
	fmt.Fprintln(w)
	if workspaceName != "" {
		fmt.Fprintf(w, `Type "%s" to confirm deletion (or Ctrl-C to abort):`+"\n", workspaceName)
	}
}

// parseTrackedPaths splits git ls-files -z output into its paths.
func parseTrackedPaths(out string) []string {
	var paths []string
	for _, p := range strings.Split(out, "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths
}
