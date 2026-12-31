package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testhook"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/watch/scheduler"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const verbWatchDiscard = "watch discard"

var (
	watchDiscardSource string
	watchDiscardYes    bool
	watchDiscardJSON   bool
)

func init() {
	watchDiscardCmd.Flags().StringVar(&watchDiscardSource, "source", "", "discard every staged session of this source (github or documents)")
	watchDiscardCmd.Flags().BoolVar(&watchDiscardYes, "yes", false, "discard without asking")
	watchDiscardCmd.Flags().BoolVar(&watchDiscardJSON, "json", false, "print one niwa.watch.discard/v1 JSON document, and ask nothing")
	watchDiscardCmd.SetFlagErrorFunc(usageFlagError(verbWatchDiscard, "json"))
	watchCmd.AddCommand(watchDiscardCmd)
}

// watchDiscardCmd removes one staged review by name, or every staged review
// from one source, in one confirmed action. It never forces a removal: each
// review goes through the pre-removal check, Claude Code's own stop and
// removal, and niwa's removal rule, and a review any of them keeps stays
// staged.
var watchDiscardCmd = &cobra.Command{
	Use:   "discard (<name> | --source <name>) [--yes] [--json]",
	Short: "Discard one staged review or document session, or every one from a source",
	Long: `Discard one staged review or document session, or every one from one source.

You run it from a plain terminal. An agent session is refused with
person-only, and nothing is discarded.

niwa watch discard <name> discards the one review or document session the name
names: its handle (the one niwa watch printed when it staged it, and niwa watch
staged lists), its Claude Code session id, or its short id. Every registered
workspace is searched. A name that matches none, or more than one, exits 2 and
changes nothing.

niwa watch discard --source <name> discards every staged review from that
source in the workspace you're in, in the order niwa watch staged shows. A
name and --source together are a usage error.

For each review, discard takes the same steps in the same order. It checks
first: the workspace's pass lock, the instance's lock, the record's handle
and instance path, who has the review's session open, the workspace's
pre-removal check, and niwa's removal rule about the instance and the
session's job directory. Then it withdraws every
need the review raised that is still open to a person, and confirms with
koto that none is left open; a need a person already answered isn't
withdrawn, and discard says so. It records the pull request as handled, ends
the review's koto wait, stops the review's Claude Code session and removes it
from the agent view, destroys the instance, and deletes the session mapping
and, last, the staged record.

Right before it removes the session, and again before it destroys the
instance, discard waits for the session's own processes to end, asks the
removal rule, and asks who has the session open. The two waits together take
at most 10 seconds. The session's own are its background worker, a process
with the session id in its environment, such as a hook, and a terminal
attached with claude attach. One that is still there after that keeps the
review. Any other process in the instance or the session's job directory
keeps it at once. Discard ends none of them; the reason names the process.

Nothing is forced, and claude rm is never asked to discard unpushed work. A
review that fails a check is left whole. One whose later step fails stays
staged with what is left, which the line about it names; run discard again
to do only the steps that remain. With --source, discard goes on to the rest.
It exits 1 if any review was kept, and 0 otherwise.

The rule is asked before the session is touched, so unpushed work in the
instance or in the session's job directory keeps the whole review. A review
kept after the stop stays staged, with its session stopped or already
removed, and discard exits 1. The reason says which.

A review whose session another program has open is kept with its instance,
and the reason begins open-elsewhere. When niwa can't tell, it is kept too,
and the reason begins open-elsewhere-unknown and says what to clear. Discard
asks before it stops anything, so such a review is left as it was. Close the
session in that program, then run discard again. Where Claude Code has no
sessions folder, niwa can never tell; discard then goes on only once the
review's instance and its session's job entry are gone, and says so. While
the review's own job still runs, the reason can instead be that Claude Code
lists the session under another id.

A review staged without its session id is discarded once Claude Code lists no
session in its instance, after a warning that niwa can't ask whether another
program has that session open. Until then discard keeps it, since niwa can't prove
which session is the review's, and names each session with its job directory
and whether unpushed work was found there. Removing a session in Claude Code's
agent view deletes its job directory, so save any work first, then remove the session and
run discard again. A listing that can't be read in full keeps the review too.
A job directory left by a session that ran there and is no longer listed stays
where it is, and discard names it.

A review whose settings files (.claude/settings.json, say) were edited since
it was staged is discarded too, and the edits are deleted with its instance.
Discard names each one before it stops or deletes anything, with --yes and
--json too, and again in its result. A settings file added since then, or one
replaced by a link, keeps the review.

At a terminal discard asks once, naming a review that holds a draft or whose
session is waiting on a person. --yes skips the question. With neither --yes
nor --json, and no terminal on both standard input and standard error, it
discards nothing and exits 2.

--json asks nothing and prints one niwa.watch.discard/v1 document that lists
each review as discarded or kept, with the step that kept it, the reason and
what is left. The lines a person reads go to standard error.

A discarded pull request stays recorded at the head the last watch pass saw,
so the next pass doesn't stage it again until it gets a new head.

A document session is discarded the same way, by its name or with --source
documents, and its koto store is removed with its record. A draft still in its
instance keeps it. Discard leaves a session that was decided untouched, and
the next pass cleans it up by its outcome. Whether a session recorded a
decision can only be read once it has stopped, so discard stops and removes
the session first; when the store then holds a decision, or can't be read,
discard keeps the record, instance and koto store, and niwa watch decide
finishes a recorded decision. A discarded document stays recorded as staged,
so the next pass doesn't stage it again.

Discard takes the workspace's pass lock, waiting up to 60 seconds for a
running pass, and exits 1 naming the pass if it still runs.`,
	Args: func(cmd *cobra.Command, args []string) error {
		err := watchDiscardArgsError(len(args), cmd.Flags().Changed("source"))
		return emitRefusalIfJSON(watchDiscardJSON, cmd.OutOrStdout(), verbWatchDiscard, watchDiscardRequest(args), err)
	},
	RunE: runWatchDiscard,
}

// watchDiscardArgsError is the usage error of a command line that doesn't
// name exactly one of a review and a source, or nil.
func watchDiscardArgsError(names int, source bool) error {
	refuse := func(format string, args ...any) error {
		return &usageRefusal{err: usageError("niwa: error: "+verbWatchDiscard+" "+format, args...)}
	}
	switch {
	case names > 1:
		return refuse("takes one name, got %d arguments", names)
	case names == 1 && source:
		return refuse("takes one name or --source, not both; nothing was discarded")
	case names == 0 && !source:
		return refuse("needs a handle, session id or short id, or --source <name>")
	}
	return nil
}

func watchDiscardRequest(args []string) map[string]string {
	req := map[string]string{}
	if len(args) > 0 {
		req["name"] = args[0]
	}
	if watchDiscardSource != "" {
		req["source"] = watchDiscardSource
	}
	return req
}

// decidedDocumentKept is why discard leaves a decided document session.
const decidedDocumentKept = "it was decided; the next pass cleans it up by its outcome"

// discardRow is one staged review discard acts on, with what the listing says
// about it.
type discardRow struct {
	handle string
	rec    watch.StagedRecord
	reason string
	// refused is why the checks before the question refused the record; its
	// Reason is empty when they passed.
	refused removalpass.KeepWhy
	// edited is the review's edited settings files as discard named them
	// before the question (editedSettingsFiles).
	edited []string
}

func runWatchDiscard(cmd *cobra.Command, args []string) error {
	r := &discardRun{cmd: cmd, out: cmd.OutOrStdout(), yes: watchDiscardYes, jsonOut: watchDiscardJSON}
	if r.jsonOut {
		r.out = cmd.ErrOrStderr()
	}
	err := refuseAgentCaller(verbWatchDiscard, "from a plain terminal, outside any agent session", "nothing was discarded")
	if err != nil {
		return emitRefusalIfJSON(r.jsonOut, cmd.OutOrStdout(), verbWatchDiscard, watchDiscardRequest(args), err)
	}
	if len(args) == 1 {
		err = r.named(registeredReviewRoots(), args[0])
	} else {
		err = r.source(watchDiscardSource)
	}
	// A run that reached its reviews has printed its document already.
	if r.reported {
		return err
	}
	return emitRefusalIfJSON(r.jsonOut, cmd.OutOrStdout(), verbWatchDiscard, watchDiscardRequest(args), err)
}

// discardRun is one niwa watch discard command: how it was run, where the
// lines a person reads go, and what became of each review so far.
type discardRun struct {
	cmd     *cobra.Command
	out     io.Writer // standard output, or standard error under --json
	yes     bool
	jsonOut bool

	results []clidoc.WatchDiscardReview
	// discarded, held and failed count the results.
	discarded, held, failed int
	// edited is the edited settings files each review's result names, by
	// handle.
	edited map[string][]string
	// reported is set once finish has ended the run.
	reported bool
}

// source discards every staged review from one source of the workspace the
// command runs in.
func (r *discardRun) source(name string) error {
	src, ok := watch.LookupSource(name)
	if !ok {
		return fmt.Errorf("niwa watch discard: unknown source %q; the registered sources are %s",
			safeText(name), strings.Join(watch.SourceNames(), ", "))
	}
	ws, release, err := lockWatchWorkspace("discard")
	if err != nil {
		var lt *scheduler.LockTimeoutError
		if !errors.As(err, &lt) {
			return err
		}
		err = fmt.Errorf("%w; nothing was discarded", err)
		if !r.jsonOut {
			return err
		}
		// The document still names each review the lock kept.
		recs, _, _, loadErr := loadDiscardRecords(ws.root, r.out)
		if loadErr != nil {
			return err
		}
		for _, ranked := range watch.Order(watch.RecordsOf(recs, src.Name)) {
			r.keep(ranked.Record, clidoc.DiscardStepChecks, removalpass.FailedWhy(lt.Error()))
		}
		return r.finish(err)
	}
	defer release()

	recs, unsafe, misfiled, err := loadDiscardRecords(ws.root, r.cmd.ErrOrStderr())
	if err != nil {
		return fmt.Errorf("niwa watch discard: could not check: reading staged records: %w; nothing was discarded", err)
	}
	const unsafeWhy = "its handle isn't one niwa will use, so discard won't read or remove it"
	for _, h := range unsafe {
		fmt.Fprintf(r.out, "niwa watch: kept staged record %s: %s: %s\n", safeText(h), removalpass.KeptWord(clidoc.AnswerHeld), unsafeWhy)
		r.count(clidoc.AnswerHeld)
		r.results = append(r.results, clidoc.WatchDiscardReview{
			Handle: safeText(h), Outcome: clidoc.WatchKept, Step: clidoc.DiscardStepChecks,
			Answer: clidoc.AnswerHeld, Reason: unsafeWhy, Left: discardLeft(clidoc.DiscardStepChecks, false),
		})
	}
	ranked := watch.Order(watch.RecordsOf(recs, src.Name))
	if len(ranked) == 0 {
		fmt.Fprintf(r.out, "niwa watch: nothing staged from %s\n", src.Name)
		return r.finish(r.keptError("staged records"))
	}

	instances, err := workspaceInstanceSet(ws.root)
	if err != nil {
		return fmt.Errorf("niwa watch discard: could not check: listing the workspace's instances: %w; nothing was discarded", err)
	}
	rows := make([]discardRow, 0, len(ranked))
	for _, rr := range ranked {
		row := discardRow{handle: rr.Record.Handle, rec: rr.Record, reason: rr.Reason}
		// A path outside the workspace's instances, or a handle niwa won't
		// use, is something found.
		if refused := discardPathRefusal(ws.root, rr.Record, instances); refused != "" {
			row.refused = removalpass.HeldWhy(refused)
		}
		if misfiled[row.handle] {
			row.refused = removalpass.HeldWhy("its record holds another handle than the one it is filed under")
		}
		rows = append(rows, row)
	}
	r.findUnrecordedSessions(ws.root, rows)
	r.findEditedSettings(rows)
	acting := 0
	for _, row := range rows {
		if row.refused.Reason == "" {
			acting++
		}
	}

	printDiscardList(r.out, src.Name, rows)
	if acting > 0 {
		goOn, err := r.confirm(fmt.Sprintf("Discard these %d %s?", acting, discardNoun(src.Name, true)))
		if err != nil || !goOn {
			return err
		}
	}

	report := r.discardRows(ws.root, src, rows)
	fmt.Fprintf(r.out, "niwa watch: discarded %d of %d %s from %s\n", r.discarded, len(rows), discardNoun(src.Name, true), src.Name)
	report()
	return r.finish(r.keptError(discardNoun(src.Name, true)))
}

// confirm asks question once, unless --yes or --json said not to ask, and
// reports whether to go on. It asks on standard error and reads standard
// input, so both must be a terminal; otherwise it refuses with a usage error.
func (r *discardRun) confirm(question string) (bool, error) {
	if r.yes || r.jsonOut {
		return true, nil
	}
	if !IsStdinTTY() || !IsStderrTTY() {
		return false, &usageRefusal{err: usageError("niwa watch discard: there's no terminal to ask on; run it again with --yes to discard without asking. Nothing was discarded")}
	}
	yes, err := ReadConfirmation(question+" Type yes to go on: ", "yes", r.cmd.InOrStdin(), r.cmd.ErrOrStderr())
	if err != nil && !errors.Is(err, io.EOF) {
		return false, fmt.Errorf("niwa watch discard: reading the answer: %w; nothing was discarded", err)
	}
	if !yes {
		fmt.Fprintln(r.out, "niwa watch: nothing was discarded")
	}
	return yes, nil
}

// discardRows runs the steps for each row and records what became of it. The
// caller runs report after its own summary line.
func (r *discardRun) discardRows(root string, src watch.Source, rows []discardRow) (report func()) {
	cc := newClaudeCalls(root)
	defer cc.Close()
	d := &discarder{
		ctx:    removalpass.WithClaudeCalls(r.cmd.Context(), cc),
		out:    r.out,
		root:   root,
		src:    src,
		gate:   removalpass.NewRemovalGate(root, removeStepWatchDiscard, r.out),
		onReap: removalpass.NewOnReapStep(root, r.out),
	}
	for _, row := range rows {
		if row.refused.Reason != "" {
			r.keep(row.rec, clidoc.DiscardStepChecks, row.refused)
			continue
		}
		why := d.discardWhy(row)
		r.setEdited(row.handle, d.edited)
		if why.Reason != "" {
			r.keep(row.rec, d.step, why)
			continue
		}
		r.discarded++
		res := r.result(row.rec, clidoc.WatchDiscarded)
		r.reportLeftJobDirs(row.rec, d.leftJobDirs, &res)
		r.results = append(r.results, res)
	}
	return d.report
}

// say prints one line about rec for a person to read.
func (r *discardRun) say(rec watch.StagedRecord, note string) {
	fmt.Fprintf(r.out, "niwa watch: %s (handle %s): %s\n", stagedLabel(rec), safeText(rec.Handle), note)
}

// result is rec's entry in the document with its outcome.
func (r *discardRun) result(rec watch.StagedRecord, outcome string) clidoc.WatchDiscardReview {
	res := clidoc.WatchDiscardReview{
		Handle: safeText(rec.Handle), Request: safeText(watch.RequestIdentity(rec)), Outcome: outcome,
	}
	if title, ok := clidoc.Clean(watch.CleanTitle(rec.Title)); ok {
		res.Title = title
	}
	for _, f := range r.edited[rec.Handle] {
		res.EditedFiles = append(res.EditedFiles, safeText(f))
	}
	return res
}

// keep says why step kept rec, and what is left of it when an earlier step
// already removed something, and records it.
func (r *discardRun) keep(rec watch.StagedRecord, step string, why removalpass.KeepWhy) {
	res := r.result(rec, clidoc.WatchKept)
	res.Step, res.Answer, res.Reason = step, why.Answer, safeText(why.Reason)
	res.Left = discardLeft(step, rec.IsDocument())
	line := fmt.Sprintf("niwa watch: kept %s for %s (handle %s): %s: %s", discardNoun(watch.SourceOf(rec), false), res.Request, res.Handle, removalpass.KeptWord(why.Answer), why.Reason)
	if step == clidoc.DiscardStepInstance || step == clidoc.DiscardStepMapping || step == clidoc.DiscardStepRecord {
		line += "; left: " + strings.Join(res.Left, ", ")
	}
	fmt.Fprintln(r.out, line)
	r.count(why.Answer)
	r.results = append(r.results, res)
}

// discardLeft is what a discard that stopped at step hasn't removed. A
// document session never has a watch mapping.
func discardLeft(step string, document bool) []string {
	all := []string{clidoc.DiscardStepSession, clidoc.DiscardStepInstance, clidoc.DiscardStepMapping, clidoc.DiscardStepRecord}
	if i := slices.Index(all, step); i > 0 {
		all = all[i:]
	}
	if document {
		all = slices.DeleteFunc(all, func(s string) bool { return s == clidoc.DiscardStepMapping })
	}
	return all
}

func (r *discardRun) count(answer string) {
	if answer == clidoc.AnswerCouldNotCheck {
		r.failed++
	} else {
		r.held++
	}
}

// keptError is the error of a run that kept any review, and nil otherwise.
func (r *discardRun) keptError(noun string) error {
	kept := r.held + r.failed
	if kept == 0 {
		return nil
	}
	return fmt.Errorf("niwa watch discard: %d %s were kept (%d held, %d could not check); each is named above with the reason", kept, noun, r.held, r.failed)
}

// finish ends a run that reached its reviews: it prints the document under
// --json and returns err, which says whether any review was kept.
func (r *discardRun) finish(err error) error {
	r.reported = true
	if !r.jsonOut {
		return err
	}
	doc := clidoc.WatchDiscard{Schema: clidoc.KindWatchDiscard, Reviews: r.results}
	if doc.Reviews == nil {
		doc.Reviews = []clidoc.WatchDiscardReview{}
	}
	if encErr := clidoc.Encode(r.cmd.OutOrStdout(), doc); encErr != nil {
		return encErr
	}
	return err
}

// discardNoun names what discard acts on for a source: staged reviews for
// github, staged document sessions for documents.
func discardNoun(source string, plural bool) string {
	noun := "staged review"
	if source == watch.SourceDocuments {
		noun = "staged document session"
	}
	if plural {
		noun += "s"
	}
	return noun
}

// loadDiscardRecords reads the workspace's staged records for discard, as the
// staged list does, but returns the file names that aren't safe handles apart
// so discard can report each as kept rather than skip it. misfiled names the
// records whose own handle isn't the one they are filed under. A record that
// fails to load is skipped with one line on errOut.
func loadDiscardRecords(root string, errOut io.Writer) (recs []watch.StagedRecord, unsafe []string, misfiled map[string]bool, err error) {
	handles, err := watch.ListStagedHandles(root)
	if err != nil {
		return nil, nil, nil, err
	}
	misfiled = map[string]bool{}
	for _, h := range handles {
		if !watch.IsSafeHandle(h) {
			unsafe = append(unsafe, h)
			continue
		}
		rec, err := watch.LoadStagedRecord(root, h)
		if err != nil {
			fmt.Fprintf(errOut, "niwa watch discard: skipped unreadable staged record %s\n", h)
			continue
		}
		// The file name is the handle the store validated, as the staged
		// list takes it. A record that holds another handle was edited, and
		// is kept.
		if rec.Handle != h {
			misfiled[h] = true
			rec.Handle = h
		}
		recs = append(recs, rec)
	}
	return recs, unsafe, misfiled, nil
}

// workspaceInstanceSet is the canonical paths of the workspace's instances.
func workspaceInstanceSet(root string) (map[string]bool, error) {
	list, err := workspace.EnumerateInstances(root)
	if err != nil {
		return nil, err
	}
	set := make(map[string]bool, len(list))
	for _, p := range list {
		set[workspace.CanonicalPath(p)] = true
	}
	return set, nil
}

// discardPathRefusal checks a record before anything is removed: its handle
// must pass the store's charset and its instance must be one of the
// workspace's own, so an edited record can't point discard at another
// directory. It returns why it refuses, or "".
//
// An instance that is gone, as after a discard that stopped once it had
// removed it, is no longer among the workspace's instances. Its path passes
// when it names an entry directly under the workspace root, where every
// instance sits; there is nothing at the path to remove.
func discardPathRefusal(root string, rec watch.StagedRecord, instances map[string]bool) string {
	if !watch.IsSafeHandle(rec.Handle) {
		return "its handle isn't one niwa will use"
	}
	const notOurs = "its instance path isn't one of this workspace's instances"
	if rec.InstancePath == "" || !filepath.IsAbs(rec.InstancePath) {
		return notOurs
	}
	if instances[workspace.CanonicalPath(rec.InstancePath)] {
		return ""
	}
	inst := filepath.Clean(rec.InstancePath)
	if _, err := os.Lstat(inst); errors.Is(err, fs.ErrNotExist) && enginebase.ValidInstanceName(filepath.Base(inst)) &&
		workspace.CanonicalPath(filepath.Dir(inst)) == workspace.CanonicalPath(root) {
		return ""
	}
	return notOurs
}

// printDiscardList prints what discard is about to act on, in order, with a
// note for each review that holds a draft or a waiting session and for each
// the path checks refused.
func printDiscardList(out io.Writer, source string, rows []discardRow) {
	fmt.Fprintf(out, "niwa watch: %d %s from %s, in the order niwa watch staged shows:\n", len(rows), discardNoun(source, true), source)
	jobsDir := defaultJobsDir()
	for _, row := range rows {
		var notes []string
		if row.refused.Reason != "" {
			notes = append(notes, "refused: "+row.refused.Reason)
		} else {
			if withoutSessionID(row.rec) {
				notes = append(notes, unrecordedNote)
			}
			if !row.rec.IsDocument() && hasReviewDraft(row.rec) {
				notes = append(notes, "has an unsubmitted review draft")
			}
			if len(row.edited) > 0 {
				notes = append(notes, editedNote(row.edited))
			}
			if watch.ClassifySessionActivity(recordJobActivity(jobsDir, row.rec)) == watch.ActivityAttached {
				notes = append(notes, "its session is waiting on a person at a terminal")
			}
		}
		line := fmt.Sprintf("  %s  %s  %s", safeText(watch.RequestIdentity(row.rec)), safeText(row.handle), safeText(row.reason))
		if len(notes) > 0 {
			line += "  (" + strings.Join(notes, "; ") + ")"
		}
		fmt.Fprintln(out, line)
	}
}

// hasReviewDraft reports whether the review's draft file is in its instance
// and holds anything. niwa never posts a review, so a draft there is one the
// developer hasn't submitted from this instance. The path is built from the
// checked instance path, not read from the record.
func hasReviewDraft(rec watch.StagedRecord) bool {
	fi, err := os.Lstat(filepath.Join(rec.InstancePath, watch.DefaultDraftRelPath))
	return err == nil && fi.Mode().IsRegular() && fi.Size() > 0
}

// reviewDraftFile reports whether the review's draft path in its instance
// is a regular file, not a link, whatever it holds. The path is built from
// the checked instance path, not read from the record.
func reviewDraftFile(rec watch.StagedRecord) bool {
	fi, err := os.Lstat(filepath.Join(rec.InstancePath, watch.DefaultDraftRelPath))
	return err == nil && fi.Mode().IsRegular()
}

// discarder runs discard's per-record steps for one command.
type discarder struct {
	ctx    context.Context
	out    io.Writer
	root   string
	src    watch.Source
	gate   *removalpass.RemovalGate
	onReap *removalpass.OnReapStep

	// step is the step discardWhy is on, or stopped at.
	step string

	// handle is the one the review discardWhy is on is filed under.
	handle string
	// sessions is that review's session, under every id it is known by.
	sessions []removalpass.OpenSession
	// worker is that session's background worker, as noteWorker recorded it.
	worker []removal.Process
	// waitLeft is what is left of discardSettleWait for that review.
	waitLeft time.Duration

	// untold is set when that review's instance is gone and niwa couldn't tell
	// whether its session is open, as openNow last found it.
	untold bool

	// edited is the edited settings files of the review discardWhy is on, as
	// takeEditedSettings found them. Each time the rule is asked it is given
	// this list, so a file edited later keeps the review.
	edited []string
	// letGo is the leftover commits the rule let go when it last allowed the
	// removal of the review discardWhy is on.
	letGo []release.LetGo
	// recorded is the part of letGo already in a removal record, written
	// before the review's session was removed.
	recorded []release.LetGo
	// sessionEnded is whether discard itself ended the session of the review
	// discardWhy is on. One Claude Code merely didn't list doesn't count.
	sessionEnded bool
	// leftJobDirs is the job directories discardWhy left alone for the review
	// it is on (noteLeftJobDirs).
	leftJobDirs []string

	// leftStopped is each session discard stopped, or found stopped, and
	// didn't remove from the agent view, by short id and review.
	leftStopped []string
	// writable is each directory niwa's check refused for group or other
	// write, in the order met.
	writable []string
}

// deleteStagedRecordFunc is the seam over watch.DeleteStagedRecord for
// discard's last step and a pass's discardStagedRecord, so a test can make the
// delete fail.
var deleteStagedRecordFunc = watch.DeleteStagedRecord

// discardWhy removes one staged review or document session in a fixed order.
// d.step names the step it is on (clidoc.WatchDiscardSteps):
//
//  1. checks: the instance lock, the registered holds, a document record's own
//     checks, the session id, who has the session open, the pre-removal command
//     and the removal rule without its liveness check. A review any of them
//     keeps is left whole.
//  2. needs: every need open on the review's koto anchor is withdrawn and
//     koto confirms none is left open (withdrawReviewNeeds). A review kept
//     here is whole.
//  3. mark-handled: the pull request is recorded at the head the last pass
//     saw, so the next pass doesn't stage it again. An ended review leaves a
//     later one's mark (handledByLaterReview). For a review with an older list
//     see olderReview.
//  4. wait: the review's koto wait is ended.
//  5. session: claude stop and claude rm. In between, the wait for the session's
//     processes, the rule, and who has the session open (settleBeforeRm).
//  6. instance: for a document the decision read on the stopped session, then
//     the same wait, the whole rule and who has the session open
//     (settleBeforeDestroy), then the destroy. For a review whose instance was
//     gone, only who has the session open is asked once more (openNow).
//  7. mapping: the review's watch mapping.
//  8. record: the staged record, last, so the review keeps its handle until
//     nothing else is left.
//
// Then the on-reap command runs, and a document's koto store goes. A step
// that fails or keeps stops the list, and the steps after it don't run. Each
// step does nothing when its target is already gone, so running discard again
// finishes one that stopped part way.
//
// It returns why the request was kept, or "" once its record is gone, with
// the answer the keep gives: held for something found (a decision recorded, a
// session still running, a record that names the wrong store, a gate's
// refusal with a reason), could-not-check for a read, a lock or a step that
// couldn't finish.
func (d *discarder) discardWhy(row discardRow) removalpass.KeepWhy {
	rec := row.rec
	d.step, d.edited, d.leftJobDirs, d.letGo, d.recorded, d.sessionEnded = clidoc.DiscardStepChecks, row.edited, nil, nil, nil, false
	d.handle, d.sessions, d.worker, d.waitLeft, d.untold = row.handle, nil, nil, discardSettleWait, false
	// An earlier discard, or another command, may have removed the instance.
	// Nothing in it is left to lock or judge then.
	present := true
	if _, err := os.Lstat(rec.InstancePath); errors.Is(err, fs.ErrNotExist) {
		present = false
	} else if err != nil {
		return removalpass.FailedWhy("its instance can't be read: " + removal.ScrubEvidence(err.Error(), 400))
	}
	if present {
		release, err := instancelock.Take(rec.InstancePath, "watch discard")
		if err != nil {
			return removalpass.FailedWhy(instancelock.Reason(err))
		}
		defer release()
	}
	if why := stagedProtected(d.root, rec); why.Reason != "" {
		return why
	}
	if hold := programHoldFunc(d.root, rec.InstancePath, rec.SessionID); hold.Reason != "" {
		return removalpass.KeepWhy{Reason: programHoldText(hold), Answer: hold.Answer}
	}

	// A document session's record is checked before anything is removed: a
	// decided one is pruned by its outcome (an accepted draft's instance is
	// where its decider publishes from), and an undecided one must name the
	// koto store niwa names for its handle.
	var store watch.KotoStore
	var home string
	if d.src.Name == watch.SourceDocuments {
		if !rec.IsDocument() {
			return removalpass.HeldWhy("its record names the documents source but isn't a document session's")
		}
		if rec.Decided != nil {
			return removalpass.HeldWhy(decidedDocumentKept)
		}
		var ok bool
		if home, store, ok = documentStoreFor(d.root, row.handle, rec); !ok {
			return removalpass.HeldWhy("its record names koto store " + safeText(rec.KotoRoot) + ", not the one niwa names for the handle")
		}
	}
	unrecorded := withoutSessionID(rec)
	if unrecorded {
		// The person may have taken a while to answer, so the listing is read
		// again while the review is still whole.
		if why := keptForListedSessions(d.ctx, d.root, rec); why.Reason != "" {
			return why
		}
	} else if d.src.DiscardsSession && (!workspace.ValidSessionID(rec.SessionID) || !watch.IsSafeHandle(rec.ShortID)) {
		return removalpass.FailedWhy(d.unusableSessionWhy(rec))
	}
	// Asked for a missing folder too: its session may still be open, or held
	// under another id.
	if why := d.openNow(rec, present); why.Reason != "" {
		return why
	}
	// Read before the pre-removal command runs, which may move the draft.
	older := readOlderReview(rec)
	if present {
		// What an earlier removal staged and didn't finish deleting would read
		// to the rule as work.
		if err := removalpass.RemovalPrelude(rec.InstancePath); err != nil {
			return removalpass.FailedWhy(removal.ScrubEvidence(err.Error(), 400))
		}
		if allowed, reason := d.gate.Check(rec.InstancePath, recordSessionIDs(rec)); !allowed {
			return removalpass.KeepWhy{Reason: reason, Answer: removalpass.GateAnswerOf(d.gate)}
		}
		if why := d.takeEditedSettings(row); why.Reason != "" {
			return why
		}
	}
	if d.src.DiscardsSession {
		// claude rm deletes the session's job directory, which the rule
		// judges with the instance, so the rule is asked before the session
		// is touched. A review it keeps is left whole, and so is one another
		// program has open. A listing that can't be read is the session
		// step's to report, which comes after the review's needs, handled mark
		// and wait are settled: a review kept there keeps its session and
		// instance only.
		if !unrecorded {
			if rows, err := removalpass.ListClaudeSessionsFunc(d.ctx); err == nil && sessionOpenElsewhere(rows, rec.SessionID, rec.ShortID) {
				return discardOpenElsewhere(rows, rec, "")
			}
		}
		if why := d.keptBeforeRemoval(rec); why.Reason != "" {
			return why
		}
	}

	d.step = clidoc.DiscardStepNeeds
	// Every open need is withdrawn before anything is removed, so a person
	// isn't left with a question no review will act on. A review that never
	// had an anchor makes no koto call, so a missing or older koto doesn't
	// keep it.
	if rec.KotoSession != "" && !rec.IsDocument() {
		w := withdrawReviewNeeds(d.ctx, d.root, rec)
		if w.invalid {
			return removalpass.HeldWhy(w.failure + "; nothing was removed")
		}
		if w.failure != "" {
			return removalpass.FailedWhy("its open koto needs couldn't all be withdrawn, so nothing was removed: " + w.failure)
		}
		rec = w.rec
		sayAnsweredNeeds(d.out, rec, row.handle, w.answered)
	}

	d.step = clidoc.DiscardStepMarkHandled
	// A record that holds no head leaves the mark its stage made. So does a
	// review with an older list, unless its draft is for the head: that head may
	// be one it was never given, or its draft can't be read. settle has the last
	// word on its mark.
	head := watch.RecordHeadCommit(rec)
	if older != nil && older.drafted != head {
		head = ""
	}
	if head != "" && !rec.IsDocument() {
		// Each review has a name, and so a record, of its own: an ended one can
		// still be here after its pull request was staged again, and then leaves
		// the later review's mark.
		later, err := handledByLaterReview(d.root, rec)
		if err == nil && !later {
			err = watch.AppendHandled(d.root, rec.Owner, rec.Repo, rec.Number, head)
		}
		if err != nil {
			return removalpass.FailedWhy("its pull request couldn't be recorded as handled, so nothing was removed: " + removal.ScrubEvidence(err.Error(), 400))
		}
	}

	d.step = clidoc.DiscardStepWait
	nr, why := clearRemovedReviewWait(d.ctx, d.root, rec)
	if why != "" {
		return removalpass.FailedWhy("its needs are withdrawn, but " + why + ", so nothing else was removed; run discard again to finish")
	}
	rec = nr

	d.step = clidoc.DiscardStepSession
	if d.src.DiscardsSession {
		remove := d.removeSession
		if unrecorded {
			// There is no session to remove, unless one started in the
			// instance while the rule was asked.
			remove = func(rec watch.StagedRecord) removalpass.KeepWhy { return keptForListedSessions(d.ctx, d.root, rec) }
		}
		if why := remove(rec); why.Reason != "" {
			return why
		}
	}

	d.step = clidoc.DiscardStepInstance
	if d.src.Name == watch.SourceDocuments {
		// The session is stopped, so nothing writes the store now. A
		// decision it recorded before it stopped is kept for niwa watch
		// decide, as a pass keeps it.
		listed, holds, why := pruneReadDecided(d.ctx, home, d.root, store, rec.StagedSession)
		switch holds {
		case decidedHoldsUnknown:
			return removalpass.FailedWhy("its session is stopped, but whether " + store.Decided() + " holds a decision can't be read (" + watch.SanitizeErrorLine(why) + ")")
		case decidedHoldsDecision:
			return removalpass.HeldWhy("its session, now stopped and removed, left recorded decision " + safeText(listed.ID) + " in " + store.Decided() + ": " + listed.howToFinish(row.handle))
		}
	}
	if present {
		if why := d.settleBeforeDestroy(rec); why.Reason != "" {
			return why
		}
	}
	if !present {
		if why := d.openNow(rec, present); why.Reason != "" {
			why.Reason += " (its instance is gone; its record stays)"
			return why
		}
	}
	if d.untold {
		fmt.Fprintf(d.out, "niwa watch: found no sessions folder of Claude Code, and went on with %s (handle %s) because its instance is gone\n", stagedLabel(rec), row.handle)
	}
	record := ""
	if present {
		var err error
		// What was left behind since the session's removal recorded the rest.
		if record, err = removalpass.RecordLeftoversLetGo(d.root, rec.InstancePath, removalpass.LetGoNotIn(d.letGo, d.recorded)); err != nil {
			return removalpass.FailedWhy("its session is gone, but its instance was kept, so its record stays: " + removal.ScrubEvidence(err.Error(), 400))
		}
	}
	fmt.Fprintf(d.out, "niwa watch: discarding %s (handle %s): discarded by niwa watch discard\n", stagedLabel(rec), row.handle)
	if unrecorded {
		d.noteLeftJobDirs(rec)
	}
	if present {
		draft := discardedDraft(rec)
		testhook.RemovalBeforeDelete(rec.InstancePath)
		if err := destroyInstanceFunc(rec.InstancePath); err != nil {
			// The rule has just found no process left in the instance.
			if d.sessionEnded {
				removeLaunchSettings(rec.InstancePath)
			}
			// An instance that is already gone is what the destroy was for,
			// whatever the destroy says about it.
			if _, statErr := os.Lstat(rec.InstancePath); !errors.Is(statErr, fs.ErrNotExist) {
				var started *workspace.RemovalStartedError
				if !errors.As(err, &started) {
					takeBackRemovalRecord(d.out, d.root, record)
				}
				return removalpass.FailedWhy("its session is gone, but its instance couldn't be destroyed, so its record stays: " + removal.ScrubEvidence(err.Error(), 400))
			}
		}
		if len(draft) > 0 {
			fmt.Fprintf(d.out, "niwa watch: removed review draft %s with the instance of %s (handle %s)\n", watch.DefaultDraftRelPath, stagedLabel(rec), row.handle)
		}
		if len(d.edited) > 0 {
			fmt.Fprintf(d.out, "niwa watch: removed edited settings files %s with the instance of %s (handle %s)\n", editedList(d.edited), stagedLabel(rec), row.handle)
		}
	}

	d.step = clidoc.DiscardStepMapping
	if err := removeReviewMapping(d.root, rec); err != nil {
		return removalpass.FailedWhy("its session and instance are gone, but its session mapping couldn't be deleted, so its record stays: " + removal.ScrubEvidence(err.Error(), 400))
	}

	d.step = clidoc.DiscardStepRecord
	if err := deleteStagedRecordFunc(d.root, row.handle); err != nil {
		return removalpass.FailedWhy("its session and instance are gone, but its staged record couldn't be deleted: " + removal.ScrubEvidence(err.Error(), 400))
	}
	older.settle(d.out, d.root, rec)
	reapDiscardedReview(d.onReap, d.root, rec)
	if d.src.Name == watch.SourceDocuments {
		// The record is gone and no decision was recorded, so nothing in the
		// store is worth keeping.
		if err := store.Remove(); err != nil {
			fmt.Fprintf(d.out, "niwa watch: warning: could not remove the koto store of %s (handle %s): %v\n", stagedLabel(rec), row.handle, err)
		}
	}
	return removalpass.KeepWhy{}
}

// handledByLaterReview reports whether rec's review has ended and its pull
// request is recorded as handled at another commit than the one rec was last
// given. A review whose instance was kept can stay on record while a pass
// stages the pull request again at a new commit, and recording the ended
// review's own head then would have that commit staged a second time. It is
// false for a live review, whose head is the last one a pass saw, and for a
// record that names no commit it was given.
func handledByLaterReview(root string, rec watch.StagedRecord) (bool, error) {
	if rec.DispatchedSHA == "" || stagedInstanceLiveFunc(defaultJobsDir(), rec.InstancePath) {
		return false, nil
	}
	handled, err := watch.LoadHandledSet(root)
	if err != nil {
		return false, err
	}
	at := handled[watch.HandledIdentity(rec.Owner, rec.Repo, rec.Number)]
	return at != "" && at != rec.DispatchedSHA, nil
}

// discardedDraft is the review's draft as a path the person discards with the
// instance, or nil when there is none.
//
// The draft is the review flow's output, at the one path niwa names in the
// review's prompt. The person asked to discard the review, discard's list
// names a draft that holds anything, and discard names the draft once it is
// removed, with --yes too. So a regular file at that path goes with the
// instance. A link there, or anything else that isn't a regular file, is
// judged like any other file and keeps the instance. A document session has no
// review draft, so its record never names one. An empty draft goes too: the
// list doesn't name it, but it holds nothing to lose.
func discardedDraft(rec watch.StagedRecord) []string {
	if rec.IsDocument() || !reviewDraftFile(rec) {
		return nil
	}
	return []string{watch.DefaultDraftRelPath}
}

// keptBeforeRemoval asks the removal rule about the review, its session's job
// directory included, while nothing has been removed yet. It returns why the
// rule keeps the review, or why it couldn't be asked, which keeps too.
//
// Only the liveness check is left out: discard is about to stop the session,
// so the session and its processes in the instance would keep every review
// that is still running. The whole rule is asked again once they are gone.
// Another session running in the instance does keep it (otherSessionsWhy).
//
// The rule has nothing to judge once the instance is gone, as when another
// command removed it while discard waited for an answer. A job directory still
// there would then go to claude rm unjudged, so it keeps the review.
//
// A jobs root that can't be listed reads to the rule as a session with no job
// directory, so it is listed here first and keeps when it can't be. One that
// doesn't exist holds no job directory.
func (d *discarder) keptBeforeRemoval(rec watch.StagedRecord) removalpass.KeepWhy {
	jobsRoot, err := passJobsRoot()
	if err != nil {
		return removalpass.FailedWhy("the removal rule couldn't be asked: " + removal.ScrubEvidence(removalpass.JobsRootReason(err), 400))
	}
	if _, err := os.ReadDir(jobsRoot); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return removalpass.FailedWhy("the removal rule couldn't be asked: the jobs root can't be listed: " + removal.ScrubEvidence(err.Error(), 400))
	}
	if _, err := os.Lstat(rec.InstancePath); errors.Is(err, fs.ErrNotExist) && removalpass.JobDirFor(jobsRoot, rec.SessionID) != "" {
		named, wayOut := sessionsAtStake(d.root, rec.InstancePath, []removalpass.ClaudeSessionRow{{ID: rec.ShortID, SessionID: rec.SessionID}})
		return removalpass.FailedWhy("its instance is gone, so the removal rule can't judge its session's job directory with it, and Claude Code's removal would delete that directory: " +
			named + "; " + wayOut + ", and the next pass removes the record")
	}
	if why := d.otherSessionsWhy(rec); why.Reason != "" {
		return why
	}
	// A review with no session id has no session to stop, so anything live in
	// the instance isn't discard's to end, and the liveness check counts.
	return d.ruleKeeps(rec, removal.LivenessGone, withoutSessionID(rec))
}

// unusableSessionWhy is why a record whose session id or short id niwa can't
// use keeps its session, and what to do about the sessions Claude Code lists
// in its instance.
func (d *discarder) unusableSessionWhy(rec watch.StagedRecord) string {
	reason := noSessionID
	switch {
	case workspace.ValidSessionID(rec.SessionID):
		reason = "its record holds no short id niwa can use"
	case rec.SessionID != "":
		reason = "its record holds a session id niwa can't use"
	}
	reason += ", so niwa can't stop or remove its Claude Code session"
	sessions, unread := sessionsInReview(d.ctx, rec)
	if unread != "" {
		return reason + "; " + unread
	}
	after := "the next pass removes the record"
	if !workspace.ValidSessionID(rec.SessionID) && !instanceGone(rec.InstancePath) {
		after = "once nobody uses that session, run " + removalpass.ForceDestroyStep(rec.InstancePath) + "; the next pass then removes the record"
	}
	if len(sessions) == 0 {
		return reason + "; Claude Code lists none in its instance; " + after
	}
	named, wayOut := sessionsAtStake(d.root, rec.InstancePath, sessions)
	return reason + "; Claude Code lists in its instance: " + named + "; " + wayOut + "; " + after
}

// instanceLiveness is whether a Claude Code job runs in the review's instance.
// A review whose record holds no session id gets here only with no session
// listed in its instance; the job directory of one that ran there is left
// alone and doesn't count, and the rule still lists the processes there.
func instanceLiveness(rec watch.StagedRecord) removal.Liveness {
	if !withoutSessionID(rec) && stagedInstanceLiveFunc(defaultJobsDir(), rec.InstancePath) {
		return removal.LivenessLive
	}
	return removal.LivenessGone
}

// keptAfterSession asks the whole removal rule, liveness included, about the
// review's instance once its session is gone, and returns why the rule keeps
// it.
func (d *discarder) keptAfterSession(rec watch.StagedRecord) removalpass.KeepWhy {
	if why := d.otherSessionsWhy(rec); why.Reason != "" {
		return why
	}
	return d.ruleKeeps(rec, instanceLiveness(rec), true)
}

// ruleKeeps asks the removal rule about the review with the liveness given,
// the draft and the edited settings files the person discards left out, and
// the session's build cache with them, and returns why the rule keeps it or
// couldn't be asked. The rule's liveness check counts only when countLiveness
// is set. Who has the session open is asked apart, last (settle), so here only
// a registered hold counts.
func (d *discarder) ruleKeeps(rec watch.StagedRecord, live removal.Liveness, countLiveness bool) removalpass.KeepWhy {
	u := rollbackUnit{
		InstancePath:   rec.InstancePath,
		Liveness:       live,
		Discarded:      append(discardedDraft(rec), d.edited...),
		DiscardedDirs:  []string{watch.BuildCacheRelDir},
		RegisteredOnly: true,
	}
	if ids := recordSessionIDs(rec); len(ids) == 1 {
		u.SessionID = ids[0]
	}
	verdict, unasked := judgeByRule(d.root, u)
	if unasked != "" {
		return removalpass.FailedWhy("the removal rule couldn't be asked: " + removal.ScrubEvidence(unasked, 400))
	}
	d.letGo = verdict.LetGo
	if verdict.Kind == removal.Reap {
		return removalpass.KeepWhy{}
	}
	if !countLiveness {
		verdict.Checks = slices.DeleteFunc(verdict.Checks, func(c removal.Check) bool { return c.Name == removal.CheckLiveness })
		if len(verdict.Checks) == 0 {
			return removalpass.KeepWhy{}
		}
	}
	var lines []string
	for _, k := range removalpass.KeptUnitLines("", verdict) {
		lines = append(lines, removalpass.KeptCheckLine(k.Check))
	}
	// The kind is Keep, or KeepAndTrim, whose trim discard never runs.
	return removalpass.KeepWhy{Reason: strings.Join(lines, "; "), Answer: removalpass.VerdictAnswer(verdict)}
}

// removeSession stops the review's Claude Code session when it is running and
// removes it from the agent view, never with the option that discards unpushed
// work. What the session's processes wrote since the rule was asked is judged
// again right before the removal, once they are gone (settleBeforeRm). One that
// left the listing on its own has nothing left to stop or remove, and no claude
// rm runs for it. It returns why the session was kept, or "".
//
// A session another program has open is kept, with its instance: the listing
// is asked before the stop and again after it, since the program's row says
// nothing on its own while the review's own job runs.
func (d *discarder) removeSession(rec watch.StagedRecord) removalpass.KeepWhy {
	rows, err := removalpass.ListClaudeSessionsFunc(d.ctx)
	if err != nil {
		return removalpass.FailedWhy("Claude Code's sessions could not be listed: " + removal.ScrubEvidence(err.Error(), 400))
	}
	if sessionOpenElsewhere(rows, rec.SessionID, rec.ShortID) {
		return discardOpenElsewhere(rows, rec, "")
	}
	row, listed := findSessionRow(rows, rec.SessionID)
	if !listed {
		return removalpass.KeepWhy{}
	}
	if row.ID != rec.ShortID {
		return removalpass.HeldWhy(fmt.Sprintf("Claude Code lists its session under %s, not %s", safeText(row.ID), rec.ShortID))
	}
	running := row.Running()
	if running {
		d.noteWorker(row.PID)
		if err := stopSessionFunc(d.ctx, rec.ShortID); err != nil {
			return removalpass.FailedWhy("Claude Code's stop of " + rec.ShortID + " failed: " + removal.ScrubEvidence(err.Error(), 400))
		}
		stopped := waitSessionStopped(d.ctx, listJobRow(rec.SessionID, rec.ShortID), rec.SessionID, rec.ShortID, retaskSettleBound, retaskSettlePoll)
		if stopped == waitTimedOut {
			return removalpass.HeldWhy("its session didn't stop after Claude Code's stop of " + rec.ShortID)
		}
		rows, err := removalpass.ListClaudeSessionsFunc(d.ctx)
		if err != nil {
			d.noteLeftStopped(rec)
			return removalpass.FailedWhy("Claude Code's sessions could not be listed again after the stop: " + removal.ScrubEvidence(err.Error(), 400))
		}
		if sessionOpenElsewhere(rows, rec.SessionID, rec.ShortID) {
			d.noteLeftStopped(rec)
			return discardOpenElsewhere(rows, rec, "; niwa had already stopped the session's background job, and the session is still open in the other program")
		}
		if stopped == waitGone {
			d.sessionEnded = true
			return removalpass.KeepWhy{}
		}
	}
	if why := d.settleBeforeRm(rec, running); why.Reason != "" {
		d.noteLeftStopped(rec)
		return why
	}
	// All of it, the instance's too: claude rm can delete a worktree there.
	record, err := removalpass.RecordLeftoversLetGo(d.root, rec.InstancePath, d.letGo)
	if err != nil {
		d.noteLeftStopped(rec)
		return removalpass.FailedWhy(removal.ScrubEvidence(err.Error(), 400))
	}
	d.recorded = d.letGo
	out, err := removalpass.RemoveClaudeSessionFunc(removalpass.WithRemovalSession(d.ctx, rec.SessionID), rec.ShortID)
	if err == nil {
		d.sessionEnded = true
		return removalpass.KeepWhy{}
	}
	d.noteLeftStopped(rec)
	if !removalpass.ClaudeRmNeverRan(err) {
		// It may have run, so what the record lists may be gone: it stays.
		return removalpass.HeldWhy("Claude Code's removal refused it: " + removal.ScrubEvidence(removalpass.FirstLine(out, err), 400))
	}
	takeBackRemovalRecord(d.out, d.root, record)
	var ve *removal.VetError
	if !errors.As(err, &ve) {
		return removalpass.HeldWhy("niwa didn't start Claude Code's removal: " + removal.ScrubEvidence(err.Error(), 400))
	}
	// niwa's own check refused the job directory.
	reason := "niwa's check before Claude Code's removal refused it: " + removal.ScrubEvidence(err.Error(), 400)
	if p := removal.VetWritablePath(err); p != "" {
		// The fix is named once for every review it applies to, after the
		// summary.
		if !slices.Contains(d.writable, p) {
			d.writable = append(d.writable, p)
		}
		return removalpass.KeepWhy{Reason: reason, Answer: removalpass.VetAnswer(err)}
	}
	// By hand: niwa cleanup refuses a review's session.
	return removalpass.KeepWhy{Reason: reason + removalpass.RemedySentence(removal.VetRemedyByHand(err)), Answer: removalpass.VetAnswer(err)}
}

// discardOpenElsewhere is why discard keeps a review whose session another
// program has open by the listing rows. after says what discard had already done
// to it.
func discardOpenElsewhere(rows []removalpass.ClaudeSessionRow, rec watch.StagedRecord, after string) removalpass.KeepWhy {
	who := "another program"
	for _, r := range rows {
		if r.SessionID == rec.SessionID && r.PID > 0 {
			who = fmt.Sprintf("another program (process %d)", r.PID)
		}
	}
	return removalpass.HeldWhy(retaskOpenElsewhere + ": " + who + " has its session open" + after + "; close it in that program, then run discard again")
}

// noteLeftStopped records a session discard leaves stopped, for report.
func (d *discarder) noteLeftStopped(rec watch.StagedRecord) {
	d.leftStopped = append(d.leftStopped, safeText(rec.ShortID)+" ("+safeText(watch.RequestIdentity(rec))+")")
}

// report prints, after discard's summary, the sessions it left stopped and
// the one command that clears group and other write from every job
// directory niwa's check refused for it.
func (d *discarder) report() {
	if len(d.leftStopped) > 0 {
		fmt.Fprintf(d.out, "niwa watch: left stopped, still listed in Claude Code's agent view: %s\n", strings.Join(d.leftStopped, ", "))
	}
	if len(d.writable) > 0 {
		paths := make([]string, len(d.writable))
		for i, p := range d.writable {
			paths[i] = removal.ShellWord(removal.StripControls(removal.StripBidi(p)))
		}
		fmt.Fprintf(d.out, "niwa watch: %s %s\n",
			removal.WritableWhy, removal.WritableWayOut(strings.Join(paths, " ")))
	}
}
