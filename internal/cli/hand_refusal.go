package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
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
// same keep (removalpass.KeptCheckLine builds both), so a person sees the words reap
// uses. The scan's findings follow as destroy has always listed them, then
// one next step per kind of item, which is never --force; --force is named
// on a last line of its own, and only when the person is at a terminal.
type handRefusal struct {
	name    string
	scan    workspace.InstanceScan
	verdict removal.Verdict

	// worktrees and listed are removalpass.DestroyWorktrees' part of the scan, as it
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

	// wayOut is the line naming the way out of the refusal, printed
	// whether or not a terminal is attached and carried in the document's
	// detail, since a dispatched session reading the refusal has to run it
	// or hand it on. Set, it is printed in the waiver's place.
	wayOut string

	// undone ends the first line: what the refusal left as it was. Empty
	// reads "nothing was destroyed".
	undone string

	// verb is the command that refuses, for the lines that name it. Empty
	// reads "destroy".
	verb string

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
// its document's detail, and the line naming the way out.
func (r *handRefusal) withWayOut(undone, line string) *handRefusal {
	r.undone, r.wayOut = undone, line
	return r
}

// forVerb words the refusal for v and the instance directory named dirName,
// the name destroy's --force line has always used. The commands look an
// instance up by the name its state file records, which is the directory's
// unless someone renamed the directory. Destroy's names --force on a last line
// of its own, at a terminal only; reset adds its line to what its check
// returns (resetForceLine), so its text carries none here.
func (r *handRefusal) forVerb(v removalpass.InstanceVerb, dirName string) *handRefusal {
	r.verb, r.undone = v.Cmd, "nothing was "+v.Past
	if v == removalpass.VerbDestroy {
		return r.withWaiver(forceDestroyWaiver(dirName))
	}
	r.deletedBy = "a forced " + v.Cmd
	return r
}

// verbOr is the command the refusal's lines name.
func (r *handRefusal) verbOr() string {
	if r.verb != "" {
		return r.verb
	}
	return "destroy"
}

// headline is the refusal's first sentence, without a final period.
func (r *handRefusal) headline() string {
	undone := r.undone
	if undone == "" {
		undone = "nothing was destroyed"
	}
	if r.checkFailedOnly() {
		what := "instance"
		if r.unlisted {
			what = "directory"
		}
		return fmt.Sprintf("%s %s was kept because a check couldn't run, so niwa can't say it holds nothing; %s", what, removal.ScrubEvidence(r.name, 80), undone)
	}
	if r.unlisted {
		return fmt.Sprintf("directory %s has no instance record and holds work that isn't safe to lose; %s", removal.ScrubEvidence(r.name, 80), undone)
	}
	if r.heldInJobDirsOnly() {
		return fmt.Sprintf("the job directory of a session of instance %s holds work that isn't safe to lose; %s", removal.ScrubEvidence(r.name, 80), undone)
	}
	return fmt.Sprintf("instance %s holds work that isn't safe to lose; %s", removal.ScrubEvidence(r.name, 80), undone)
}

// heldInJobDirsOnly reports whether every held item is in a job directory.
func (r *handRefusal) heldInJobDirsOnly() bool {
	held, _ := r.scan.Split()
	if held.HasLoss() || len(r.heldWorktrees()) > 0 {
		return false
	}
	for _, c := range r.heldChecks() {
		if !removalpass.JobPaths(c.Paths) {
			return false
		}
	}
	return r.hasHeld()
}

// empty reports whether nothing keeps the instance: the scan found nothing
// and no check kept it.
func (r *handRefusal) empty() bool {
	return !r.scan.HasLoss() && len(r.worktrees) == 0 && len(r.verdict.Checks) == 0
}

// scanLines is every finding of the scan, one line each, the worktrees'
// included.
func (r *handRefusal) scanLines() []string {
	held, _ := r.scan.Split()
	lines := held.LossLines()
	for _, f := range r.heldWorktrees() {
		lines = append(lines, f.Name+": "+f.Skipped)
	}
	return lines
}

// heldWorktrees is the worktree findings that hold the instance: one whose
// status listed changes, or one niwa won't remove on its own. A worktree
// whose status couldn't be read is a check that couldn't run, reported by
// failedChecks.
func (r *handRefusal) heldWorktrees() []workspace.RepoScan {
	var out []workspace.RepoScan
	for _, f := range r.worktrees {
		if f.Skipped != "" && !strings.HasPrefix(f.Skipped, removalpass.WorktreeStatusUnread) {
			out = append(out, f)
		}
	}
	return out
}

// unreadWorktrees is the worktree findings whose status couldn't be read.
func (r *handRefusal) unreadWorktrees() []workspace.RepoScan {
	var out []workspace.RepoScan
	for _, f := range r.worktrees {
		if strings.HasPrefix(f.Skipped, removalpass.WorktreeStatusUnread) {
			out = append(out, f)
		}
	}
	return out
}

// heldChecks is the rule's keeps that found an item; the ones that couldn't
// run are reported by failedChecks.
func (r *handRefusal) heldChecks() []removal.Check {
	var out []removal.Check
	for _, c := range r.verdict.Checks {
		if c.Held() {
			out = append(out, c)
		}
	}
	return out
}

// hasHeld reports whether the refusal holds an item: anything the scan or a
// check found, as opposed to a check that couldn't run.
func (r *handRefusal) hasHeld() bool {
	held, _ := r.scan.Split()
	if held.HasLoss() || len(r.heldChecks()) > 0 {
		return true
	}
	return len(r.heldWorktrees()) > 0
}

// attemptedBy is what each check of the rule tried to do, for a check of it
// that couldn't run.
var attemptedBy = map[removal.CheckName]string{
	removal.CheckHold:       "read the hold markers",
	removal.CheckRecords:    "read the instance's records",
	removal.CheckRepository: "read each repository's refs, files and remotes",
	removal.CheckOutside:    "walk the files outside every repository",
}

// failedChecks is every check that couldn't run, as a refusal's checks member
// lists them: the rule's checks that failed, then the scan's, a repository it
// couldn't read and a branch it couldn't place included. A value that fails
// clidoc.Clean is replaced by a placeholder, never dropped.
func (r *handRefusal) failedChecks() []clidoc.FailedCheck {
	clean := func(s string, max int) string {
		if v, ok := clidoc.Clean(removal.ScrubEvidence(s, max)); ok && v != "" {
			return v
		}
		return clidoc.UnprintableCheckValue
	}
	var out []clidoc.FailedCheck
	for _, c := range r.verdict.Checks {
		if c.Held() {
			continue
		}
		attempted, ok := attemptedBy[c.Name]
		if !ok {
			attempted = "run the " + string(c.Name) + " check"
		}
		out = append(out, clidoc.FailedCheck{Check: clean(string(c.Name), 80), Attempted: attempted, Reason: clean(c.Evidence, 400)})
	}
	_, failed := r.scan.Split()
	for _, repo := range failed.Repos {
		if repo.Skipped != "" {
			out = append(out, clidoc.FailedCheck{
				Check:     string(removal.CheckRepository),
				Attempted: "check repository " + clean(repo.Name, 80),
				Reason:    clean(repo.Skipped, 400),
			})
		}
		for _, l := range repo.Losses {
			attempted := "check repository " + clean(repo.Name, 80)
			if l.Branch != "" {
				attempted = "compare branch " + clean(l.Branch, 80) + " in " + clean(repo.Name, 80) + " with its remote"
			}
			out = append(out, clidoc.FailedCheck{Check: string(removal.CheckRepository), Attempted: attempted, Reason: clean(l.Detail, 400)})
		}
	}
	for _, f := range r.unreadWorktrees() {
		reason := f.Skipped
		if reason == "" {
			reason = removalpass.CleanupScanErrorDetail
		}
		out = append(out, clidoc.FailedCheck{
			Check:     string(removal.CheckRepository),
			Attempted: "read the status of worktree " + clean(f.Name, 80),
			Reason:    clean(reason, 400),
		})
	}
	return out
}

// answer is the refusal's removal answer: held when it holds an item, and
// could-not-check when it was kept only because a check couldn't run.
func (r *handRefusal) answer() string {
	return clidoc.Combine(r.hasHeld(), len(r.failedChecks()) > 0)
}

// checkFailedOnly reports whether the refusal holds no item and keeps the
// instance for checks that couldn't run alone.
func (r *handRefusal) checkFailedOnly() bool {
	return !r.hasHeld() && len(r.failedChecks()) > 0
}

// maxRefusalItems is how many held items, and how many failed checks, a
// refusal's text names before it counts the rest. The document's losses and
// checks members list every one.
const maxRefusalItems = 20

// retryStep is the next step of every refusal with a check that couldn't run.
// It is never --force or --discard-unpushed: nothing was found to discard.
const retryStep = "run the command again; if a remote stays unreachable, fix or remove it in the repository's git configuration"

// nextSteps is the next step for each kind of item the refusal names, each
// once, in the order the kinds first appear: held checks first, then the
// scan's losses. The table is keyed by the check's name and the loss's kind.
// None of them is --force.
func (r *handRefusal) nextSteps() []string {
	if r.unlisted {
		if r.checkFailedOnly() {
			return []string{retryStep}
		}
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
		out = append(out, strings.ReplaceAll(step, stepVerb, r.verbOr()))
	}
	for _, c := range r.heldChecks() {
		if removalpass.JobPaths(c.Paths) {
			add("job:" + string(c.Name))
			continue
		}
		add("check:" + string(c.Name))
	}
	heldScan, _ := r.scan.Split()
	for _, repo := range heldScan.Repos {
		for _, l := range repo.Losses {
			add("loss:" + string(l.Kind))
		}
	}
	// A held worktree is one whose status listed changes; an unread one is a
	// check that couldn't run, whose next step is the retry below.
	for _, f := range r.heldWorktrees() {
		if len(r.listed[f.Name]) > 0 {
			add("loss:" + string(workspace.LossWorkingTreeDirty))
		} else {
			add("worktree:held")
		}
	}
	if len(r.failedChecks()) > 0 {
		out = append(out, retryStep)
	}
	return out
}

// Shared wording of the next steps below. stepVerb stands for the command the
// refusal is worded for.
const (
	stepVerb          = "{verb}"
	stepPushOrRelease = "push the branch, or if a merged pull request holds its commits, run `niwa release add` for it"
	stepCopyOut       = "copy the files out of the instance, or commit and push them from their repository"
)

// handNextSteps is the next step for each kind of item, keyed by "check:"
// and the check's name, "job:" and the check's name when the item is in a
// session's job directory, or "loss:" and the scan's loss kind.
var handNextSteps = map[string]string{
	"job:" + string(removal.CheckRepository): "work in a repository in a session's job directory, which goes with the session: push it, or copy it out and delete the repository",
	"job:" + string(removal.CheckOutside):    "files in a session's job directory, which goes with the session: copy them out, then delete them",
	"job:" + string(removal.CheckNamedFiles): "files the keep record names in a session's job directory: copy them somewhere else first, since this removal deletes them and saves no copy",

	"check:" + string(removal.CheckHold):       "a hold marker: remove .niwa/dispatch-retain once the instance is no longer needed",
	"check:" + string(removal.CheckRecords):    "unreadable records: make the instance's .niwa directory readable, then run " + stepVerb + " again",
	"check:" + string(removal.CheckRepository): "work in a repository (a commit, a tag, a branch, an ignored file, an index flag): push it, or for a branch a merged pull request holds, run `niwa release add`; copy out a file and delete it",
	"check:" + string(removal.CheckOutside):    "files outside every repository: copy them out of the instance, then delete them",

	"loss:" + string(workspace.LossWorkingTreeDirty): "dirty or untracked files: " + stepCopyOut,
	"loss:" + string(workspace.LossUntracked):        "dirty or untracked files: " + stepCopyOut,
	"loss:" + string(workspace.LossUnpushedCommits):  "unpushed commits: " + stepPushOrRelease,
	"loss:" + string(workspace.LossLocalOnlyBranch):  "unpushed commits: " + stepPushOrRelease,
	"loss:" + string(workspace.LossUnlanded):         "unpushed commits: " + stepPushOrRelease,
	"loss:" + string(workspace.LossDetachedOrphan):   "unpushed commits: " + stepPushOrRelease,
	"loss:" + string(workspace.LossStash):            "stash: apply it and push the work, or save it with git stash show -p and drop it",
	"worktree:held":                                  "a worktree niwa won't remove on its own: unlock it or remove it with git worktree remove, then run " + stepVerb + " again",
	"loss:" + string(workspace.LossExternalWorktree): "external worktree: remove it with git worktree remove, or move it inside the instance",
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
	// At most maxRefusalItems held items are named in all, checks first and
	// then the scan's findings; the rest are counted.
	shown := 0
	omitted := 0
	for _, c := range r.heldChecks() {
		if shown >= maxRefusalItems {
			omitted++
			continue
		}
		shown++
		b.WriteString("\n")
		b.WriteString(removalpass.KeptCheckLine(c))
	}
	failedShown := 0
	failedOmitted := 0
	for _, f := range r.failedChecks() {
		if failedShown >= maxRefusalItems {
			failedOmitted++
			continue
		}
		failedShown++
		b.WriteString("\ncould not check: ")
		b.WriteString(f.Check + " check: " + f.Attempted + ": " + f.Reason)
	}
	if failedOmitted > 0 {
		fmt.Fprintf(&b, "\n... and %d more checks that couldn't run, not listed here", failedOmitted)
	}
	if lines := r.scanLines(); len(lines) > 0 {
		b.WriteString("\n" + r.verbOr() + " counted:")
		for _, line := range lines {
			if shown >= maxRefusalItems {
				omitted++
				continue
			}
			shown++
			b.WriteString("\n  ")
			b.WriteString(line)
		}
		if omitted > 0 {
			fmt.Fprintf(&b, "\n  ... and %d more held items, not listed here", omitted)
			omitted = 0
		}
		for _, note := range destroyHiddenNotes([]workspace.InstanceScan{r.scan}, r.deletedByOr(instanceDeletedBy), false) {
			b.WriteString("\n")
			b.WriteString(note)
		}
	}
	if omitted > 0 {
		fmt.Fprintf(&b, "\n... and %d more held items, not listed here", omitted)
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
	// The way out and the waiver both let held work go, so a refusal that
	// holds nothing (every keep a check that couldn't run) prints neither:
	// its way out is running the command again.
	switch {
	case r.wayOut != "" && r.hasHeld():
		b.WriteString("\n")
		b.WriteString(r.wayOut)
	case tty && r.waiver != "" && r.hasHeld():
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
	heldScan, _ := r.scan.Split()
	var losses []clidoc.Loss
	for _, l := range append(cleanupLosses(heldScan), cleanupWorktreeLosses(heldScan, r.worktrees, r.listed)...) {
		// A scan-error the worktrees' part adds is a check that couldn't run.
		if !workspace.LossKind(l.Kind).CouldNotCheck() {
			losses = append(losses, l)
		}
	}
	// A worktree niwa won't remove on its own holds the instance, though
	// cleanupWorktreeLosses words it as a scan-error.
	for _, f := range r.heldWorktrees() {
		if len(r.listed[f.Name]) > 0 {
			continue
		}
		loss := clidoc.Loss{Kind: string(workspace.LossHeld), Check: string(removal.CheckRepository)}
		if v, ok := clidoc.Clean(removal.ScrubEvidence(f.Name+": "+f.Skipped, 400)); ok {
			loss.Evidence = v
		}
		if v, ok := clidoc.Clean(f.Name); ok {
			loss.Paths = []string{v}
		}
		losses = append(losses, loss)
	}
	for _, c := range r.heldChecks() {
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
		fmt.Fprintf(w, "waived %s\n", removalpass.KeptCheckLine(removal.Check{Name: removal.CheckName(it.Check), Evidence: it.Evidence}))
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
// condition uses, or check-failed when nothing is held and a check couldn't
// run.
func (e *handRefusalError) RefusalReason() string {
	if e.refusal.checkFailedOnly() {
		return clidoc.ReasonCheckFailed
	}
	return cleanupUnpushedWork
}

// RefusalAnswer is the refusal's removal_answer, and RefusalChecks the
// checks that couldn't run.
func (e *handRefusalError) RefusalAnswer() string { return e.refusal.answer() }

func (e *handRefusalError) RefusalChecks() []clidoc.FailedCheck { return e.refusal.failedChecks() }

// RefusalDetail is the one line the document carries as its detail, with
// the way out when one was set: the losses member lists the
// rest.
func (e *handRefusalError) RefusalDetail() string {
	if e.refusal.wayOut != "" && e.refusal.hasHeld() {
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
// are the ones loaded under it. jobs is the job directory of every session
// the command will pass to claude rm, which deletes it: each is judged too
// (judgeWithJobDirs).
func handVerdict(ctx context.Context, env *removal.Env, workspaceRoot, instanceDir string, created time.Time, releases release.Set, judged []string, jobs []removalpass.DoomedJobDir) removal.Verdict {
	return judgeByHand(ctx, env, workspaceRoot, instanceDir, created, releases, judged, jobs).verdict
}

// handJudgment is a hand removal's verdict with the unit and the policy it was
// given under, for the second look right before the first removal.
type handJudgment struct {
	workspaceRoot string
	unit          removal.Unit
	policy        removal.Policy
	verdict       removal.Verdict
	// scan is what the scan beside the verdict found, for the branches it let
	// go because a merged pull request holds their commits.
	scan workspace.InstanceScan
}

// lookAgain reads the instance once more and returns what the verdict didn't
// have (removal.LookAgainByHand). It runs last of what is read again after the
// flip to removing, in an environment of its own, under a deadline as long as
// the verdict's. The unit is the verdict's, its job directory included, but
// what is new in that directory alone is left out. What the scan let go for a
// merged pull request is asked about again first, and the second result is each
// branch that isn't proven now. The local reads come after it, so they are as
// close to the removal as before, and their time starts there.
func (j handJudgment) lookAgain(ctx context.Context) (removal.LateWork, workspace.InstanceScan) {
	env := removalpass.NewRemovalEnv(j.workspaceRoot, enginebase.HomeDir(), os.Getenv("PATH"))
	defer env.Close()
	p := j.policy
	p.Env = env
	unproven := removalpass.RecheckMerged(ctx, env, j.scan)
	ctx, cancel := removal.WithLimit(ctx, removalpass.PassDeadline, removal.LimitInstance)
	defer cancel()
	return removal.LookAgainByHand(ctx, j.unit, p, j.verdict), unproven
}

// lateRefusal is the refusal for what a second look found, in the words and
// with the next steps of the refusal the judgment itself gives.
func lateRefusal(instanceDir string, late removal.LateWork, unproven workspace.InstanceScan) *handRefusal {
	return newHandRefusal(filepath.Base(instanceDir), unproven, removal.Verdict{Checks: late.Checks()})
}

// withoutUnproven is scan without the branches it let go for a merged pull
// request that the last look no longer has the proof of.
func withoutUnproven(scan, unproven workspace.InstanceScan) workspace.InstanceScan {
	lost := map[[2]string]bool{}
	for _, r := range unproven.Repos {
		for _, l := range r.Losses {
			lost[[2]string{r.Name, l.Branch}] = true
		}
	}
	repos := slices.Clone(scan.Repos)
	for i, r := range repos {
		repos[i].Merged = slices.DeleteFunc(slices.Clone(r.Merged), func(m workspace.MergedBranch) bool {
			return lost[[2]string{r.Name, m.Branch}]
		})
	}
	scan.Repos = repos
	return scan
}

// mergedLines is one line for each branch the scan let go because a merged
// pull request holds its commits, naming the pull request.
func mergedLines(scan workspace.InstanceScan) []string {
	var out []string
	for _, r := range scan.Repos {
		for _, m := range r.Merged {
			out = append(out, fmt.Sprintf("niwa: lets go branch %s in %s: merged PR #%d of %s holds its commits",
				removal.ScrubEvidence(m.Branch, 80), removal.ScrubEvidence(r.Name, 80), m.Pull, removal.ScrubEvidence(m.Repo, 160)))
		}
	}
	return out
}

// judgeByHand is handVerdict with what the verdict was given on.
func judgeByHand(ctx context.Context, env *removal.Env, workspaceRoot, instanceDir string, created time.Time, releases release.Set, judged []string, jobs []removalpass.DoomedJobDir) handJudgment {
	policy := handPolicy(workspaceRoot, env)
	policy.JudgedWorktrees = judged

	unit := removal.Unit{
		Name:         filepath.Base(instanceDir),
		InstancePath: instanceDir,
		Releases:     releases,
	}
	// A review instance's pull-request clone is judged against the heads
	// niwa watch recorded for it; a record that can't be read keeps.
	unit.ReviewHeads, unit.ReviewHeadsErr = removalpass.LoadReviewHeads(workspaceRoot, instanceDir)
	unit = withJobDir(unit, jobs)

	ctx, cancel := removal.WithLimit(ctx, removalpass.PassDeadline, removal.LimitInstance)
	defer cancel()
	return handJudgment{
		workspaceRoot: workspaceRoot,
		unit:          unit,
		policy:        policy,
		verdict:       removalpass.WithStagedRemains(judgeWithJobDirs(ctx, unit, policy, jobs), instanceDir),
	}
}

// handPolicy is the rule's policy for a hand removal in the workspace at
// workspaceRoot: reap's, with an unreadable configuration kept as a keep.
func handPolicy(workspaceRoot string, env *removal.Env) removal.Policy {
	cfg, cfgErr := sessionlist.LoadWorkspaceConfig(workspaceRoot)
	policy := removalpass.RemovalPolicy(cfg, env)
	policy.ConfigError = cfgErr
	policy.Now = time.Now()
	return policy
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
	return removalpass.ReleasedDocs(rels), rels
}
