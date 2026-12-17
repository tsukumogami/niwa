package cli

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// handRefusal is what a hand removal (a person's own destroy of an instance)
// refuses with: the union of what workspace.ScanInstance found and what the
// removal rule's checks keep the instance for, as removal.EvaluateHand
// judges it. It renders the same refusal as text and as the losses of a
// niwa.refusal/v1 document, so a program and a person are told the same
// things.
//
// Each check that kept the instance gets one line, "<check> check:
// <evidence>", the text niwa reap prints after "niwa: kept <name>: " for the
// same keep (keptCheckLine builds both), so a person sees the words reap
// uses. The scan's findings follow as destroy has always listed them, then
// one next step per kind of item, which is never --force; --force is named
// on a last line of its own, and only when the person is at a terminal.
type handRefusal struct {
	name    string
	scan    workspace.InstanceScan
	verdict removal.Verdict

	// worktrees and listed are destroyWorktrees' part of the scan, as it
	// returned them: a finding for each linked worktree it couldn't read or
	// found changes in, and the status entries of each one it read.
	worktrees []workspace.RepoScan
	listed    map[string][]string

	// letGo is a line for each released item the removal would have let go,
	// printed so the person sees a release isn't what keeps the instance.
	letGo []string

	// waiver is the line that names the waiver, printed only at a terminal.
	// Empty prints none.
	waiver string

	// wayOut is the line naming the way out only a person takes, printed
	// whether or not a terminal is attached and carried in the document's
	// detail, since a dispatched session reading the refusal has to hand it
	// to a person. Set, it is printed in the waiver's place.
	wayOut string

	// undone ends the first line: what the refusal left as it was. Empty
	// reads "nothing was destroyed".
	undone string

	// unlisted marks the refusal of a directory under the workspace root
	// that has no instance record (judged by a whole-workspace destroy). Its
	// header says so, and its one next step is a person's own: read or copy
	// out what the directory holds and remove it by hand.
	unlisted bool

	// deletedBy, when set, is what the notes on hidden files say deletes
	// them, in place of an instance destroy's. A whole-workspace refusal sets
	// the workspace destroy's.
	deletedBy string
}

// unlistedNextStep is the one next step of an unlisted directory's refusal. A
// directory with no instance record isn't removed by niwa on its own; what it
// holds is read by a person, who removes the directory.
const unlistedNextStep = "read or copy out what the directory holds, then remove it by hand and run niwa destroy again"

// deletedByOr is what the hidden-file notes name as deleting the files.
func (r *handRefusal) deletedByOr(def string) string {
	if r.deletedBy != "" {
		return r.deletedBy
	}
	return def
}

// asUnlisted marks the refusal as the one of an unlisted directory.
func (r *handRefusal) asUnlisted() *handRefusal {
	r.unlisted = true
	return r
}

// newHandRefusal is the refusal of the instance named name, from its scan
// and the rule's verdict. It is empty (handRefusal.empty) when both are.
func newHandRefusal(name string, scan workspace.InstanceScan, v removal.Verdict) *handRefusal {
	return &handRefusal{name: name, scan: scan, verdict: v}
}

// withWorktrees adds the worktrees' part of an unforced destroy's scan.
func (r *handRefusal) withWorktrees(findings []workspace.RepoScan, listed map[string][]string) *handRefusal {
	r.worktrees, r.listed = findings, listed
	return r
}

// withReleased adds a line for each released item that is not what keeps
// the instance, in the words of the "would let go" line.
func (r *handRefusal) withReleased(released []clidoc.Released) *handRefusal {
	for _, d := range released {
		r.letGo = append(r.letGo, cleanupReleasedLine("would let go", d))
	}
	return r
}

// withWaiver sets the line that names the waiver.
func (r *handRefusal) withWaiver(line string) *handRefusal {
	r.waiver = line
	return r
}

// withWayOut sets what the refusal left as it was, for its first line and
// its document's detail, and the line naming the way out a person takes.
func (r *handRefusal) withWayOut(undone, line string) *handRefusal {
	r.undone, r.wayOut = undone, line
	return r
}

// headline is the refusal's first sentence, without a final period.
func (r *handRefusal) headline() string {
	undone := r.undone
	if undone == "" {
		undone = "nothing was destroyed"
	}
	if r.unlisted {
		return fmt.Sprintf("directory %s has no instance record and holds work that isn't safe to lose; %s", removal.ScrubEvidence(r.name, 80), undone)
	}
	return fmt.Sprintf("instance %s holds work that isn't safe to lose; %s", removal.ScrubEvidence(r.name, 80), undone)
}

// empty reports whether nothing keeps the instance: the scan found nothing
// and no check kept it.
func (r *handRefusal) empty() bool {
	return !r.scan.HasLoss() && len(r.worktrees) == 0 && len(r.verdict.Checks) == 0
}

// scanLines is every finding of the scan, one line each, the worktrees'
// included.
func (r *handRefusal) scanLines() []string {
	lines := r.scan.LossLines()
	for _, f := range r.worktrees {
		if f.Skipped != "" {
			lines = append(lines, f.Name+": "+f.Skipped)
		}
	}
	return lines
}

// nextSteps is the next step for each kind of item the refusal names, each
// once, in the order the kinds first appear: held checks first, then the
// scan's losses. The table is keyed by the check's name and the loss's kind.
// None of them is --force.
func (r *handRefusal) nextSteps() []string {
	if r.unlisted {
		return []string{unlistedNextStep}
	}
	var out []string
	seen := map[string]bool{}
	add := func(key string) {
		step, ok := handNextSteps[key]
		if !ok || seen[step] {
			return
		}
		seen[step] = true
		out = append(out, step)
	}
	for _, c := range r.verdict.Checks {
		add("check:" + string(c.Name))
	}
	for _, repo := range append(append([]workspace.RepoScan(nil), r.scan.Repos...), r.worktrees...) {
		if repo.Skipped != "" {
			add("loss:" + string(workspace.LossScanError))
		}
		for _, l := range repo.Losses {
			add("loss:" + string(l.Kind))
		}
	}
	return out
}

// Shared wording of the next steps below.
const (
	stepPushOrRelease = "push the branch, or if a merged pull request holds its commits, run `niwa release add` for it"
	stepCopyOut       = "copy the files out of the instance, or commit and push them from their repository"
)

// handNextSteps is the next step for each kind of item, keyed by "check:"
// and the check's name or "loss:" and the scan's loss kind.
var handNextSteps = map[string]string{
	"check:" + string(removal.CheckHold):       "a hold marker: remove .niwa/dispatch-retain once the instance is no longer needed",
	"check:" + string(removal.CheckRecords):    "unreadable records: make the instance's .niwa directory readable, then run destroy again",
	"check:" + string(removal.CheckRepository): "work in a repository (a tag, a branch, an ignored file, an index flag): push it, or for a branch a merged pull request holds, run `niwa release add`; copy out a file and delete it",
	"check:" + string(removal.CheckOutside):    "files outside every repository: copy them out of the instance, then delete them",

	"loss:" + string(workspace.LossWorkingTreeDirty): "dirty or untracked files: " + stepCopyOut,
	"loss:" + string(workspace.LossUntracked):        "dirty or untracked files: " + stepCopyOut,
	"loss:" + string(workspace.LossUnpushedCommits):  "unpushed commits: " + stepPushOrRelease,
	"loss:" + string(workspace.LossLocalOnlyBranch):  "unpushed commits: " + stepPushOrRelease,
	"loss:" + string(workspace.LossUnlanded):         "unpushed commits: " + stepPushOrRelease,
	"loss:" + string(workspace.LossUnverified):       "unpushed commits: " + stepPushOrRelease,
	"loss:" + string(workspace.LossDetachedOrphan):   "unpushed commits: " + stepPushOrRelease,
	"loss:" + string(workspace.LossStash):            "stash: apply it and push the work, or save it with git stash show -p and drop it",
	"loss:" + string(workspace.LossExternalWorktree): "external worktree: remove it with git worktree remove, or move it inside the instance",
	"loss:" + string(workspace.LossScanError):        "scan error: fix what the scan couldn't read, then run destroy again",
}

// Text is the refusal as the text a person reads: a first line saying
// nothing was destroyed, a line for each check that kept the instance, the
// scan's findings indented under "destroy counted:", the notes on untracked
// files the person's own git status doesn't show, the next steps, and the
// way out when one was set, or else, when tty is true and a waiver was set,
// the waiver line.
func (r *handRefusal) Text(tty bool) string {
	var b strings.Builder
	b.WriteString(r.headline() + ".")
	for _, c := range r.verdict.Checks {
		b.WriteString("\n")
		b.WriteString(keptCheckLine(c))
	}
	if lines := r.scanLines(); len(lines) > 0 {
		b.WriteString("\ndestroy counted:")
		for _, line := range lines {
			b.WriteString("\n  ")
			b.WriteString(line)
		}
		for _, note := range destroyHiddenNotes([]workspace.InstanceScan{r.scan}, r.deletedByOr(instanceDeletedBy), false) {
			b.WriteString("\n")
			b.WriteString(note)
		}
	}
	for _, line := range r.letGo {
		b.WriteString("\n")
		b.WriteString(line)
	}
	if steps := r.nextSteps(); len(steps) > 0 {
		b.WriteString("\nnext steps:")
		for _, s := range steps {
			b.WriteString("\n  ")
			b.WriteString(s)
		}
	}
	switch {
	case r.wayOut != "":
		b.WriteString("\n")
		b.WriteString(r.wayOut)
	case tty && r.waiver != "":
		b.WriteString("\n")
		b.WriteString(r.waiver)
	}
	return b.String()
}

// JSON is the refusal's losses, for the losses member of its niwa.refusal/v1
// document: the scan's, in cleanup's shape, then one loss of kind held for
// each check that kept the instance, with its check name, its evidence and
// its paths. A value that fails clidoc.Clean is left out.
func (r *handRefusal) JSON() []clidoc.Loss {
	losses := append(cleanupLosses(r.scan), cleanupWorktreeLosses(r.scan, r.worktrees, r.listed)...)
	for _, c := range r.verdict.Checks {
		loss := clidoc.Loss{Kind: string(workspace.LossHeld)}
		if v, ok := clidoc.Clean(string(c.Name)); ok {
			loss.Check = v
		}
		if v, ok := clidoc.Clean(removal.ScrubEvidence(c.Evidence, 400)); ok {
			loss.Evidence = v
		}
		for _, p := range c.Paths {
			if v, ok := clidoc.Clean(p); ok {
				loss.Paths = append(loss.Paths, v)
			}
		}
		losses = append(losses, loss)
	}
	return losses
}

// waived is every item the refusal names, as the entries a forced removal
// records and prints: one for each check that kept the instance, under its
// check name, then one for each finding of the scan, under the repository
// check, with the repository it was found in as its path. The evidence is
// scrubbed and bounded as the refusal's lines are, so a printed line and the
// record say the same.
func (r *handRefusal) waived() []release.Waived {
	var out []release.Waived
	for _, c := range r.verdict.Checks {
		w := release.Waived{Check: string(c.Name), Evidence: removal.ScrubEvidence(c.Evidence, 400)}
		for _, p := range c.Paths {
			if v, ok := clidoc.Clean(p); ok {
				w.Paths = append(w.Paths, v)
			}
		}
		out = append(out, w)
	}
	for _, repo := range append(append([]workspace.RepoScan(nil), r.scan.Repos...), r.worktrees...) {
		var lines []string
		if repo.Skipped != "" {
			lines = append(lines, repo.Name+": "+repo.Skipped)
		}
		lines = append(lines, workspace.InstanceScan{Repos: []workspace.RepoScan{{Name: repo.Name, Losses: repo.Losses}}}.LossLines()...)
		for _, line := range lines {
			w := release.Waived{Check: string(removal.CheckRepository), Evidence: removal.ScrubEvidence(line, 400)}
			if v, ok := clidoc.Clean(repo.Name); ok {
				w.Paths = []string{v}
			}
			out = append(out, w)
		}
	}
	return out
}

// printWaived prints one line for each item a forced removal let go,
// "waived <check> check: <evidence>", the words of the kept line with the
// check's name after "waived".
func printWaived(w io.Writer, items []release.Waived) {
	for _, it := range items {
		fmt.Fprintf(w, "waived %s\n", keptCheckLine(removal.Check{Name: removal.CheckName(it.Check), Evidence: it.Evidence}))
	}
}

// handRefusalError is the error a hand removal returns for a refusal. Its
// text is the refusal's, written for a terminal or not; under --json its
// document carries reason unpushed-work and the refusal's losses.
type handRefusalError struct {
	refusal *handRefusal
	tty     bool
}

func (e *handRefusalError) Error() string { return e.refusal.Text(e.tty) }

// RefusalReason is unpushed-work, the word cleanup's refusal of the same
// condition uses.
func (e *handRefusalError) RefusalReason() string { return cleanupUnpushedWork }

// RefusalDetail is the one line the document carries as its detail, with
// the way out a person takes when one was set: the losses member lists the
// rest.
func (e *handRefusalError) RefusalDetail() string {
	if e.refusal.wayOut != "" {
		return e.refusal.headline() + "; " + e.refusal.wayOut
	}
	return e.refusal.headline()
}

func (e *handRefusalError) RefusalLosses() []clidoc.Loss { return e.refusal.JSON() }

func (e *handRefusalError) RefusalRecords() []clidoc.RecordOutcome { return nil }

// handVerdict is the removal rule's judgment of the instance at instanceDir
// for a hand removal, through removal.EvaluateHand: the hold, records,
// repository and outside checks reap makes, and never its liveness or
// session checks, which the command decides about itself. The unit and the
// policy are built as reap builds them: the instance's releases and review
// heads, the workspace's [session.removal] settings and the environment git
// runs in, with an unreadable configuration kept as a keep (ConfigError).
// created is the instance's creation time when it could be read; releases
// are the ones loaded under it.
func handVerdict(ctx context.Context, env *removal.Env, workspaceRoot, instanceDir string, created time.Time, releases release.Set, judged []string) removal.Verdict {
	cfg, cfgErr := loadWorkspaceConfig(workspaceRoot)
	policy := removalPolicy(cfg, env)
	policy.ConfigError = cfgErr
	policy.Now = time.Now()
	policy.JudgedWorktrees = judged

	unit := removal.Unit{
		Name:         filepath.Base(instanceDir),
		InstancePath: instanceDir,
		Releases:     releases,
	}
	// A review instance's pull-request clone is judged against the heads
	// niwa watch recorded for it; a record that can't be read keeps.
	unit.ReviewHeads, unit.ReviewHeadsErr = loadReviewHeads(workspaceRoot, instanceDir)

	ctx, cancel := context.WithTimeout(ctx, passDeadline)
	defer cancel()
	return removal.EvaluateHand(ctx, unit, policy)
}

// handReleased is every item a release let go for a hand removal, each once:
// those the scan listed as released and those the rule's repository check
// let go. docs are them as a document lists them; rels are the releases
// themselves, for the removal record.
func handReleased(scan workspace.InstanceScan, v removal.Verdict) (docs []clidoc.Released, rels []release.Release) {
	_, rels = cleanupReleased(scan)
	for _, r := range v.Released {
		dup := false
		for _, have := range rels {
			if have.Item == r.Item && have.Commit == r.Commit {
				dup = true
				break
			}
		}
		if !dup {
			rels = append(rels, r)
		}
	}
	return releasedDocs(rels), rels
}
