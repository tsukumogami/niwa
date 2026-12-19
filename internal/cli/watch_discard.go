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

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/watch/scheduler"
	"github.com/tsukumogami/niwa/internal/workspace"
)

var (
	watchDiscardSource string
	watchDiscardYes    bool
)

func init() {
	watchDiscardCmd.Flags().StringVar(&watchDiscardSource, "source", "", "the source whose staged sessions to discard (github or documents)")
	watchDiscardCmd.Flags().BoolVar(&watchDiscardYes, "yes", false, "discard without asking")
	_ = watchDiscardCmd.MarkFlagRequired("source")
	watchCmd.AddCommand(watchDiscardCmd)
}

// watchDiscardCmd removes every staged review from one source in one
// confirmed action. It never forces a removal: each review goes through the
// pre-removal check, Claude Code's own stop and removal, and niwa's removal
// rule, and a review any of them keeps stays staged.
var watchDiscardCmd = &cobra.Command{
	Use:   "discard --source <name> [--yes]",
	Short: "Discard every staged review from one source",
	Long: `Discard every staged review from one source in this workspace. For each
review, in the order niwa watch staged shows, discard runs the workspace's
pre-removal check, asks niwa's removal rule about the instance and the
session's job directory, stops the review's Claude Code session, removes it
from the agent view, waits up to 10 seconds for the session's own processes (its
hooks, proved by the session id in their environment) to leave the
instance, destroys its instance and deletes its staged record. Discard
never waits for or stops any other process; one in the instance keeps it,
with a line saying why.

Nothing is forced. A review the pre-removal check or the removal rule keeps,
whose session Claude Code won't stop or remove, whose record holds no
session id, whose instance can't be destroyed, or whose instance another
niwa command is acting on is reported with the reason and stays staged, and
discard goes on to the rest. It exits 1 if any review was kept. claude rm is
never asked to discard unpushed work.

The rule is asked before the session is touched, so unpushed work in the
instance or in the session's job directory keeps the whole review. It is
asked again after the stop, and once more when the session is gone. If only
that last time keeps the instance, for a process still running in it, say,
the record is still deleted and the review is reported as removed with its
instance kept.

Discard lists the reviews and asks once at a terminal, naming any that hold
a review draft or whose session is waiting on a person. --yes skips the
question; with neither a terminal nor --yes it refuses and changes nothing.

A discarded pull request stays recorded at the head it was staged against,
so the next pass doesn't stage it again until it gets a new head.

--source documents discards staged document sessions the same way, and
removes each one's koto store with its record. It leaves one that was
decided untouched, and the next pass cleans it up by its outcome. Whether a
session recorded a decision can only be read once it has stopped, so discard
stops and removes the session first; when the store then holds a decision,
or can't be read, discard keeps the record, instance and koto store, and
niwa watch decide finishes a recorded decision. A discarded document stays
recorded as staged, so the next pass doesn't stage it again.

Discard takes the workspace's pass lock, waiting up to 60 seconds for a
running pass, and exits 1 naming the pass if it still runs.`,
	Args: cobra.NoArgs,
	RunE: runWatchDiscard,
}

// discardRow is one staged review discard acts on, with what the listing says
// about it.
type discardRow struct {
	handle string
	rec    watch.StagedRecord
	reason string
	// refused is why the path checks refused the record before anything was
	// removed; empty when they passed.
	refused string
}

func runWatchDiscard(cmd *cobra.Command, _ []string) error {
	src, ok := watch.LookupSource(watchDiscardSource)
	if !ok {
		return fmt.Errorf("niwa watch discard: unknown source %q; the registered sources are %s",
			safeText(watchDiscardSource), strings.Join(watch.SourceNames(), ", "))
	}
	ws, release, err := lockWatchWorkspace("discard")
	if err != nil {
		var lt *scheduler.LockTimeoutError
		if errors.As(err, &lt) {
			return fmt.Errorf("%w; nothing was discarded", err)
		}
		return err
	}
	defer release()
	out := cmd.OutOrStdout()

	recs, unsafe, err := loadDiscardRecords(ws.root, cmd.ErrOrStderr())
	if err != nil {
		return fmt.Errorf("niwa watch discard: could not check: reading staged records: %w; nothing was discarded", err)
	}
	for _, h := range unsafe {
		fmt.Fprintf(out, "niwa watch: kept staged record %s: %s: its handle isn't one niwa will use, so discard won't read or remove it\n", safeText(h), keptWord(clidoc.AnswerHeld))
	}
	ranked := watch.Order(watch.RecordsOf(recs, src.Name))
	if len(ranked) == 0 {
		fmt.Fprintf(out, "niwa watch: nothing staged from %s\n", src.Name)
		if len(unsafe) > 0 {
			return fmt.Errorf("niwa watch discard: %d staged records were kept (%d held, 0 could not check); each is named above with the reason", len(unsafe), len(unsafe))
		}
		return nil
	}

	instances, err := workspaceInstanceSet(ws.root)
	if err != nil {
		return fmt.Errorf("niwa watch discard: could not check: listing the workspace's instances: %w; nothing was discarded", err)
	}
	rows := make([]discardRow, 0, len(ranked))
	acting := 0
	for _, r := range ranked {
		row := discardRow{handle: r.Record.Handle, rec: r.Record, reason: r.Reason, refused: discardPathRefusal(r.Record, instances)}
		if row.refused == "" {
			acting++
		}
		rows = append(rows, row)
	}

	printDiscardList(out, src.Name, rows)
	if acting > 0 && !watchDiscardYes {
		if !IsStdinTTY() {
			return fmt.Errorf("niwa watch discard: there's no terminal to ask on; run it again with --yes to discard without asking. Nothing was discarded")
		}
		yes, err := ReadConfirmation(fmt.Sprintf("Discard these %d %s? Type yes to go on: ", acting, discardNoun(src.Name, true)), "yes", cmd.InOrStdin(), out)
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("niwa watch discard: reading the answer: %w; nothing was discarded", err)
		}
		if !yes {
			fmt.Fprintln(out, "niwa watch: nothing was discarded")
			return nil
		}
	}

	cc := newClaudeCalls(ws.root)
	defer cc.close()
	ctx := withClaudeCalls(cmd.Context(), cc)
	d := &discarder{
		ctx:    ctx,
		out:    out,
		root:   ws.root,
		src:    src,
		gate:   newRemovalGate(ws.root, removeStepWatchDiscard, out),
		onReap: newOnReapStep(ws.root, out),
	}
	removed, kept, heldN, failedN := 0, len(unsafe), len(unsafe), 0
	count := func(answer string) {
		kept++
		if answer == clidoc.AnswerCouldNotCheck {
			failedN++
		} else {
			heldN++
		}
	}
	for _, row := range rows {
		if row.refused != "" {
			// A path outside the workspace's instances, or a handle niwa
			// won't use, is something found.
			fmt.Fprintf(out, "niwa watch: kept %s for %s (handle %s): %s: %s\n", discardNoun(src.Name, false), safeText(watch.RequestIdentity(row.rec)), safeText(row.handle), keptWord(clidoc.AnswerHeld), row.refused)
			count(clidoc.AnswerHeld)
			continue
		}
		if why := d.discardWhy(row); why.Reason != "" {
			fmt.Fprintf(out, "niwa watch: kept %s for %s (handle %s): %s: %s\n", discardNoun(src.Name, false), safeText(watch.RequestIdentity(row.rec)), row.handle, keptWord(why.Answer), why.Reason)
			count(why.Answer)
			continue
		}
		removed++
	}
	fmt.Fprintf(out, "niwa watch: discarded %d of %d %s from %s\n", removed, len(rows), discardNoun(src.Name, true), src.Name)
	d.report()
	if kept > 0 {
		return fmt.Errorf("niwa watch discard: %d %s were kept (%d held, %d could not check); each is named above with the reason", kept, discardNoun(src.Name, true), heldN, failedN)
	}
	return nil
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
// so discard can report each as kept rather than skip it. A record that fails
// to load is skipped with one line on errOut.
func loadDiscardRecords(root string, errOut io.Writer) (recs []watch.StagedRecord, unsafe []string, err error) {
	handles, err := watch.ListStagedHandles(root)
	if err != nil {
		return nil, nil, err
	}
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
		// list takes it.
		rec.Handle = h
		recs = append(recs, rec)
	}
	return recs, unsafe, nil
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
func discardPathRefusal(rec watch.StagedRecord, instances map[string]bool) string {
	if !watch.IsSafeHandle(rec.Handle) {
		return "its handle isn't one niwa will use"
	}
	if rec.InstancePath == "" || !filepath.IsAbs(rec.InstancePath) || !instances[workspace.CanonicalPath(rec.InstancePath)] {
		return "its instance path isn't one of this workspace's instances"
	}
	return ""
}

// printDiscardList prints what discard is about to act on, in order, with a
// note for each review that holds a draft or a waiting session and for each
// the path checks refused.
func printDiscardList(out io.Writer, source string, rows []discardRow) {
	fmt.Fprintf(out, "niwa watch: %d %s from %s, in the order niwa watch staged shows:\n", len(rows), discardNoun(source, true), source)
	jobsDir := defaultJobsDir()
	for _, row := range rows {
		var notes []string
		if row.refused != "" {
			notes = append(notes, "refused: "+row.refused)
		} else {
			if !row.rec.IsDocument() && hasReviewDraft(row.rec) {
				notes = append(notes, "has an unsubmitted review draft")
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
	gate   *removalGate
	onReap *onReapStep

	// leftStopped is each session discard stopped, or found stopped, and
	// didn't remove from the agent view, by short id and review.
	leftStopped []string
	// writable is each directory niwa's check refused for group or other
	// write, in the order met.
	writable []string
}

// discard removes one staged review or document session, in order: the
// instance lock, a document record's checks (not decided, its own koto
// store), the session id, the pre-removal check, the removal rule without its
// liveness check, claude stop and claude rm (with the rule asked again between
// them), for a document the decision read on the stopped session, then the teardown
// a pass gives a request whose session is gone, and for a document the koto
// store's removal. It returns why the request was kept, or "" once its
// record is gone. A document kept at the decision read has already lost its
// session.
func (d *discarder) discard(row discardRow) string { return d.discardWhy(row).Reason }

// discardWhy is discard with the answer its keep gives: held for something
// found (a decision recorded, a session still running, a record that names
// the wrong store, a gate's refusal with a reason), could-not-check for a
// read, a lock or a step that couldn't finish.
func (d *discarder) discardWhy(row discardRow) keepWhy {
	rec := row.rec
	release, err := takeInstanceLock(rec.InstancePath, "watch discard")
	if err != nil {
		return failedWhy(instanceLockReason(err))
	}
	defer release()

	// A document session's record is checked before anything is removed: a
	// decided one is pruned by its outcome (an accepted draft's instance is
	// where its decider publishes from), and an undecided one must name the
	// koto store niwa names for its handle.
	var store watch.KotoStore
	var home string
	if d.src.Name == watch.SourceDocuments {
		if !rec.IsDocument() {
			return heldWhy("its record names the documents source but isn't a document session's")
		}
		if rec.Decided != nil {
			return heldWhy("it was decided; the next pass cleans it up by its outcome")
		}
		var ok bool
		if home, store, ok = documentStoreFor(d.root, row.handle, rec); !ok {
			return heldWhy("its record names koto store " + safeText(rec.KotoRoot) + ", not the one niwa names for the handle")
		}
	}
	if d.src.DiscardsSession && (!workspace.ValidSessionID(rec.SessionID) || !watch.IsSafeHandle(rec.ShortID)) {
		return failedWhy("its record holds no session id, so niwa can't stop or remove its Claude Code session; dismiss it in claude agents, and the next pass removes the record")
	}
	if allowed, reason := d.gate.check(rec.InstancePath, recordSessionIDs(rec)); !allowed {
		return keepWhy{Reason: reason, Answer: gateAnswerOf(d.gate)}
	}
	if d.src.DiscardsSession {
		// claude rm deletes the session's job directory, which the rule
		// judges with the instance, so the rule is asked before the session
		// is touched. A review it keeps is left whole.
		if why := d.keptBeforeRemoval(rec); why.Reason != "" {
			return why
		}
		if why := d.removeSession(rec); why.Reason != "" {
			return why
		}
	}
	if d.src.Name == watch.SourceDocuments {
		// The session is stopped, so nothing writes the store now. A
		// decision it recorded before it stopped is kept for niwa watch
		// decide, as a pass keeps it.
		listed, holds, why := pruneReadDecided(d.ctx, home, d.root, store, rec.StagedSession)
		switch holds {
		case decidedHoldsUnknown:
			return failedWhy("its session is stopped, but whether " + store.Decided() + " holds a decision can't be read (" + watch.SanitizeErrorLine(why) + ")")
		case decidedHoldsDecision:
			return heldWhy("its session, now stopped and removed, recorded decision " + safeText(listed.ID) + "; run niwa watch decide " + row.handle + " to finish it")
		}
	}
	// The session is stopped, but a hook it started can still be finishing
	// in the instance, and the rule keeps an instance any live process sits
	// in. Discard waits a short, fixed time for the session's own processes,
	// proved by the session id in their environment, before it asks the
	// whole rule. It stops nothing, and the rule is asked the same way after.
	if d.src.DiscardsSession {
		d.waitDiscardedSessionHooks(stagedLabel(rec), row.handle, rec.InstancePath, recordSessionIDs(rec))
	}
	// A person asked for this removal, so a review instance's pull-request
	// clone is left out of the rule as niwa destroy leaves it out.
	discarded := discardedDraft(rec)
	removed, err := teardownStagedRecord(d.out, d.root, row.handle, rec, "discarded by niwa watch discard",
		stagedTeardown{Discarded: discarded, KeepOnDestroyError: true})
	if err != nil {
		return failedWhy("its session is gone, but its instance couldn't be destroyed, so its record stays: " + removal.ScrubEvidence(err.Error(), 400))
	}
	if removed {
		if len(discarded) > 0 {
			fmt.Fprintf(d.out, "niwa watch: removed review draft %s with the instance of %s (handle %s)\n", watch.DefaultDraftRelPath, stagedLabel(rec), row.handle)
		}
		reapDiscardedReview(d.onReap, d.root, rec)
	}
	if handles, err := watch.ListStagedHandles(d.root); err != nil || slices.Contains(handles, row.handle) {
		return failedWhy("its session and instance are gone, but its staged record couldn't be deleted")
	}
	if d.src.Name == watch.SourceDocuments {
		// The record is gone and no decision was recorded, so nothing in the
		// store is worth keeping.
		if err := store.Remove(); err != nil {
			fmt.Fprintf(d.out, "niwa watch: warning: could not remove the koto store of %s (handle %s): %v\n", stagedLabel(rec), row.handle, err)
		}
	}
	return keepWhy{}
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
//
// The rule has nothing to judge once the instance is gone, as when another
// command removed it while discard waited for an answer. A job directory still
// there would then go to claude rm unjudged, so it keeps the review.
//
// A jobs root that can't be listed reads to the rule as a session with no job
// directory, so it is listed here first and keeps when it can't be. One that
// doesn't exist holds no job directory.
func (d *discarder) keptBeforeRemoval(rec watch.StagedRecord) keepWhy {
	jobsRoot, err := passJobsRoot()
	if err != nil {
		return failedWhy("the removal rule couldn't be asked: " + removal.ScrubEvidence(jobsRootReason(err), 400))
	}
	if _, err := os.ReadDir(jobsRoot); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return failedWhy("the removal rule couldn't be asked: the jobs root can't be listed: " + removal.ScrubEvidence(err.Error(), 400))
	}
	if _, err := os.Lstat(rec.InstancePath); errors.Is(err, fs.ErrNotExist) && jobDirFor(jobsRoot, rec.SessionID) != "" {
		return failedWhy("its instance is gone, so the removal rule can't judge its session's job directory, which claude rm would delete; " +
			"keep what you want from that directory, then dismiss the session in claude agents, and the next pass removes the record")
	}
	verdict, unasked := judgeByRule(d.root, rollbackUnit{
		InstancePath: rec.InstancePath,
		Liveness:     removal.LivenessGone,
		SessionID:    rec.SessionID,
		Discarded:    discardedDraft(rec),
	})
	if unasked != "" {
		return failedWhy("the removal rule couldn't be asked: " + removal.ScrubEvidence(unasked, 400))
	}
	verdict.Checks = slices.DeleteFunc(verdict.Checks, func(c removal.Check) bool { return c.Name == removal.CheckLiveness })
	if len(verdict.Checks) == 0 {
		return keepWhy{}
	}
	var lines []string
	for _, k := range keptUnitLines("", verdict) {
		lines = append(lines, keptCheckLine(k.Check))
	}
	// A verdict that keeps for liveness alone was handled above, so the kind
	// is Keep, or KeepAndTrim, whose trim discard never runs.
	return keepWhy{Reason: strings.Join(lines, "; "), Answer: verdictAnswer(verdict)}
}

// removeSession stops the review's Claude Code session when it is running and
// removes it from the agent view, never with the option that discards unpushed
// work. A session that was running could have written work since the rule was
// asked, so the rule is asked again between the two. A session Claude Code no
// longer lists has nothing left to stop or remove. It returns why the session
// was kept, or "".
func (d *discarder) removeSession(rec watch.StagedRecord) keepWhy {
	rows, err := listClaudeSessionsFunc(d.ctx)
	if err != nil {
		return failedWhy("Claude Code's sessions could not be listed: " + removal.ScrubEvidence(err.Error(), 400))
	}
	row, listed := findSessionRow(rows, rec.SessionID)
	if !listed {
		return keepWhy{}
	}
	if row.ID != rec.ShortID {
		return heldWhy(fmt.Sprintf("Claude Code lists its session under %s, not %s", safeText(row.ID), rec.ShortID))
	}
	if row.running() {
		if err := stopSessionFunc(d.ctx, rec.ShortID); err != nil {
			return failedWhy("claude stop " + rec.ShortID + " failed: " + removal.ScrubEvidence(err.Error(), 400))
		}
		list := func(ctx context.Context) ([]claudeSessionRow, error) { return listClaudeSessionsFunc(ctx) }
		switch waitSessionStopped(d.ctx, list, rec.SessionID, rec.ShortID, retaskSettleBound, retaskSettlePoll) {
		case waitTimedOut:
			return heldWhy("its session didn't stop after claude stop " + rec.ShortID)
		case waitGone:
			return keepWhy{}
		}
		if why := d.keptBeforeRemoval(rec); why.Reason != "" {
			d.noteLeftStopped(rec)
			return why
		}
	}
	out, err := removeClaudeSessionFunc(withRemovalSession(d.ctx, rec.SessionID), rec.ShortID)
	if err == nil {
		return keepWhy{}
	}
	d.noteLeftStopped(rec)
	var ve *removal.VetError
	if !errors.As(err, &ve) {
		return heldWhy("claude rm refused it: " + removal.ScrubEvidence(firstLine(out, err), 400))
	}
	// niwa's own check refused the job directory before claude rm ran.
	reason := "niwa's check before claude rm refused it: " + removal.ScrubEvidence(err.Error(), 400)
	if p := removal.VetWritablePath(err); p != "" {
		// The fix is named once for every review it applies to, after the
		// summary.
		if !slices.Contains(d.writable, p) {
			d.writable = append(d.writable, p)
		}
		return keepWhy{Reason: reason, Answer: vetAnswer(err)}
	}
	return keepWhy{Reason: reason + vetRemedy(err), Answer: vetAnswer(err)}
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
		fmt.Fprintf(d.out, "niwa watch: left stopped, still listed in claude agents: %s\n", strings.Join(d.leftStopped, ", "))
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
