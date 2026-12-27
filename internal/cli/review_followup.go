package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/shellword"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A review follow-up is niwa retask naming a niwa watch review: the person's
// text goes to the review's session as its next turn, through retaskCore with
// caller kind review-followup, under the same containment checks a watch
// continuation runs. The review guard in retaskCore checks the staged record
// before anything is locked; the hooks here re-read it under the instance
// lock, check the session is idle, and re-apply the review's settings the way
// a continuation's preWake does. Last before the wake it ends the review's
// koto wait (clearReviewWaitBeforeTurn), and a delivered follow-up removes a
// need note. Nothing else records the follow-up in the staged record:
// drafted_commit, dispatched_sha and the need stay as they were.

// reviewUnchangedNote ends every refusal of a follow-up made before its wake.
const reviewUnchangedNote = "The review's draft, its staged record and its need are as they were."

// reviewFollowupPlanFunc resolves the sandbox posture a follow-up's settings
// gate runs under, the one a niwa watch pass on this machine would resolve; a
// seam so a test can give the fixture's plan.
var reviewFollowupPlanFunc = resolveFollowupPlan

func resolveFollowupPlan(ctx context.Context) (reviewPlan, error) {
	gc, err := config.LoadGlobalConfig()
	if err != nil {
		return reviewPlan{}, fmt.Errorf("loading %s: %w", globalConfigPathForError(), err)
	}
	mode, err := resolveSandboxMode(gc)
	if err != nil {
		return reviewPlan{}, err
	}
	return resolveReviewPlan(ctx, mode)
}

// retaskReviewRoots are the workspaces niwa retask looks a review name up in:
// every registered workspace, and the working directory's, as niwa sessions
// <target> looks one up without --workspace.
func retaskReviewRoots() []string {
	roots := registeredReviewRoots()
	if cwd, err := os.Getwd(); err == nil {
		if class, err := workspace.ClassifyCwd(cwd); err == nil && class.WorkspaceRoot != "" {
			roots = append(roots, class.WorkspaceRoot)
		}
	}
	return roots
}

// lookupRetaskReview asks whether target names a staged review. A name that
// names none falls through (found false), and so does one resolveReview
// would refuse as usage (empty, or starting with '-'), which the dispatched
// lookup refuses as it always has. A name that names more than one review is
// refused ambiguous-target with retask's exit code, 1.
func lookupRetaskReview(target string) (reviewMatch, bool, error) {
	if target == "" || strings.HasPrefix(target, "-") {
		return reviewMatch{}, false, nil
	}
	m, found, err := resolveReview(retaskReviewRoots(), verbRetask, target)
	if err != nil {
		var nr *reviewNameRefusal
		if errors.As(err, &nr) && nr.detail != "" {
			return reviewMatch{}, false, workerRefuse(verbRetask, target, nr.reason, "%s", nr.detail)
		}
		return reviewMatch{}, false, workerRefuse(verbRetask, target, retaskAmbiguousTarget, "%v", err)
	}
	return m, found, nil
}

// reviewFollowupView is the view a follow-up hands the core: the one a watch
// continuation builds, with the staged record set, no launch record, the
// Claude launch spec, the workspace's dispatch unset list, and every
// credential-shaped name but the model's withheld.
func reviewFollowupView(m reviewMatch) workerView {
	rec := m.Record
	inst := rec.InstancePath
	if inst != "" && filepath.IsAbs(inst) {
		inst = filepath.Clean(inst)
	}
	_, unset := loadDispatchEnvLists(m.Root)
	staged := rec
	return workerView{
		SessionID:           rec.SessionID,
		ShortID:             rec.ShortID,
		InstancePath:        inst,
		Staged:              &staged,
		Root:                m.Root,
		Spec:                claudeLaunchSpec(),
		Unset:               unset,
		WithholdCredentials: true,
	}
}

// runReviewFollowup is niwa retask for the staged review m: the text is the
// review's next turn, exactly as given. Every refusal before the wake says
// the review is as it was. It prints what a delivered retask prints, with
// the review's identity.
func runReviewFollowup(cmd *cobra.Command, m reviewMatch, target, text string, jsonOut, interrupt bool) error {
	out := cmd.OutOrStdout()
	request := map[string]string{"target": target}
	if interrupt {
		err := fmt.Errorf("niwa: error: cannot %s %q: it names a niwa watch review, whose turn a follow-up never interrupts; run it again without --%s once the review is idle", verbRetask, target, retaskInterruptFlag)
		_ = emitRefusalIfJSON(jsonOut, out, verbRetask, request, &commandLineError{err: err})
		return err
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	res, err := reviewFollowupCore(ctx, cmd.ErrOrStderr(), m, target, text)
	if err != nil {
		return emitRefusalIfJSON(jsonOut, out, verbRetask, request, err)
	}
	c := reviewCandidate(m)
	if jsonOut {
		return clidoc.Encode(out, retaskDoc{
			Schema:       clidoc.KindRetask,
			Session:      sessionlist.Identity(c),
			StoppedFirst: res.Stopped,
			OpenAsk:      res.OpenAsk,
			Declined:     res.Declined,
			NamesLost:    res.NamesLost,
			Models:       res.Models,
		})
	}
	fmt.Fprintf(out, "Sent a follow-up to review session %s\n", m.Record.SessionID)
	fmt.Fprintf(out, "  review: %s\n", m.Record.Handle)
	printModelDifference(out, res.Models)
	if n := len(res.Declined); n > 0 {
		fmt.Fprintf(out, "  declined %d call(s): the review's task names them, and none was approved or answered\n", n)
	}
	if res.NamesLost {
		fmt.Fprintf(out, "  names lost: the transcript couldn't be read, so calls it declined may not be named\n")
	}
	if t := shellword.Token(target); printableToken(t) {
		fmt.Fprintf(out, "  niwa sessions %s --last-message\n", t)
		fmt.Fprintf(out, "  niwa watch draft %s\n", t)
	}
	return nil
}

// reviewFollowupCore runs the follow-up through the retask core and adds
// reviewUnchangedNote to a refusal made before the wake.
func reviewFollowupCore(ctx context.Context, stderr io.Writer, m reviewMatch, target, text string) (retaskResult, error) {
	plan, err := reviewFollowupPlanFunc(ctx)
	if err != nil {
		return retaskResult{Outcome: retaskRefused}, workerRefuse(verbRetask, target, "",
			"the sandbox posture a review's settings are checked under can't be resolved (%v). %s", err, reviewUnchangedNote)
	}
	v := reviewFollowupView(m)
	fu := &reviewFollowup{root: m.Root, rec: m.Record, inst: v.InstancePath, target: target, sandbox: plan.sandbox, stderr: stderr}
	res, err := retaskCore(ctx, v, retaskCaller{
		Kind:       retaskCallerReviewFollowup,
		Prompt:     text,
		Target:     target,
		PreStop:    fu.preStop,
		PreWake:    fu.preWake,
		PreDeliver: fu.preDeliver,
		// PostCommit only removes a need note once the turn is delivered.
		// drafted_commit and dispatched_sha stay, so the pass's facts read
		// the review as they did, and a draft the turn writes is the
		// review's draft as any other.
		PostCommit: fu.postCommit,
	})
	if err != nil && res.Outcome == retaskRefused {
		var wr *workerRefusal
		if errors.As(err, &wr) {
			note := ""
			switch {
			case fu.cleared:
				// The wait was ended and the turn not sent. The person sends
				// the text again; nothing queues it.
				note = "The review's koto wait was ended before the refusal; the follow-up wasn't sent and isn't queued."
				if text := sessionlist.ReviewNeedNoteText(fu.rec); text != "" {
					note += " " + text
				}
			case !fu.wrote:
				note = reviewUnchangedNote
			}
			if note != "" {
				wr.Detail = strings.TrimRight(wr.Detail, " ")
				if !strings.HasSuffix(wr.Detail, ".") {
					wr.Detail += "."
				}
				wr.Detail += " " + note
				if wr.DocDetail != "" {
					wr.DocDetail += " " + note
				}
			}
		}
	}
	return res, err
}

// reviewFollowup is one follow-up's hooks and what they share. They run under
// the instance lock the core holds.
type reviewFollowup struct {
	root    string
	rec     watch.StagedRecord
	inst    string
	target  string
	sandbox bool
	stderr  io.Writer
	// wrote is set once preWake saved the record's settings digest after a
	// re-apply that changed .claude/settings.json, or once preDeliver left
	// a need note in the record.
	wrote bool
	// cleared is set once preDeliver ended the review's koto wait.
	cleared bool
}

// preDeliver ends the review's koto wait, last before the wake and under the
// instance lock (clearReviewWaitBeforeTurn). A wait that can't be ended
// refuses the follow-up with wait-clear-failed and nothing is sent.
func (fu *reviewFollowup) preDeliver(ctx context.Context, _ workerSnapshot) error {
	before := fu.rec.NeedNote
	rec, cleared, err := clearReviewWaitBeforeTurn(ctx, retaskCallerReviewFollowup, fu.root, fu.rec)
	fu.rec = rec
	fu.cleared = cleared
	if !reflect.DeepEqual(before, rec.NeedNote) {
		fu.wrote = true
	}
	var cr *reviewClearRefusal
	if errors.As(err, &cr) {
		return fu.refuse(cr.Word, "%s", cr.Detail)
	}
	return err
}

// postCommit removes the record's need note and answer note once the
// follow-up is delivered:
// the review has had a turn, and the person's text is what told it of the
// answer, if it was told. A refused follow-up keeps the note, and a turn that
// may or may not have reached the review (a copy, an unconfirmed wake) keeps
// it too. A failed write is said on stderr; the turn went out either way.
func (fu *reviewFollowup) postCommit(_ context.Context, _ workerSnapshot, r retaskResult) error {
	if r.Outcome != retaskDelivered || (fu.rec.NeedNote == nil && fu.rec.AnswerNote == nil) {
		return nil
	}
	nr := watch.CloneReviewNeedFields(fu.rec)
	nr.NeedNote, nr.AnswerNote = nil, nil
	if err := saveStagedRecordFunc(fu.root, nr); err != nil {
		fmt.Fprintf(fu.stderr, "niwa retask: the follow-up was delivered, but the review's need note couldn't be removed from its staged record (%v)\n", err)
		return nil
	}
	fu.rec = nr
	return nil
}

func (fu *reviewFollowup) refuse(state, format string, args ...any) error {
	return workerRefuse(verbRetask, fu.target, state, format, args...)
}

// preStop re-reads the staged record under the lock and compares it with the
// one the guard checked, checks the session is detached and idle, and runs
// the settings gate's read-only checks, as a continuation's preStop does.
// Nothing is written or stopped.
func (fu *reviewFollowup) preStop(_ context.Context, snap workerSnapshot) error {
	cur, err := watch.LoadStagedRecord(fu.root, fu.rec.Handle)
	if err != nil {
		return fu.refuse(retaskInvalidRecord, "the review's staged record can't be read again under the instance lock")
	}
	if cur.SessionID != fu.rec.SessionID || cur.ShortID != fu.rec.ShortID || cur.InstancePath != fu.rec.InstancePath ||
		cur.SettingsDigest != fu.rec.SettingsDigest || cur.LaunchOptionsDigest != fu.rec.LaunchOptionsDigest ||
		cur.ContinuationHalted != fu.rec.ContinuationHalted || cur.DispatchedSHA != fu.rec.DispatchedSHA {
		return fu.refuse(retaskInvalidRecord, "the review's staged record changed while retask was reading it")
	}
	if cur.ContinuationHalted != "" {
		return fu.refuse(retaskStateUnknown, "the staged review is halted at %s: a niwa watch continuation's wake may have started a second session at the review instance, so niwa doesn't wake it again until the review session is dismissed", shortSHA(cur.ContinuationHalted))
	}
	jobsDir := defaultJobsDir()
	js, err := readJobStateChecked(jobsDir, cur.SessionID)
	if err != nil {
		return fu.refuse(retaskStateUnknown, "the review session's job state can't be read again under the instance lock")
	}
	if !reviewSessionIdle(jobActivityFromState(js), func() removalpass.ClaudeSessionRow { return snap.Row }) {
		return fu.refuse(retaskReviewWorking, "the review session %s doesn't read as detached and idle; a follow-up is sent once the review is idle, and isn't queued", cur.SessionID)
	}
	opts, err := readSavedOptionsFunc(jobsDir, cur.SessionID)
	if err != nil {
		return fu.refuse(retaskOptionsDrift, "the options saved with the review session can't be read")
	}
	if err := watch.CheckReviewSavedOptions(opts, cur.InstancePath, fu.sandbox, cur.ReadPlaces); err != nil {
		return fu.refuse(retaskOptionsDrift, "%s", savedOptionsReason(err))
	}
	// From here the hooks work on the record as read under the lock: a
	// watch pass may have written its need fields since the guard read it,
	// and a later write from the guard's copy would undo them.
	fu.rec = cur
	return fu.gateRefusal(reviewWakePrecheck(fu.inst, cur))
}

// preWake re-applies the review's settings and checks them from disk through
// the gate a continuation's preWake runs (runReviewWakeGate), with the saved
// options as they read after the stop. Unlike a continuation it fetches no
// head, writes no PR context and sets no pending marker: the turn is the
// person's text, at the head the review already has. The gate refuses a
// re-apply that changed anything but .claude/settings.json; one that changed
// that file (a new guard path after an upgrade) moves the record's settings
// digest to match, as a continuation's marker write does, so the next wake
// or follow-up compares against what is on disk. A refusal puts that file
// back, as a continuation's does.
func (fu *reviewFollowup) preWake(_ context.Context, snap workerSnapshot) (err error) {
	pre := snapshotReviewSettings(fu.inst)
	launchSum := fu.rec.ReadPlaces.SettingsSum
	putBack := watch.KeepReviewSettings(fu.inst, fu.rec.SettingsDigest, fu.rec.ReadPlaces)
	defer func() {
		if err != nil {
			putBackReviewSettings(fu.stderr, putBack)
		}
	}()
	post, err := runReviewWakeGate(fu.stderr, fu.inst, fu.rec, fu.sandbox, snap.Options, pre)
	if err != nil {
		return fu.gateRefusal(err)
	}
	if post == fu.rec.SettingsDigest && fu.rec.ReadPlaces.SettingsSum == launchSum {
		return nil
	}
	nr := fu.rec
	nr.SettingsDigest = post
	nr.GuardPath = watch.GuardPath()
	if err := saveStagedRecordFunc(fu.root, nr); err != nil {
		return fu.refuse(retaskStateUnknown, "the review's staged record can't be written, so the follow-up wasn't sent")
	}
	fu.rec = nr
	fu.wrote = true
	return nil
}

// gateRefusal is a refusal of the review's settings gate in a follow-up's
// words: the saved options' check gives options-drift, and every other check
// of the instance's settings settings-drift. The gate's reason names paths,
// flags and state words only, never a value.
func (fu *reviewFollowup) gateRefusal(err error) error {
	if err == nil {
		return nil
	}
	var de *watchDeferError
	if !errors.As(err, &de) {
		return err
	}
	if de.State == watchDeferSavedOptions {
		return fu.refuse(retaskOptionsDrift, "%s", de.Reason)
	}
	return fu.refuse(retaskSettingsDrift, "%s (%s)", de.Reason, de.State)
}

// reviewTarget is the staged review v names, if any: v's own staged record,
// or a review record of v's workspace whose instance is v's. A view built
// from a launch record names a review only when its instance is a review's.
func reviewTarget(v workerView) (watch.StagedRecord, bool) {
	if v.Staged != nil {
		return *v.Staged, true
	}
	if v.Root == "" || v.InstancePath == "" || !filepath.IsAbs(v.InstancePath) {
		return watch.StagedRecord{}, false
	}
	inst := filepath.Clean(v.InstancePath)
	for _, rec := range sessionlist.StagedReviewRecords(v.Root) {
		if rec.InstancePath != "" && filepath.IsAbs(rec.InstancePath) && filepath.Clean(rec.InstancePath) == inst {
			return rec, true
		}
	}
	return watch.StagedRecord{}, false
}

// reviewGuard is the core's first step. When the target is a niwa watch
// review (reviewTarget), a caller kind with no review handling (the CLI's
// dispatched-worker path, the observer, authority change, or a kind the core
// doesn't know) is refused not-dispatched. A follow-up and the wake pass go
// on only once the guard's checks pass, each refusing with nothing locked,
// written or run:
//
//   - no valid session id in the staged record: no-session-id;
//   - no list of read places, or a list of withheld names without one niwa
//     always lists (a review an older niwa staged): invalid-record;
//   - no launch options digest (a record staged before niwa kept one, until a
//     pass records it), no settings digest or an unusable instance path:
//     invalid-record;
//   - saved options that can't be read, or whose launch options digest isn't
//     the record's: options-drift;
//   - instance settings that can't be digested, or whose digest differs from
//     the record's settings digest at any path: settings-drift.
//
// The wake pass records a refusal here as a hold on the review's wake, under
// the refusal's word (settleReviewRefusal), so a drifted review is held for
// its drift ahead of anything the wake's own hooks would find.
//
// A watch continuation is let through unchecked here. Its own hooks already
// make these checks with watch's defer words (a capture miss never reaches
// the core, a missing or differing settings digest defers missing-digest or
// settings-digest, and the saved options pass CheckReviewSavedOptions), and
// it re-applies the settings and records the new digest itself. Running the
// guard's checks for it too would change the words a pass defers with, and
// the launch options digest would defer every review staged before it, which
// is the record the pass that is continuing it backfills.
func (r *retaskRun) reviewGuard() (retaskResult, error) {
	v := r.v
	rec, ok := reviewTarget(v)
	if !ok {
		return r.res, nil
	}
	switch r.c.Kind {
	case retaskCallerWatch:
		return r.res, nil
	case retaskCallerReviewFollowup, retaskCallerWake:
	default:
		return r.refuse(retaskNotDispatched, "it is a niwa watch review, which niwa dispatch didn't start; name the review by its handle, session id or short id to send it a follow-up")
	}
	if !workspace.ValidSessionID(rec.SessionID) {
		return r.refuse(retaskNoSessionID, "the review's staged record holds no session id: niwa watch didn't capture one when it staged the review, so there is no session to resume")
	}
	// Before the digests: no later pass gives this review a missing one.
	if rec.ReadPlaces == nil {
		return r.refuse(retaskInvalidRecord, "%s", stagedEarlierText(rec))
	}
	if hasOlderList(rec) {
		return r.refuse(retaskInvalidRecord, "%s", olderListText(rec))
	}
	if rec.LaunchOptionsDigest == "" {
		return r.refuse(retaskInvalidRecord, "the review's staged record holds no launch options digest: it was staged before niwa recorded one. The next niwa watch pass records it once the review is idle and its saved options pass the pass's check")
	}
	// The record is a file in the workspace, so a digest that isn't one
	// LaunchOptionsDigest could have written is refused as the record's fault,
	// not reported as drift in the saved options.
	if !watch.ValidLaunchOptionsDigest(rec.LaunchOptionsDigest) {
		return r.refuse(retaskInvalidRecord, "the review's staged record holds a launch options digest that isn't one niwa writes")
	}
	if rec.SettingsDigest == "" {
		return r.refuse(retaskInvalidRecord, "the review's staged record holds no settings digest, so its instance can't be checked; dismiss the review session and a later pass stages a fresh review")
	}
	if v.InstancePath == "" || !filepath.IsAbs(v.InstancePath) {
		return r.refuse(retaskInvalidRecord, "the review's instance path isn't one niwa derived")
	}
	jobsDir := removal.RecordStoreRoot(v.Spec.Records, enginebase.HomeDir(), os.Getenv)
	if jobsDir == "" {
		return r.refuse(retaskStateUnknown, "Claude Code's job state can't be read, so the review's saved options can't be checked")
	}
	opts, err := readSavedOptionsFunc(jobsDir, rec.SessionID)
	if err != nil {
		return r.refuse(retaskOptionsDrift, "the options Claude Code saved for the review session can't be read (%v)", err)
	}
	d, err := watch.LaunchOptionsDigest(opts)
	if err != nil {
		return r.refuse(retaskOptionsDrift, "the options Claude Code saved for the review session can't be read as options (%v)", err)
	}
	if d != rec.LaunchOptionsDigest {
		return r.refuse(retaskOptionsDrift, "the options Claude Code saved for the review session differ from the ones it saved when the review was staged, and a wake would re-apply them")
	}
	cur, err := watch.ReviewSettingsDigest(v.InstancePath)
	if err != nil {
		return r.refuse(retaskSettingsDrift, "the review instance's settings digest can't be taken")
	}
	changed, err := watch.ReviewSettingsDigestChanges(rec.SettingsDigest, cur)
	if err != nil {
		return r.refuse(retaskSettingsDrift, "the review's staged settings digest can't be read")
	}
	if len(changed) > 0 {
		return r.refuse(retaskSettingsDrift, "the review instance's settings changed since the review was staged (%s), and the session would load them", digestPathList(changed))
	}
	return r.res, nil
}
