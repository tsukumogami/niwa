package removal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/submodulefolder"
	"github.com/tsukumogami/niwa/internal/testhook"
)

// maxNamed bounds how many paths or refs one check names in its evidence;
// the rest are counted.
const maxNamed = 5

// checkRepositories is the repository check. The walk finds every
// repository in the instance and the job directory, and each one is judged
// on its own, in path order. What the walk's own rules keep on (another
// filesystem, an external git directory, an unreadable git file, a
// worktree outside the instance) keeps the unit here too. The walk is kept
// for the outside check.
func checkRepositories(ctx context.Context, u Unit, p Policy, s *evalState) []Check {
	f := walkUnit(ctx, u, p)
	s.walk = &f
	keeps := append([]Check(nil), f.errs...)
	found := f.keeps
	if p.Env.listsWork() {
		// Nothing reads what is there, so nothing can list it.
		found = unlistable(found)
	}
	for _, k := range found {
		keeps = append(keeps, k)
		for _, path := range k.Paths {
			s.classes.add(path, ClassUnique, "")
		}
	}
	sort.SliceStable(f.repos, func(i, j int) bool { return f.repos[i].Rel < f.repos[j].Rel })
	gen := s.generated(u.InstancePath)
	proof := proofPolicy{cloneURLs: p.CloneURLs, cloneURLOf: p.CloneURL, prefixes: p.ProofRemotes}
	if p.Env != nil && p.Env.credErr != nil {
		// Without the person's credential helpers no network call to a
		// proof remote can be made as they would make it, so every unit
		// keeps, with the reason named.
		keeps = append(keeps, Check{Class: KeepCouldNotCheck, Evidence: "the credential-helper read failed: " + p.Env.credErr.Error()})
	}
	seen := map[string]bool{}
	for _, k := range keeps {
		seen[k.Evidence] = true
	}
	rp := repoPolicy{
		ignoredUnique: p.IgnoredUnique,
		disposable:    append(append([]string(nil), ShippedDisposable...), p.Disposable...),
		unique:        p.Unique,
		generated:     gen,
		proof:         proof,
	}

	// The configuration read is the first git call in every repository, and
	// it runs on all of them before any other git call in any of them: a
	// repository whose configuration names a program keeps the unit before
	// anything else could start that program, wherever it sits in the
	// walk's order.
	type opened struct {
		r   foundRepo
		t   repoTarget
		rc  repoConfig
		res repoResult
		ok  bool
	}
	// The path a release names each repository the walk found in the
	// instance by: a clone's own path, and for a linked worktree the path of
	// the clone whose common directory it shares.
	inInstance := func(r foundRepo) bool { return r.Base == f.roots[0].given || r.Base == f.roots[0].real }
	// Both an instance directory called "job:repo" and the job directory's
	// repo give "job:repo" as Rel, so where the repository was found decides
	// which of the records' names its files are asked about.
	discards := s.discards(u, p)
	named := s.namedFiles(u)
	rp.named = func(r foundRepo, rel string) bool {
		if inInstance(r) {
			return named.inInstance(rel)
		}
		rel, ok := strings.CutPrefix(rel, jobPrefix)
		return ok && named.inJobDir(rel)
	}
	cloneRel := map[string]string{}
	for _, r := range f.repos {
		if inInstance(r) && !r.Linked && r.Common != "" {
			cloneRel[filepath.Clean(r.Common)] = filepath.ToSlash(r.Rel)
		}
	}
	if u.ReviewHeadsErr != "" {
		keeps = append(keeps, Check{Class: KeepCouldNotCheck, Evidence: u.ReviewHeadsErr})
	}
	var repos []opened
	var shares heldShares
	memory := openLeftoverMemory(p.LeftoverMemory, u.InstancePath)
	defer memory.save()
	for _, r := range f.repos {
		if s.isKnown(r, inInstance(r)) {
			continue
		}
		if p.ConfigError != nil {
			keeps = append(keeps, Check{Paths: []string{r.Rel}, Class: KeepCouldNotCheck, Evidence: fmt.Sprintf("%s: configuration unreadable: %v", r.Rel, p.ConfigError)})
			s.classes.add(dirPath(filepath.ToSlash(r.Rel)), ClassUnique, "")
			continue
		}
		var trees []string
		if p.BuildTrees != nil && r.Repo != "" && !r.Linked {
			trees = p.BuildTrees(r.Repo)
		}
		t := repoTarget{
			Rel:        r.Rel,
			Base:       r.Base,
			Dirs:       r.dirs(),
			URL:        r.URL,
			BuildTrees: trees,
			wtInfo:     r.wtInfo,
			gitInfo:    r.gitInfo,
			walk:       &f,
			repo:       r,
			discards:   discards.inJobDir(),
			shared:     shares.of(r.Common),
			clone:      filepath.ToSlash(r.Rel),

			leftoverMemory: memory,
		}
		if rel, ok := cloneRel[filepath.Clean(r.Common)]; ok && inInstance(r) {
			t.clone = rel
		}
		if inInstance(r) {
			t.discards = discards.inInstance()
			t.discardedCommits = discards.commitsIn(filepath.ToSlash(r.Rel))
		}
		if inInstance(r) && u.Releases.Len() > 0 {
			t.releaseRepo, t.releases = cloneRel[filepath.Clean(r.Common)], u.Releases
		}
		if inInstance(r) && !r.Linked {
			t.reviewHeads = reviewHeadsFor(u.ReviewHeads, r.Rel)
		}
		rc, res, ok := p.Env.openRepo(ctx, t)
		repos = append(repos, opened{r: r, t: t, rc: rc, res: res, ok: ok})
	}

	// Each repository's reads are its own: its git calls, its own scratch
	// stores and its own network calls. They run a few at a time, since one
	// repository spends most of its time waiting on its proof remote, and
	// their results are judged below in path order, as they always were.
	// Clones are started before linked worktrees, which share their commits'
	// answers (heldShare); whichever of the two gets there first judges.
	results := make([]repoResult, len(repos))
	linked := make([]bool, len(repos))
	for i, o := range repos {
		linked[i] = o.r.Linked
	}
	order := cloneFirst(linked)
	readRepos(len(repos), repoReadWidth, func(n int) {
		i := order[n]
		results[i] = repos[i].res
		if repos[i].ok {
			results[i] = p.Env.readRepo(ctx, repos[i].t, rp, repos[i].rc)
		}
	})
	for i, o := range repos {
		r, res := o.r, results[i]
		repoKeeps := res.keeps
		s.released = addReleased(s.released, res.released)
		s.letGo = append(s.letGo, res.letGo...)
		s.lost = append(s.lost, res.lost...)
		read := RepoRead{
			Rel: r.Rel, dirs: r.dirs(), base: r.Base,
			inInstance: inInstance(r),
			linked:     r.Linked, prunable: r.Prunable,
			wtInfo: r.wtInfo, gitInfo: r.gitInfo,
			read:   res.configRead && res.workTreeRead,
			status: res.status, index: res.index, prints: res.prints,
			logs: res.logs, refs: res.refs, heads: res.heads,
			staged: res.staged,

			checkouts: res.checkouts,
		}
		if res.configRead && r.Prunable {
			staged, keeps := p.Env.checkTreelessIndex(ctx, r.Rel, r.dirs())
			repoKeeps = append(repoKeeps, keeps...)
			read.staged = staged
			read.read = read.read && len(keeps) == 0
		}
		s.reads = append(s.reads, read)
		if p.Env.listsWork() && !(res.configRead && res.workTreeRead) {
			repoKeeps = unlistable(repoKeeps)
		}
		if res.listed && !r.Linked {
			reached := f.reach(r, res.worktrees)
			if p.Env.listsWork() {
				reached = unlistable(reached)
			}
			repoKeeps = append(repoKeeps, reached...)
		}
		for _, k := range repoKeeps {
			if seen[k.Evidence] {
				continue
			}
			seen[k.Evidence] = true
			keeps = append(keeps, k)
		}
		s.classes.paths = append(s.classes.paths, res.classes...)
	}
	for i := range keeps {
		k := &keeps[i]
		k.Evidence = f.showNames(k.Evidence, k.Paths...)
		k.What = f.showNames(k.What, k.Paths...)
	}
	return keeps
}

// repoReadWidth bounds how many repositories checkRepositories reads at
// once.
const repoReadWidth = 4

// readRepos runs read(i) for each i below n, at most width at a time, and
// returns once every one has returned.
func readRepos(n, width int, read func(i int)) {
	if width < 1 {
		width = 1
	}
	next := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < width && w < n; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				read(i)
			}
		}()
	}
	for i := 0; i < n; i++ {
		next <- i
	}
	close(next)
	wg.Wait()
}

// checkTreelessIndex reads the index of a repository whose files are gone: a
// worktree whose working tree is gone, through its admin directory, or a
// submodule's store with nothing checked out. A staged entry that differs from
// its HEAD, or a read that fails, keeps the unit. It returns what it read with
// the keeps.
func (e *Env) checkTreelessIndex(ctx context.Context, rel string, r repoDirs) ([]string, []Check) {
	c := Check{Paths: []string{rel}, Class: KeepCouldNotCheck}
	staged, err := e.readTreelessIndex(ctx, r)
	if err != nil {
		c.Evidence = rel + ": " + err.Error()
		return nil, []Check{c}
	}
	if len(staged) > 0 {
		c.Class = KeepHeld
		c.What = rel + ": staged changes in " + treelessName(r)
		c.Evidence = c.What + ": " + nameSome(staged)
		for _, name := range staged {
			c.Listed = append(c.Listed, Listed{"staged:" + rel + ":" + name, name})
		}
		return staged, []Check{c}
	}
	return nil, nil
}

// treelessName is what checkTreelessIndex calls the repository at r.
func treelessName(r repoDirs) string {
	if r.NoTree {
		return "a submodule's repository with no work tree"
	}
	return "a worktree whose working tree is gone"
}

// readTreelessIndex runs git diff-index --cached against HEAD in r's git
// directory, and returns every staged path. git takes a missing index for one
// with every file deleted. A submodule's store has none until its first
// checkout, and then nothing is staged there.
func (e *Env) readTreelessIndex(ctx context.Context, r repoDirs) ([]string, error) {
	failed := func(err error) ([]string, error) {
		return nil, fmt.Errorf("reading the index of %s: %v", treelessName(r), err)
	}
	if r.NoTree {
		info, err := os.Lstat(filepath.Join(r.GitDir, "index"))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil, nil
		case err != nil:
			return failed(err)
		case !info.Mode().IsRegular():
			return failed(errors.New("the index is not a regular file"))
		}
	}
	cmd, err := e.gitCommand(ctx, r, callOpts{}, "diff-index", "--cached", "--name-only", "-z", "HEAD")
	if err != nil {
		return nil, err
	}
	out, err := run(cmd)
	if err != nil {
		return failed(err)
	}
	var staged []string
	for _, name := range strings.Split(string(out), "\x00") {
		if name != "" {
			staged = append(staged, name)
		}
	}
	return staged, nil
}

// repoTarget is one repository the rule judges, wherever the walk found it.
type repoTarget struct {
	// Rel names the repository in evidence: its path relative to the
	// instance, or "job:"-prefixed in the job directory.
	Rel string
	// Base is the root the repository was found under, the instance or the
	// job directory; the identity check looks for a link below it.
	Base string
	// Dirs is where its git calls run. An empty WorkTree judges a
	// repository with no work tree, with --git-dir alone.
	Dirs repoDirs
	// URL is the clone URL its refs are compared with; empty when the
	// workspace gives it none, which keeps any ref it holds.
	URL string
	// BuildTrees are the build trees the workspace declares for it.
	BuildTrees []string
	// wtInfo and gitInfo are the walk's view of its directories; nil skips
	// the identity check for that directory.
	wtInfo, gitInfo fs.FileInfo
	// walk and repo are the walk that found the repository and what it
	// found, nil and zero for a repository judged apart from a walk.
	walk *found
	repo foundRepo
	// releaseRepo is the repository's path inside the instance as a
	// release names it, slash-separated: the clone's path, for a linked
	// worktree too. It is empty for a repository a release can't name,
	// which releases nothing. releases are the unit's releases.
	releaseRepo string
	releases    release.Set
	// clone names the clone whose refs these are, for Listed.Key: Rel, or
	// for a linked worktree in the instance its clone's.
	clone string
	// reviewHeads are the pull-request heads recorded for this repository,
	// a review instance's clone: a commit one of them contains holds. Empty
	// for every other repository.
	reviewHeads []string
	// discards releases the unique paths the unit's discard record covers in
	// this repository, by where it was found. The zero value, for a
	// repository judged apart from a walk, releases nothing.
	discards discardsIn
	// discardedCommits are the commits the unit's discard record names in
	// this repository.
	discardedCommits []string
	// leftoverMemory is what earlier passes remember of the unit's leftover
	// commits, nil for a caller that remembers nothing.
	leftoverMemory *leftoverMemory
	// shared are the answers the repository shares with the others of its
	// common git directory in one repository check; nil for a repository
	// judged on its own, which shares nothing.
	shared *heldShare
}

// discardedCommit reports whether a person discarded the commit id here.
func (t repoTarget) discardedCommit(id string) bool {
	return slices.Contains(t.discardedCommits, id)
}

// reviewHeadsFor is the recorded heads whose repository is rel, the
// repository's path inside the instance.
func reviewHeadsFor(heads []ReviewHead, rel string) []string {
	rel = filepath.ToSlash(filepath.Clean(rel))
	var out []string
	for _, h := range heads {
		if h.Repo == rel && !slices.Contains(out, h.Commit) {
			out = append(out, h.Commit)
		}
	}
	return out
}

// releaseWorktree is the name a detached release gives the worktree at p:
// its path inside the instance, slash-separated. A worktree outside the
// instance, or a repository judged apart from a walk, has none.
func (t repoTarget) releaseWorktree(p string) string {
	if t.walk == nil {
		return ""
	}
	rel, ok := t.walk.instanceRel(p)
	if !ok {
		return ""
	}
	return rel
}

// display names a path in evidence: relative to the instance or
// "job:"-prefixed when the walk covers it, as given otherwise.
func (t repoTarget) display(p string) string {
	if t.walk == nil {
		return p
	}
	return t.walk.label(p)
}

// checkWorkTreeConfig checks the work tree the repository's own
// configuration names against the walk. A core.worktree outside the
// instance and the job directory keeps, and so does one inside that isn't
// the work tree the walk found; a store with no work tree may name one
// inside. A git directory found by its structure that isn't bare, isn't a
// submodule store, names no work tree and that no .git file names has its
// work tree somewhere the walk can't see (git init --separate-git-dir), and
// keeps too.
func (t repoTarget) checkWorkTreeConfig(rc repoConfig) string {
	if t.walk == nil {
		return ""
	}
	if rc.worktree != "" {
		wt := resolveFrom(t.Dirs.GitDir, rc.worktree)
		switch {
		case !t.walk.inside(wt):
			return "work tree outside the instance: " + wt
		case t.Dirs.WorkTree != "" && !t.walk.samePath(wt, t.Dirs.WorkTree):
			return "configured work tree is not the one the walk found: " + t.display(wt)
		}
		return ""
	}
	r := t.repo
	if r.Structural && !r.InModules && !r.ViaFile && !r.Linked && !rc.bare {
		return "work tree outside the instance: " + r.GitDir
	}
	return ""
}

// repoPolicy is what the classes of a repository's paths depend on.
type repoPolicy struct {
	ignoredUnique bool
	disposable    []string
	// unique are the workspace's unique patterns; a match is unique before
	// anything else is asked.
	unique []string
	// generated reports whether a path, relative to the instance, is a
	// file niwa wrote and still holds what niwa wrote.
	generated func(rel string) bool
	// named reports whether the unit's keep record names the file at rel in
	// repository r. rel is r.Rel joined with the file's path in r: relative
	// to the instance, or "job:"-prefixed when r is in the job directory.
	named func(r foundRepo, rel string) bool
	// proof decides which of the repository's remotes are proof remotes.
	proof proofPolicy
	// worktree narrows the read to one linked worktree of the repository;
	// nil reads the whole repository, as every check of an instance does.
	worktree *worktreeNarrowing
}

// worktreeNarrowing narrows a read of a linked worktree's own repository to
// that worktree. The repository's common directory is shared with the clone
// and every sibling worktree, so unnarrowed its branches, tags, stash and
// every worktree's HEAD would be judged as this worktree's: a sibling's
// unpushed commit or a stash made in the main clone would keep it.
//
// Narrowed, the read judges only the per-worktree refs (refs/worktree/,
// refs/bisect/, refs/rewritten/) and this worktree's HEAD when it is
// detached; every HEAD git's worktree listing names is dropped, and the
// listing must hold an entry naming this worktree, or the read keeps. Only
// stash entries made from the session branch keep, and while HEAD is
// detached those made on no branch too. A directory git reports as one
// ignored or untracked entry is asked about through generatedDir.
type worktreeNarrowing struct {
	// head is this worktree's HEAD when it is detached, as the worktree's own
	// rev-parse read it; nil when HEAD is on a branch.
	head *ref
	// stashBranch is the session branch a stash entry's message must name
	// for the entry to be this worktree's.
	stashBranch string
	// detached says HEAD is detached, so entries recorded on no branch are
	// this worktree's too.
	detached bool
	// generatedDir reports whether a directory, relative to the work tree,
	// holds only files niwa wrote and still holds what it wrote.
	generatedDir func(rel string) bool
}

// judged reports whether the narrowed read judges ref rf: only the
// per-worktree namespaces pass.
func (n *worktreeNarrowing) judged(rf ref) bool {
	for _, p := range perWorktreeRefPrefixes {
		if strings.HasPrefix(rf.Name, p) {
			return true
		}
	}
	return false
}

// ownsStash reports whether a stash entry's message attributes it to this
// worktree: made from the session branch, or on no branch while HEAD is
// detached. The match is the one WorktreeUnchanged makes.
func (n *worktreeNarrowing) ownsStash(msg string) bool {
	for _, b := range []string{n.stashBranch, "(no branch)"} {
		if b == "" || (b == "(no branch)" && !n.detached) {
			continue
		}
		if strings.HasPrefix(msg, "WIP on "+b+":") || strings.HasPrefix(msg, "On "+b+":") {
			return true
		}
	}
	return false
}

// repoResult is one repository's keeping results, in the order the rule
// names them, and the class of every path in it.
type repoResult struct {
	keeps   []Check
	classes []PathClass
	// configRead is true once the configuration read passed: the identity
	// check held, no key names a program and the work tree it names is the
	// walk's.
	configRead bool
	// worktrees is git's worktree listing, and listed says it was read.
	worktrees []worktreeEntry
	listed    bool
	// status and index are what the status and index reads returned, and
	// workTreeRead says both ran without an error; a repository with no
	// work tree has neither, and workTreeRead true.
	status       []statusEntry
	index        []indexEntry
	workTreeRead bool
	// checkouts are the submodules with a .git entry in their folder
	// (workTreeResult.checkouts).
	checkouts []string
	// staged are the staged paths of a submodule's store with nothing checked
	// out.
	staged []string
	// prints are the fingerprints of the loose paths counted as unique.
	prints map[string]string
	// released are the releases that let a ref go no check held.
	released []release.Release
	// unheld are the refs and worktree HEADs that keep for want of a proof
	// remote shown to hold them. pushTo names the first of the repository's
	// remotes that is a proof remote and names no other URL to push to, and is
	// empty when a proof remote that was asked about a ref couldn't be read.
	unheld []ref
	pushTo string
	// refKeeps is how many of keeps are about commits no proof remote holds.
	refKeeps int
	// letGo are the commits only the clone's logs hold that the rules let
	// go.
	letGo []release.LetGo
	// lost are the ones that keep.
	lost []LostCommit
	// logs is the digest of the logs they were judged by, and refs and heads
	// are the refs and worktree HEADs.
	logs  string
	refs  map[string]string
	heads []string
}

// stopRepo is a repository's whole result when a check before its reads
// keeps it: the one keep, and the repository classed unique.
func (t repoTarget) stopRepo(evidence string) repoResult {
	return t.stopRepoAs(KeepCouldNotCheck, evidence)
}

// stopHeld is stopRepo for a repository kept for something found in it, a
// configuration key that names a program, rather than a read that failed.
func (t repoTarget) stopHeld(evidence string) repoResult {
	return t.stopRepoAs(KeepHeld, evidence)
}

func (t repoTarget) stopRepoAs(class KeepClass, evidence string) repoResult {
	return repoResult{
		keeps:   []Check{{Paths: []string{t.Rel}, Class: class, Evidence: t.Rel + ": " + evidence}},
		classes: []PathClass{{Path: dirPath(filepath.ToSlash(t.Rel)), Class: ClassUnique}},
	}
}

// openRepo runs the identity check and the configuration read, the first
// git call in the repository. It returns the configuration, or, with ok
// false, the repository's whole result when either keeps it: nothing more
// runs there. A key that names a program keeps, and so does a partial clone
// on a git older than 2.45, before any call that could read an object.
func (e *Env) openRepo(ctx context.Context, t repoTarget) (rc repoConfig, res repoResult, ok bool) {
	if e == nil {
		return rc, t.stopRepo("git can't be run for this pass"), false
	}
	if err := t.checkIdentity(); err != nil {
		return rc, t.stopRepoAs(readClass(err), "changed since the walk: "+err.Error()), false
	}
	rc, err := e.readConfig(ctx, t.Dirs)
	if err != nil {
		return rc, t.stopRepo(err.Error()), false
	}
	if _, why := e.refusal(rc); why != "" {
		return rc, t.stopHeld(why), false
	}
	if why := t.checkWorkTreeConfig(rc); why != "" {
		return rc, t.stopHeld(why), false
	}
	return rc, repoResult{configRead: true}, true
}

// checkRepo runs the per-repository check sequence on one repository:
// openRepo, then readRepo.
func (e *Env) checkRepo(ctx context.Context, t repoTarget, rp repoPolicy) repoResult {
	rc, res, ok := e.openRepo(ctx, t)
	if !ok {
		return res
	}
	return e.readRepo(ctx, t, rp, rc)
}

// readRepo runs every read in a repository whose configuration read passed,
// and the keeping results come out in the rule's order: git errors and an
// unreachable proof remote, then remotes that aren't proof remotes and the
// commits and tags no proof remote holds (checkHeld), then stashes, then
// modified tracked files, then index flags, then untracked files. The
// identity check runs again first, since other repositories' configuration
// reads can come between this one's and its reads, and on a git older than
// 2.45 so does the configuration refusal, for a key that names a program and
// for a partial clone, before any call that reads an object.
func (e *Env) readRepo(ctx context.Context, t repoTarget, rp repoPolicy, rc repoConfig) repoResult {
	rel := filepath.ToSlash(t.Rel)
	if err := t.checkIdentity(); err != nil {
		return t.stopRepoAs(readClass(err), "changed since the walk: "+err.Error())
	}
	if !e.gitVersion.atLeast(lazyFetchOffVersion.major, lazyFetchOffVersion.minor) {
		again, err := e.readConfig(ctx, t.Dirs)
		if err != nil {
			return t.stopRepo(err.Error())
		}
		if _, why := e.refusal(again); why != "" {
			return t.stopHeld(why)
		}
	}
	res := repoResult{configRead: true}
	keepAt := func(bucket *[]Check, evidence string, paths ...string) {
		if len(paths) == 0 {
			paths = []string{t.Rel}
		}
		*bucket = append(*bucket, Check{Paths: paths, Class: KeepHeld, Evidence: t.Rel + ": " + evidence})
	}
	opts := callOpts{excludesUnset: rc.excludesUnset}

	var errs, refKeeps, stashKeeps, modKeeps, flagKeeps, untrackedKeeps []Check
	gitDirClass := ClassPushed

	// git stash list refuses to run without a work tree, so a repository
	// with none (a bare one, a submodule store) has its stash reflog read
	// directly: every entry keeps, not only the newest, which is all a
	// judgment of refs/stash as a ref would see.
	var stashes []string
	var stashErr error
	nw := rp.worktree
	if t.Dirs.WorkTree != "" && nw != nil {
		stashes, stashErr = listOwnStashes(ctx, e, t.Dirs, opts, nw)
	} else if t.Dirs.WorkTree != "" {
		stashes, stashErr = listStashes(ctx, e, t.Dirs, opts)
	} else {
		stashes, stashErr = listStashReflog(ctx, e, t.Dirs, opts)
	}
	if stashErr != nil {
		keepAt(&errs, stashErr.Error())
	} else if len(stashes) > 0 {
		keepAt(&stashKeeps, "stashes: "+nameSome(stashes))
		gitDirClass = ClassUnique
	}

	refs, warn, err := listRefs(ctx, e, t.Dirs, opts)
	switch {
	case err != nil:
		keepAt(&errs, err.Error())
		gitDirClass = ClassUnique
	default:
		if warn != "" {
			keepAt(&errs, "the ref listing reported a problem: "+warn)
			gitDirClass = ClassUnique
		}
		res.refs = map[string]string{}
		for _, rf := range refs {
			res.refs[rf.Name] = rf.OID
		}
		// Every worktree's HEAD counts like a ref, a detached one included,
		// so a commit that only HEAD reaches is judged too.
		entries, headErr := listWorktrees(ctx, e, t.Dirs, opts)
		if headErr != nil {
			keepAt(&errs, headErr.Error())
			gitDirClass = ClassUnique
		} else {
			res.worktrees, res.listed = entries, true
		}
		if nw == nil {
			for _, h := range headsOf(entries) {
				res.heads = append(res.heads, h.OID)
				refs = append(refs, ref{OID: h.OID, Name: t.headLabel(h), Worktree: t.releaseWorktree(h.Path)})
			}
		} else if headErr == nil && !listsWorktree(entries, t.Dirs.WorkTree) {
			keepAt(&errs, "git's worktree listing has no entry for this worktree")
			gitDirClass = ClassUnique
		}
		var judged []ref
		for _, rf := range refs {
			if rf.Name == "refs/stash" && stashErr == nil && len(stashes) > 0 {
				// Named as stashes above, from the stash list.
				continue
			}
			if nw != nil && !nw.judged(rf) {
				// The shared branches, tags and the stash ref are the
				// clone's, not this worktree's.
				continue
			}
			judged = append(judged, rf)
		}
		if nw != nil && nw.head != nil {
			h := *nw.head
			h.Worktree = t.releaseWorktree(t.Dirs.WorkTree)
			// A detached HEAD that a local branch, tag or remote-tracking
			// ref reaches loses nothing when its worktree goes: the ref
			// keeps the commit, so no proof remote is asked. A read that
			// fails judges the HEAD as before.
			reached, reachErr := refsReach(ctx, e, t.Dirs, opts, h.OID)
			switch {
			case reachErr != nil:
				keepAt(&errs, reachErr.Error())
				gitDirClass = ClassUnique
				judged = append(judged, h)
			case !reached:
				judged = append(judged, h)
			}
		}
		ps := selectProofs(rc.remotes, t.URL, rp.proof, e.allowFile)
		held := e.checkHeld(ctx, t, opts, judged, ps)
		for _, ev := range held.errs {
			keepAt(&errs, ev)
		}
		for _, ev := range held.keeps {
			keepAt(&refKeeps, ev)
			for _, rf := range held.lists[ev].refs {
				res.unheld = append(res.unheld, rf.ref)
			}
		}
		if len(res.unheld) == 0 && len(held.errs)+len(held.keeps) > 0 {
			// There is no proof remote, or a read failed, and checkHeld lists no refs.
			for _, rf := range judged {
				if len(ps.remotes) == 0 || held.unheld[rf.Name] {
					res.unheld = append(res.unheld, rf)
				}
			}
		} else if i := slices.IndexFunc(rc.remotes, func(r remoteEntry) bool { return ps.names[r.Name] != "" && !rc.pushURL[r.Name] }); i >= 0 {
			res.pushTo = rc.remotes[i].Name
		}
		if e.listsWork() && len(held.errs) == 0 {
			proved := held.provedIDs(judged)
			for i, ev := range held.keeps {
				l, ok := held.lists[ev]
				if !ok {
					continue
				}
				// refKeeps holds held.keeps and nothing before them.
				c := &refKeeps[i]
				c.What = t.Rel + ": " + l.what
				if c.Listed, err = e.listRefWork(ctx, t, opts, l, proved); err != nil {
					keepAt(&errs, err.Error())
				}
			}
			if len(stashes) > 0 {
				c := &stashKeeps[0]
				c.What = t.Rel + ": stashes"
				if c.Listed, err = e.listStashWork(ctx, t, opts, stashes, proved); err != nil {
					keepAt(&errs, err.Error())
				}
			}
		}
		res.released = held.released
		if len(held.errs) > 0 || len(held.keeps) > 0 {
			gitDirClass = ClassUnique
		}
		// A clone's logs, its worktrees' among them, are read once, with
		// the clone. The verdict on one worktree doesn't read them.
		if nw == nil && !t.repo.Linked && headErr == nil {
			// A ref that is let go itself holds nothing for them. One a
			// person released still does, or releasing an amended branch
			// would bring its older versions back to keep the instance.
			staying := slices.DeleteFunc(slices.Clone(judged), func(rf ref) bool { return held.letGo[rf.Name] })
			left := e.checkLeftovers(ctx, t, opts, staying, ps)
			// No path in the instance: the evidence names the repository
			// and the commits, and niwa list prints a keep's paths in the
			// evidence's place. A job directory's keep is told by its path.
			var paths []string
			if strings.HasPrefix(t.Rel, jobPrefix) {
				paths = []string{t.Rel}
			}
			if left.err != "" {
				errs = append(errs, Check{Paths: paths, Class: KeepCouldNotCheck, Evidence: t.Rel + ": " + left.err})
			}
			if left.keep != "" {
				c := Check{Paths: paths, Class: KeepHeld, Evidence: t.Rel + ": " + left.keep}
				if e.listsWork() {
					c.What, c.Listed = t.Rel+": commits on no branch, tag, stash or remote", listLost(left.lost)
				}
				refKeeps = append(refKeeps, c)
			}
			if left.err != "" || left.keep != "" {
				gitDirClass = ClassUnique
			}
			res.letGo, res.lost, res.logs = left.letGo, left.lost, left.logs
		}
	}
	gitRel := ".git/"
	if rel != "." {
		gitRel = rel + "/.git/"
	}
	if t.Dirs.WorkTree == "" {
		gitRel = dirPath(rel)
	}
	res.classes = append(res.classes, PathClass{Path: gitRel, Class: gitDirClass})

	res.workTreeRead = true
	if t.Dirs.WorkTree != "" {
		c := t.workTreeChecks(ctx, e, opts, rc, rp)
		errs = append(errs, c.errs...)
		modKeeps, flagKeeps, untrackedKeeps = c.modified, c.flags, c.untracked
		res.classes = append(res.classes, c.classes...)
		res.status, res.index, res.workTreeRead, res.prints = c.status, c.index, c.read, c.prints
		res.checkouts = c.checkouts
	} else if t.Dirs.NoTree {
		res.staged, modKeeps = e.checkTreelessIndex(ctx, t.Rel, t.Dirs)
		res.workTreeRead = len(modKeeps) == 0
	}

	// Everything in errs is a read or a command that failed, never an item
	// found: the repository check couldn't decide, and says so.
	for i := range errs {
		errs[i].Class = KeepCouldNotCheck
	}
	for _, bucket := range [][]Check{errs, refKeeps, stashKeeps, modKeeps, flagKeeps, untrackedKeeps} {
		res.keeps = append(res.keeps, bucket...)
	}
	res.refKeeps = len(refKeeps)
	return res
}

// checkIdentity checks, right before git first runs in the repository,
// that its directories are still the ones the walk recorded: read without
// following a link, still directories, the same device and inode, and no
// symlink on the way down from the instance.
func (t repoTarget) checkIdentity() error {
	for _, d := range []struct {
		path     string
		recorded fs.FileInfo
	}{{t.Dirs.WorkTree, t.wtInfo}, {t.Dirs.GitDir, t.gitInfo}} {
		if d.path == "" || d.recorded == nil {
			continue
		}
		if err := noLinkBelow(t.Base, d.path); err != nil {
			return err
		}
		info, err := os.Lstat(d.path)
		if err != nil {
			return fmt.Errorf("%s: %s", t.relOf(d.path), errText(err))
		}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			return findingf("%s is now a symlink", t.relOf(d.path))
		case !info.IsDir():
			return findingf("%s is no longer a directory", t.relOf(d.path))
		case !os.SameFile(info, d.recorded):
			return findingf("%s is not the directory the walk found", t.relOf(d.path))
		}
	}
	return nil
}

// noLinkBelow checks that no component of p below base is a symlink.
func noLinkBelow(base, p string) error {
	rel, err := filepath.Rel(base, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
		return nil
	}
	cur := base
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "." || part == "" {
			continue
		}
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			return fmt.Errorf("%s: %s", relOrSelf(base, cur), errText(err))
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return findingf("%s is now a symlink", relOrSelf(base, cur))
		}
	}
	return nil
}

func (t repoTarget) relOf(p string) string {
	if t.Base == "" {
		return p
	}
	return relOrSelf(t.Base, p)
}

// workTreeResult is what the reads that need a work tree found.
type workTreeResult struct {
	errs, modified, flags, untracked []Check
	classes                          []PathClass
	// status and index are what the reads returned; read says both ran
	// without an error or a warning.
	status []statusEntry
	index  []indexEntry
	read   bool
	// checkouts is checkoutsAt's answer, less what came after the walk.
	checkouts []string
	// prints are the fingerprints of the untracked and git-ignored paths
	// counted as unique or released by a discard, keyed by the path status
	// printed.
	prints map[string]string
}

// workTreeChecks runs the status and index reads of a repository with a
// work tree and classes every path they report.
func (t repoTarget) workTreeChecks(ctx context.Context, e *Env, opts callOpts, rc repoConfig, rp repoPolicy) workTreeResult {
	var w workTreeResult
	rel := filepath.ToSlash(t.Rel)
	inst := func(p string) string {
		if rel == "." || rel == "" {
			return p
		}
		return rel + "/" + p
	}
	keepAt := func(bucket *[]Check, evidence string) {
		*bucket = append(*bucket, Check{Paths: []string{t.Rel}, Class: KeepHeld, Evidence: t.Rel + ": " + evidence})
	}
	keepFiles := func(bucket *[]Check, what string, shown, paths []string) {
		what = t.Rel + ": " + what
		*bucket = append(*bucket, Check{Paths: paths, Class: KeepHeld, What: what, Evidence: what + ": " + nameSome(shown)})
	}

	testhook.RemovalBeforeStatus(testhook.StageRule, t.Dirs.GitDir, t.Dirs.WorkTree)
	entries, warn, statusErr := repoStatus(ctx, e, t.Dirs, opts)
	var refused *configRefused
	if errors.As(statusErr, &refused) {
		// The read right before the status, or the one right after it, found a
		// key that keeps: no status answer is used, and nothing more runs here.
		keepAt(&w.errs, statusErr.Error())
		w.classes = append(w.classes, PathClass{Path: dirPath(rel), Class: ClassUnique})
		return w
	}
	if statusErr != nil {
		keepAt(&w.errs, statusErr.Error())
	} else if warn != "" {
		keepAt(&w.errs, "the status read reported a problem: "+warn)
	}
	index, indexErr := listIndex(ctx, e, t.Dirs, opts)
	if indexErr == nil {
		entries, indexErr = settleEntries(t.Dirs.WorkTree, entries, index)
	}
	if indexErr == nil {
		w.checkouts, indexErr = checkoutsAt(t.Dirs.WorkTree, index)
	}
	if indexErr != nil {
		keepAt(&w.errs, indexErr.Error())
	}
	w.status, w.index = entries, index
	w.read = statusErr == nil && warn == "" && indexErr == nil
	if t.walk != nil && t.walk.gitEntries[filepath.Join(t.Dirs.WorkTree, ".git")] {
		// One that came after the walk was here wasn't judged. Left out, it is
		// new to the later looks.
		w.checkouts = slices.DeleteFunc(w.checkouts, func(p string) bool {
			return !t.walk.gitEntries[filepath.Join(t.Dirs.WorkTree, filepath.FromSlash(p), ".git")]
		})
	}

	modified := map[string]bool{}
	var modShown, modPaths, untrackedShown, untrackedPaths, ignoredShown, ignoredPaths, discarded []string
	var unseen, unseenShown, unseenPaths []string
	for _, en := range entries {
		p := strings.TrimSuffix(en.Path, "/")
		isDir := strings.HasSuffix(en.Path, "/")
		switch en.Kind {
		case "changed", "renamed", "unmerged":
			modified[p] = true
			if t.discards.tracked(inst(p), en) {
				w.classes = append(w.classes, PathClass{Path: inst(p), Class: ClassDiscarded})
				continue
			}
			modShown = append(modShown, p)
			modPaths = append(modPaths, inst(p))
			w.classes = append(w.classes, PathClass{Path: inst(p), Class: ClassUnique})
		case "untracked", "ignored":
			if isDir && !en.Unseen && t.walk != nil && t.walk.skip[filepath.Join(t.Dirs.WorkTree, filepath.FromSlash(p))] {
				// A repository the walk found here, or a directory on
				// another filesystem, is judged on its own. An unseen
				// folder can be a bare repository, whose judgment says
				// nothing of a loose file beside its own.
				continue
			}
			ignored := en.Kind == "ignored"
			class, notice, at := t.classifyLoose(p, isDir, ignored, rp)
			if en.Unseen {
				// Nothing says what is in there, so no pattern lets it go.
				class, notice, at = ClassUnique, "", en.Path
				modified[p] = true // the index's entry gives it no second class
			}
			if class == ClassUnique && t.discards.loose(inst(p), isDir) {
				class = ClassDiscarded
				discarded = append(discarded, en.Path)
			}
			w.classes = append(w.classes, PathClass{Path: inst(at), Class: class, Notice: notice})
			if class != ClassUnique {
				continue
			}
			if en.Unseen {
				unseen = append(unseen, en.Path)
				unseenShown = append(unseenShown, shownName(en.Path))
				unseenPaths = append(unseenPaths, inst(p))
			} else if ignored {
				ignoredShown = append(ignoredShown, en.Path)
				ignoredPaths = append(ignoredPaths, inst(p))
			} else {
				untrackedShown = append(untrackedShown, en.Path)
				untrackedPaths = append(untrackedPaths, inst(p))
			}
		}
	}
	if len(modShown) > 0 {
		keepFiles(&w.modified, "modified tracked files", modShown, modPaths)
	}

	var flagged, flagPaths []string
	for _, ie := range index {
		switch {
		case ie.Tag == 'S':
			flagged = append(flagged, "skip-worktree "+ie.Path)
			flagPaths = append(flagPaths, inst(ie.Path))
		case ie.Tag >= 'a' && ie.Tag <= 'z':
			flagged = append(flagged, "assume-unchanged "+ie.Path)
			flagPaths = append(flagPaths, inst(ie.Path))
		}
		if !modified[ie.Path] {
			class := ClassTracked
			if ie.Tag == 'S' || (ie.Tag >= 'a' && ie.Tag <= 'z') {
				class = ClassUnique
			}
			w.classes = append(w.classes, PathClass{Path: inst(ie.Path), Class: class})
		}
	}
	if len(flagged) > 0 {
		keepFiles(&w.flags, "index flag hides changes", flagged, flagPaths)
	}
	if rc.sparse || sparseFileExists(t.Dirs.GitDir) {
		keepAt(&w.flags, "sparse checkout")
	}
	if len(untrackedShown) > 0 {
		keepFiles(&w.untracked, "untracked files", untrackedShown, untrackedPaths)
	}
	if len(unseenShown) > 0 {
		keepFiles(&w.untracked, submodulefolder.UnseenLead, unseenShown, unseenPaths)
	}
	if len(ignoredShown) > 0 {
		keepFiles(&w.untracked, "git-ignored files counted as unique", ignoredShown, ignoredPaths)
	}
	if w.read {
		// A released path is compared too: the move takes the files the rule
		// saw, so one added to a released directory since must keep the unit.
		loose := slices.Concat(untrackedShown, unseen, ignoredShown)
		w.prints = fingerprintLoose(t.Dirs.WorkTree, append(loose, discarded...))
		for _, fp := range w.prints {
			if fingerprintIsUnread(fp) {
				// The re-read can't be compared with a read that
				// didn't finish.
				w.read = false
				break
			}
		}
	}
	return w
}

// classifyLoose classes an untracked or git-ignored path in a work tree,
// relative to the repository root, and returns the path its class is given
// at: a declared build tree's own path when the path sits inside one.
func (t repoTarget) classifyLoose(p string, isDir, ignored bool, rp repoPolicy) (Class, Notice, string) {
	if matchAny(rp.unique, p, isDir) {
		// A workspace unique pattern wins over every disposable reading,
		// build trees included.
		at := p
		if isDir {
			at = dirPath(p)
		}
		return ClassUnique, "", at
	}
	if tree, ok := underDeclared(p, isDir, t.BuildTrees); ok {
		return ClassBuildTree, "", dirPath(tree)
	}
	at := p
	if isDir {
		at = dirPath(p)
	}
	if !isDir && rp.named != nil {
		instRel := p
		if r := filepath.ToSlash(t.Rel); r != "." && r != "" {
			instRel = r + "/" + p
		}
		if rp.named(t.repo, instRel) {
			return ClassKept, "", at
		}
	}
	if ignored && isDir && t.Dirs.WorkTree != "" && hasCacheDirTag(filepath.Join(t.Dirs.WorkTree, filepath.FromSlash(p))) {
		return ClassBuildTree, "", at
	}
	if matchAny(rp.disposable, p, isDir) {
		return ClassDisposable, "", at
	}
	if isDir && rp.worktree != nil && rp.worktree.generatedDir != nil && rp.worktree.generatedDir(strings.TrimSuffix(p, "/")) {
		return ClassGenerated, "", at
	}
	if rp.generated != nil && !isDir {
		instRel := p
		if r := filepath.ToSlash(t.Rel); r != "." && r != "" {
			instRel = r + "/" + p
		}
		if rp.generated(instRel) {
			return ClassGenerated, "", at
		}
	}
	if ignored && !rp.ignoredUnique {
		return ClassDisposable, NoticeGitIgnored, at
	}
	return ClassUnique, "", at
}

// IsBuildTree reports whether the directory rel, relative to the work tree
// at workTree, is a build tree: one the workspace declares, or a git-ignored
// directory carrying a CACHEDIR.TAG with the standard signature. ignored
// says whether git ignores it.
func IsBuildTree(workTree, rel string, ignored bool, declared []string) bool {
	if _, ok := underDeclared(rel, true, declared); ok {
		return true
	}
	return ignored && hasCacheDirTag(filepath.Join(workTree, filepath.FromSlash(rel)))
}

// underDeclared reports whether p is a declared build tree or sits inside
// one, and returns that build tree.
func underDeclared(p string, isDir bool, declared []string) (string, bool) {
	p = strings.Trim(p, "/")
	for _, d := range declared {
		tree := strings.Trim(d, "/")
		if tree == "" {
			continue
		}
		if (p == tree && isDir) || strings.HasPrefix(p, tree+"/") {
			return tree, true
		}
	}
	return "", false
}

// cacheDirSignature is the line the Cache Directory Tagging convention puts
// at the start of a CACHEDIR.TAG.
const cacheDirSignature = "Signature: 8a477f597d28d172789f06886806bc55"

// hasCacheDirTag reports whether dir, a real directory and not a link,
// holds a regular CACHEDIR.TAG of the user's that starts with the standard
// signature. A tag the shared reader refuses (a link, a FIFO, another
// user's file, one over its cap) makes no build tree.
func hasCacheDirTag(dir string) bool {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	b, err := readCapped(filepath.Join(dir, "CACHEDIR.TAG"), maxCacheTagBytes)
	return err == nil && bytes.HasPrefix(b, []byte(cacheDirSignature))
}

// sparseFileExists reports whether a git directory carries a sparse-checkout
// file.
func sparseFileExists(gitDir string) bool {
	if gitDir == "" {
		return false
	}
	_, err := os.Lstat(filepath.Join(gitDir, "info", "sparse-checkout"))
	return err == nil
}

// listRefs runs for-each-ref with NUL separators, each local branch with
// the upstream its configuration names. Anything git writes to
// standard error on a zero exit, such as a broken ref or one with an invalid
// name it skips, comes back as warn, which keeps.
func listRefs(ctx context.Context, e *Env, r repoDirs, o callOpts) ([]ref, string, error) {
	cmd, err := e.gitCommand(ctx, r, o, "for-each-ref", "--format=%(objectname)%00%(refname)%00%(upstream)%00")
	if err != nil {
		return nil, "", err
	}
	out, warn, err := runWarn(cmd)
	if err != nil {
		return nil, "", fmt.Errorf("listing refs: %v", err)
	}
	refs, err := parseRefs(out)
	return refs, warn, err
}

// refsReach reports whether any local branch, tag or remote-tracking ref
// has the commit oid in its history.
func refsReach(ctx context.Context, e *Env, r repoDirs, o callOpts, oid string) (bool, error) {
	cmd, err := e.gitCommand(ctx, r, o, "for-each-ref", "--count=1", "--format=%(refname)",
		"--contains", oid, "refs/heads/", "refs/tags/", "refs/remotes/")
	if err != nil {
		return false, err
	}
	out, err := run(cmd)
	if err != nil {
		return false, fmt.Errorf("checking which refs reach HEAD: %v", err)
	}
	return len(bytes.TrimSpace(out)) > 0, nil
}

// worktreeHead is one worktree's HEAD from git worktree list.
type worktreeHead struct {
	Path string
	OID  string
	// Main is the first entry git lists, the repository's own work tree.
	Main bool
}

// label names a worktree's HEAD in evidence: "HEAD" for the repository's own
// work tree, "HEAD of worktree <path>" for any other. isHeadLabel (held.go)
// matches these two forms; a change here changes it too.
func (h worktreeHead) label(workTree string) string {
	if h.Main || (workTree != "" && filepath.Clean(h.Path) == filepath.Clean(workTree)) {
		return "HEAD"
	}
	return "HEAD of worktree " + h.Path
}

// headLabel names a worktree's HEAD in evidence, with a worktree inside the
// instance or job directory named by its path there. The main entry is
// "HEAD" only for the repository whose own work tree it is: a linked
// worktree's listing names the main work tree's HEAD by its path.
func (t repoTarget) headLabel(h worktreeHead) string {
	if t.repo.Linked && h.Main {
		return "HEAD of worktree " + t.display(h.Path)
	}
	if h.Main || (t.Dirs.WorkTree != "" && filepath.Clean(h.Path) == filepath.Clean(t.Dirs.WorkTree)) {
		return "HEAD"
	}
	return "HEAD of worktree " + t.display(h.Path)
}

// worktreeEntry is one record of git worktree list: its path, its HEAD
// when it names a commit, and its flags.
type worktreeEntry struct {
	Path     string
	OID      string
	Main     bool
	Bare     bool
	Prunable bool
	Detached bool
}

// headsOf returns every entry's HEAD that names a commit. A HEAD on an
// unborn branch names none.
func headsOf(entries []worktreeEntry) []worktreeHead {
	var heads []worktreeHead
	for _, e := range entries {
		if e.OID != "" && strings.Trim(e.OID, "0") != "" {
			heads = append(heads, worktreeHead{Path: e.Path, OID: e.OID, Main: e.Main})
		}
	}
	return heads
}

// listWorktrees runs worktree list --porcelain -z and returns every
// record. A listing that fails or doesn't parse is an error, which keeps.
func listWorktrees(ctx context.Context, e *Env, r repoDirs, o callOpts) ([]worktreeEntry, error) {
	cmd, err := e.gitCommand(ctx, r, o, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	out, err := run(cmd)
	if err != nil {
		return nil, fmt.Errorf("listing worktrees: %v", err)
	}
	return parseWorktreeEntries(out)
}

// parseWorktreeList reads git worktree list --porcelain -z output and
// returns every worktree's HEAD that names a commit.
func parseWorktreeList(out []byte) ([]worktreeHead, error) {
	entries, err := parseWorktreeEntries(out)
	if err != nil {
		return nil, err
	}
	return headsOf(entries), nil
}

// parseWorktreeEntries reads git worktree list --porcelain -z output: each
// worktree is a run of NUL-terminated "<label> [<value>]" fields starting
// with "worktree <path>", and an empty field ends it. Every record but a
// bare one must carry a HEAD line: a worktree whose HEAD git didn't list is
// one the rule can't judge, so the listing fails rather than drop it.
func parseWorktreeEntries(out []byte) ([]worktreeEntry, error) {
	if len(out) == 0 {
		return nil, errors.New("worktree listing is empty")
	}
	if !bytes.HasSuffix(out, []byte("\x00\x00")) {
		return nil, errors.New("worktree listing does not end a record")
	}
	var entries []worktreeEntry
	for i, block := range strings.Split(string(out[:len(out)-2]), "\x00\x00") {
		fields := strings.Split(block, "\x00")
		path, ok := strings.CutPrefix(fields[0], "worktree ")
		if !ok || path == "" {
			return nil, fmt.Errorf("worktree listing has a record that does not parse: %q", block)
		}
		en := worktreeEntry{Path: path, Main: i == 0}
		sawHead := false
		for _, f := range fields[1:] {
			label, value, _ := strings.Cut(f, " ")
			switch label {
			case "HEAD":
				if !isObjectID(value) {
					return nil, fmt.Errorf("worktree listing has a HEAD that does not parse: %q", f)
				}
				en.OID = value
				sawHead = true
			case "bare":
				en.Bare = true
			case "prunable":
				en.Prunable = true
			case "detached":
				en.Detached = true
			case "branch", "locked":
			default:
				return nil, fmt.Errorf("worktree listing has a field that does not parse: %q", f)
			}
		}
		if !sawHead && !en.Bare {
			return nil, fmt.Errorf("worktree listing has a record with no HEAD: %q", block)
		}
		entries = append(entries, en)
	}
	return entries, nil
}

// listStashes runs stash list and returns each entry's name.
func listStashes(ctx context.Context, e *Env, r repoDirs, o callOpts) ([]string, error) {
	cmd, err := e.gitCommand(ctx, r, o, "stash", "list", "-z", "--format=%gd")
	if err != nil {
		return nil, err
	}
	out, err := run(cmd)
	if err != nil {
		return nil, fmt.Errorf("listing stashes: %v", err)
	}
	return parseStashes(out)
}

// listsWorktree reports whether git's worktree listing has an entry naming
// the work tree at workTree, as text or with links resolved: git records the
// resolved path, and the walk spells it under the instance as given.
func listsWorktree(entries []worktreeEntry, workTree string) bool {
	for _, en := range entries {
		if !en.Bare && sameDir(en.Path, workTree) {
			return true
		}
	}
	return false
}

// listOwnStashes runs stash list with each entry's message and returns the
// names of the entries the narrowing attributes to its worktree. The stash
// is shared by every worktree of the repository, so an entry made in a
// sibling or the main clone isn't this worktree's.
func listOwnStashes(ctx context.Context, e *Env, r repoDirs, o callOpts, nw *worktreeNarrowing) ([]string, error) {
	cmd, err := e.gitCommand(ctx, r, o, "stash", "list", "-z", "--format=%gd%x00%gs")
	if err != nil {
		return nil, err
	}
	out, err := run(cmd)
	if err != nil {
		return nil, fmt.Errorf("listing stashes: %v", err)
	}
	entries, err := parseStashMessages(out)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, en := range entries {
		if nw.ownsStash(en[1]) {
			names = append(names, en[0])
		}
	}
	return names, nil
}

// parseStashMessages reads stash list -z --format=%gd%x00%gs output: each
// entry is its stash@{<n>} name and its message, each NUL-terminated.
func parseStashMessages(out []byte) ([][2]string, error) {
	fields := strings.Split(string(out), "\x00")
	if len(fields) > 0 && fields[len(fields)-1] == "" {
		fields = fields[:len(fields)-1]
	}
	var entries [][2]string
	for i := 0; i < len(fields); i++ {
		name := strings.TrimPrefix(fields[i], "\n")
		if name == "" && i == len(fields)-1 {
			break
		}
		if !strings.HasPrefix(name, "stash@{") || !strings.HasSuffix(name, "}") || strings.ContainsAny(name, " \n\t") || i+1 >= len(fields) {
			return nil, fmt.Errorf("stash listing has a record that does not parse: %q", name)
		}
		entries = append(entries, [2]string{name, fields[i+1]})
		i++
	}
	return entries, nil
}

// listStashReflog lists the stashes of a repository with no work tree from
// its refs/stash reflog, through git log -g, which runs without one. A
// refs/stash whose reflog lists nothing is named by the ref itself, and a
// stash reflog with no refs/stash is an error: either way the repository
// keeps.
func listStashReflog(ctx context.Context, e *Env, r repoDirs, o callOpts) ([]string, error) {
	cmd, err := e.gitCommand(ctx, r, o, "for-each-ref", "--format=%(refname)", "refs/stash")
	if err != nil {
		return nil, err
	}
	out, err := run(cmd)
	if err != nil {
		return nil, fmt.Errorf("listing stashes: %v", err)
	}
	if strings.TrimSpace(string(out)) != "refs/stash" {
		if _, err := os.Lstat(filepath.Join(r.GitDir, "logs", "refs", "stash")); err == nil {
			return nil, errors.New("listing stashes: a stash reflog with no refs/stash")
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("listing stashes: %v", err)
		}
		return nil, nil
	}
	// No "--" after the ref: gitCommand appends --no-show-signature to every
	// log call, which must stay an option.
	cmd, err = e.gitCommand(ctx, r, o, "log", "-g", "-z", "--format=%gd", "refs/stash")
	if err != nil {
		return nil, err
	}
	out, err = run(cmd)
	if err != nil {
		return nil, fmt.Errorf("listing stashes: %v", err)
	}
	names, err := parseStashes([]byte(strings.ReplaceAll(string(out), "refs/stash@{", "stash@{")))
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		names = []string{"refs/stash"}
	}
	return names, nil
}

// parseStashes reads stash list -z --format=%gd output, one stash@{<n>}
// per NUL-terminated record.
func parseStashes(out []byte) ([]string, error) {
	var names []string
	for _, rec := range strings.Split(string(out), "\x00") {
		rec = strings.TrimPrefix(rec, "\n")
		if rec == "" {
			continue
		}
		if !strings.HasPrefix(rec, "stash@{") || !strings.HasSuffix(rec, "}") || strings.ContainsAny(rec, " \n\t") {
			return nil, fmt.Errorf("stash listing has a record that does not parse: %q", rec)
		}
		names = append(names, rec)
	}
	return names, nil
}

// RepoStatus is the status read of a repository with a work tree: every
// modified, untracked and git-ignored entry, in its NUL-terminated form. The
// re-read and the check after the flip repeat it and compare. Like every status,
// it runs the configuration read again first (see repoStatus).
func (e *Env) RepoStatus(ctx context.Context, gitDir, workTree string, excludesUnset bool) ([]statusEntry, string, error) {
	return repoStatus(ctx, e, repoDirs{GitDir: gitDir, WorkTree: workTree}, callOpts{excludesUnset: excludesUnset})
}

// repoStatus runs git status in its NUL-terminated form, git-ignored paths
// included, a directory an ignore pattern matches reported once. Anything git
// writes to standard error on a zero exit comes back as warn.
//
// It is the only place a status on the removal path is started, and it runs
// the configuration read again right before it, under the same bound as the
// first: status is the call that can start a filter, and a process still
// alive in the instance can write a key in the seconds since the first read.
// A key that keeps returns a *configRefused, and the status isn't started.
// The re-check and the status are separate processes, so the configuration
// is read once more right after the status too, and a key that keeps there
// returns a *configRefused in place of what the status printed, saying a
// program may have run.
func repoStatus(ctx context.Context, e *Env, r repoDirs, o callOpts) ([]statusEntry, string, error) {
	if e == nil {
		return nil, "", errors.New("git can't be run for this pass")
	}
	rc, err := e.recheckConfig(ctx, r)
	if err != nil {
		return nil, "", err
	}
	// The re-check's read is the fresher one: an excludes file it no longer
	// sees adds the override, and one it sees never drops an override the
	// caller asked for.
	o.excludesUnset = o.excludesUnset || rc.excludesUnset
	cmd, err := e.gitCommand(ctx, r, o, "status", "--porcelain=v2", "-z", "--ignored=matching")
	if err != nil {
		return nil, "", err
	}
	out, warn, err := runWarn(cmd)
	if err != nil {
		return nil, "", fmt.Errorf("reading status: %v", err)
	}
	if err := e.recheckAfter(ctx, r, "status"); err != nil {
		return nil, "", err
	}
	entries, err := parseStatus(out)
	return entries, warn, err
}

// indexEntry is one git ls-files -v entry: its tag letter and path.
type indexEntry struct {
	Tag  byte
	Path string
	// Submodule is whether the entry has the mode of a submodule.
	Submodule bool
}

// IndexFlags is the index read of a repository with a work tree: every
// tracked path with its ls-files -v tag and whether it is a submodule. The
// re-read and the check after the flip repeat it and compare paths and tags.
func (e *Env) IndexFlags(ctx context.Context, gitDir, workTree string) ([]indexEntry, error) {
	return listIndex(ctx, e, repoDirs{GitDir: gitDir, WorkTree: workTree}, callOpts{})
}

// listIndex runs ls-files -v -s -z.
func listIndex(ctx context.Context, e *Env, r repoDirs, o callOpts) ([]indexEntry, error) {
	cmd, err := e.gitCommand(ctx, r, o, "ls-files", "-v", "-s", "-z")
	if err != nil {
		return nil, err
	}
	out, err := run(cmd)
	if err != nil {
		return nil, fmt.Errorf("reading the index: %v", err)
	}
	return parseLsFiles(out)
}

// lsFilesTags are the tag letters git ls-files -v prints, in upper case;
// a lowercase one marks an assume-unchanged entry.
const lsFilesTags = "HSMRCKU?"

// parseLsFiles reads git ls-files -v -s -z output:
// "<tag> <mode> <object> <stage>\t<path>" per NUL-terminated record. A record
// that doesn't parse is an error, which keeps.
func parseLsFiles(out []byte) ([]indexEntry, error) {
	if len(out) == 0 {
		return nil, nil
	}
	if out[len(out)-1] != 0 {
		return nil, errors.New("index listing is not NUL-terminated")
	}
	var entries []indexEntry
	for _, rec := range strings.Split(string(out[:len(out)-1]), "\x00") {
		entry, p, ok := strings.Cut(rec, "\t")
		if f := strings.Split(entry, " "); !ok || p == "" || len(f) != 4 || len(f[0]) != 1 {
			return nil, fmt.Errorf("index listing has a record that does not parse: %q", rec)
		}
		tag := rec[0]
		upper := tag
		if tag >= 'a' && tag <= 'z' {
			upper = tag - 'a' + 'A'
		}
		if !strings.ContainsRune(lsFilesTags, rune(upper)) {
			return nil, fmt.Errorf("index listing has an unknown tag: %q", rec)
		}
		entries = append(entries, indexEntry{Tag: tag, Path: p, Submodule: strings.HasPrefix(entry[1:], " 160000 ")})
	}
	return entries, nil
}

// refLabel names a ref the way a person reads it: a local branch by its
// branch name, anything else by its full name.
func refLabel(name string) string {
	if b, ok := strings.CutPrefix(name, "refs/heads/"); ok {
		return "branch " + b
	}
	return name
}

// nameSome joins the first few names and counts the rest.
func nameSome(names []string) string {
	if len(names) <= maxNamed {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:maxNamed], ", "), len(names)-maxNamed)
}
