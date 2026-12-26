package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/watch/scheduler"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A whole-workspace destroy (niwa destroy --workspace, and niwa destroy at a
// root that lists no instance) judges everything under the root before it
// removes the root: every listed instance as an unforced destroy of that
// instance judges it, with its releases read, and every directory the root
// holds that niwa doesn't list (workspace.UnlistedDirs) through the same rule.
// A directory has no instance lock to take, so it is first renamed to a
// holding name in the same directory (workspace.HoldUnlisted): a writer that
// had it open keeps writing into the same directory and nothing new reaches
// it by its own name. Any keep, or a directory that can't be read, renames
// every held directory back and refuses, naming each kept instance or
// directory; nothing is removed.

// heldDir is an unlisted directory judged under a holding name.
type heldDir struct {
	// name is the directory's own name, the one a person knows it by.
	name string
	// path is where it is now: a holding name.
	path string
	// restorable is false for a holding directory whose name can't be read
	// back into an original name; it is judged in place and left where it is.
	restorable bool
}

// instanceRecordPlan is a listed instance or an unlisted directory whose
// removal lets a release or a leftover commit go: the removal record of those
// items is written before the first removal. dir has the name it is known by,
// never a holding name.
type instanceRecordPlan struct {
	dir     string
	created time.Time
	rels    []release.Release
	letGo   []release.LetGo
}

// rootJudgment is what a whole-workspace destroy found: every refusal of a
// kept instance or directory, the directories it holds under holding names,
// and what a destroy that goes ahead lets go.
type rootJudgment struct {
	root  string
	holds []*heldDir
	kept  []*handRefusal

	// letGo holds the "lets go" line of each released item, and of each branch
	// a merged pull request holds, that the removal lets go.
	letGo []string
	// records holds the removal records to write, one per instance.
	records []instanceRecordPlan
	// clean holds what was judged safe to remove, for lookAgain.
	clean []judgedDir
	// onReapRan is set once the instances are gone, nothing else was in the
	// root, and an on-reap command ran.
	onReapRan bool
	// left are the files found at removed instances' paths after that, by the
	// instance's name.
	left map[string][]string
}

// judgedDir is an instance or directory with nothing to keep.
type judgedDir struct {
	name string
	// path is where it is now: a holding name for an unlisted directory.
	path     string
	unlisted bool
	// judge makes the rule's judgment again, and letGo is the leftover
	// commits the first one let go.
	judge func(context.Context, *removal.Env) removal.Verdict
	letGo []release.LetGo
	// scan is the first judgment's, for the branches it let go because a
	// merged pull request holds their commits.
	scan workspace.InstanceScan
	// worktrees are the linked ones, removed before the instance; nil for an
	// unlisted directory.
	worktrees *removalpass.DestroyWorktrees

	// outside is what lay outside every repository right before the second
	// judgment, second that judgment, and snapshot what unchanged read of its
	// repositories after it. stillUnchanged compares with all three.
	outside  map[string]string
	second   removal.Verdict
	snapshot removal.Snapshot
}

// newRootJudgment starts the judgment of the root at root.
func newRootJudgment(root string) *rootJudgment { return &rootJudgment{root: root} }

// destroyScanOptions returns the options every scan of a whole-workspace destroy
// starts from: an unforced destroy's, as runDestroyInstance builds them.
func destroyScanOptions(ctx context.Context, scanEnv *removal.Env, walk workspace.RepositoryWalkFunc) []workspace.ScanOption {
	return append([]workspace.ScanOption{
		workspace.WithForge(removalpass.NewDestroyForge(func() string { return scanEnv.GitHubToken(ctx) })),
		workspace.WithRepositoryWalk(walk),
		workspace.WithGitCommand(scanEnv.ScanCommand),
		workspace.WithRecheck(scanEnv.ScanRecheck),
		workspace.WithCaseTwins(removal.DropCaseTwins),
		workspace.WithRemoteFetch(scanEnv.ScanFetch),
	}, removalpass.ExtraScanOptions...)
}

// judgeInstance judges one listed instance as an unforced destroy of it does:
// the scan's findings and the rule's keeps are one refusal, and a released item
// is let go by the scan or by the rule's repository check. scan already holds
// the instance's releases (workspace.WithReleasesFor); findings and listed are
// the worktrees' part of the scan. jobs is the job directories of the
// instance's sessions that will be passed to claude rm.
func (j *rootJudgment) judgeInstance(ctx context.Context, env *removal.Env, inst string, scan workspace.InstanceScan,
	w *removalpass.DestroyWorktrees, findings []workspace.RepoScan, created time.Time, releases release.Set, jobs []removalpass.DoomedJobDir) {
	judge := func(ctx context.Context, env *removal.Env) removal.Verdict {
		return handVerdict(ctx, env, j.root, inst, created, releases, removalpass.JudgedWorktreePaths(w.Found), jobs)
	}
	verdict := judge(ctx, env)
	released, rels := handReleased(scan, verdict)
	refusal := newHandRefusal(filepath.Base(inst), scan, verdict).withWorktrees(findings, w.Listed)
	if !refusal.empty() {
		j.keep(ctx, env, refusal)
		return
	}
	j.clean = append(j.clean, judgedDir{name: filepath.Base(inst), path: inst, worktrees: w, judge: judge, letGo: verdict.LetGo, scan: scan})
	j.letGo = append(j.letGo, mergedLines(scan)...)
	for _, r := range released {
		j.letGo = append(j.letGo, cleanupReleasedLine("lets go", r))
	}
	if len(rels) > 0 || len(verdict.LetGo) > 0 {
		j.records = append(j.records, instanceRecordPlan{dir: inst, created: created, rels: rels, letGo: verdict.LetGo})
	}
}

// keep adds a refusal, marking the untracked files the person's own git
// status doesn't show first. It reads only, and changes nothing the scan
// counts.
func (j *rootJudgment) keep(ctx context.Context, env *removal.Env, r *handRefusal) {
	r.deletedBy = workspaceDeletedBy
	marked := []workspace.InstanceScan{r.scan}
	markDestroyHidden(ctx, env, marked)
	r.scan = marked[0]
	j.kept = append(j.kept, r)
}

// holdUnlisted renames each unlisted directory to a holding name and judges it
// there. A holding directory a crashed destroy left is judged where it is,
// under the name it was made from. A rename that fails stops the destroy, with
// the directories already held to be restored by the caller.
func (j *rootJudgment) holdUnlisted(ctx context.Context, env *removal.Env, dirs []string) error {
	for _, d := range dirs {
		base := filepath.Base(d)
		if strings.HasPrefix(base, workspace.HoldingPrefix) {
			name, ok := workspace.ParseHoldingName(base)
			if !ok {
				name = base
			}
			j.holds = append(j.holds, &heldDir{name: name, path: d, restorable: ok})
			continue
		}
		held, err := workspace.HoldUnlisted(j.root, base)
		if err != nil {
			return removalpass.WithAnswer(fmt.Errorf("nothing was destroyed: directory %s was kept: %v", removal.ScrubEvidence(base, 80), err), clidoc.AnswerCouldNotCheck)
		}
		j.holds = append(j.holds, &heldDir{name: base, path: held, restorable: true})
	}
	for _, h := range j.holds {
		j.judgeHeld(ctx, env, h)
	}
	return nil
}

// judgeHeld judges the directory under its holding name through the scan and
// the hand verdict. A directory that can't be read is a refusal naming it.
func (j *rootJudgment) judgeHeld(ctx context.Context, env *removal.Env, h *heldDir) {
	if err := readableDir(h.path); err != nil {
		scan := workspace.InstanceScan{InstanceName: h.name, InstanceDir: h.path, Repos: []workspace.RepoScan{{
			Name:    h.name,
			Skipped: fmt.Sprintf("the directory can't be read: %s", removal.ScrubEvidence(removalpass.ErrText(err), 200)),
		}}}
		j.keep(ctx, env, newHandRefusal(h.name, scan, removal.Verdict{}).asUnlisted())
		return
	}
	found := removal.FindWorktrees(ctx, h.path)
	walk := removalpass.CleanupScanWalk(removalpass.DestroyScanWalk(env), found)
	scan, err := workspace.ScanDirectory(h.path, h.name, destroyScanOptions(ctx, env, walk)...)
	if err != nil {
		scan.Repos = append(scan.Repos, workspace.RepoScan{Name: h.name, Skipped: fmt.Sprintf("the scan couldn't finish: %s", removal.ScrubEvidence(err.Error(), 200))})
	}
	judge := func(ctx context.Context, env *removal.Env) removal.Verdict {
		return handVerdictUnlisted(ctx, env, j.root, h.name, h.path, removalpass.JudgedWorktreePaths(found))
	}
	verdict := judge(ctx, env)
	refusal := newHandRefusal(h.name, scan, verdict).asUnlisted()
	if !refusal.empty() {
		j.keep(ctx, env, refusal)
		return
	}
	j.clean = append(j.clean, judgedDir{name: h.name, path: h.path, unlisted: true, judge: judge, letGo: verdict.LetGo, scan: scan})
	j.letGo = append(j.letGo, mergedLines(scan)...)
	if len(verdict.LetGo) > 0 {
		j.records = append(j.records, instanceRecordPlan{dir: filepath.Join(j.root, h.name), letGo: verdict.LetGo})
	}
}

// readableDir reports whether the directory at dir can be opened and read.
func readableDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Readdirnames(1); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

// handVerdictUnlisted is handVerdict for a directory with no instance record:
// no creation time, no releases and no review heads, and the names the
// workspace's configuration has provisioning write counted as provisioning
// output (removal.Policy.ProvisionedNames), since there is no managed-files
// record to say what niwa wrote. It has no job directory to judge: destroy
// removes only the sessions mapped to a listed instance.
func handVerdictUnlisted(ctx context.Context, env *removal.Env, workspaceRoot, name, dir string, judged []string) removal.Verdict {
	cfg, cfgErr := sessionlist.LoadWorkspaceConfig(workspaceRoot)
	policy := removalpass.RemovalPolicy(cfg, env)
	policy.ConfigError = cfgErr
	policy.Now = time.Now()
	policy.JudgedWorktrees = judged
	policy.ProvisionedNames = provisionedNamesFromConfig(cfg)

	ctx, cancel := removal.WithLimit(ctx, removalpass.PassDeadline, removal.LimitInstance)
	defer cancel()
	return removal.EvaluateHand(ctx, removal.Unit{Name: name, InstancePath: dir}, policy)
}

// provisionedNamesFromConfig is every path at an instance's top level (and
// each group's) that provisioning writes under the workspace configuration:
// the context files, the .claude directory, a group's context file and the
// files the configuration's [instance.files] put at the root. A name ending in
// "/" is a directory whose contents aren't read. Only a regular file or a real
// directory with such a name counts as provisioning output, and only where the
// directory has no managed-files record.
//
// This is the known limitation of reading a directory with no record: a file an
// older configuration wrote, or a file in a directory this list skips, isn't
// recognized here; the first keeps the root, the second isn't read.
func provisionedNamesFromConfig(cfg *config.WorkspaceConfig) []string {
	names := []string{
		"CLAUDE.md", "AGENTS.md",
		"workspace-context.md", "CLAUDE.overlay.md", "CLAUDE.global.md",
		".claude/",
	}
	if cfg == nil {
		return names
	}
	groups := make([]string, 0, len(cfg.Groups))
	for g := range cfg.Groups {
		groups = append(groups, g)
	}
	sort.Strings(groups)
	for _, g := range groups {
		if g == "" || strings.ContainsAny(g, `/\`) || g == "." || g == ".." {
			continue
		}
		names = append(names, g+"/CLAUDE.md", g+"/AGENTS.md")
	}
	dests := make([]string, 0, len(cfg.Instance.Files))
	for _, dest := range cfg.Instance.Files {
		dests = append(dests, dest)
	}
	sort.Strings(dests)
	for _, dest := range dests {
		clean := path.Clean(filepath.ToSlash(dest))
		if dest == "" || strings.HasSuffix(dest, "/") || path.IsAbs(clean) || clean == "." || strings.HasPrefix(clean, "../") {
			continue
		}
		names = append(names, clean)
	}
	return names
}

// restore renames every held directory back to its own name, never replacing
// what is there. A rename that fails is reported on w with both names and
// joined into the returned error; the others are still attempted. A held
// directory that is gone is not an error: the root's removal began.
func (j *rootJudgment) restore(w io.Writer) error {
	var errs []error
	for _, h := range j.holds {
		if !h.restorable {
			continue
		}
		if _, err := os.Lstat(h.path); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if _, err := workspace.RestoreHeld(j.root, h.path); err != nil {
			fmt.Fprintf(w, "niwa: warning: %v\n", err)
			errs = append(errs, err)
			continue
		}
	}
	j.holds = nil
	return errors.Join(errs...)
}

// heldPaths is the set of paths the destroy holds, for the check that
// nothing else with a holding name is under the root.
func (j *rootJudgment) heldPaths() map[string]bool {
	m := make(map[string]bool, len(j.holds))
	for _, h := range j.holds {
		m[h.path] = true
	}
	return m
}

// appearedCheck wraps the guard a destroy runs once more before it removes
// anything: the root is listed again, and a directory that is neither a listed
// instance nor one this destroy holds refuses all of it, named, before the
// guard's own checks run. Every unlisted directory present at the judgment is
// under a holding name by now, so a directory at an ordinary name, or a
// holding name this destroy didn't make, appeared since.
func (j *rootJudgment) appearedCheck(guard func() error) func() error {
	return func() error {
		dirs, err := workspace.UnlistedDirs(j.root)
		if err != nil {
			return removalpass.WithAnswer(fmt.Errorf("enumerating directories: %w", err), clidoc.AnswerCouldNotCheck)
		}
		held := j.heldPaths()
		for _, d := range dirs {
			if !held[d] && !j.leftByOnReap(d) {
				return removalpass.WithAnswer(fmt.Errorf("directory %s appeared while destroy ran and was kept", removal.ScrubEvidence(filepath.Base(d), 80)), clidoc.AnswerHeld)
			}
		}
		return guard()
	}
}

// leftByOnReap reports whether dir is a removed instance's path that an on-reap
// command, which is handed that path, made again to write files in. Those go
// with the root, or such a command would keep every root. A repository there,
// or a path that can't be read, still keeps it. What was there before the
// commands ran isn't theirs: the check before them refused it.
func (j *rootJudgment) leftByOnReap(dir string) bool {
	name := filepath.Base(dir)
	if !j.onReapRan || !slices.ContainsFunc(j.clean, func(d judgedDir) bool { return !d.unlisted && d.name == name }) {
		return false
	}
	files, ok := plainFiles(dir)
	if !ok {
		return false
	}
	if j.left == nil {
		j.left = map[string][]string{}
	}
	j.left[name] = files
	return true
}

// maxLeftNamed is how many files reportLeftByOnReap names for one instance.
const maxLeftNamed = 10

// reportLeftByOnReap says which files at removed instances' paths go with the
// root: niwa can't tell whether a command wrote them or somebody else did.
func (j *rootJudgment) reportLeftByOnReap(w io.Writer) {
	for _, name := range slices.Sorted(maps.Keys(j.left)) {
		files := j.left[name]
		if len(files) == 0 {
			continue
		}
		what := fmt.Sprintf("%d files", len(files))
		if len(files) <= maxLeftNamed {
			for i, f := range files {
				files[i] = removal.ScrubEvidence(f, 200)
			}
			what = strings.Join(files, ", ")
		}
		fmt.Fprintf(w, "niwa: removing with the workspace what was written in %s while the on-reap commands ran: %s\n", removal.ScrubEvidence(name, 80), what)
	}
}

// lookAgain judges everything the judgment let go once more, and refuses all of
// the destroy when any of it now keeps, or leaves a commit behind that the
// removal record wouldn't list. The judgment came before the prompt, which can
// be open for long while work goes on. It takes an environment of its own, since
// the first one remembers what the remotes held.
func (j *rootJudgment) lookAgain(ctx context.Context) error {
	if len(j.clean) == 0 {
		return nil
	}
	env := removalpass.NewRemovalEnv(j.root, enginebase.HomeDir(), os.Getenv("PATH"))
	defer env.Close()
	for i, d := range j.clean {
		unproven := j.recheckMerged(ctx, env, d.scan)
		unproven.InstanceName = d.name
		j.clean[i].outside = outsideFiles(d.path)
		v := d.judge(ctx, env)
		j.clean[i].second = v
		refusal := newHandRefusal(d.name, unproven, v)
		refusal.unlisted = d.unlisted
		if !refusal.empty() {
			j.keep(ctx, env, refusal)
			continue
		}
		if len(removalpass.LetGoNotIn(v.LetGo, d.letGo)) > 0 {
			return removalpass.WithAnswer(fmt.Errorf("nothing was destroyed: a commit was left behind in %s while destroy ran; run the same command again",
				removal.ScrubEvidence(d.name, 80)), clidoc.AnswerHeld)
		}
	}
	if err := j.refusal(); err != nil {
		return err
	}
	if afterDestroyLook != nil {
		afterDestroyLook(j.root)
	}
	return nil
}

// recheckMerged is removalpass.RecheckMerged under the deadline one instance's
// second look has.
func (j *rootJudgment) recheckMerged(ctx context.Context, env *removal.Env, scan workspace.InstanceScan) workspace.InstanceScan {
	ctx, cancel := removal.WithLimit(ctx, removalpass.PassDeadline, removal.LimitInstance)
	defer cancel()
	return removalpass.RecheckMerged(ctx, env, scan)
}

// afterDestroyLook, when set, runs once lookAgain has let everything go. A
// variable so a test can change a clone there.
var afterDestroyLook func(workspaceRoot string)

// unchanged reads everything lookAgain judged once more, right before the
// first removal, and refuses all of the destroy on any difference in a
// repository's refs, HEADs, logs or files, on a file or repository that is new
// or changed outside them, or on a read that fails. lookAgain asks the remotes
// and can take minutes, and the session and worktree checks after it don't
// look at a clone. These reads are local. The schedule is gone by now, so the
// refusal doesn't say nothing was. A repository cloned into a directory git
// already ignored isn't seen here, nor is a record written under .niwa.
func (j *rootJudgment) unchanged(ctx context.Context) error {
	if len(j.clean) == 0 {
		return nil
	}
	env := removalpass.NewRemovalEnv(j.root, enginebase.HomeDir(), os.Getenv("PATH"))
	defer env.Close()
	for i, d := range j.clean {
		for n, v := range append([]removal.Verdict{d.second}, d.second.Jobs...) {
			snap := env.TakeSnapshot(ctx, v, d.path, d.path, nil)
			diffs := snap.RuleDifferences(v)
			if n == 0 {
				j.clean[i].snapshot = snap
				diffs = append(diffs, outsideWork(d.outside, outsideFiles(d.path))...)
			}
			if len(diffs) > 0 {
				why := removalpass.ChangeKeep(diffs, snap.Failed())
				return removalpass.WithAnswer(fmt.Errorf("every instance and directory was kept: %s had changed or couldn't be read right before the removal: %s; run the same command again",
					removal.ScrubEvidence(d.name, 80), strings.TrimPrefix(why.Reason, "changed during the pass: ")), why.Answer)
			}
		}
	}
	return nil
}

// instanceUnchanged compares one instance with what unchanged read, right
// before it is removed: the worktrees, the sessions and the instances before it
// went in the meantime.
func (j *rootJudgment) instanceUnchanged(ctx context.Context, instanceDir string) error {
	if beforeInstanceGoes != nil {
		beforeInstanceGoes(instanceDir)
	}
	for _, d := range j.clean {
		if !d.unlisted && d.name == filepath.Base(instanceDir) {
			return j.stillUnchanged(ctx, d, d.worktrees.ToRemove())
		}
	}
	return removalpass.WithAnswer(fmt.Errorf("instance %s was kept: destroy didn't judge it", removal.ScrubEvidence(filepath.Base(instanceDir), 80)), clidoc.AnswerCouldNotCheck)
}

// beforeInstanceGoes, when set, runs before instanceUnchanged compares an
// instance. A variable so a test can change the root while its instances go.
var beforeInstanceGoes func(instanceDir string)

// unlistedUnchanged is instanceUnchanged for the directories niwa doesn't list,
// which go with the root.
func (j *rootJudgment) unlistedUnchanged(ctx context.Context) error {
	for _, d := range j.clean {
		if d.unlisted {
			if err := j.stillUnchanged(ctx, d, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkWorktrees has each worktree's removal compare its instance first, for
// the commit on a detached HEAD that only the worktree's own log names.
func (j *rootJudgment) checkWorktrees(ctx context.Context) {
	for _, d := range j.clean {
		if d.worktrees != nil {
			d.worktrees.Before = func(gone []removal.Worktree) error { return j.stillUnchanged(ctx, d, gone) }
		}
	}
}

// stillUnchanged compares d with what unchanged read, once the worktrees in
// gone were removed. The repositories in job directories are left out: claude
// rm may have removed those by now.
func (j *rootJudgment) stillUnchanged(ctx context.Context, d judgedDir, gone []removal.Worktree) error {
	var skip []string
	for _, w := range gone {
		skip = append(skip, w.Rel)
	}
	for _, r := range d.second.Repos {
		if !r.InInstance() {
			skip = append(skip, r.Rel)
		}
	}
	env := removalpass.NewRemovalEnv(j.root, enginebase.HomeDir(), os.Getenv("PATH"))
	defer env.Close()
	snap := env.TakeSnapshot(ctx, d.second, d.path, d.path, skip)
	diffs := append(snap.WorkSince(d.snapshot, gone), outsideWork(d.outside, outsideFiles(d.path))...)
	if len(diffs) == 0 {
		return nil
	}
	why := removalpass.ChangeKeep(diffs, snap.Failed())
	// With no instance in the workspace, nothing went before.
	rest, mayBeGone := "", ""
	if slices.ContainsFunc(j.clean, func(d judgedDir) bool { return !d.unlisted }) {
		rest = ", with everything not removed before it"
		mayBeGone = "clean worktrees may be gone and sessions removed already, in every instance; "
	}
	return removalpass.WithAnswer(fmt.Errorf("%s was kept%s: it had changed or couldn't be read right before its removal: %s; %srun the same command again",
		removal.ScrubEvidence(d.name, 80), rest, strings.TrimPrefix(why.Reason, "changed during the pass: "), mayBeGone), why.Answer)
}

// writeRecords writes the removal record of each instance or directory whose
// removal lets something go, before the first removal. A record that can't be
// written keeps everything, and the ones written before it are taken back.
func (j *rootJudgment) writeRecords(w io.Writer) error {
	var written []string
	for _, rec := range j.records {
		name, err := writeInstanceRemovalRecord(j.root, rec.dir, rec.created, rec.rels, nil, rec.letGo)
		if err != nil {
			for _, name := range written {
				takeBackRemovalRecord(w, j.root, name)
			}
			return removalpass.WithAnswer(&releaseRefusal{
				Verb: "destroy", Target: filepath.Base(rec.dir), Word: removalpass.RemovalRecordUnwritten,
				Detail: fmt.Sprintf("the removal record of what it lets go couldn't be written, so the workspace was kept with nothing removed: %v", err),
			}, clidoc.AnswerCouldNotCheck)
		}
		written = append(written, name)
	}
	return nil
}

// refusal is the error a whole-workspace destroy returns for what it kept, or
// nil when nothing was kept.
func (j *rootJudgment) refusal() error {
	if len(j.kept) == 0 {
		return nil
	}
	return &rootRefusalError{kept: j.kept}
}

// rootRefusalError is the refusal of a whole-workspace destroy that kept
// something: the text of each kept instance's and directory's refusal, with
// the steps a person takes. It never names --force or --discard-unpushed,
// whatever the terminal: the whole workspace takes no waiver, and the steps of
// a kept instance are the ones a destroy of that instance names without one.
type rootRefusalError struct {
	kept []*handRefusal
	// restoreErr is set when a held directory couldn't be renamed back; the
	// refusal then names both names, and the root is left in place.
	restoreErr error
}

// RefusalAnswer is held when any kept instance or directory holds an item,
// and could-not-check when every one was kept only because a check couldn't
// run; RefusalChecks lists the checks that couldn't run.
func (e *rootRefusalError) RefusalAnswer() string {
	answers := make([]string, 0, len(e.kept))
	for _, r := range e.kept {
		answers = append(answers, r.answer())
	}
	return removalpass.CombineAnswers(answers...)
}

func (e *rootRefusalError) RefusalChecks() []clidoc.FailedCheck {
	var out []clidoc.FailedCheck
	for _, r := range e.kept {
		out = append(out, r.failedChecks()...)
	}
	return out
}

func (e *rootRefusalError) Error() string {
	parts := make([]string, 0, len(e.kept)+2)
	for _, r := range e.kept {
		parts = append(parts, r.Text(false))
	}
	parts = append(parts, "nothing was destroyed: the workspace root and everything under it were kept.")
	if e.restoreErr != nil {
		parts = append(parts, "a directory could not be renamed back, so it is still under its holding name; rename it back by hand:\n"+e.restoreErr.Error())
	}
	return strings.Join(parts, "\n\n")
}

// joinRestoreError adds a failed rename back to err: onto a refusal's text, or
// after another error's.
func joinRestoreError(err, restoreErr error) error {
	var rr *rootRefusalError
	if errors.As(err, &rr) {
		rr.restoreErr = restoreErr
		return err
	}
	return answerOr(fmt.Errorf("%w\na directory could not be renamed back, so it is still under its holding name; rename it back by hand:\n%v", err, restoreErr), clidoc.AnswerCouldNotCheck)
}

// removeScheduleFor removes the workspace's watch schedule for a destroy. put
// says on w, when the destroy then kept the root, that the schedule is gone and
// how to put it back.
func removeScheduleFor(ctx context.Context, out, w io.Writer, root string) (put func(), err error) {
	var rec *watch.ScheduleRecord
	if home, err := watchHomeDir(); err == nil {
		rec, _ = watch.LoadScheduleRecordForKey(home, scheduler.KeyFor(filelock.CanonicalPath(root)))
	}
	if err := destroyRemoveSchedule(ctx, out, w, root); err != nil {
		return nil, err
	}
	return func() {
		if rec == nil {
			return
		}
		if _, err := os.Lstat(root); os.IsNotExist(err) {
			return
		}
		again := "niwa watch schedule install"
		if every := rec.Interval(); every > 0 {
			again += " --every " + every.String()
		}
		if rec.AllowUncontained {
			again += " --allow-uncontained"
		}
		if rec.AllowEndpoints {
			again += " --allow-endpoints"
		}
		fmt.Fprintf(w, "niwa: the workspace was kept, but its watch schedule was already removed; to put it back, run in %s: %s\n", watch.ShowPath(root), again)
	}, nil
}
