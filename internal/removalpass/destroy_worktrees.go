package removalpass

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// DestroyWorktrees is what niwa destroy knows about the linked worktrees
// inside one instance: every one niwa's walk found there, and for an
// unforced destroy, what each one's status listed and which ones the walk
// won't remove, which go with the instance directory once the instance name
// is confirmed.
type DestroyWorktrees struct {
	instance string
	force    bool
	// verb is the command a refusal names; destroy's when unset.
	Verb   InstanceVerb
	env    *removal.Env
	Found  []removal.Worktree
	Listed map[string][]string
	leave  map[string]bool
	// removedAny is set once a worktree has been removed: from then on a
	// stopped removal can't be backed out.
	RemovedAny bool
	// Before, if set, runs right before each worktree goes in an unforced
	// removal, with the ones already gone; an error stops it there.
	Before func(gone []removal.Worktree) error
}

// FindWorktreesFunc is removal.FindWorktrees, a walk of the whole instance,
// swappable so a test can count the walks.
var FindWorktreesFunc = removal.FindWorktrees

// NewDestroyWorktrees finds the worktrees inside the instance. The removal
// environment is made only for an unforced destroy of an instance that has
// any, since only that destroy runs git in them.
func NewDestroyWorktrees(ctx context.Context, workspaceRoot, instance string, force bool) *DestroyWorktrees {
	d := &DestroyWorktrees{
		instance: instance,
		force:    force,
		Found:    FindWorktreesFunc(ctx, instance),
		Listed:   map[string][]string{},
		leave:    map[string]bool{},
	}
	if !force && len(d.Found) > 0 {
		d.env = NewRemovalEnv(workspaceRoot, enginebase.HomeDir(), os.Getenv("PATH"))
	}
	return d
}

// close releases the removal environment.
func (d *DestroyWorktrees) Close() {
	if d.env != nil {
		d.env.Close()
	}
}

// reviewNotWork is the repositories of the instance at instanceDir that
// niwa's removal checks don't count as the person's work: in a review
// instance, the pull-request clone at watch.DefaultCloneRelDir, which niwa
// fetched from someone else's pull request with no remote, so every commit
// in it reads as unpushed. Any other instance has none, so a repository
// named pr-clone there is scanned like the rest. Only niwa destroy's scan
// reads it, so its forge checks never read the pull request's commits as
// unlanded; the removal rule judges the clone against the review-head
// record instead (LoadReviewHeads), and never skips it.
func reviewNotWork(instanceDir string) []string {
	if workspace.IsReviewInstance(instanceDir) {
		return []string{watch.DefaultCloneRelDir}
	}
	return nil
}

// DestroyScanWalk is the walk an unforced destroy's scan runs before its
// first git call: the removal walk over the instance and the configuration
// check on every repository it finds, from env, handed to the scan in its
// own terms.
//
// The walk leaves out the repositories reviewNotWork names. A clone the
// configuration check flagged stays in, so its refusal still stops the
// destroy.
func DestroyScanWalk(env *removal.Env) workspace.RepositoryWalkFunc {
	return func(ctx context.Context, instanceDir string) []workspace.WalkedRepository {
		repos := env.ScanRepositories(ctx, instanceDir)
		notWork := reviewNotWork(instanceDir)
		out := make([]workspace.WalkedRepository, 0, len(repos))
		for _, r := range repos {
			if r.Reason == "" && slices.Contains(notWork, r.Rel) {
				continue
			}
			out = append(out, workspace.WalkedRepository{Name: r.Rel, WorkTree: r.WorkTree, Reason: r.Reason})
		}
		return out
	}
}

// scan is the worktrees' part of an unforced destroy's scan. For each
// worktree it reads the repository's configuration, which refuses the
// destroy on any reason, then reads the worktree the way its removal will
// and runs its git status. A change the status reports, a status that
// can't be read, or a worktree the walk won't remove (locked, holding a
// repository, a .git file that doesn't name its admin directory) comes back
// as a finding with the path named, to join the scan's; a worktree the walk
// won't remove, or whose status can't be read, then goes with the instance
// directory. Something that changed under the walk refuses the destroy.
//
// A worktree can hold another found worktree inside its tree, as a niwa
// worktree holds the one Claude Code makes for its session under
// .claude/worktrees. The worktrees are read deepest first, so each nested
// one is judged before the one holding it. A nested worktree niwa will
// remove itself is left out of its holder's read (CheckWorktreeHolding) and
// of its holder's status (git lists it there as one untracked directory),
// since it is read on its own and removed before its holder; one left to go
// with the instance directory is not, so its holder is left too. Findings
// come back in the walk's order.
func (d *DestroyWorktrees) Scan(ctx context.Context) ([]workspace.RepoScan, error) {
	byIndex := make([]*workspace.RepoScan, len(d.Found))
	for i := len(d.Found) - 1; i >= 0; i-- {
		w := d.Found[i]
		if key, reason := d.env.RecheckConfig(ctx, w.AdminDir, w.WorkTree); reason != "" {
			return nil, WithAnswer(fmt.Errorf("nothing was %s: worktree %s: %s", d.wording().Past, w.Rel, reason), ConfigAnswer(key))
		}
		nested := d.nestedRemoved(w)
		var paths []string
		for _, n := range nested {
			paths = append(paths, n.WorkTree)
		}
		if err := removal.CheckWorktreeHolding(d.instance, w.WorkTree, w.AdminDir, paths); err != nil {
			if removal.WalkChanged(err) {
				// The walk's open or read failed: nothing was found.
				return nil, WithAnswer(fmt.Errorf("nothing was %s: worktree %s: %s", d.wording().Past, w.Rel, err), clidoc.AnswerCouldNotCheck)
			}
			d.leave[w.Rel] = true
			byIndex[i] = &workspace.RepoScan{Name: w.Rel, Kind: workspace.LossScanError, Skipped: "a worktree niwa won't remove on its own (" + err.Error() + "); it goes with the instance directory"}
			continue
		}
		entries, err := d.status(ctx, w)
		if err != nil {
			d.leave[w.Rel] = true
			byIndex[i] = &workspace.RepoScan{Name: w.Rel, Kind: workspace.LossScanError, Skipped: WorktreeStatusUnread + " (" + err.Error() + "); it goes with the instance directory"}
			continue
		}
		// listed holds an entry only for a worktree whose status was read;
		// cleanup's losses tell a dirty worktree from an unreadable one by it.
		d.Listed[w.Rel] = entries
		if len(entries) > 0 {
			byIndex[i] = &workspace.RepoScan{Name: w.Rel, Kind: workspace.LossWorkingTreeDirty, Skipped: "the worktree has changes: " + strings.Join(entries, ", ")}
		}
	}
	var findings []workspace.RepoScan
	for _, f := range byIndex {
		if f != nil {
			findings = append(findings, *f)
		}
	}
	return findings, nil
}

// nestedRemoved is every found worktree inside w's tree that niwa removes
// itself, before w: none of them left to go with the instance directory.
func (d *DestroyWorktrees) nestedRemoved(w removal.Worktree) []removal.Worktree {
	var out []removal.Worktree
	for _, n := range d.Found {
		if n.Rel == w.Rel || d.leave[n.Rel] || !strings.HasPrefix(n.Rel, w.Rel+"/") {
			continue
		}
		out = append(out, n)
	}
	return out
}

// status is w's git status entries, less the one untracked-directory entry
// git writes for each nested worktree niwa removes itself before w
// (nestedRemoved): that worktree's own status is read on its own.
func (d *DestroyWorktrees) status(ctx context.Context, w removal.Worktree) ([]string, error) {
	entries, err := d.env.WorktreeStatus(ctx, w)
	if err != nil {
		return nil, err
	}
	nested := d.nestedRemoved(w)
	if len(nested) == 0 {
		return entries, nil
	}
	drop := map[string]bool{}
	for _, n := range nested {
		drop["untracked "+strings.TrimPrefix(n.Rel, w.Rel+"/")+"/"] = true
	}
	kept := entries[:0]
	for _, e := range entries {
		if !drop[e] {
			kept = append(kept, e)
		}
	}
	return kept, nil
}

// remove removes each worktree through the no-follow walk, before the
// sessions and the instance directory. Unforced, every worktree's
// repository configuration is read again and a fresh status taken, all of
// them before the first removal: a reason, a status that can't be read, or
// a change the scan's listing didn't show stops the destroy before any
// worktree goes, with the path named. Then each is removed; a stop the walk
// makes stops the destroy there. A worktree left to go with the instance
// directory is skipped. Under --force nothing is read, and a worktree the
// walk won't remove is left to go with the instance directory, with a line
// on out naming it and the walk's reason. No git call removes or prunes a
// worktree here, and none runs between the removals.
func (d *DestroyWorktrees) remove(ctx context.Context, out io.Writer) error {
	if err := d.Recheck(ctx); err != nil {
		return err
	}
	return d.RemoveChecked(out)
}

// recheck is remove's reading half: unforced, every worktree the walk will
// remove has its repository configuration read again and a fresh status
// taken, and a reason, a status that can't be read, or a change the scan's
// listing didn't show stops the destroy with the path named. It removes
// nothing, so a caller destroying several instances runs it on every one
// before the first removal anywhere. Under --force it reads nothing.
func (d *DestroyWorktrees) Recheck(ctx context.Context) error {
	if d.force {
		return nil
	}
	for _, w := range d.ToRemove() {
		if key, reason := d.env.RecheckConfig(ctx, w.AdminDir, w.WorkTree); reason != "" {
			return WithAnswer(d.stop(w, reason), ConfigAnswer(key))
		}
		entries, err := d.status(ctx, w)
		if err != nil {
			// A status that can't be read: a check that couldn't run.
			return WithAnswer(d.stop(w, err.Error()), clidoc.AnswerCouldNotCheck)
		}
		if fresh := unlisted(d.Listed[w.Rel], entries); len(fresh) > 0 {
			// A change the scan didn't list is something found.
			return WithAnswer(d.stop(w, changedReason(prefixed(w.Rel, fresh))), clidoc.AnswerHeld)
		}
	}
	return nil
}

// removeChecked is remove's removing half, run only after recheck passed:
// each worktree goes through the no-follow walk, with no git call in
// between but those of Before, and a stop the walk makes stops the destroy
// there. Under --force
// a worktree the walk won't remove is left to go with the instance
// directory, with a line on out naming it.
func (d *DestroyWorktrees) RemoveChecked(out io.Writer) error {
	if d.force {
		for _, w := range deepestFirst(d.Found) {
			if err := WorktreeRemover.RemoveWorktree(d.instance, w.WorkTree, w.AdminDir); err != nil {
				fmt.Fprintf(out, "worktree %s goes with the instance directory: %s\n", w.Rel, err)
			}
		}
		return nil
	}
	ws := deepestFirst(d.ToRemove())
	for i, w := range ws {
		if d.Before != nil {
			if err := d.Before(ws[:i]); err != nil {
				return err
			}
		}
		if err := WorktreeRemover.RemoveWorktree(d.instance, w.WorkTree, w.AdminDir); err != nil {
			// A walk that deleted something before it stopped leaves its
			// begun mark: the instance has started to lose files, so the
			// marker stays removing and the next run finishes the worktree.
			if removal.WorktreeBegun(w.AdminDir) {
				d.RemovedAny = true
			}
			return WithAnswer(d.stop(w, err.Error()), RemoveStepAnswer(err))
		}
		d.RemovedAny = true
	}
	return nil
}

// toRemove is every worktree found that isn't left to go with the instance
// directory.
func (d *DestroyWorktrees) ToRemove() []removal.Worktree {
	var out []removal.Worktree
	for _, w := range d.Found {
		if !d.leave[w.Rel] {
			out = append(out, w)
		}
	}
	return out
}

// deepestFirst is ws, in the walk's path order, reversed: a worktree nested
// inside another one's tree comes before it, so it is removed first and the
// one holding it then holds no repository.
func deepestFirst(ws []removal.Worktree) []removal.Worktree {
	out := slices.Clone(ws)
	slices.Reverse(out)
	return out
}

// ConfigAnswer is the answer of a configuration re-read that kept a
// worktree: held when it named the key that keeps the repository (a program
// key was found), could-not-check when the read itself failed.
func ConfigAnswer(key string) string {
	if key != "" {
		return clidoc.AnswerHeld
	}
	return clidoc.AnswerCouldNotCheck
}

// RemoveStepAnswer is the answer of a worktree removal step that stopped: a
// stop the walk makes on what it found (a repository, a lock, another
// filesystem) is held, and a step that failed (an open, a read or a removal)
// could-not-check.
func RemoveStepAnswer(err error) string {
	var stop *removal.WalkStop
	if errors.As(err, &stop) && !stop.Changed {
		return clidoc.AnswerHeld
	}
	return clidoc.AnswerCouldNotCheck
}

// wording is the command a refusal names: verb, or destroy when it is unset.
func (d *DestroyWorktrees) wording() InstanceVerb {
	if d.Verb == (InstanceVerb{}) {
		return VerbDestroy
	}
	return d.Verb
}

// stop is the error that stops the command before worktree w goes.
func (d *DestroyWorktrees) stop(w removal.Worktree, why string) error {
	return fmt.Errorf("%s stopped before worktree %s was removed: %s; the instance and its sessions were kept", d.wording().Cmd, w.Rel, why)
}

// unlisted is every entry of now that listed doesn't hold.
func unlisted(listed, now []string) []string {
	seen := map[string]bool{}
	for _, e := range listed {
		seen[e] = true
	}
	var out []string
	for _, e := range now {
		if !seen[e] {
			out = append(out, e)
		}
	}
	return out
}

// prefixed names each status entry by its path under the worktree.
func prefixed(rel string, entries []string) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		_, p, _ := strings.Cut(e, " ")
		out = append(out, rel+"/"+p)
	}
	return out
}

// WorktreeStatusUnread opens the finding of a worktree whose status couldn't
// be read: a check that couldn't run, where every other finding is held.
const WorktreeStatusUnread = "the worktree's status can't be read"
