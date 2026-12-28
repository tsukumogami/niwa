package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// saveStagedRecordFunc is the seam over watch.SaveStagedRecord for the
// continuation's two writes (the pending marker and the outcome), so a test
// can fail a write or check that it happens under the instance lock.
var saveStagedRecordFunc = watch.SaveStagedRecord

// watch's own state words for a continuation it defers. Each names one
// refusal of watch's hooks; the core's refusals keep the core's words.
const (
	watchDeferLiveness       = "liveness"
	watchDeferRecordChanged  = "record-changed"
	watchDeferSavedOptions   = "saved-options"
	watchDeferSettingsFile   = "settings-file"
	watchDeferReviewSettings = "review-settings"
	watchDeferSettingsDigest = "settings-digest"
	watchDeferMissingDigest  = "missing-digest"
	watchDeferMarkerWrite    = "marker-write"
	// The review's draft is there but can't be read, so the delivery
	// couldn't record what the resumed turn was given.
	watchDeferDraftUnreadable = "draft-unreadable"
	// The PR's new head didn't advance from the dispatched one: it was
	// rewound behind it, or force-pushed or rebased off it.
	watchDeferStaleHead = "stale-head"
	// The compare that would show the new head advanced from the dispatched
	// one failed, so the pass can't tell.
	watchDeferUnconfirmedHead = "unconfirmed-head"
)

// watchDeferError is a refusal by one of watch's continuation hooks. It is not
// a *workerRefusal, so the core hands it back unchanged and continueReview can
// tell a gate refusal (a defer line, no pass error) from a real failure. The
// reason names paths, flags and state words only, never file content, a
// settings value or an environment value.
type watchDeferError struct {
	State, Reason string
}

func (e *watchDeferError) Error() string { return e.State + ": " + e.Reason }

func watchDefer(state, format string, args ...any) error {
	return &watchDeferError{State: state, Reason: fmt.Sprintf(format, args...)}
}

// watchHaltStates are the core outcomes after the wake ran: the prompt may
// already have been acted on, so the record stays halted and the pass fails
// rather than deferring. watch never reaches the check after the wake that
// gives woke-with-drift (it runs for the CLI only), but the word is listed
// here because it shares the meaning: the wake ran.
var watchHaltStates = map[string]bool{
	retaskCopyStarted:     true,
	retaskCopyLeft:        true,
	retaskCopyKept:        true,
	retaskWakeUnconfirmed: true,
	retaskWokeWithDrift:   true,
}

// watchCoreDeferReasons is watch's own text for each core refusal it defers
// on, so a watch user never reads a retask message. Every core state word but
// the halt words has an entry (TestWatchDeferReasonsCoverCoreStates), and so
// has each word of a standing niwa stop (stop_standing.go) and the word of a
// program's hold. The concurrency entry is replaced by the lock's own reason,
// which names the holder.
var watchCoreDeferReasons = map[string]string{
	retaskUnknownTarget:     "the review session couldn't be found",
	retaskAmbiguousTarget:   "the review session matched more than one session",
	retaskInvalidRecord:     "the staged record's session id, short id or instance path can't be used",
	retaskInstanceGone:      "the review instance is gone; the record is discarded once its session is gone",
	retaskInstanceOccupied:  "something other than the review instance occupies its path",
	retaskTranscriptGone:    "the review session's transcript is gone, so there is nothing to continue",
	retaskTranscriptDirGone: "the review session's transcript belongs to a directory that is gone, so it can't be continued",
	retaskHooksMissing:      "the review session can only be continued in a directory where the workspace's hooks aren't in force",
	retaskDirNotTrusted:     "the review session can only be continued in a directory Claude Code doesn't trust",
	retaskJobEntryGone:      "the review session's job entry is gone; the record is discarded and a fresh review staged on a later pass",
	retaskStateUnknown:      "the review session's state couldn't be read as idle",
	retaskHeldForPerson:     "the review session set a hold to wait on a person",
	retaskHoldUnreadable:    "the review session's hold record can't be read",
	retaskBusy:              "the review session is in the middle of a turn",
	retaskPolicyTightened:   "the permission policy for the review session changed",
	retaskOptionsDrift:      "the options saved with the review session can't be read after the stop",
	retaskStraySession:      "another session is rooted in the review instance",
	retaskOpenElsewhere:     "another program has the review session open; closing it there frees it",
	retaskConcurrency:       "another command or program is acting on the review instance",
	retaskAgentUnsupported:  "the review session's agent can't be woken in place",
	retaskBuildForks: fmt.Sprintf("the installed Claude Code is older than %d.%d.%d, whose wake starts a copy of the session instead of continuing it",
		retaskMinClaudeVersion[0], retaskMinClaudeVersion[1], retaskMinClaudeVersion[2]),
	retaskStopFailed:    "stopping the review session failed; a later pass tries again",
	retaskSettleTimeout: "the review session's stop didn't settle in time; a later pass tries again",
	// The words of a standing niwa stop, which aren't retask's state words.
	retaskStoppedOnPurpose:   "somebody stopped the review session with niwa stop, and nobody has taken it up again since",
	retaskReleaseUnknown:     "somebody stopped the review session with niwa stop, and niwa can't tell whether anybody has taken it up again since",
	retaskStopNoteUnreadable: "the review session's stop note can't be read, so niwa can't tell whether somebody stopped it",
	// A program's hold, whose word isn't retask's either.
	clidoc.ReasonHeldByProgram: "a program that hosts Claude Code holds the review session or its instance, or niwa can't tell whether one does",
}

// watchContinuation is one continuation of a staged review: what continueReview
// read, and the hooks it hands the retask core. The hooks run under the
// instance lock the core holds.
type watchContinuation struct {
	root, token string
	pr          github.PRRef
	// rec is the staged record as the sweep read it, until the marker write
	// replaces it with what is on disk.
	rec  watch.StagedRecord
	inst string // rec.InstancePath, cleaned
	head github.PullHead
	// prContext is the PR's metadata and diff at head, fetched before the
	// stop and written into the instance in preWake.
	prContext watch.PRContext
	sandbox   bool
	stderr    io.Writer

	marked    bool  // the pending marker is on disk
	commitErr error // a record write after PreWake that failed

	// draftBefore is the review's draft as it stood just before the wake:
	// its digest and when it was read. A delivery records these, not a read
	// taken after the wake, so a resumed turn that drafts before the record
	// is written still reads as a new draft.
	draftBeforeDigest string
	draftBeforeAt     time.Time
}

// continueReview continues a live, idle review session at the PR's new head
// in the same session: same session id, same short id, same job entry. It
// hands the session its fixed re-review prompt through the retask core, which
// takes the instance lock, checks the build, classifies the session, stops a
// live one and waits for the stop to settle, wakes it with
// `--bg --resume <id> -- <prompt>` and nothing else, and removes a copy the
// wake started. continueReview takes no lock of its own.
//
// A flagless wake carries no containment on its command line: the session
// re-applies the options it was staged with, and reads its settings from the
// instance at start. So watch's hooks check both before the wake (see preStop
// and preWake), and a pending marker in the staged record makes the outcome
// durable. Any refusal before the wake prints one defer line and returns nil;
// a copy or an unconfirmed wake halts the record and returns an error. The
// sandbox posture is the plan runWatchOnce already resolved fail-closed, so a
// continuation never runs on a host whose sandbox a stage would refuse.
//
// Continue is cap-neutral: it reuses an already-counted live agent.
func continueReview(cmd *cobra.Command, root, _, token string, client *github.APIClient, pr github.PRRef, rec watch.StagedRecord, plan reviewPlan) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	// The ids are validated again before they become arguments of a claude
	// verb; the core checks them a third time.
	if !workspace.ValidSessionID(rec.SessionID) {
		return fmt.Errorf("captured session id is not a valid UUID")
	}
	if !watch.IsSafeHandle(rec.ShortID) {
		return fmt.Errorf("captured short id is unsafe")
	}
	if rec.InstancePath == "" || !filepath.IsAbs(rec.InstancePath) {
		return fmt.Errorf("staged record has no absolute instance path")
	}
	inst := filepath.Clean(rec.InstancePath)

	// The head is looked up before anything is stopped; it is fetched into
	// the clone only after the stop settles (preWake).
	head, err := client.GetPullHead(ctx, pr.Owner, pr.Repo, pr.Number)
	if err != nil {
		return err
	}
	// Only a head that advanced from the one the session was dispatched at
	// continues the session. A head rewound behind it or moved off it by a
	// force-push or rebase leaves the review drafted against history that no
	// longer leads to the head: nothing is stopped or woken, and the record
	// stays at its dispatched head, so the pass's freshness check keeps
	// reporting it stale until its session is gone and a later pass stages a
	// fresh review. A compare that fails defers too, and a later pass asks
	// again. The check reads the same head the wake would use.
	if head.SHA != rec.DispatchedSHA {
		ancestry, err := client.CompareCommits(ctx, pr.Owner, pr.Repo, rec.DispatchedSHA, head.SHA)
		switch {
		case err != nil || ancestry == github.AncestryUnknown:
			fmt.Fprintf(cmd.OutOrStdout(), "niwa watch: deferring continuation of %s/%s#%d: %s: couldn't confirm that the new head %s advanced from the reviewed head %s; a later pass checks again\n",
				pr.Owner, pr.Repo, pr.Number, watchDeferUnconfirmedHead, shortSHA(head.SHA), shortSHA(rec.DispatchedSHA))
			return nil
		case ancestry != github.AncestryAncestor:
			fmt.Fprintf(cmd.OutOrStdout(), "niwa watch: deferring continuation of %s/%s#%d: %s: the new head %s didn't advance from the reviewed head %s, so the review session isn't continued there\n",
				pr.Owner, pr.Repo, pr.Number, watchDeferStaleHead, shortSHA(head.SHA), shortSHA(rec.DispatchedSHA))
			return nil
		}
	}
	// The PR's refreshed metadata and diff are read before anything is
	// stopped, so a GitHub failure is a plain pass error that leaves the
	// session running; they're written into the instance after the stop
	// settles (preWake).
	prContext, err := fetchPRContextFunc(ctx, client, pr, head.SHA)
	if err != nil {
		return err
	}

	wc := &watchContinuation{
		root: root, token: token, pr: pr, rec: rec, inst: inst, head: head,
		prContext: prContext, sandbox: plan.sandbox, stderr: cmd.ErrOrStderr(),
	}
	_, unset := loadDispatchEnvLists(root)
	staged := rec
	v := workerView{
		SessionID:    rec.SessionID,
		ShortID:      rec.ShortID,
		InstancePath: inst,
		Staged:       &staged,
		Root:         root,
		Spec:         claudeLaunchSpec(),
		Unset:        unset,
		// A continuation is withheld the credentials its stage was.
		WithholdCredentials: true,
	}
	res, err := retaskCore(ctx, v, retaskCaller{
		Kind:       retaskCallerWatch,
		Prompt:     watch.BuildResumePrompt(watch.DefaultCloneRelDir, watch.DefaultContextRelDir, watch.DefaultDraftRelPath),
		Target:     wc.prName(),
		PreStop:    wc.preStop,
		PreWake:    wc.preWake,
		PreDeliver: wc.preDeliver,
		PostCommit: wc.postCommit,
	})
	return wc.report(cmd.OutOrStdout(), res, err)
}

func (wc *watchContinuation) prName() string {
	return fmt.Sprintf("%s/%s#%d", wc.pr.Owner, wc.pr.Repo, wc.pr.Number)
}

// report maps the core's answer to watch's own output. The core's own text is
// never printed: it speaks of retask, which a watch user never ran.
func (wc *watchContinuation) report(out io.Writer, res retaskResult, err error) error {
	// A record write after PreWake that failed is a pass error whatever the
	// core answered: the record on disk may still hold the marker.
	if wc.commitErr != nil {
		return wc.commitErr
	}
	if err == nil {
		fmt.Fprintf(out, "niwa watch: continued review for %s (handle %s)%s\n",
			wc.prName(), wc.rec.Handle, reviewWritePosture(wc.sandbox))
		printOpenHint(out, wc.rec.Handle)
		return nil
	}
	var de *watchDeferError
	if errors.As(err, &de) {
		wc.printDefer(out, de.State, de.Reason)
		return nil
	}
	var wr *workerRefusal
	if !errors.As(err, &wr) {
		// The head fetch failed, or something else that isn't a refusal.
		return err
	}
	state := res.State
	if state == "" {
		state = wr.State
	}
	if watchHaltStates[state] {
		return fmt.Errorf("%s: %s", state, wc.haltText(state, res))
	}
	reason, ok := watchCoreDeferReasons[state]
	if state == retaskConcurrency {
		// The lock's reason names the holder or the missing file locking.
		reason = wr.Detail
	}
	if !ok || reason == "" {
		reason = "the continuation was refused"
	}
	if state == "" {
		state = "refused"
	}
	wc.printDefer(out, state, reason)
	return nil
}

func (wc *watchContinuation) printDefer(out io.Writer, state, reason string) {
	fmt.Fprintf(out, "niwa watch: deferring continuation of %s: %s: %s\n", wc.prName(), state, reason)
}

// haltText is what a halted continuation tells the user: the wake ran, so the
// prompt may already have been acted on, and watch won't send it again. The
// record stays halted until the review session is dismissed, after which a
// later pass stages a fresh review.
func (wc *watchContinuation) haltText(state string, res retaskResult) string {
	var b strings.Builder
	switch state {
	case retaskCopyStarted:
		b.WriteString("the wake started a second session at the review instance instead of continuing the review session for " + wc.prName() + ", and the second session was removed")
	case retaskCopyLeft:
		b.WriteString("the wake started a second session at the review instance instead of continuing the review session for " + wc.prName() + ", and it couldn't be removed")
		if safeRetaskHandle(res.CopyID) {
			b.WriteString(" (short id " + res.CopyID + ")")
		}
		b.WriteString("; look in Claude Code's agent view for a second session rooted at " + wc.inst + ", check its job directory for unsaved work, and remove it")
	case retaskCopyKept:
		b.WriteString("the wake started a second session at the review instance instead of continuing the review session for " + wc.prName() + ", and that session was stopped and kept, because its job directory holds work found nowhere else or couldn't be checked for it")
		if safeRetaskHandle(res.CopyID) {
			b.WriteString(" (short id " + res.CopyID + ")")
		}
		b.WriteString("; save what is worth keeping there, then remove the session in Claude Code's agent view")
	case retaskWokeWithDrift:
		b.WriteString("the wake continued the review session for " + wc.prName() + ", but the options saved with it afterwards differ from its launch record, so it was stopped again")
	default:
		b.WriteString("the wake ran, but the review session for " + wc.prName() + " wasn't seen running; look in Claude Code's agent view for a second session rooted at " + wc.inst)
	}
	if res.CopyDirLeft != "" {
		b.WriteString(". " + res.CopyDirLeft)
	}
	fmt.Fprintf(&b, ". The staged review is halted at %s: the re-review prompt may already have been acted on, so watch won't send it again. To end it, %s, and %s",
		shortSHA(wc.head.SHA), dismissReviewHint(wc.rec), freshReviewAfterDiscard)
	return b.String()
}

// shortSHA is a head as a message prints it.
func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// preStop runs under the lock, after the core classified the session and
// before it stops anything. It holds every check that can refuse the wake
// without writing: the staged record, liveness, the saved options and the
// instance's settings and repositories (reviewPrecheck, which here passes over
// a refusal that is only about files the fetch replaces). Every refusal is a
// *watchDeferError.
func (wc *watchContinuation) preStop(_ context.Context, snap workerSnapshot) error {
	// The core re-reads only a CLI caller's records, so the staged record is
	// read again here, under the lock: another pass may have continued,
	// halted or discarded it since this pass's sweep read it.
	cur, err := watch.LoadStagedRecord(wc.root, wc.rec.Handle)
	if err != nil {
		return watchDefer(watchDeferRecordChanged, "the staged record can't be read again under the instance lock")
	}
	if cur.SessionID != wc.rec.SessionID || cur.ShortID != wc.rec.ShortID ||
		cur.ContinuationHalted != wc.rec.ContinuationHalted || cur.SettingsDigest != wc.rec.SettingsDigest ||
		cur.DispatchedSHA != wc.rec.DispatchedSHA || cur.InstancePath != wc.rec.InstancePath {
		return watchDefer(watchDeferRecordChanged, "the staged record changed since this pass read it")
	}
	if cur.ReadPlaces == nil {
		return watchDefer(watchDeferReviewSettings, "%s", stagedEarlierText(cur))
	}
	if hasOlderList(cur) {
		return watchDefer(watchDeferReviewSettings, "%s", olderListText(cur))
	}

	// The two-way liveness cross-check, read fresh under the lock.
	jobsDir := defaultJobsDir()
	sid := wc.rec.SessionID
	if !sessionLive(jobsDir, sid, timeNow()) || !removalpass.InstanceHasLiveJob(jobsDir, wc.inst) {
		return watchDefer(watchDeferLiveness, "the review session's job entry and the review instance's live job don't agree")
	}
	// sessionLive and removalpass.InstanceHasLiveJob only see that the entry is there. A
	// fresh checked read, classified again, catches a turn that started after
	// the core's listing. The core reads the listing again right before it
	// stops the session (recheckBeforeStop).
	js, err := readJobStateChecked(jobsDir, sid)
	if err != nil || !reviewSessionIdle(jobActivityFromState(js), func() removalpass.ClaudeSessionRow { return snap.Row }) {
		return watchDefer(watchDeferLiveness, "the review session's job state doesn't read as detached and idle")
	}

	opts, err := readSavedOptionsFunc(jobsDir, sid)
	if err != nil {
		return watchDefer(watchDeferSavedOptions, "the options saved with the review session can't be read")
	}
	if err := watch.CheckReviewSavedOptions(opts, cur.InstancePath, wc.sandbox, cur.ReadPlaces); err != nil {
		return watchDefer(watchDeferSavedOptions, "%s", savedOptionsReason(err))
	}
	// From here the hooks work on the record as read under the lock: the
	// pass's need fields may have changed since the sweep read it, and the
	// marker and outcome writes from the sweep's copy would undo them.
	wc.rec = cur
	// The gate's read-only checks, before the stop: a wake the instance
	// already refuses costs the session nothing and leaves the clone alone.
	// Files of the pull request that can't all be checked don't refuse here:
	// the fetch replaces them, and the gate runs the full check after it.
	return reviewPrecheck(wc.inst, wc.rec, true)
}

// preDeliver ends the review's koto wait, last before the wake and under the
// instance lock (clearReviewWaitBeforeTurn), and keeps the record it leaves
// for postCommit. A wait that can't be ended defers the continuation with
// wait-clear-failed, and one whose need fields niwa didn't write with
// invalid-record; nothing is sent, and postCommit clears the marker.
func (wc *watchContinuation) preDeliver(ctx context.Context, _ workerSnapshot) error {
	rec, _, err := clearReviewWaitBeforeTurn(ctx, retaskCallerWatch, wc.root, wc.rec)
	wc.rec = rec
	var cr *reviewClearRefusal
	if errors.As(err, &cr) {
		return watchDefer(cr.Word, "%s", cr.Detail)
	}
	return err
}

// savedOptionsReason is a saved-options refusal as a defer line prints it.
// CheckReviewSavedOptions' error names a flag and never a value.
func savedOptionsReason(err error) string {
	var se *watch.SavedOptionsError
	if errors.As(err, &se) {
		return se.Error()
	}
	return "the saved options were refused"
}

// reviewNotRefreshedError is a continuation that stopped because the pull
// request's new head or context couldn't be put into the instance. It says
// nothing about the next review, so the pass goes on and fails at its end.
type reviewNotRefreshedError struct{ err error }

// Error is one line, whatever the cause holds: git's text can have several,
// and a path any character.
func (e *reviewNotRefreshedError) Error() string {
	cause := watch.SanitizeErrorLine(strings.NewReplacer("\r", " ", "\n", " ").Replace(e.err.Error()))
	return fmt.Sprintf("%s. The review wasn't continued; a later pass tries again. If something in %s or %s can't be deleted, look at that one of the two folders first. If it's a link, delete only the link. Otherwise run `chmod -R u+rwX` on it, then delete it. Don't use a path from this message",
		strings.TrimRight(cause, "."), watch.DefaultCloneRelDir, watch.DefaultContextRelDir)
}

func (e *reviewNotRefreshedError) Unwrap() error { return e.err }

// notRefreshed is err as a reviewNotRefreshedError, or err itself when the
// pass was cancelled, which stops it at once.
func notRefreshed(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return err
	}
	return &reviewNotRefreshedError{err}
}

// preWake runs under the lock, after the stop settled and before the core's
// final re-read and wake. Its order is fixed: the instance as it stood before
// anything is written, the head fetch, the gate, the draft's time and digest,
// and last the pending marker. Every refusal comes before the marker, and puts
// back the settings the gate re-applied when they were the ones the record's
// digest has, so a later pass finds the instance as recorded.
func (wc *watchContinuation) preWake(ctx context.Context, snap workerSnapshot) (err error) {
	// Taken first, so the digest comparison sees what the review session left
	// behind and not what the gate re-applies.
	pre := snapshotReviewSettings(wc.inst)

	// The fetch replaces the clone's contents, so it runs only now that no
	// session process is running in the instance. When it fails, the worker
	// stays stopped with its job entry, the pass goes on to the next review
	// and fails at its end (reviewNotRefreshedError), and a later pass
	// continues this one.
	cloneURL := wc.head.CloneURL
	if cloneURL == "" {
		cloneURL = fmt.Sprintf("https://github.com/%s/%s.git", wc.pr.Owner, wc.pr.Repo)
	}
	// The new head goes into the review-head record before the fetch, so the
	// clone never holds a commit the record doesn't cover; a failed write
	// stops the continuation with nothing fetched.
	if err := recordReviewHeadFunc(wc.root, wc.inst, wc.head.SHA); err != nil {
		return err
	}
	if err := fetchPRHeadFunc(ctx, cloneURL, wc.head.SHA, filepath.Join(wc.inst, watch.DefaultCloneRelDir), wc.token); err != nil {
		return notRefreshed(ctx, fmt.Errorf("fetching PR head: %w", err))
	}
	// The refreshed context replaces pr-context/ the same way, without
	// following anything the session left there. An old one that can't be
	// removed is like a failed fetch; any other failure stops the pass.
	if err := watch.WritePRContext(wc.inst, wc.prContext); err != nil {
		if errors.Is(err, watch.ErrOldPRContext) {
			return notRefreshed(ctx, err)
		}
		return err
	}

	putBack := watch.KeepReviewSettings(wc.inst, wc.rec.SettingsDigest, wc.rec.ReadPlaces)
	defer func() {
		if err != nil {
			putBackReviewSettings(wc.stderr, putBack)
		}
	}()
	post, err := runReviewWakeGate(wc.stderr, wc.inst, wc.rec, wc.sandbox, snap.Options, pre)
	if err != nil {
		return err
	}

	// The marker names the head the wake is about to send. It goes with the
	// digest as it stands after the re-apply, so a change only niwa made (a
	// new guard binary path after an upgrade) doesn't refuse the next wake,
	// while an edit by the session still shows up in the next pre-apply
	// digest. The gate has already refused a post digest that differs from
	// pre anywhere but .claude/settings.json.
	//
	// The draft is read before the marker, so a draft that is there but
	// can't be read defers with nothing written and nothing sent: a
	// delivery that recorded no digest for it would later read the old
	// draft as the resumed turn's. The time is taken first, so a draft
	// rewritten after the read is never older than the recorded delivery.
	draftAt := timeNow()
	draftDigest, err := reviewDraftDigest(wc.rec)
	if err != nil {
		return watchDefer(watchDeferDraftUnreadable, "the review's draft is there but can't be read, so the wake isn't sent")
	}
	nr := wc.rec
	nr.ContinuationHalted = wc.head.SHA
	nr.SettingsDigest = post
	nr.GuardPath = watch.GuardPath()
	if err := saveStagedRecordFunc(wc.root, nr); err != nil {
		return watchDefer(watchDeferMarkerWrite, "the staged record can't be written, so the wake isn't sent")
	}
	wc.rec = nr
	wc.marked = true
	wc.draftBeforeAt = draftAt
	wc.draftBeforeDigest = draftDigest
	return nil
}

// postCommit settles the staged record by the core's outcome.
func (wc *watchContinuation) postCommit(_ context.Context, _ workerSnapshot, r retaskResult) error {
	o, repo, n := wc.pr.Owner, wc.pr.Repo, wc.pr.Number
	switch r.Outcome {
	case retaskDelivered:
		// The handled set first: if either write fails, the marker is still on
		// disk, the record stays halted, and no second prompt goes out.
		if err := watch.AppendHandled(wc.root, o, repo, n, wc.head.SHA); err != nil {
			wc.commitErr = fmt.Errorf("the review session for %s took the re-review prompt, but recording head %s failed (%w); the staged review stays halted, so %s",
				wc.prName(), shortSHA(wc.head.SHA), err, dismissReviewHint(wc.rec))
			return wc.commitErr
		}
		nr := wc.rec
		nr.ContinuationHalted = ""
		// The review has had its turn: a need note's work is done.
		nr.NeedNote = nil
		stampDelivery(&nr, wc.head.SHA, wc.prContext.Title, wc.draftBeforeAt, wc.draftBeforeDigest)
		if err := saveStagedRecordFunc(wc.root, nr); err != nil {
			wc.commitErr = fmt.Errorf("the review session for %s took the re-review prompt, but its staged record couldn't be written (%w); the staged review stays halted, so %s",
				wc.prName(), err, dismissReviewHint(wc.rec))
			return wc.commitErr
		}
		wc.rec = nr
	case retaskRefused:
		// Reached only when the final re-read, preDeliver's clear or the
		// ledger entry after it refused after preWake wrote the marker:
		// nothing was sent, so the marker alone is cleared, and a need note
		// the clear wrote stays. The
		// post-apply digest stays, since it matches the instance on disk.
		if !wc.marked {
			return nil
		}
		nr := wc.rec
		nr.ContinuationHalted = ""
		if err := saveStagedRecordFunc(wc.root, nr); err != nil {
			// The core ignores PostCommit's error on this path, so it is kept
			// for report.
			wc.commitErr = fmt.Errorf("clearing the pending continuation of %s failed (%w); the staged review stays halted, so %s",
				wc.prName(), err, dismissReviewHint(wc.rec))
			return wc.commitErr
		}
		wc.rec = nr
		wc.marked = false
	default:
		// A copy, or a wake that couldn't be confirmed: the prompt may have
		// gone out, so the marker, the ids and the handled set stay as they are.
	}
	return nil
}

// reviewSettingsSnapshot is the digest of what the review session loads from
// the instance root, as it stood at one moment.
type reviewSettingsSnapshot struct {
	digest string
	err    error
}

// snapshotReviewSettings takes the instance's settings digest.
func snapshotReviewSettings(inst string) reviewSettingsSnapshot {
	d, err := watch.ReviewSettingsDigest(inst)
	return reviewSettingsSnapshot{digest: d, err: err}
}

// putBackReviewSettings runs putBack, from watch.KeepReviewSettings, after a
// wake stopped without recording the settings it re-applied. When they can't
// be put back it says so, since every later wake then refuses.
func putBackReviewSettings(stderr io.Writer, putBack func() error) {
	if err := putBack(); err != nil {
		fmt.Fprintf(stderr, "niwa: warning: the review's settings couldn't be put back after its wake was stopped, so later wakes will refuse it as changed (%s)\n", strings.ReplaceAll(err.Error(), "\n", "; "))
	}
}

// runReviewWakeGate is the containment gate a review session passes before
// every wake, in this order: seed the instance's trust; refuse when something
// new stands at the top of the file system (watch.ReadPlaces.CheckTop), or the
// instance no longer matches pre at any path; re-apply the file layer
// (watch.ReapplyReviewSettings) and verify it from disk; refuse an .mcp.json,
// and a .claude/settings.local.json other than the one the stage recorded
// (checkReviewSettingsFiles); compare the recorded
// settings digest with pre, the instance as it stood before the re-apply; and
// check the saved option argv opts, and renew the settings file they name
// (watch.ReadPlaces.RenewLaunchSettings). It returns the digest after the
// re-apply, which the caller records with the pending marker, once that digest
// is checked to differ from pre only in .claude/settings.json.
//
// Every refusal is a *watchDeferError whose reason names paths, flags and
// state words only. It writes the instance's settings (the re-apply) and may
// seed the instance's Claude trust, but never the staged record: a caller that
// doesn't record the digest puts the settings back (watch.KeepReviewSettings).
func runReviewWakeGate(stderr io.Writer, inst string, rec watch.StagedRecord, sandbox bool, opts []string, pre reviewSettingsSnapshot) (string, error) {
	seedReviewInstanceTrust(stderr, inst, sandbox)

	// Again after the stop and the fetch, which can take minutes.
	if err := rec.ReadPlaces.CheckTop(); err != nil {
		return "", watchDefer(watchDeferReviewSettings, "%s", err.Error())
	}

	// The re-apply merges whatever .claude/settings.json holds, and the
	// post-apply check below can't tell that file's edits from the re-apply's.
	// So the instance is compared with pre once more before anything is
	// written: an edit made during the head fetch, by a process that outlived
	// the stop, would otherwise be merged and recorded as the new baseline.
	// When pre itself failed, the digest check below refuses.
	if pre.err == nil {
		before, err := watch.ReviewSettingsDigest(inst)
		if err != nil {
			return "", digestUnusable(rec, "the review instance's settings digest can't be taken before re-applying its settings", "")
		}
		window, err := watch.ReviewSettingsDigestChanges(pre.digest, before)
		if err != nil {
			return "", digestUnusable(rec, "the review instance's settings digests can't be compared", before)
		}
		if len(window) > 0 {
			return "", watchDefer(watchDeferSettingsDigest, "%s", digestWindowRefusalText(window, rec, before))
		}
	}

	// The errors of the re-apply and the verify can quote a settings value,
	// so the defer line names the file and the kinds of cause instead.
	if err := watch.ReapplyReviewSettings(inst, sandbox, rec.ReadPlaces, rec.GuardPath); err != nil {
		return "", watchDefer(watchDeferReviewSettings, reapplyRefusedText)
	}
	merged, err := readReviewSettings(inst)
	if err != nil || watch.VerifyReviewSettings(merged, inst, sandbox, rec.ReadPlaces) != nil {
		return "", watchDefer(watchDeferReviewSettings,
			"the review settings in .claude/settings.json don't verify after re-applying them")
	}
	// The stage removed every secret-named settings entry in the instance; one
	// back since then refuses the wake rather than reach the session. The
	// refusal names files and variables, never a value.
	if err := watch.CheckReviewSecrets(inst); err != nil {
		return "", watchDefer(watchDeferReviewSettings, "%s", err.Error())
	}

	if err := checkReviewSettingsFiles(inst, rec, pre); err != nil {
		return "", err
	}
	if err := checkStagedDigest(rec, pre); err != nil {
		return "", err
	}
	if err := checkInstanceForSession(context.Background(), inst); err != nil {
		return "", watchDefer(watchDeferReviewSettings, "%s", err.Error())
	}

	if err := watch.CheckReviewSavedOptions(opts, inst, sandbox, rec.ReadPlaces); err != nil {
		return "", watchDefer(watchDeferSavedOptions, "%s", savedOptionsReason(err))
	}
	// The file those options name gets this niwa's hooks, as settings.json did.
	if err := rec.ReadPlaces.RenewLaunchSettings(inst); err != nil {
		return "", watchDefer(watchDeferSavedOptions, "the review's settings file can't be renewed: %v", err)
	}

	post, err := watch.ReviewSettingsDigest(inst)
	if err != nil {
		return "", digestUnusable(rec, "the review instance's settings digest can't be taken after re-applying its settings", "")
	}
	// post becomes the record's baseline, so it must differ from pre only by
	// the re-apply. Anything else changed between the pre-apply digest and now
	// (during the fetch or the gate, by a process the stop didn't end) would
	// otherwise be recorded as the starting point and never refuse a wake.
	// The re-apply rewrites .claude/settings.json and nothing else.
	window, err := watch.ReviewSettingsDigestChanges(pre.digest, post)
	if err != nil {
		return "", digestUnusable(rec, "the review instance's settings digests can't be compared", post)
	}
	window = slices.DeleteFunc(window, func(p string) bool { return p == ".claude/settings.json" })
	if len(window) > 0 {
		return "", watchDefer(watchDeferSettingsDigest, "%s", digestWindowRefusalText(window, rec, post))
	}
	return post, nil
}

// reviewLocalSettingsRel and reviewMCPConfigRel are the two files Claude Code
// loads from the session's working directory beside .claude/settings.json.
const (
	reviewLocalSettingsRel = ".claude/settings.local.json"
	reviewMCPConfigRel     = ".mcp.json"
)

// reapplyRefusedText is the defer line for review settings that can't be
// re-applied. CheckReviewSettingsSources names the causes; its error can quote
// a settings value, so this doesn't pass it on.
const reapplyRefusedText = "the review settings couldn't be re-applied: .claude/settings.json or .claude/settings.local.json can't be read, doesn't parse or sets disableAllHooks, or settings.local.json names another permission mode"

// checkReviewSettingsFiles refuses the wake over .claude/settings.local.json
// or .mcp.json in the review instance. cur is the instance's digest as the
// caller took it; rec is the staged record, whose digest is the recorded one.
//
// .mcp.json refuses on existence. The review apply generates no MCP servers,
// even for a workspace that declares [mcp.servers], but it copies the
// workspace's [instance.files] verbatim, so a table entry whose destination
// is .mcp.json puts one in every review: deleting the file lets this review
// wake, and the next one is refused the same way until the entry is taken
// out and apply runs. A review Create records that copy with no source, so
// the refusal can't tell it from a file something else wrote, and says both
// cases in fixed text.
//
// .claude/settings.local.json is niwa's own when the instance was
// provisioned with plugins to pre-warm: `claude plugin install --scope
// local` writes the plugins' enablement there, before the stage takes its
// digest and before the session starts. So the file passes only when it is
// a regular file now, the recorded digest holds it as a regular file, and
// cur holds the same entry: the bytes the stage recorded, which only niwa
// had written. A file the stage didn't record, one changed since, or one
// replaced by a link refuses, as does a digest that's missing or can't be
// read, since then there is nothing to tell niwa's file from another.
//
// Every refusal is a *watchDeferError that names the file and never its
// content, and names a way out. .mcp.json isn't in the settings digest, so
// deleting it lets a later pass wake the review. A settings.local.json is, so
// its refusal gives the digest's discard advice: an edited file is deleted
// with the instance, an added one is named to delete first.
func checkReviewSettingsFiles(inst string, rec watch.StagedRecord, cur reviewSettingsSnapshot) error {
	recorded := rec.SettingsDigest
	if _, err := os.Lstat(filepath.Join(inst, reviewMCPConfigRel)); err == nil {
		return watchDefer(watchDeferSettingsFile, "%[1]s exists in the review instance, and the session would load it; if the workspace's [instance.files] copies %[1]s, every review gets it: declare those servers under [mcp.servers] instead, which ordinary instances keep and a review doesn't, and take the entry out and apply; otherwise delete the file, and a later pass tries the wake again, or, to drop the review, delete it first, then %[2]s",
			reviewMCPConfigRel, dismissReviewHint(rec))
	} else if !errors.Is(err, fs.ErrNotExist) {
		return watchDefer(watchDeferSettingsFile, "%s in the review instance can't be checked", reviewMCPConfigRel)
	}

	fi, err := os.Lstat(filepath.Join(inst, filepath.FromSlash(reviewLocalSettingsRel)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return watchDefer(watchDeferSettingsFile, "%s in the review instance can't be checked", reviewLocalSettingsRel)
	}
	if fi.Mode().IsRegular() && recorded != "" && cur.err == nil {
		if same, err := watch.ReviewSettingsDigestKeepsFile(recorded, cur.digest, reviewLocalSettingsRel); err == nil && same {
			return nil
		}
	}
	return watchDefer(watchDeferSettingsFile,
		"%s exists in the review instance and isn't the file niwa wrote when it staged the review, and the session would load it; %s",
		reviewLocalSettingsRel, digestDiscardAdvice(rec, cur.digest))
}

// checkStagedDigest refuses the wake when the staged record holds no
// settings digest, when cur couldn't be taken, or when the two differ at any
// path. A record without a digest is never woken: there is nothing to
// compare the instance against, so the comparison is refused, not skipped.
func checkStagedDigest(rec watch.StagedRecord, cur reviewSettingsSnapshot) error {
	if rec.SettingsDigest == "" {
		return watchDefer(watchDeferMissingDigest,
			"the staged record holds no settings digest, so the review instance can't be checked; %s", digestDiscardAdvice(rec, cur.digest))
	}
	if cur.err != nil {
		return digestUnusable(rec, "the review instance's settings digest can't be taken", "")
	}
	changed, err := watch.ReviewSettingsDigestChanges(rec.SettingsDigest, cur.digest)
	if err != nil {
		return watchDefer(watchDeferSettingsDigest,
			"the staged record's settings digest can't be read; %s", digestDiscardAdvice(rec, cur.digest))
	}
	if len(changed) > 0 {
		return watchDefer(watchDeferSettingsDigest, "%s", digestRefusalText(changed, rec, cur.digest))
	}
	return nil
}

// reviewWakePrecheck runs, before anything is stopped or fetched, every
// check of the wake gate that only reads: that nothing new stands at the top of
// the file system, the settings sources the re-apply would refuse,
// .claude/settings.local.json and .mcp.json, and the staged digest, that
// nothing the session loads from the root is a link and no repository stores a
// login (checkInstanceForSession), and the secrets check over every settings
// file in the instance. Each refuses in the state the gate would give the same
// instance, so a review that can't be woken keeps its running session and its
// clone at the old head. The gate runs them all again after the stop, since a
// process can still write into the instance in between; it alone re-applies the
// settings and verifies them, which writes.
//
// The secrets check comes last. In the gate the re-apply drops an env entry
// off the allowlist from the root's .claude/settings.json before that check
// runs, so the gate refuses such an edit in the digest comparison; running
// the digest first here gives the same state. A repository's settings file
// is outside the digest, and both refuse an entry there as review-settings.
func reviewWakePrecheck(inst string, rec watch.StagedRecord) error {
	return reviewPrecheck(inst, rec, false)
}

// reviewPrecheck is reviewWakePrecheck. With filesReplaced, for a caller that
// fetches the pull request's files anew before it runs the gate, it passes over
// a refusal that is only about those files (removal.ErrReviewFiles). Every
// other check still refuses.
func reviewPrecheck(inst string, rec watch.StagedRecord, filesReplaced bool) error {
	if err := rec.ReadPlaces.CheckTop(); err != nil {
		return watchDefer(watchDeferReviewSettings, "%s", err.Error())
	}
	if err := watch.CheckReviewSettingsSources(inst); err != nil {
		return watchDefer(watchDeferReviewSettings, reapplyRefusedText)
	}
	cur := snapshotReviewSettings(inst)
	if err := checkReviewSettingsFiles(inst, rec, cur); err != nil {
		return err
	}
	if err := checkStagedDigest(rec, cur); err != nil {
		return err
	}
	if err := checkInstanceForSession(context.Background(), inst); err != nil && !(filesReplaced && errors.Is(err, removal.ErrReviewFiles)) {
		return watchDefer(watchDeferReviewSettings, "%s", err.Error())
	}
	if err := watch.CheckReviewSecrets(inst); err != nil {
		return watchDefer(watchDeferReviewSettings, "%s", err.Error())
	}
	return nil
}

// digestMaxNamed caps how many changed paths a digest refusal names.
const digestMaxNamed = 10

// digestPathMax caps the quoted bytes of one path a digest refusal names, not
// counting the quotes. A longer path keeps its start and ends in "...": the
// refusal can name it twice, and the start is enough to find the file in the
// instance.
const digestPathMax = 80

// digestUnusable is the settings-digest refusal for a digest that can't be
// taken or compared: what failed, then the discard advice, given the current
// digest when one was taken ("" when it wasn't).
func digestUnusable(rec watch.StagedRecord, what, current string) error {
	return watchDefer(watchDeferSettingsDigest, "%s; %s", what, digestDiscardAdvice(rec, current))
}

// digestRefusalText is the settings-digest refusal: the changed paths,
// relative to the instance and quoted, what that means and what to do. It
// names no content and no value.
func digestRefusalText(changed []string, rec watch.StagedRecord, current string) string {
	return fmt.Sprintf("the review instance changed since the review was staged (%s), by the review agent or by anything else that wrote there; %s",
		digestPathList(changed), digestDiscardAdvice(rec, current))
}

// digestWindowRefusalText is the settings-digest refusal for a change made
// while the continuation fetched the head and ran the gate. Like
// digestRefusalText it names paths only.
func digestWindowRefusalText(changed []string, rec watch.StagedRecord, current string) string {
	return fmt.Sprintf("the review instance changed while the wake was being prepared (%s); something is still writing into the instance; %s",
		digestPathList(changed), digestDiscardAdvice(rec, current))
}

// digestDiscardAdvice is the way out a settings-digest refusal names, given
// the instance's current digest. Discard deletes an edit to a file that was
// there at staging with the instance, but keeps the review for a path added
// since or turned into a link or a directory, so those paths are named and
// deleted first. Without a staged digest to compare with, discard keeps the
// review for any changed file and names it, so the advice is to delete what
// discard names and run it again.
func digestDiscardAdvice(rec watch.StagedRecord, current string) string {
	paths, err := watch.ReviewSettingsDigestNewPaths(rec.SettingsDigest, current)
	if err != nil {
		return fmt.Sprintf("%s; if discard holds on files in the instance, delete the files it names and run it again, and %s",
			dismissReviewHint(rec), freshReviewAfterDiscard)
	}
	if len(paths) == 0 {
		return dismissReviewHint(rec) + ", and " + freshReviewAfterDiscard
	}
	verb, them := "is", "it"
	if len(paths) > 1 {
		verb, them = "are", "them"
	}
	return fmt.Sprintf("discard keeps the review while %s %s there: delete %s, then %s, and %s",
		digestPathList(paths), verb, them, dismissReviewHint(rec), freshReviewAfterDiscard)
}

// digestPathList quotes up to digestMaxNamed changed paths, each cut to
// digestPathMax quoted bytes, and counts the rest.
func digestPathList(changed []string) string {
	named := changed
	if len(named) > digestMaxNamed {
		named = named[:digestMaxNamed]
	}
	quoted := make([]string, len(named))
	for i, p := range named {
		quoted[i] = quoteCut(p, digestPathMax)
	}
	list := strings.Join(quoted, ", ")
	if extra := len(changed) - len(named); extra > 0 {
		list += fmt.Sprintf(" and %d more", extra)
	}
	return list
}

// quoteCut quotes p, cut so that the quoted text inside the quotes holds at
// most max bytes: a longer path keeps whole quoted characters from its start
// and ends in "...". The cut counts the quoted form, so a control byte or a
// byte that isn't UTF-8, quoted as four bytes, counts as four.
func quoteCut(p string, max int) string {
	q := strconv.Quote(p)
	if len(q)-2 <= max {
		return q
	}
	var b strings.Builder
	budget := max - 3
	for i := 0; i < len(p); {
		_, size := utf8.DecodeRuneInString(p[i:])
		piece := strconv.Quote(p[i : i+size])
		piece = piece[1 : len(piece)-1]
		if b.Len()+len(piece) > budget {
			break
		}
		b.WriteString(piece)
		i += size
	}
	return `"` + b.String() + `..."`
}

// readReviewSettings reads the instance's .claude/settings.json: the
// instance's project settings, not Claude Code's config directory, so
// CLAUDE_CONFIG_DIR doesn't apply.
func readReviewSettings(inst string) (map[string]any, error) {
	data, err := os.ReadFile(filepath.Join(inst, ".claude", "settings.json"))
	if err != nil {
		return nil, err
	}
	var merged map[string]any
	if err := json.Unmarshal(data, &merged); err != nil {
		return nil, err
	}
	return merged, nil
}
