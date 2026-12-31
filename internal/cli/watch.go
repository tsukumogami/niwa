package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/claudetrust"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/keyreport"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sandboxbin"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

var watchOnce bool

// watchScheduled is `--scheduled`: the pass an installed schedule's unit runs
// (see runScheduledWatchOnce).
var watchScheduled bool

// watchCapture is the session-id capture seam (a var so tests can substitute a
// fake). Production wires it to captureSessionID: the same jobs-dir cwd
// correlation `niwa dispatch` uses to recover a launched worker's resume-usable
// session UUID and short id.
var watchCapture = captureSessionID

// watchCaptureTimeout bounds the best-effort session-id capture in stageReview.
// It is shorter than the dispatch path's timeout because a capture miss here is
// non-fatal (the record simply saves without ids and that PR can never be
// Continued); the pass must not stall for long per PR on a host where capture
// does not resolve. A capture SUCCESS returns as soon as the job appears, so the
// full timeout is only ever paid on a genuine miss.
const watchCaptureTimeout = 10 * time.Second

func init() {
	watchCmd.Flags().BoolVar(&watchOnce, "once", false, "perform exactly one poll-and-dispatch pass and exit (the only supported mode)")
	watchCmd.Flags().BoolVar(&watchScheduled, "scheduled", false, "run the pass an installed schedule runs: lock first, then the install record, the preflight and the Claude Code check (exit 75 while waiting for Claude Code, 78 on a preflight failure)")
	rootCmd.AddCommand(watchCmd)
}

// reviewPlan is the resolved posture for a run. The dispatched review session
// always runs under the developer's real HOME, environment, and Claude daemon;
// sandbox records whether the OS no-egress sandbox is applied to it.
type reviewPlan struct {
	sandbox bool
}

// posture is the human-readable contract the run operates under, surfaced once
// per run so the operator always knows which guarantees are in force.
func (p reviewPlan) posture() string {
	return "sandboxed (OS no-egress boundary; agent drafts and waits, you submit)"
}

// resolveSandboxMode reads the single watch_sandbox switch from the global config
// and validates it. The default is the safe posture "required". An unrecognized
// value is a hard error, never silently coerced.
func resolveSandboxMode(gc *config.GlobalConfig) (string, error) {
	mode := "required"
	if gc != nil {
		if v := gc.Global.WatchSandbox; v != "" {
			mode = v
		}
	}
	switch mode {
	case "required", "off":
		return mode, nil
	default:
		return "", fmt.Errorf("invalid watch_sandbox %q (want required | off)", mode)
	}
}

// resolveMaxStaged reads the watch_max_staged switch from the global config and
// resolves it into the cross-run staged-agent cap, mirroring resolveSandboxMode.
// It follows the decision layer's `<= 0 -> default` convention: an unset value (0)
// resolves to watch.DefaultMaxStaged, and a positive value is honored as-is. Only a
// truly negative value is a hard error -- never silently coerced -- consistent with
// resolveSandboxMode rejecting an unrecognized mode.
func resolveMaxStaged(gc *config.GlobalConfig) (int, error) {
	max := 0
	if gc != nil {
		max = gc.Global.WatchMaxStaged
	}
	if max < 0 {
		return 0, fmt.Errorf("invalid watch_max_staged %d (must be >= 0; 0 means the default of %d)", max, watch.DefaultMaxStaged)
	}
	if max == 0 {
		return watch.DefaultMaxStaged, nil
	}
	return max, nil
}

// resolveDailyStageLimit reads [global].watch_daily_stage_limit: nil when the
// key is absent (no limit), the value when it is zero or more, and an error
// naming the key for a negative value.
func resolveDailyStageLimit(gc *config.GlobalConfig) (*int, error) {
	if gc == nil || gc.Global.WatchDailyStageLimit == nil {
		return nil, nil
	}
	n := *gc.Global.WatchDailyStageLimit
	if n < 0 {
		return nil, fmt.Errorf("invalid watch_daily_stage_limit %d (must be a whole number >= 0; 0 holds every new staging, and removing the key means no limit)", n)
	}
	return &n, nil
}

// ledgerLockWait is how long a pass waits for the staging ledger's lock; a
// var so tests can shorten it.
var ledgerLockWait = watch.LedgerLockWait

// stageLimit is the daily staging limit as one pass applies it. ledger is the
// open ledger, or nil when the pass can't count (the lock stayed busy, the
// platform has no file locking, or a reservation couldn't be written); then
// blocked says why and nothing new is staged.
type stageLimit struct {
	limit   int
	ledger  *watch.Ledger
	blocked string
}

// openStageLimit opens the staging ledger for a pass with a limit set. A
// ledger that can't be read fails the pass; a busy lock or a platform without
// file locking returns a blocked limit, so the pass stages nothing new and
// still continues reviews.
func openStageLimit(ctx context.Context, home string, limit int, started time.Time) (*stageLimit, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	l := &stageLimit{limit: limit}
	ledger, err := watch.OpenLedger(ctx, home, timeNow(), watch.PassLockHolder(os.Getpid(), started), ledgerLockWait)
	var busy *watch.LedgerBusyError
	var writeErr *watch.LedgerWriteError
	switch {
	case err == nil:
		l.ledger = ledger
	case errors.As(err, &busy):
		l.blocked = busy.Error()
	case errors.Is(err, filelock.ErrLockUnsupported):
		l.blocked = "file locking isn't supported on this host, so the ledger can't be counted"
	case errors.As(err, &writeErr):
		l.blocked = watch.SanitizeErrorLine(writeErr.Error())
	default:
		return nil, err
	}
	return l, nil
}

// room is how many new stagings the limit still allows this pass.
func (l *stageLimit) room() int {
	if l.ledger == nil {
		return 0
	}
	return max(l.limit-l.ledger.Count(), 0)
}

// block stops new staging for the rest of the pass, saying why.
func (l *stageLimit) block(reason string) {
	l.blocked = reason
}

// close releases the ledger lock, once.
func (l *stageLimit) close() {
	if l.ledger != nil {
		l.ledger.Close()
	}
}

// line is the pass's `staging limit` line for held new requests, reviews and
// documents together: what held them, and when the next place frees (the
// oldest counted entry plus 24 hours).
func (l *stageLimit) line(held int) string {
	if l.blocked != "" {
		return fmt.Sprintf("niwa watch: staging limit: %s; held %d new request(s), staging nothing new this pass", l.blocked, held)
	}
	count := l.ledger.Count()
	if oldest, ok := l.ledger.Oldest(); ok {
		return fmt.Sprintf("niwa watch: staging limit: held %d new request(s) (limit %d, %d staged in the last 24 hours); next place frees at %s",
			held, l.limit, count, oldest.Add(watch.LedgerWindow).UTC().Format(time.RFC3339))
	}
	return fmt.Sprintf("niwa watch: staging limit: held %d new request(s) (limit %d); nothing new stages until the limit is raised", held, l.limit)
}

// countLiveStaged counts the live staged review agents: entries in the liveness map
// whose value is true. It is the cross-run cap's occupancy input. A Defer'd session
// is live (it still holds an agent) and so counts; a future Continue (Issue 5)
// reuses one of these already-counted agents rather than adding one, so continuation
// is cap-neutral and must not inflate this count.
func countLiveStaged(live map[string]bool) int {
	n := 0
	for _, isLive := range live {
		if isLive {
			n++
		}
	}
	return n
}

// errSandboxOff refuses to stage, wake or open a session without the sandbox:
// only the sandbox holds what a session reads to its list (watch.ReadPlaces).
var errSandboxOff = errors.New("refusing to dispatch: watch_sandbox is \"off\", and niwa watch starts, wakes and opens sessions only in the OS sandbox. Run niwa config unset watch-sandbox to go back to the default, required")

// resolveReviewPlan turns the resolved sandbox mode into a plan. "off" is
// refused. "required" runs the capability probe and
// returns a sandboxed plan on success, or a fail-closed refusal when the OS
// sandbox cannot be enforced on this host, or Claude Code wouldn't hold a
// session to it (checkSandboxedHost).
func resolveReviewPlan(ctx context.Context, mode string) (reviewPlan, error) {
	if mode == "off" {
		return reviewPlan{}, errSandboxOff
	}
	if err := sandboxCapabilityCheck(ctx); err != nil {
		// A bwrap from another install than the profile's (a second tsuku
		// home, say) isn't fixed by running setup-sandbox once: that would
		// move the one-attachment profile off the bwrap it covers now. Give
		// the real choices instead of the one-time-setup hint. Either way,
		// turning the sandbox off comes after the choices, as OffNote, not
		// as one of them.
		var uncovered sandboxbin.Uncovered
		if errors.As(err, &uncovered) && !uncovered.SameInstall() {
			return reviewPlan{}, fmt.Errorf("refusing to dispatch: watch_sandbox=required but the OS sandbox cannot be enforced here: %w\n"+
				"  your choices:\n    - %s\n%s", err, strings.Join(uncovered.Choices(), "\n    - "), sandboxbin.OffNote)
		}
		return reviewPlan{}, fmt.Errorf("refusing to dispatch: watch_sandbox=required but the OS sandbox cannot be enforced here: %w\n"+
			"  run `niwa setup-sandbox` once to enable it\n%s", err, sandboxbin.OffNote)
	}
	if err := checkSandboxedHostFunc(ctx); err != nil {
		return reviewPlan{}, err
	}
	return reviewPlan{sandbox: true}, nil
}

var watchCmd = &cobra.Command{
	Use:         "watch",
	Annotations: map[string]string{applyPipelineAnnotation: "true"},
	Short:       "Stage review agents for PRs you were directly requested on",
	Long: `watch --once performs a single poll-and-dispatch pass: it finds open PRs
on GitHub where you are the directly-requested reviewer (intersected with the
repos in your niwa workspace), and for each new one dispatches a review agent
that reads the PR in an isolated clone and drafts a review.

You run it from a plain terminal, or a schedule does (niwa watch schedule
install sets one up). An agent session is refused with person-only, before
anything is staged.

In every mode the agent only drafts a review and waits -- it never posts;
you read the draft and submit it yourself. The review session always runs under
your real HOME, environment, and Claude daemon, so it can read the linked issue,
CI, and threads a good review needs. Containment is governed by a single global
setting. watch_sandbox (required by default) applies the OS no-egress sandbox to
the dispatched session and refuses to dispatch when it cannot be enforced on this
host. With watch_sandbox = off nothing is staged, woken or opened. Each run
reports the posture it is operating under.

watch_max_staged, a second global setting, caps how many staged sessions, reviews
and document sessions together, may be live at once, across runs; a dismissed
session frees its place on the next pass, and reviews are staged first. 0 (the
default) means a cap of ` + fmt.Sprint(watch.DefaultMaxStaged) + `, and a negative value is refused.
Whatever the cap, one pass stages at most ` + fmt.Sprint(watch.DefaultPerRunBound) + ` new sessions. Set it with
niwa config set watch-max-staged <n>.

watch_daily_stage_limit caps how many new reviews passes stage in any rolling
24 hours, across every workspace on the host, counted in ~/.niwa/watch-ledger.json.
Unset means no limit and 0 holds every new staging; continuing a review never
counts. Set it with niwa config set watch-daily-stage-limit <n>.

A review runs on the model the [global] dispatch_model setting names, resolved
as niwa dispatch resolves it, and a continued review keeps that model. With no
dispatch_model set, the review gets no --model and runs on Claude Code's own
default model, as a dispatch with no --model does.

--scheduled runs the pass the way an installed schedule's unit does: it takes
the workspace's pass lock first, reads the install record, checks the
binaries, the GitHub token, CLAUDE_CONFIG_DIR and the sandbox, and stages
nothing while Claude Code isn't running. It never starts a Claude daemon. It
exits 75 while waiting for Claude Code and 78 when the preflight fails; a pass
without it never exits with either. Type it to reproduce a scheduled pass.

To open or resume a staged review, run niwa watch open <handle> with the
handle the pass printed. It checks on this host that the pull request still
requests your review and wasn't force-pushed off the reviewed commit, and only
then attaches to the review session; a stale review is reported and not opened.
Attaching through Claude Code directly skips that check.

niwa watch staged lists the staged reviews, ready before draft and oldest
first, with each one's state as the last pass found it. It reads only the
staged records: no network call, no token and no lock.

niwa watch draft <handle> prints the draft a staged review wrote, cleaned,
without opening its instance; the review's session id or short id names it
too. It reads the same way: no network call and no koto call.

It is a stateless single-shot verb -- no daemon, no resident process. A staged
session you no longer want is dismissed from the Claude Code agents view.
See docs/guides/watch-reviews.md.`,
	RunE: runWatchOnce,
}

// runWatchOnce is `niwa watch --once`: it classifies the working directory,
// takes the workspace's pass lock, runs one pass (runWatchPass) and records the
// pass's outcome in watch-status.json while still holding the lock.
//
// The lock is an admission check at the command's entry, like the refusal
// outside a workspace: the pass body runs exactly as it does without it. A
// pass that finds the lock held doesn't wait; it says who holds it and exits 0
// without touching the record, which only the holder writes. Classification
// runs before global config loading, so the refusal outside a workspace comes
// first and a pass that never reached the lock writes no record.
//
// An agent session is refused before any of it, scheduled or not.
func runWatchOnce(cmd *cobra.Command, _ []string) error {
	if err := refuseAgentCaller("watch --once", "from a plain terminal, outside any agent session, or by a schedule", "nothing was staged"); err != nil {
		return err
	}
	if watchScheduled {
		return runScheduledWatchOnce(cmd)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("niwa watch: getting working directory: %w", err)
	}
	class, err := workspace.ClassifyCwd(cwd)
	if err != nil {
		return fmt.Errorf("niwa watch: classifying working directory: %w", err)
	}
	if class.WorkspaceRoot == "" {
		return fmt.Errorf("niwa watch: not inside a niwa workspace; run watch from within a workspace")
	}
	root := class.WorkspaceRoot

	home, err := watchHomeDir()
	if err != nil {
		return err
	}

	start := timeNow()
	release, err := watch.TakePassLock(home, root, os.Getpid(), start)
	switch {
	case err == nil:
		defer release()
	case errors.Is(err, filelock.ErrLockUnsupported):
		// No flock here: run unlocked, as every pass did before the lock, and
		// write no record, since only a lock holder may write it.
		_, passErr := runWatchPass(cmd, cwd, root, "")
		return passErr
	case errors.Is(err, filelock.ErrLockHeld):
		printSkipLine(cmd, err, scheduleInterval(home, root))
		return nil
	default:
		return fmt.Errorf("niwa watch: taking the pass lock: %w", err)
	}

	res, passErr := runWatchPass(cmd, cwd, root, "")
	r := watch.PassResult{
		Start:              start,
		End:                timeNow(),
		Outcome:            watch.OutcomeOK,
		Staged:             res.staged,
		Deferred:           res.deferred,
		HeldByLimit:        res.heldByLimit,
		LaunchRefused:      res.launchRefused,
		LaunchRetryWaiting: res.launchRetryWaiting,
	}
	if passErr != nil {
		r.Outcome = watch.OutcomeFailed
		r.Err = passErr
	}
	// The record never changes the pass's own result: a write failure is
	// reported and the pass's exit status stands.
	if err := recordPassFunc(home, root, r); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa watch: warning: %v\n", err)
	}
	return passErr
}

// recordPassFunc writes the pass's outcome record; a var so tests can fail it.
var recordPassFunc = watch.RecordPass

// watchUserHomeDir resolves the home directory; a var so a test can return an
// empty one with no error, which os.UserHomeDir does on some platforms.
var watchUserHomeDir = os.UserHomeDir

// watchHomeDir resolves the home directory the pass lock and the records live
// under, refusing in plain words when there is none.
func watchHomeDir() (string, error) {
	home, err := watchUserHomeDir()
	if err != nil {
		return "", fmt.Errorf("niwa watch: resolving the home directory for the pass lock: %w", err)
	}
	if home == "" {
		return "", fmt.Errorf("niwa watch: the home directory resolved to an empty path; set HOME so the pass lock has somewhere to live")
	}
	return home, nil
}

// scheduleInterval is the installed schedule's interval for the workspace, or
// zero when no install record can be read, so the hung-holder threshold is
// HungThreshold's floor without one.
func scheduleInterval(home, root string) time.Duration {
	rec, err := watch.LoadScheduleRecord(home, root)
	if err != nil {
		return 0
	}
	return rec.Interval()
}

// printSkipLine prints the line for a pass that found the lock held: the
// plain skip on stdout, or the hung-holder warning on stderr once the holder
// has run past the threshold the interval gives. The holder line passes
// through the pass's one sanitizer first.
func printSkipLine(cmd *cobra.Command, lockErr error, interval time.Duration) {
	holder := watch.SanitizeErrorLine(watch.HolderFromLockError(lockErr))
	line, warning := watch.SkipLine(holder, timeNow(), watch.HungThreshold(interval))
	if warning {
		fmt.Fprintln(cmd.ErrOrStderr(), line)
	} else {
		fmt.Fprintln(cmd.OutOrStdout(), line)
	}
}

// watchPassResult is what a pass reports for the outcome record.
type watchPassResult struct {
	staged, deferred, heldByLimit int
	// launchRefused counts the launches Claude Code refused this pass, and
	// launchRetryWaiting the PRs left alone while an earlier refusal's
	// backoff runs.
	launchRefused, launchRetryWaiting int
}

// runWatchPass is the single poll-and-dispatch pass, run under the pass lock.
// It is fail-closed (refuses to dispatch where containment cannot be enforced)
// and fail-loud (reports and exits non-zero on a poll/dispatch failure,
// recording nothing it could not stage safely). cwd and root are the working
// directory and the workspace root runWatchOnce classified. token is the
// GitHub token a scheduled pass's preflight already resolved; a hand-run pass
// passes "" and the pass resolves its token as it always has.
func runWatchPass(cmd *cobra.Command, cwd, root, token string) (watchPassResult, error) {
	ctx := cmd.Context()
	var res watchPassResult

	// (1) Preflight: resolve the sandbox posture from the single global switch
	// BEFORE creating any instance. This refuses in the required-but-unenforceable
	// case; otherwise it yields a plan the per-PR stage applies. A capability probe
	// runs here (not per PR) when the sandbox is required.
	gc, err := config.LoadGlobalConfig()
	if err != nil {
		return res, fmt.Errorf("niwa watch: error: loading %s: %w", globalConfigPathForError(), err)
	}
	mode, err := resolveSandboxMode(gc)
	if err != nil {
		return res, fmt.Errorf("niwa watch: %w", err)
	}
	maxStaged, err := resolveMaxStaged(gc)
	if err != nil {
		return res, fmt.Errorf("niwa watch: %w", err)
	}
	dailyLimit, err := resolveDailyStageLimit(gc)
	if err != nil {
		return res, fmt.Errorf("niwa watch: %w", err)
	}
	plan, err := resolveReviewPlan(ctx, mode)
	if err != nil {
		return res, fmt.Errorf("niwa watch: %w", err)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "niwa watch: %s\n", plan.posture())
	if _, err := provision.LookClaude(); err != nil {
		return res, fmt.Errorf("niwa watch: claude binary not found in PATH; install Claude Code before watching")
	}

	scope, watchCfg, err := workspaceScope(cwd)
	if err != nil {
		return res, fmt.Errorf("niwa watch: reading workspace repos: %w", err)
	}

	// (2) Poll every enabled source. Each source's failures are fail-loud: a
	// broken poll must not look like "nothing to review", and it makes the
	// pass exit non-zero. But one source's failure never stops the other: a
	// review poll that fails still lets the document source run, and the
	// reverse. reviewErr is the review source's one failure, returned at the
	// end of the pass; the document source prints each of its failures as it
	// meets them. The document source polls only when the workspace turns it
	// on; a pass with it off removes its state and makes no document call.
	if token == "" {
		token = provision.GitHubToken()
	}
	client := github.NewAPIClient(token)
	out := cmd.OutOrStdout()
	review := &reviewSource{cmd: cmd, root: root, cwd: cwd, token: token, client: client, plan: plan, scope: scope}
	// The review source runs unless the workspace sets [watch] reviews =
	// false. With it off the pass makes no review poll and no review
	// decision, so it stages, continues and records no review, and the rest
	// of the pass reads it as a source that found nothing. Prune gets no
	// requested set, as after a failed poll, so a review staged before the
	// switch is kept while its session lives and discarded once it ends.
	reviewsOn := watchCfg.ReviewsEnabled()
	var reviewErr error
	if !reviewsOn {
		fmt.Fprintln(out, "niwa watch: reviews: off ([watch] reviews = false); no pull request is polled or staged")
	} else if err := review.Poll(ctx); err != nil {
		reviewErr = err
	}
	var docFailed bool
	docs, err := newDocumentSource(cmd, root, cwd, client, plan, scope)
	if err != nil {
		fmt.Fprintf(out, "niwa watch: documents: %s\n", watch.SanitizeErrorLine(err.Error()))
		docFailed = true
		docs = nil
	}
	if docs != nil {
		if err := docs.Poll(ctx); err != nil {
			fmt.Fprintf(out, "niwa watch: %v\n", err)
			docFailed = true
		}
	}

	// Staged-record GC (runs EACH PASS, before the decision): prune records whose
	// session is dead; a record that fails freshness (PR closed/no longer
	// requested, or force-pushed off the dispatched head) is kept while its session
	// is live, so the PR is never staged twice. This is the record-layer
	// counterpart to reapOpportunistically -- it bounds record-store growth and
	// frees capacity on dismissal, and it runs before liveStagedSessions/Decide so a
	// dead record never inflates the live-count or suppresses a re-fire. A
	// per-record failure is skipped, not fatal: one bad record must not abort the
	// pass (fail-safe), matching the shipped skip-malformed contract. It walks
	// review and document records alike.
	requested := review.requested()
	pruneStagedRecords(ctx, out, root, client, requested, review.polledByIdentity())
	if home, err := reviewHomeDir(); err == nil {
		if err := watch.SweepLaunchSettings(home, root, timeNow()); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "niwa watch: warning: couldn't remove settings files of sessions whose instances are gone: %s\n",
				removal.StripControls(removal.StripBidi(strings.ReplaceAll(err.Error(), "\n", "; "))))
		}
	}
	// A refused launch's record goes once its PR is no longer requested. A
	// failed review poll answers nothing about that (requested is nil), so the
	// records stay until a pass that polled.
	if requested != nil {
		if err := watch.PruneLaunchFailures(root, requested); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "niwa watch: warning: pruning the refused-launch record: %s\n", watch.SanitizeErrorLine(err.Error()))
		}
	}

	// Liveness anchor: for every staged record, ask whether a Claude Code job is
	// still rooted in its instance. A dismissed or crashed-and-reaped session has
	// no live job, so its PR re-fires fresh on a new head; a still-running review
	// suppresses the re-fire (Defer). continuableRecs additionally carries, per PR
	// identity, the record of a live session that is safe to context-preserving-
	// resume (detached-idle with a valid captured resume id, not halted, with a
	// recorded settings digest and saved options the plan's posture accepts) --
	// the Continue input. Reviews are keyed by PR identity (HandledIdentity) and
	// documents by handle, so the two never collide; both count toward the cap.
	live, continuableRecs, err := liveStagedSessions(ctx, root, plan.sandbox)
	if err != nil {
		return res, fmt.Errorf("niwa watch: reading staged records: %w", err)
	}
	review.live, review.continuableRecs = live, continuableRecs

	// Every source decides before the pause step, so a paused pass can record
	// what each would have staged. Deciding stages nothing: the review
	// source reads the handled set and confirms heads, and the document
	// source settles any staging an earlier pass cut short.
	var plans []watch.SourcePlan
	if reviewsOn && reviewErr == nil {
		plans, reviewErr = review.Decide(ctx)
	}
	var docPlans []watch.SourcePlan
	if docs != nil {
		if docPlans, err = docs.Decide(ctx); err != nil {
			fmt.Fprintf(out, "niwa watch: documents: %s\n", watch.SanitizeErrorLine(err.Error()))
			docFailed = true
			docPlans = nil
		}
		docFailed = docFailed || docs.failed
	}

	// Pause: prune has run and every source has decided, so a paused pass
	// records what it would have staged or continued from each source, and
	// stops before the budget, the staging switch and the continuation branch.
	// A pause file that can't be read fails the pass rather than reading as
	// "not paused".
	//
	// Before it, every staged review with a session id gets its watch
	// mapping, so a review staged before the mapping existed, or one whose
	// session a SessionStart hook mapped, is found by its session id from
	// this pass on, paused or not.
	syncReviewMappings(out, root, defaultJobsDir())
	paused, err := recordPausedPass(out, root, review, reviewErr == nil, docPlans, !docFailed)
	if err != nil {
		return res, fmt.Errorf("niwa watch: %w", err)
	}
	if paused {
		return res, passFailure(reviewErr, nil, nil, nil, docFailed)
	}

	// Cross-run staged-agent cap (Issue 4): count the live staged agents (the prune
	// above has already removed dead records, so this reflects real occupancy),
	// then compose the cap with the per-run bound into a per-pass fresh budget. Only
	// Fresh consumes the budget; Noop-adopt and Defer proceed regardless. A
	// Continue reuses one of these already-counted live agents, so it is
	// cap-neutral and must NOT be gated on this budget. The sources share the
	// budget: reviews are offered it first, then documents.
	liveCount := countLiveStaged(live)
	budget := watch.StageBudget(watch.DefaultPerRunBound, maxStaged, liveCount)

	// Count the fresh reviews the decision planned so we can report when the cap
	// leaves some pending (unrecorded) for a later pass.
	freshPlanned := 0
	for _, p := range plans {
		if p.Kind == watch.Fresh {
			freshPlanned++
		}
	}
	// Daily staging limit: only with watch_daily_stage_limit set. The ledger
	// lock is taken here, just before the staging switch, and held until the
	// pass returns, so another workspace's pass can't count the same free
	// place. The budget becomes the smaller of the cap's room and the
	// limit's; with no limit set the ledger is never touched. Reviews and
	// documents both count, each staging one ledger entry under its source.
	st := &passStaging{root: root, budget: budget}
	if dailyLimit != nil {
		home, err := watchHomeDir()
		if err != nil {
			return res, err
		}
		st.limit, err = openStageLimit(ctx, home, *dailyLimit, timeNow())
		if err != nil {
			return res, fmt.Errorf("niwa watch: %w", err)
		}
		defer st.limit.close()
		// A pass that can't count (busy lock, no file locking) holds every
		// eligible request by the limit, whatever the cap's room.
		if room := st.limit.room(); room < st.budget || st.limit.blocked != "" {
			st.budget = room
			st.limitBinds = true
		}
	}
	budget = st.budget
	// refusedNames are the PRs whose launch Claude Code refused this pass,
	// and waits the PRs left alone while an earlier refusal's backoff runs.
	var refusedNames []string
	var waits []refusalWait

	capBlocked := budget < freshPlanned
	if capBlocked && !st.limitBinds {
		if budget <= 0 {
			fmt.Fprintf(out, "niwa watch: staged-agent cap reached (%d live staged, cap %d); %d eligible fresh review(s) stay pending (unrecorded) for a later pass\n",
				liveCount, maxStaged, freshPlanned)
		} else {
			fmt.Fprintf(out, "niwa watch: staged-agent cap: staging %d of %d eligible fresh review(s) this pass (%d live staged, cap %d); the rest stay pending for a later pass\n",
				budget, freshPlanned, liveCount, maxStaged)
		}
	}

	// The review source stops at its first failure, as it always has, but the
	// failure stays inside the source: it charges no budget, and the document
	// source below still runs with whatever the reviews left. A review refused
	// over its pull request's own files, or a staged one whose new head couldn't
	// be put into its instance, says nothing about the next one: the source
	// goes on, and the pass fails once the others were tried.
	var passedOver []error
	for _, p := range plans {
		if reviewErr != nil {
			break
		}
		pr := p.Item.(github.PRRef)
		if p.Kind != watch.Fresh {
			// Continue, Noop and Defer stage nothing new; Commit applies them.
			if err := review.Commit(ctx, p); err != nil {
				var notRefreshed *reviewNotRefreshedError
				if errors.As(err, &notRefreshed) {
					passedOver = append(passedOver, err)
					continue
				}
				reviewErr = err
			}
			continue
		}
		// Cap/per-run budget: stage only while budget remains. Surplus Fresh stays
		// unrecorded so the next pass re-decides it oldest-first (backfill). Because
		// Decide already ordered plans oldest-first, staging the first `budget` here
		// preserves that ordering. Continue is cap-neutral and is NOT gated at
		// this site.
		if !st.room(&res) {
			continue
		}
		entry, ok := st.reserve(watch.SourceGitHub, p.Key)
		if !ok {
			continue
		}
		if err := review.Stage(ctx, p); err != nil {
			st.release(cmd.ErrOrStderr(), entry, fmt.Sprintf("%s/%s#%d", pr.Owner, pr.Repo, pr.Number))
			// Under the launch floor the PR is deferred like a cap-blocked one:
			// unrecorded, outside the budget, and the pass carries on.
			var def *admissionDeferred
			if errors.Is(err, errAdmissionDeferred) && errors.As(err, &def) {
				fmt.Fprintln(out, deferLine(pr.Number, def.Verdict))
				res.deferred++
				continue
			}
			// A launch Claude Code refused never produced a session: the
			// head stays unrecorded, the refusal is recorded for a later
			// pass to retry, and this pass carries on to the other PRs. It
			// fails once they are all tried (refusedLaunchesError).
			var refused *launchRefusedError
			if errors.As(err, &refused) {
				recordRefusedLaunch(cmd.ErrOrStderr(), root, pr, refused)
				res.launchRefused++
				refusedNames = append(refusedNames, p.Key)
				continue
			}
			// An earlier refusal's backoff still runs: nothing was
			// provisioned, and the pass carries on.
			var wait *launchBackoffError
			if errors.As(err, &wait) {
				fmt.Fprintln(out, backoffLine(pr, wait.failure))
				res.launchRetryWaiting++
				waits = append(waits, refusalWait{name: p.Key, failure: wait.failure})
				continue
			}
			// Fail loud. A failed stage whose instance the removal rule
			// passed was destroyed and left the PR unrecorded, so a later
			// run re-attempts it; one whose instance the rule kept recorded
			// the PR handled at this head (see stageReview), so a later run
			// stages it again only once its head moves. A launch the host's
			// setup stopped (launchSetupFailedError) fails here too, at once
			// and naming its cause, with no refused-launch record and the
			// head unrecorded, so the pass after the fix stages it.
			err = fmt.Errorf("niwa watch: staging %s/%s#%d: %w", pr.Owner, pr.Repo, pr.Number, err)
			if errors.Is(err, removal.ErrReviewFiles) {
				passedOver = append(passedOver, err)
				continue
			}
			reviewErr = err
			continue
		}
		res.staged++
	}
	for _, err := range slices.Backward(passedOver) {
		if reviewErr == nil {
			reviewErr = err
		} else {
			reviewErr = fmt.Errorf("%w; %w", err, reviewErr)
		}
	}
	// The document source takes what the reviews left of the budget: the
	// reviews staged this pass are already in res.staged, and a review that
	// failed took nothing.
	docCapBlocked := false
	var docWaits []docWait
	if docs != nil {
		dr := runDocumentPlans(ctx, out, docs, docPlans, st, &res)
		docCapBlocked = dr.capBlocked
		docFailed = docFailed || dr.failed
		docWaits = dr.waits
	}

	st.settle(out, &res)
	if res.staged == 0 && !capBlocked && !docCapBlocked && res.deferred == 0 && res.heldByLimit == 0 &&
		res.launchRefused == 0 && res.launchRetryWaiting == 0 && !docFailed && reviewErr == nil {
		// Only claim "nothing to stage" when the pass genuinely had nothing to do; a
		// cap-blocked, floor-deferred, refused or backed-off pass already reported
		// that eligible PRs stay pending, and a failed one says what failed.
		fmt.Fprintln(out, "niwa watch: nothing to stage")
	}
	// A launch still refused at the PR's head, or a document staging still
	// failing at its accepted commit, fails a pass that waited it out and
	// staged nothing, so the failure streak, and the notice that reads it,
	// sees a failure that never clears. A pass that staged something else
	// succeeded for that and ends ok, the wait still counted.
	if res.staged > 0 {
		waits = nil
		docWaits = nil
	}
	return res, passFailure(reviewErr, refusedNames, waits, docWaits, docFailed)
}

// passFailure is the pass's error from its sources' failures: the review
// source's own error, the review launches Claude Code refused, the refused
// launches a pass that staged nothing only waited on, the failed document
// stagings it only waited on, and the document source's sentinel, joined in
// that order. The first one present is wrapped, so errors.Is still finds it.
func passFailure(reviewErr error, refusedNames []string, waits []refusalWait, docWaits []docWait, docFailed bool) error {
	var errs []error
	if reviewErr != nil {
		errs = append(errs, reviewErr)
	}
	if len(refusedNames) > 0 {
		errs = append(errs, refusedLaunchesError(refusedNames))
	}
	if len(waits) > 0 {
		errs = append(errs, refusalWaitError(waits))
	}
	if len(docWaits) > 0 {
		errs = append(errs, docWaitError(docWaits))
	}
	if len(errs) == 0 {
		if docFailed {
			return errDocumentSourceFailed
		}
		return nil
	}
	err := errs[0]
	for _, more := range errs[1:] {
		err = fmt.Errorf("%w; %s", err, more.Error())
	}
	if docFailed {
		err = fmt.Errorf("%w; the document source also reported a failure, see the lines above", err)
	}
	return err
}

// passStaging is the pass's staging budget, shared by its sources in order:
// the room the cap and the per-pass bound leave and, with
// watch_daily_stage_limit set, the daily limit's ledger.
type passStaging struct {
	root   string
	budget int
	// limit is the open ledger, nil with no limit set. limitBinds is set when
	// the limit's room is what bounds this pass: it was the smaller at the
	// start, or a reservation failed and stopped new staging.
	limit      *stageLimit
	limitBinds bool
	// leftover counts the fresh plans this pass doesn't attempt once the
	// budget is spent. They are held by the limit when a limit is set and its
	// room was the smaller; otherwise (no limit, or the cap's room the smaller
	// or equal) they count as deferred, so `deferred` means the same thing
	// whether or not the limit key is set.
	leftover int
}

// room reports whether the budget has room for one more staging. When it
// hasn't, the plan counts as left over.
func (st *passStaging) room(res *watchPassResult) bool {
	if res.staged >= st.budget {
		st.leftover++
		return false
	}
	return true
}

// reserve writes a staging's ledger entry before its session launches, so a
// crash can only over-count; with no limit set it does nothing. A reservation
// that can't be written stops new staging for the rest of the pass, and the
// plan counts as left over.
func (st *passStaging) reserve(source, identity string) (watch.LedgerEntry, bool) {
	if st.limit == nil {
		return watch.LedgerEntry{}, true
	}
	entry := watch.LedgerEntry{
		At:        timeNow().UTC().Format(time.RFC3339),
		Workspace: hostdir.WorkspaceKey(st.root),
		Source:    source,
		Identity:  identity,
	}
	if err := st.limit.ledger.Reserve(entry); err != nil {
		st.limit.block(watch.SanitizeErrorLine(err.Error()))
		st.budget = 0
		st.limitBinds = true
		st.leftover++
		return watch.LedgerEntry{}, false
	}
	return entry, true
}

// release removes a failed staging's ledger entry again; label names the
// request in the warning when it can't.
func (st *passStaging) release(errOut io.Writer, entry watch.LedgerEntry, label string) {
	if st.limit == nil {
		return
	}
	if err := st.limit.ledger.Release(entry); err != nil {
		fmt.Fprintf(errOut, "niwa watch: warning: the failed stage of %s still counts toward the daily staging limit: %v\n", label, err)
	}
}

// settle reports the plans the budget left over, once every source ran:
// held by the limit, with its line, or deferred.
func (st *passStaging) settle(out io.Writer, res *watchPassResult) {
	if st.leftover == 0 {
		return
	}
	if st.limitBinds {
		res.heldByLimit += st.leftover
		fmt.Fprintln(out, st.limit.line(st.leftover))
	} else {
		res.deferred += st.leftover
	}
}

// recordPausedPass is the pass's pause step. With no pause file it returns
// false and the pass goes on. With one, it records what each source would have
// done and returns true, so nothing new is staged from any source.
//
// For reviews it decides again with the bound set to every polled PR (Decide
// reads a bound of zero or less as its default of three, so the bound is never
// below one), and records each Fresh plan as new and each Continue plan as an
// update. For documents it records each Fresh plan as new, at the accepted
// document's commit. An entry its source no longer returns is dropped; a source whose
// poll or decision failed this pass (reviewOK or docsOK false) returned
// nothing to compare against, so its entries are kept as they were. It writes
// the file back and prints the paused line.
func recordPausedPass(out io.Writer, root string, review *reviewSource, reviewOK bool, docPlans []watch.SourcePlan, docsOK bool) (bool, error) {
	home, err := watchHomeDir()
	if err != nil {
		return false, err
	}
	p, err := watch.LoadPause(home, root)
	if err != nil {
		return false, err
	}
	if p == nil {
		return false, nil
	}
	polled := map[string]bool{}
	var seen []watch.Seen
	if reviewOK {
		for _, pr := range review.prs {
			if review.scope.Contains(pr.Owner, pr.Repo) {
				polled[watch.WaitingKey(watch.SourceGitHub, watch.HandledIdentity(pr.Owner, pr.Repo, pr.Number))] = true
			}
		}
		continuable := make(map[string]bool, len(review.continuableRecs))
		for id := range review.continuableRecs {
			continuable[id] = true
		}
		for _, pl := range watch.Decide(review.prs, review.scope, review.handled, review.live, continuable, review.heads, max(len(review.prs), 1)) {
			id := watch.HandledIdentity(pl.PR.Owner, pl.PR.Repo, pl.PR.Number)
			switch pl.Kind {
			case watch.Fresh:
				seen = append(seen, watch.Seen{Key: watch.WaitingKey(watch.SourceGitHub, id), Kind: watch.WaitingNew, Head: review.heads[id]})
			case watch.Continue:
				seen = append(seen, watch.Seen{Key: watch.WaitingKey(watch.SourceGitHub, id), Kind: watch.WaitingUpdate, Head: review.heads[id]})
			}
		}
	}
	for _, pl := range docPlans {
		key := watch.WaitingKey(watch.SourceDocuments, pl.Key)
		polled[key] = true
		if pl.Kind == watch.Fresh {
			seen = append(seen, watch.Seen{Key: key, Kind: watch.WaitingNew, Head: pl.Item.(docPlan).entry.Commit})
		}
	}
	for k := range p.Waiting {
		source, _, _ := strings.Cut(k, "|")
		if (source == watch.SourceDocuments && !docsOK) || (source != watch.SourceDocuments && !reviewOK) {
			polled[k] = true
		}
	}
	p.Observe(seen, polled, timeNow())
	if err := watch.SavePause(home, root, *p); err != nil {
		return false, err
	}
	fmt.Fprintf(out, "niwa watch: staging paused since %s: %d waiting\n", p.Since, len(p.Waiting))
	return true, nil
}

// liveStagedSessions reads the staged-record store once and returns, per PR
// identity: (1) whether a Claude Code job is still rooted in its recorded
// instance (the liveness anchor the cap and Defer both key on), and (2) for a
// live session that is safe to context-preserving-resume, the record to resume
// (the continuation input). It is best-effort per record: a record that fails to
// load is skipped, not fatal. When several records share a PR identity, any live
// session marks the PR live; continuation, however, requires an UNAMBIGUOUS
// single continuable record for the identity -- if two live sessions for the
// same PR both classify continuable, neither is continued (fail-closed to Defer)
// rather than guessing which to resume. sandbox is the pass's plan, which the
// saved options are checked against. It isn't read-only: a continuable record
// with no launch options digest has one written to it
// (backfillLaunchOptionsDigest).
func liveStagedSessions(ctx context.Context, root string, sandbox bool) (live map[string]bool, continuable map[string]watch.StagedRecord, err error) {
	handles, err := watch.ListStagedHandles(root)
	if err != nil {
		return nil, nil, err
	}
	jobsDir := defaultJobsDir()
	now := timeNow()
	rows := newSessionRows(ctx, root)
	live = map[string]bool{}
	continuable = map[string]watch.StagedRecord{}
	ambiguous := map[string]bool{}
	for _, h := range handles {
		rec, err := watch.LoadStagedRecord(root, h)
		if err != nil {
			continue // a malformed/partial record is not evidence of a live session
		}
		if rec.IsDocument() {
			// A document session counts toward the cap under its own key and is
			// never continued: a document's live draft already holds its handle.
			if removalpass.InstanceHasLiveJob(jobsDir, rec.InstancePath) {
				live[documentLiveKey(h)] = true
			}
			continue
		}
		id := watch.HandledIdentity(rec.Owner, rec.Repo, rec.Number)
		if !removalpass.InstanceHasLiveJob(jobsDir, rec.InstancePath) {
			continue
		}
		live[id] = true
		if !recordContinuable(jobsDir, rec, now, sandbox, rows) {
			continue
		}
		// A review a program holds is live and never continued. One that could be
		// continued but for the hold keeps every other review of its pull request
		// from it too, as two that could be continued do without a hold. A held
		// one the check above turned down doesn't, since a review that couldn't
		// be continued, held or not, is no choice between two. The prune has said
		// it is held, and the retask core asks again under the instance's lock.
		if programHoldFunc(root, rec.InstancePath, rec.SessionID).Reason != "" {
			delete(continuable, id)
			ambiguous[id] = true
			continue
		}
		// A continuable record's saved options passed CheckReviewSavedOptions
		// just now, so a record staged before launch options digests were kept
		// gets its digest here, and a follow-up through niwa retask no longer
		// refuses it as invalid-record.
		rec = backfillLaunchOptionsDigest(root, jobsDir, rec, sandbox)
		if ambiguous[id] {
			continue
		}
		if _, seen := continuable[id]; seen {
			// A second continuable record for the same PR: refuse to pick one.
			delete(continuable, id)
			ambiguous[id] = true
			continue
		}
		continuable[id] = rec
	}
	return live, continuable, nil
}

// timeNow is a seam over time.Now so continuation-liveness tests can pin the
// clock. It matches the reaper's injected-clock convention.
var timeNow = time.Now

// recordContinuable reports whether a live staged record is safe to
// context-preserving-resume: it must carry a valid captured resume id (a UUID)
// AND a safe short id (needed to stop the prior process), pass the two-way
// liveness cross-check (sessionLive on the id AND removalpass.InstanceHasLiveJob on the
// instance), and classify as detached-idle. A stopped session whose job state
// still reads done after `claude stop` reads detached-idle too, so a review a
// gate refusal left stopped is continued once the cause is gone; one whose
// state reads stopped isn't (niwa#1384). The record must also not be halted or
// have an older list (hasOlderList), must carry the settings digest the gate
// compares against, and the options Claude Code saved with the job
// must pass watch.CheckReviewSavedOptions for this pass's posture. Any failure
// -> not continuable (Defer), and Defer stops nothing, so a cause that persists
// doesn't stop the review on every pass. This is the fail-closed gate:
// Continue fires only on positive confirmation across every axis.
//
// rows is the pass's session listing, read only for a job state that reads
// working with the turn over (reviewSessionIdle); nil leaves such a review
// deferred. No lock is held here, so a turn can start after this answer. It
// only nominates the review: the continuation reads both again under the
// instance's lock before it stops anything.
func recordContinuable(jobsDir string, rec watch.StagedRecord, now time.Time, sandbox bool, rows *sessionRows) bool {
	if !workspace.ValidSessionID(rec.SessionID) {
		return false // no resume-usable id captured: can never Continue (stays Defer)
	}
	if !watch.IsSafeHandle(rec.ShortID) {
		return false // no safe short id to `claude stop` the prior process
	}
	if rec.ContinuationHalted != "" {
		return false // a wake may have gone out; only a dismissal clears it
	}
	if hasOlderList(rec) {
		return false // it may be able to use no tool: sayOlderList says what to do
	}
	if rec.SettingsDigest == "" {
		return false // nothing to compare the instance against: never woken
	}
	// Two-way liveness cross-check: the persisted id must resolve to a live
	// session AND a live job must be rooted in the instance. A mismatch means a
	// stale or mis-captured handle -- never act on it.
	if !sessionLive(jobsDir, rec.SessionID, now) {
		return false
	}
	if !removalpass.InstanceHasLiveJob(jobsDir, rec.InstancePath) {
		return false
	}
	if !reviewSessionIdle(recordJobActivity(jobsDir, rec), func() removalpass.ClaudeSessionRow { return rows.row(rec.SessionID) }) {
		return false
	}
	// A read error is never "no options": it refuses like a bad option does.
	opts, err := readSavedOptionsFunc(jobsDir, rec.SessionID)
	if err != nil {
		return false
	}
	return watch.CheckReviewSavedOptions(opts, rec.InstancePath, sandbox, rec.ReadPlaces) == nil
}

// recordJobActivity reads the Claude Code job state for a staged record and
// projects it onto the pure watch.JobActivity the classifier consumes. An
// invalid/absent/mismatched session id yields an unreadable activity (which
// classifies dead/unknown), never a wrong Continue.
func recordJobActivity(jobsDir string, rec watch.StagedRecord) watch.JobActivity {
	if !workspace.ValidSessionID(rec.SessionID) {
		return watch.JobActivity{Readable: false}
	}
	js, ok := readJobState(jobsDir, rec.SessionID)
	if !ok {
		return watch.JobActivity{Readable: false}
	}
	// The job dir is keyed by a session-id prefix; confirm the full id matches
	// before trusting the fields, so a colliding prefix is not misclassified.
	if js.SessionID != "" && js.SessionID != rec.SessionID {
		return watch.JobActivity{Readable: false}
	}
	return jobActivityFromState(js)
}

// jobActivityFromState projects a decoded job state onto the classifier's
// input. inFlight.kinds names each kind of task in flight once, not once per
// task: on Claude Code 2.1.337 a worker with five tasks in flight read
// ["session_cron"], and one with three read ["local_bash","session_cron"]
// (niwa#734). So when kinds lists any kind, NonCronInFlight counts the kinds
// other than session_cron, a lower bound on those tasks, and CronOnly is true
// when there are none: every task in flight is an armed self-wake. With no
// kinds listed, each task counts as non-cron, so a missing or unreadable kinds
// fails closed to busy.
func jobActivityFromState(js sessionlist.JobState) watch.JobActivity {
	tasks := js.InFlight.Tasks
	nonCron, cronOnly := tasks, false
	if tasks > 0 && len(js.InFlight.Kinds) > 0 {
		nonCron = 0
		for _, kind := range js.InFlight.Kinds {
			if kind != kindSelfWake {
				nonCron++
			}
		}
		cronOnly = nonCron == 0
	}
	return watch.JobActivity{
		Readable:        true,
		State:           js.State,
		Tempo:           js.Tempo,
		InFlightTasks:   tasks,
		NonCronInFlight: nonCron,
		CronOnly:        cronOnly,
		AwaitingInput:   len(js.Block) > 0 || js.Needs != "",
		Asked:           len(js.NeedsAsk) > 0 && string(js.NeedsAsk) != "null",
		NothingInFlight: js.InFlight.Empty,
	}
}

// captureReviewSession runs the best-effort session-id capture for a launched
// review agent and returns the validated (SessionID, ShortID) pair, or ("", "")
// on any miss/timeout/validation failure. It never errors: a capture miss is a
// non-fatal degrade (the record saves without ids and that PR stays Defer).
func captureReviewSession(instancePath string) (sessionID, shortID string) {
	records := claudeLaunchSpec().Records
	sid, short, err := watchCapture(records, removal.RecordStoreRoot(records, enginebase.HomeDir(), os.Getenv), instancePath, watchCaptureTimeout, nil, 0)
	if err != nil {
		return "", ""
	}
	// captureSessionID already validates the UUID, but re-check both ids here so
	// nothing unvalidated is ever persisted.
	if !workspace.ValidSessionID(sid) || !watch.IsSafeHandle(short) {
		return "", ""
	}
	return sid, short
}

// stagedLaunchOptionsDigest is the launch options digest a stage records for
// the review session it captured: watch.LaunchOptionsDigest of the options
// Claude Code saved with the job, read from the job state, never of the
// launch's own argv, since the saved options are what a wake re-applies and
// what a follow-up compares with. Options that can't be read, or that don't
// pass watch.CheckReviewSavedOptions for the stage's posture, record none,
// and so does a capture miss; a later pass records one once the saved options
// pass (backfillLaunchOptionsDigest).
func stagedLaunchOptionsDigest(sessionID, instancePath string, sandbox bool, places *watch.ReadPlaces) string {
	if !workspace.ValidSessionID(sessionID) {
		return ""
	}
	return launchOptionsDigestFor(defaultJobsDir(), sessionID, instancePath, sandbox, places)
}

// launchOptionsDigestFor is the launch options digest of the options saved
// for sessionID under jobsDir, or "" when they can't be read, don't pass
// watch.CheckReviewSavedOptions for the posture, or can't be digested.
func launchOptionsDigestFor(jobsDir, sessionID, instancePath string, sandbox bool, places *watch.ReadPlaces) string {
	opts, err := readSavedOptionsFunc(jobsDir, sessionID)
	if err != nil || watch.CheckReviewSavedOptions(opts, instancePath, sandbox, places) != nil {
		return ""
	}
	d, err := watch.LaunchOptionsDigest(opts)
	if err != nil {
		return ""
	}
	return d
}

// backfillLaunchOptionsDigest records the launch options digest of a review
// staged before records kept one. The pass calls it for a record
// liveStagedSessions found continuable, which already read the saved options
// and found them passing watch.CheckReviewSavedOptions, so a follow-up stops
// refusing the review with invalid-record from that pass on. The write takes
// the instance lock, re-reads the record under it and writes only a record
// that still has no digest, names the same session and isn't held by a
// program; a lock another command holds, or any read or write that fails,
// leaves the record as it was for a later pass. It returns the record as it
// then stands.
func backfillLaunchOptionsDigest(root, jobsDir string, rec watch.StagedRecord, sandbox bool) watch.StagedRecord {
	if rec.LaunchOptionsDigest != "" || !workspace.ValidSessionID(rec.SessionID) || rec.InstancePath == "" || !filepath.IsAbs(rec.InstancePath) {
		return rec
	}
	release, err := instancelock.TryFunc(filepath.Clean(rec.InstancePath), instancelock.Holder("watch"))
	if err != nil {
		return rec
	}
	if release != nil {
		defer release()
	}
	cur, err := watch.LoadStagedRecord(root, rec.Handle)
	if err != nil || cur.LaunchOptionsDigest != "" || cur.SessionID != rec.SessionID || cur.InstancePath != rec.InstancePath {
		return rec
	}
	if programHoldFunc(root, cur.InstancePath, cur.SessionID).Reason != "" {
		return rec
	}
	d := launchOptionsDigestFor(jobsDir, cur.SessionID, cur.InstancePath, sandbox, cur.ReadPlaces)
	if d == "" {
		return rec
	}
	cur.LaunchOptionsDigest = d
	if err := saveStagedRecordFunc(root, cur); err != nil {
		return rec
	}
	return cur
}

// stopSessionFunc is the seam over `claude stop <shortID>` so continuation tests
// can drive the stop step without a real daemon. Production wires it to
// realStopSession.
var stopSessionFunc = realStopSession

// fetchPRHeadFunc is the seam over watch.FetchPRHead so the watch
// characterization tests can drive stageReview/continueReview without a
// network fetch. Production wires it to watch.FetchPRHead.
var fetchPRHeadFunc = watch.FetchPRHead

// fetchPRContextFunc is the seam over watch.FetchPRContext, the network half
// of a review's prefetched PR context, so tests that drive
// stageReview/continueReview against a fake GitHub needn't serve the PR's
// metadata and diff. Production wires it to watch.FetchPRContext.
var fetchPRContextFunc = watch.FetchPRContext

// realStopSession stops a background review session by its short id (the id
// `claude stop` accepts; the full UUID is rejected). The short id is charset-
// validated before it becomes an argument -- defense in depth over the capture-
// time validation. A stop is required before a resume so the prior detached-idle
// process is not-live when `claude --resume` takes over.
func realStopSession(ctx context.Context, shortID string) error {
	if !watch.IsSafeHandle(shortID) {
		return fmt.Errorf("refusing to stop: unsafe short id %q", shortID)
	}
	bin, err := exec.LookPath("claude")
	if err != nil {
		return fmt.Errorf("claude binary not found in PATH")
	}
	return exec.CommandContext(ctx, bin, "stop", shortID).Run()
}

// prFreshnessClient is the subset of the GitHub client the freshness check needs:
// the current head of a PR and the ancestry of the dispatched SHA against it.
// *github.APIClient satisfies it; a test passes a fake so the prune logic is
// exercised without a live server.
type prFreshnessClient interface {
	GetPullHead(ctx context.Context, owner, repo string, number int) (github.PullHead, error)
	CompareCommits(ctx context.Context, owner, repo, base, head string) (github.Ancestry, error)
}

// stagedInstanceLiveFunc is a seam over removalpass.InstanceHasLiveJob so a test can drive the
// prune's liveness branch without staging real Claude Code jobs.
var stagedInstanceLiveFunc = removalpass.InstanceHasLiveJob

// requestedIdentities projects the poll results onto the set of PR identities that
// are still open and still requesting the developer's review. Presence in this set
// is the freshness predicate's "stillRequested" input.
func requestedIdentities(prs []github.PRRef) map[string]bool {
	set := make(map[string]bool, len(prs))
	for _, pr := range prs {
		set[watch.HandledIdentity(pr.Owner, pr.Repo, pr.Number)] = true
	}
	return set
}

// polledRequests indexes the poll results by PR identity so the prune can
// refresh a staged record's open time and draft flag from this poll: a PR that
// left draft moves up the staged list on the next pass.
func polledRequests(prs []github.PRRef) map[string]github.PRRef {
	m := make(map[string]github.PRRef, len(prs))
	for _, pr := range prs {
		m[watch.HandledIdentity(pr.Owner, pr.Repo, pr.Number)] = pr
	}
	return m
}

// recordAncestry resolves the ancestry of a staged record's dispatched SHA against
// its PR's current head, on the trusted GitHub API, and returns the head it read
// ("" when it read none), which the pass records as the review's head commit. An
// identical head short-circuits to Ancestor without a compare call. Any API error
// yields AncestryUnknown -- an inconclusive result the freshness predicate treats
// conservatively (keeps the review) rather than a fatal error, so a transient
// hiccup never discards a valid staged review nor aborts the pass.
func recordAncestry(ctx context.Context, client prFreshnessClient, rec watch.StagedRecord) (github.Ancestry, string) {
	head, err := client.GetPullHead(ctx, rec.Owner, rec.Repo, rec.Number)
	if err != nil {
		return github.AncestryUnknown, ""
	}
	if head.SHA == rec.DispatchedSHA {
		return github.AncestryAncestor, head.SHA // unchanged head: trivially an ancestor
	}
	ancestry, err := client.CompareCommits(ctx, rec.Owner, rec.Repo, rec.DispatchedSHA, head.SHA)
	if err != nil {
		return github.AncestryUnknown, head.SHA
	}
	return ancestry, head.SHA
}

// evalRecordFreshness runs the freshness predicate for one staged record against
// live GitHub state: stillRequested from the poll set, ancestry from the trusted
// compare (only fetched when still requested, since a not-requested record is stale
// regardless of ancestry). It is shared by the watcher-pass prune and niwa watch
// open, which runs it host-side before attaching, so both apply the identical
// deterministic check.
func evalRecordFreshness(ctx context.Context, client prFreshnessClient, requested map[string]bool, rec watch.StagedRecord) (ok bool, reason string) {
	ok, reason, _ = evalRecordFreshnessHead(ctx, client, requested, rec)
	return ok, reason
}

// evalRecordFreshnessHead is evalRecordFreshness that also returns the pull
// request's head the check read, "" when it read none.
func evalRecordFreshnessHead(ctx context.Context, client prFreshnessClient, requested map[string]bool, rec watch.StagedRecord) (ok bool, reason, head string) {
	id := watch.HandledIdentity(rec.Owner, rec.Repo, rec.Number)
	stillRequested := requested[id]
	ancestry := github.AncestryUnknown
	if stillRequested {
		ancestry, head = recordAncestry(ctx, client, rec)
	}
	ok, reason = watch.Freshness(rec, stillRequested, ancestry)
	return ok, reason, head
}

// pruneStagedRecords is the staged-record GC: for every staged record it either
// prunes a dead record (no live job in its instance), deleting the record and
// best-effort destroying the instance (a dead session's instance is already
// gone; destroy is idempotent), or keeps a live one. A live record that fails
// freshness is kept too, and says so, until its session's job entry is gone.
//
// It never aborts the pass: a record that fails to load is skipped (a
// malformed/partial record is not evidence of anything), and a delete/destroy error
// is reported but does not stop the sweep -- one bad record must not block pruning
// the rest, matching the shipped skip-malformed contract. It is best-effort by
// design (the next pass re-runs it), so it returns nothing.
//
// polled is this pass's poll indexed by PR identity (polledRequests). Each
// record the prune keeps gets the state it found and, when its PR is in the
// poll, the PR's current open time and draft flag. nil refreshes the state
// only.
func pruneStagedRecords(ctx context.Context, out io.Writer, root string, client prFreshnessClient, requested map[string]bool, polled map[string]github.PRRef) {
	handles, err := watch.ListStagedHandles(root)
	if err != nil {
		// Listing failed (e.g. an unreadable store): nothing to prune this pass, and
		// the decision layer's own load is fail-loud, so stay quiet here.
		return
	}
	jobsDir := defaultJobsDir()
	onReap := removalpass.NewOnReapStep(root, out)
	gate := removalpass.NewRemovalGate(root, removeStepWatchDiscard, out)
	facts := newReviewFactsPass(ctx, root, jobsDir)
	for _, h := range handles {
		rec, err := watch.LoadStagedRecord(root, h)
		if err != nil {
			// Not fatal to the pass, and nothing of the review is changed.
			fmt.Fprintf(out, "niwa watch: the staged record %s can't be read, so the pass leaves its session as it is: %s\n",
				safeText(h), watch.SanitizeErrorLine(err.Error()))
			continue
		}
		pruneStagedRecord(ctx, out, root, h, rec, client, requested, polled, jobsDir, onReap, gate, facts)
	}
}

// pruneStagedRecord decides one staged record: discard it when its session is
// gone, keep it otherwise. A stale review whose session is still live is
// kept, with one line naming why it is stale, until its job entry is gone, so
// a later pass never stages a second review beside a listed session.
//
// A record that names its review's instance takes that instance's lock before
// reading the session's liveness, and holds it through the freshness check,
// the instance's destroy and the record's deletion. Another niwa command that
// holds the lock -- a resume, a destroy or a reap acting on the instance -- is
// never raced by the discard: while the lock is held, the record is kept, with
// one line naming the holder, and the next pass asks again. A review
// continuation runs through the retask core, which holds the same lock while
// it stops and wakes the session, so a discard never races a continuation.
//
// A halted record (its continuation's wake may have gone out unconfirmed, or
// as a copy) is kept for as long as its instance has a live job, without the
// freshness check: discarding it on a force-push would let a later pass stage
// a second review beside the job entry still there. Once the job entry is
// gone, it is discarded as dead and the on-reap command runs.
//
// Every review record the prune keeps after checking it gets what the prune
// found written to it (recordPruneState), under the instance lock when it
// names an instance, so niwa watch staged can show the state without a
// network call. A discarded record, and one kept because another command
// holds its lock, is left as it is. One a program holds gets at most its pull
// request's newest commit (noteHeldHead). A document record goes to
// pruneStagedDocument, which judges it by its draft's state.
func pruneStagedRecord(ctx context.Context, out io.Writer, root, h string, rec watch.StagedRecord, client prFreshnessClient, requested map[string]bool, polled map[string]github.PRRef, jobsDir string, onReap *removalpass.OnReapStep, gate *removalpass.RemovalGate, facts *reviewFactsPass) {
	// A document record written before its launch returned is a staging cut
	// short; the document source settles it on its own, so prune leaves it.
	if rec.IsDocument() && !rec.Launched {
		return
	}
	if rec.IsDocument() {
		pruneStagedDocument(ctx, out, root, h, rec, jobsDir, onReap, gate)
		return
	}
	if rec.InstancePath != "" {
		release, err := instancelock.Take(rec.InstancePath, "watch")
		if err != nil {
			fmt.Fprintf(out, "niwa watch: kept %s (handle %s): %s\n",
				stagedLabel(rec), h, instancelock.Reason(err))
			return
		}
		defer release()
	}
	live := stagedInstanceLiveFunc(jobsDir, rec.InstancePath)
	if !live && keptByList(out, root, h, rec) {
		return
	}
	if keptByProgram(out, root, h, rec, jobsDir, live) {
		noteHeldHead(ctx, out, root, h, rec, client, requested, jobsDir)
		return
	}

	if !live {
		if keptUnreadSession(out, h, rec) {
			return
		}
		if discardStagedRecord(out, root, h, rec, "session no longer live", gate) {
			reapDiscardedReview(onReap, root, rec)
		}
		return
	}

	if rec.ContinuationHalted != "" {
		fmt.Fprintf(out, "niwa watch: kept staged review for %s/%s#%d (handle %s): its continuation is halted; %s, and %s\n",
			rec.Owner, rec.Repo, rec.Number, h, dismissReviewHint(rec), freshReviewAfterDiscard)
		recordPruneState(out, root, h, rec, watch.StateHalted, polled, facts, "")
		return
	}

	rec = sayStagedEarlier(out, root, rec)

	// A stale review whose session is still live is kept, record and
	// instance, until its job entry is gone. The removal rule would keep the
	// instance anyway, since its first keeping check is liveness; deleting
	// the record alone would make watch forget a listed session and let a
	// later pass stage a second review beside it. Once the entry is gone, the
	// dead branch above discards the record and runs the on-reap command.
	// A nil requested set means the review poll failed this pass, so nothing
	// says whether the review is still requested: the live record is kept
	// without a verdict.
	if requested == nil {
		return
	}
	ok, reason, head := evalRecordFreshnessHead(ctx, client, requested, rec)
	if !ok {
		fmt.Fprintf(out, "niwa watch: kept staged review for %s/%s#%d (handle %s): %s, but its review session is still live; the record is discarded only once that session's job entry is gone, so %s\n",
			rec.Owner, rec.Repo, rec.Number, h, reason, dismissReviewHint(rec))
		recordPruneState(out, root, h, rec, watch.StateStale, polled, facts, head)
		return
	}
	// live + fresh: keep the record and its session; only the order inputs,
	// the state and the review facts are brought up to date.
	recordPruneState(out, root, h, rec, watch.StateFresh, polled, facts, head)
	sayOlderList(out, root, h, facts)
}

// noteHeldHead writes the newest commit of rec's pull request to the record of a
// review a program holds, and nothing else of it. A discard once the hold is over
// marks that commit handled, so one that stayed behind would have the next pass
// stage the pull request again. It writes nothing where the prune of a live
// review no program holds leaves the commit as it is: the continuation is halted,
// the pull request isn't requested, or the poll or the read of the head failed.
// It writes nothing for a review whose session is gone either: with no hold the
// prune goes to discard that one, and never calls recordPruneState for it. The
// caller has the instance's lock.
func noteHeldHead(ctx context.Context, out io.Writer, root, h string, rec watch.StagedRecord, client prFreshnessClient, requested map[string]bool, jobsDir string) {
	if !requested[watch.HandledIdentity(rec.Owner, rec.Repo, rec.Number)] || rec.ContinuationHalted != "" ||
		!stagedInstanceLiveFunc(jobsDir, rec.InstancePath) {
		return
	}
	head, err := client.GetPullHead(ctx, rec.Owner, rec.Repo, rec.Number)
	if err != nil || head.SHA == "" || head.SHA == watch.RecordHeadCommit(rec) {
		return
	}
	rec.HeadCommit = head.SHA
	if err := saveStagedRecordFunc(root, rec); err != nil {
		fmt.Fprintf(out, "niwa watch: warning: could not update staged record %s: %v\n", h, err)
	}
}

// recordPruneState writes what the prune found onto a kept record: the state,
// the source when a record written before the field existed has none, and the
// open time and draft flag from this pass's poll when the PR is in it. A PR
// that left the poll keeps its last values. The record is saved only when
// something changed, so a quiet pass rewrites nothing. A failed save is a
// warning: the prune never aborts the pass, and the next pass tries again.
//
// facts, when given, also brings the review facts up to date (head is the
// head the freshness check read, "" for none; see reviewFactsPass.apply).
func recordPruneState(out io.Writer, root, h string, rec watch.StagedRecord, state string, polled map[string]github.PRRef, facts *reviewFactsPass, head string) {
	// The record holds slices and pointers, so the copy the facts change is a
	// deep one and the two are compared by value.
	nr := watch.CloneReviewNeedFields(rec)
	if facts != nil {
		nr = facts.apply(nr, head)
	}
	nr.State = state
	if nr.Source == "" {
		nr.Source = watch.SourceGitHub
	}
	if pr, ok := polled[watch.HandledIdentity(rec.Owner, rec.Repo, rec.Number)]; ok {
		nr.CreatedAt = pr.CreatedAt
		nr.Draft = pr.Draft
	}
	if reflect.DeepEqual(nr, rec) {
		return
	}
	if err := saveStagedRecordFunc(root, nr); err != nil {
		fmt.Fprintf(out, "niwa watch: warning: could not update staged record %s: %v\n", h, err)
	}
}

// pruneStagedDocument cleans up one launched staged document session by the
// state its draft is in, under its instance's lock. It never runs the pull
// request freshness check: a document has no pull request.
//
//   - Decided: see pruneDecidedDocument.
//   - Waiting on its question (its session is live): left alone.
//   - Ended without an answer: before anything is removed, decided/ is read
//     for a decision. One there is a decide that recorded and then stopped
//     before marking the record; it is kept as decided, with live/ removed,
//     for niwa watch decide to finish. With none, the record and instance go
//     the way a dead review's do, through discardStagedRecord's removal gate
//     and the on-reap step, and the store goes with the record. When its
//     instance is kept, so are the record and the store. No decision
//     is written, and the document's entry in documents.json stays staged,
//     so it isn't staged again. When decided/ can't be read, nothing is
//     removed until it can.
func pruneStagedDocument(ctx context.Context, out io.Writer, root, h string, rec watch.StagedRecord, jobsDir string, onReap *removalpass.OnReapStep, gate *removalpass.RemovalGate) {
	label := stagedLabel(rec)
	if rec.InstancePath != "" {
		release, err := instancelock.Take(rec.InstancePath, "watch")
		if err != nil {
			fmt.Fprintf(out, "niwa watch: kept %s (handle %s): %s\n", label, h, instancelock.Reason(err))
			return
		}
		defer release()
	}
	live := stagedInstanceLiveFunc(jobsDir, rec.InstancePath)
	if (!live || rec.Decided != nil) && keptByList(out, root, h, rec) {
		return
	}
	// A decided session's job can still be listed after its worker was stopped,
	// and what follows removes, so a process that has it open counts there too.
	if keptByProgram(out, root, h, rec, jobsDir, live && rec.Decided == nil) {
		return
	}
	_, store, storeOK := documentStoreFor(root, h, rec)

	if rec.Decided != nil {
		pruneDecidedDocument(out, root, h, rec, store, storeOK, rec.Decided.Outcome, onReap, gate)
		return
	}
	if live {
		// A store staged before the config seed is kept like any live one,
		// since its session is still listed, but the line says it can't go
		// on and what clears it.
		if storeOK && !store.HasSeed() {
			fmt.Fprintf(out, "niwa watch: kept %s (handle %s): %s\n", label, h, store.UnseededStoreReason())
			return
		}
		if rec.ReadPlaces == nil {
			fmt.Fprintf(out, "niwa watch: kept %s (handle %s): %s\n", label, h, stagedEarlierText(rec))
			return
		}
		fmt.Fprintf(out, "niwa watch: kept %s (handle %s): its session is waiting on its acceptance question\n", label, h)
		return
	}
	endStagedDocument(ctx, out, root, h, rec, onReap, gate)
}

// endStagedDocument ends an undecided document session that isn't live any
// more, for the pass and for niwa watch open, under the instance's lock (see
// pruneStagedDocument's last case). The koto store goes only with the record,
// and the record only with the instance.
func endStagedDocument(ctx context.Context, out io.Writer, root, h string, rec watch.StagedRecord, onReap *removalpass.OnReapStep, gate *removalpass.RemovalGate) {
	if keptUnreadSession(out, h, rec) {
		return
	}
	label := stagedLabel(rec)
	home, store, storeOK := documentStoreFor(root, h, rec)
	if storeOK {
		listed, holds, why := pruneReadDecided(ctx, home, root, store, rec.StagedSession)
		switch holds {
		case decidedHoldsUnknown:
			fmt.Fprintf(out, "niwa watch: kept %s (handle %s): its session ended, but whether %s holds a decision can't be read (%s); nothing is removed until it can\n",
				label, h, store.Decided(), watch.SanitizeErrorLine(why))
			return
		case decidedHoldsDecision:
			if !removeDocumentLive(out, label, h, store) {
				return
			}
			fmt.Fprintf(out, "niwa watch: kept %s (handle %s): %s holds decision %s, but the record isn't marked decided; %s\n",
				label, h, store.Decided(), listed.ID, listed.howToFinish(h))
			return
		}
	}
	if discardStagedRecord(out, root, h, rec, "its session ended without an answer", gate) {
		reapDiscardedReview(onReap, root, rec)
	}
	if _, err := watch.LoadStagedRecord(root, h); err == nil {
		return // its instance was kept, and the store stays with it; the next pass asks again
	}
	// The record is gone and no decision was recorded, so nothing in the
	// store is worth keeping.
	if storeOK {
		if err := store.Remove(); err != nil {
			fmt.Fprintf(out, "niwa watch: warning: could not remove the koto store of %s (handle %s): %v\n", label, h, err)
		}
	}
}

// pruneDecidedDocument cleans up a document record niwa watch decide marked
// decided. Its live/ store is removed, sealed or not, and its decided/ copy
// is kept, since the decision and the answer are recorded there; the whole
// store is never removed. Then, by the outcome: a discarded draft's record
// and instance go through discardDecidedDraft, and an
// accepted draft's instance is kept, with its record, because the decider
// publishes from it. Once the developer removed that instance with niwa
// destroy, the record goes too.
func pruneDecidedDocument(out io.Writer, root, h string, rec watch.StagedRecord, store watch.KotoStore, storeOK bool, outcome string, onReap *removalpass.OnReapStep, gate *removalpass.RemovalGate) {
	label := stagedLabel(rec)
	if !storeOK {
		fmt.Fprintf(out, "niwa watch: kept %s (handle %s): its record names koto store %s, not the one niwa names for the handle; nothing is removed\n",
			label, h, rec.KotoRoot)
		return
	}
	if fi, err := os.Lstat(store.Decided()); err != nil || !fi.IsDir() {
		fmt.Fprintf(out, "niwa watch: kept %s (handle %s): it was decided, but %s is missing, so its live/ store is kept\n",
			label, h, store.Decided())
		return
	}
	if !removeDocumentLive(out, label, h, store) {
		return
	}
	switch outcome {
	case watch.DecisionDiscarded:
		if discardDecidedDraft(out, root, h, rec, "its draft was discarded; its decision stays in "+store.Decided(), gate) {
			reapDiscardedReview(onReap, root, rec)
		}
	case watch.DecisionAccepted:
		if _, err := os.Lstat(rec.InstancePath); err == nil || !errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(out, "niwa watch: kept %s (handle %s): its draft was accepted; the instance %s stays until you remove it with niwa destroy\n",
				label, h, rec.InstancePath)
			return
		}
		fmt.Fprintf(out, "niwa watch: removing the record of %s (handle %s): its accepted draft's instance was removed; %s and the export stay for you to remove\n",
			label, h, store.Decided())
		deleteReviewMapping(out, root, rec)
		if err := watch.DeleteStagedRecord(root, h); err != nil {
			fmt.Fprintf(out, "niwa watch: warning: could not delete staged record %s: %v\n", h, err)
		}
	default:
		fmt.Fprintf(out, "niwa watch: kept %s (handle %s): its record holds an outcome niwa doesn't know (%q)\n",
			label, h, watch.SanitizeErrorLine(outcome))
	}
}

// stagedOpenHold is why rec's session or instance is in use by a program niwa
// didn't start, or an empty reason (removalpass.OpenHold), from a new read of
// Claude Code's records beside jobsDir. registeredOnly asks for the holds a
// program registered with niwa; no process counts then.
func stagedOpenHold(root string, rec watch.StagedRecord, jobsDir string, registeredOnly bool) removalpass.KeepWhy {
	q := removalpass.OpenQuestion{Root: root, Instance: rec.InstancePath, JobsDir: jobsDir, Now: time.Now(), RegisteredOnly: registeredOnly}
	if workspace.ValidSessionID(rec.SessionID) {
		q.Sessions = []removalpass.OpenSession{{ID: rec.SessionID, ShortID: rec.ShortID}}
	}
	return removalpass.OpenHold(q)
}

// keptByProgram reports whether a program has rec's session or instance in use,
// or that can't be told, after a line that says so (stagedOpenHold). The
// background worker of a review itself doesn't count. The pass keeps such a
// record and its instance, and writes at most a review's newest commit
// (noteHeldHead). registeredOnly is for a review whose session is live: the pass
// removes nothing of it, so a process that has it open doesn't keep the record
// from being brought up to date. The caller has the instance's lock.
func keptByProgram(out io.Writer, root, h string, rec watch.StagedRecord, jobsDir string, registeredOnly bool) bool {
	why := stagedOpenHold(root, rec, jobsDir, registeredOnly)
	if why.Reason == "" {
		return false
	}
	fmt.Fprintf(out, "niwa watch: kept %s (handle %s): %s\n", stagedLabel(rec), h, removal.ScrubEvidence(programHoldText(why), 600))
	return true
}

// discardDecidedDraft tears down a draft its decider discarded: the
// instance is destroyed and the record deleted. The workspace's pre-removal
// command is asked first, as for every staged instance, and when it keeps
// the instance nothing is torn down and the next pass asks again. Who has the
// session open is asked once more after it, right before the destroy. The
// removal rule isn't asked. Its repository check keeps an instance holding
// work no remote has, and the draft is exactly that, uncommitted in the
// clone; the decider has already judged that work and discarded it, through
// niwa watch decide, which stopped the session and kept the decision. So no
// removal record lists the leftover commits that go with it, as the guide says.
func discardDecidedDraft(out io.Writer, root, handle string, rec watch.StagedRecord, reason string, gate *removalpass.RemovalGate) bool {
	if rec.InstancePath != "" {
		var ids []string
		if workspace.ValidSessionID(rec.SessionID) {
			ids = []string{rec.SessionID}
		}
		if !gate.Ask(rec.InstancePath, ids) {
			return false
		}
		// A program may have opened the session while the command ran.
		if keptByProgram(out, root, handle, rec, defaultJobsDir(), false) {
			return false
		}
	}
	if rec.InstancePath != "" {
		if err := destroyInstanceFunc(rec.InstancePath); err != nil {
			// A destroy that failed with the instance still there keeps the
			// record, so the next pass tries again rather than forgetting it.
			if _, lerr := os.Lstat(rec.InstancePath); !errors.Is(lerr, fs.ErrNotExist) {
				fmt.Fprintf(out, "niwa watch: kept %s (handle %s): its draft was discarded, but its instance couldn't be destroyed (%v); the next pass tries again\n",
					stagedLabel(rec), handle, err)
				return false
			}
		}
	}
	fmt.Fprintf(out, "niwa watch: discarding %s (handle %s): %s\n", stagedLabel(rec), handle, reason)
	deleteReviewMapping(out, root, rec)
	if err := watch.DeleteStagedRecord(root, handle); err != nil {
		fmt.Fprintf(out, "niwa watch: warning: could not delete staged record %s: %v\n", handle, err)
	}
	return true
}

// documentStoreFor names the koto store niwa would make for a document
// record's handle. ok is false when the home directory can't be resolved or
// the record names any other store: only the store niwa names for the handle
// is ever removed, never a path the record merely claims.
func documentStoreFor(root, h string, rec watch.StagedRecord) (string, watch.KotoStore, bool) {
	home, err := watchHomeDir()
	if err != nil {
		return "", watch.KotoStore{}, false
	}
	store, err := watch.NewKotoStore(home, root, watch.DeveloperKotoHome(os.Getenv, home), h)
	if err != nil || rec.KotoRoot == "" || store.Dir() != rec.KotoRoot {
		return home, watch.KotoStore{}, false
	}
	return home, store, true
}

// removeDocumentLive removes a document store's live/ directory, printing
// one line when it removed one. It reports false, after a warning line, when
// live/ couldn't be removed; the next pass tries again.
func removeDocumentLive(out io.Writer, label, h string, store watch.KotoStore) bool {
	if _, err := os.Lstat(store.Live); errors.Is(err, fs.ErrNotExist) {
		return true
	}
	if err := store.RemoveLive(); err != nil {
		fmt.Fprintf(out, "niwa watch: warning: could not remove the live koto store of %s (handle %s): %v\n", label, h, err)
		return false
	}
	fmt.Fprintf(out, "niwa watch: removed the live koto store of %s (handle %s); its decision stays in %s\n",
		label, h, store.Decided())
	return true
}

// stagedLabel names a staged record in the pass's output: a review by its
// pull request, a document session by its repository and path.
func stagedLabel(rec watch.StagedRecord) string {
	if rec.IsDocument() {
		return fmt.Sprintf("staged document session for %s/%s:%s", rec.Owner, rec.Repo, rec.Path)
	}
	return fmt.Sprintf("staged review for %s/%s#%d", rec.Owner, rec.Repo, rec.Number)
}

// dismissReviewHint is how a line tells the reader to dismiss a review
// session: a person runs niwa watch discard with the record's handle, or its
// short id when the handle can't be printed. Discard records the pull request
// as handled at its head, so a caller that promises a fresh review says it
// comes once the head moves (freshReviewAfterDiscard). A review with an older
// list is the exception (olderListText).
func dismissReviewHint(rec watch.StagedRecord) string {
	for _, name := range []string{rec.Handle, rec.ShortID} {
		if safeShortID(name) {
			return "have a person run niwa watch discard " + name + " from a terminal"
		}
	}
	return "have a person run niwa watch discard from a terminal, with the handle niwa watch staged lists"
}

// keptDocumentAdvice is what a line that kept an ended document session says
// to do about it.
func keptDocumentAdvice(rec watch.StagedRecord) string {
	return fmt.Sprintf("Its record and koto store stay with it. Push what you want to keep, or move it out of %s, or delete it; "+
		"once nothing keeps the instance, a later pass removes the session, or a person does, with niwa watch discard %s from a terminal", rec.InstancePath, rec.Handle)
}

// discardDocumentAdvice is how a refusal tells the reader to end a document
// session. The removal rule keeps one whose draft is still in its instance,
// so the draft comes first.
func discardDocumentAdvice(rec watch.StagedRecord) string {
	return fmt.Sprintf("Read the draft in %s. Move it out of the instance if you want to keep it, or delete it. "+
		"Then have a person run niwa watch discard %s from a terminal. If it keeps the session, the line it prints says why", rec.InstancePath, rec.Handle)
}

// freshReviewAfterDiscard is what follows dismissReviewHint where a line
// promises the next review.
const freshReviewAfterDiscard = "a later pass stages a fresh review once the pull request's head moves"

// reapDiscardedReview runs the workspace's on-reap command for a staged review
// whose session is gone, once its record has been discarded. A pass's discard
// and niwa watch discard both run it last.
//
// A review's watch mapping is deleted with its staged record, before this
// runs. A mapping another path wrote for the session (a SessionStart hook's,
// before a pass replaced it) is settled as a reap settles it (deleted on
// success, kept for the next reap on failure). Otherwise the key comes from
// the staged record, the value the review was launched with and the one its
// watch mapping carried, and a failed run is warned
// about and not repeated, since the record that would carry the retry is
// already gone. A record whose session id was never captured names no session
// and runs nothing.
func reapDiscardedReview(onReap *removalpass.OnReapStep, root string, rec watch.StagedRecord) {
	if rec.SessionID == "" {
		return
	}
	if workspace.ValidSessionID(rec.SessionID) {
		if m, err := workspace.ReadSessionMapping(root, rec.SessionID); err == nil {
			onReap.Settle(m)
			return
		}
	}
	key := rec.ReapKey
	if key == "" {
		key = rec.SessionID
	}
	onReap.Run(removalpass.RemovedSession{SessionID: rec.SessionID, ReapKey: key, InstancePath: rec.InstancePath})
}

// discardStagedRecord tears down one staged review: it destroys the
// instance when the removal rule passes it, then deletes the record. The
// reason is printed so the operator sees which condition retired the review.
// The watcher-pass GC calls it only once the review session's job entry is
// gone: a stale record whose session is live is kept, never discarded, so a
// pass can't stage a second review beside a listed session.
//
// The workspace's pre-removal command is asked first. When it keeps the
// instance, nothing is torn down: the instance and its record stay as they
// were, so the next pass asks again, and it returns false.
//
// Then it asks whether a program has the session open, with a new read, since
// the pre-removal command takes a while (keptByProgram). One that does, or that
// can't be told, keeps everything, and it returns false. The removal rule asks
// the same twice more, the last time right before the destroy. When that is what
// kept the instance, the review's mapping, its staged record and its trust grants
// stay too, since the session is in use.
//
// Then the removal rule is asked about the instance, told whether the review
// session is live. The liveness is read here, with stagedInstanceLiveFunc,
// before anything else, so the rule always gets a current reading and no
// caller can tell it a live session is gone. A caller that holds the
// instance's lock gets that reading under the lock. When the rule keeps it for
// anything but an open session, its first keeping check is printed, the
// instance stays where it is (a unit the normal lifecycle reaps later), its
// Claude trust grants are withdrawn as a destroy would have withdrawn them, a
// review's record is still deleted, and it returns false, so the caller runs no
// on-reap command for a review whose instance is still there. It returns true
// once the review is discarded and its instance
// destroyed.
//
// A document session is kept whole instead: while its instance stays, for any
// of the four reasons (the pre-removal command, an open session, the rule, a
// destroy that failed), nothing else is removed and one line gives the handle,
// the reason and what to do. The record is the only way to its draft and its koto store,
// and unlike a review's it keeps no instance from the reap. A document whose
// staging was cut short isn't staged again while its record is kept, so what
// that session drafted is looked at first. A review's draft is in its instance
// alone, and its record going is what lets the reap take the instance and a
// new head stage again.
//
// A review with a koto session has its needs withdrawn once the pre-removal
// command lets it go and before anything is removed (withdrawReviewNeeds),
// and its wait ended. When koto can't answer, or the record's need fields
// aren't ones niwa writes, the whole review is kept with a line saying why,
// and the next pass tries again. A record with no koto session makes no
// koto call.
//
// A review with an older list has its handled mark brought in line once its
// record is gone (olderReview.settle), so for one the caller holds the
// workspace's pass lock too.
func discardStagedRecord(out io.Writer, root, handle string, rec watch.StagedRecord, reason string, gate *removalpass.RemovalGate) bool {
	// Read before the pre-removal command runs, which may move the draft.
	older := readOlderReview(rec)
	keepDocument := func(why string) bool {
		fmt.Fprintf(out, "niwa watch: kept %s (handle %s): %s, but %s. %s\n",
			stagedLabel(rec), handle, reason, why, keptDocumentAdvice(rec))
		return false
	}
	if rec.IsDocument() && rec.InstancePath != "" {
		if allowed, why := gate.Check(rec.InstancePath, recordSessionIDs(rec)); !allowed {
			return keepDocument("the pre-removal check kept its instance: " + why)
		}
	} else if rec.InstancePath != "" && !gate.Ask(rec.InstancePath, recordSessionIDs(rec)) {
		return false
	}
	if keptByProgram(out, root, handle, rec, defaultJobsDir(), false) {
		return false
	}
	if rec.KotoSession != "" && !rec.IsDocument() {
		ctx := context.Background()
		kept := func(why string) bool {
			fmt.Fprintf(out, "niwa watch: kept %s (handle %s): %s, but %s; nothing was removed, and the next pass tries again\n",
				stagedLabel(rec), handle, reason, why)
			return false
		}
		w := withdrawReviewNeeds(ctx, root, rec)
		if w.failure != "" {
			return kept(w.failure)
		}
		var why string
		if rec, why = clearRemovedReviewWait(ctx, root, w.rec); why != "" {
			return kept(why)
		}
		sayAnsweredNeeds(out, rec, handle, w.answered)
	}
	isLive := rec.InstancePath != "" && stagedInstanceLiveFunc(defaultJobsDir(), rec.InstancePath)
	kept := false
	if rec.InstancePath != "" {
		ids := recordSessionIDs(rec)
		u := rollbackUnit{InstancePath: rec.InstancePath, Liveness: removal.LivenessGone, DiscardedDirs: []string{watch.BuildCacheRelDir}}
		if isLive {
			u.Liveness = removal.LivenessLive
		}
		if len(ids) == 1 {
			u.SessionID = ids[0]
		}
		by := keptUnitsByRule(root, u)
		kept = len(by) > 0
		open := keptForOpenSession(by)
		switch {
		case kept && rec.IsDocument():
			if !open {
				withdrawKeptReviewTrust(rec.InstancePath)
			}
			return keepDocument("the removal rule kept its instance: " + keptWhys(by))
		case open:
			fmt.Fprintf(out, "niwa watch: kept %s (handle %s): %s\n", stagedLabel(rec), handle, keptWhys(by))
			return false
		}
		for _, k := range by {
			reportKeptUnit(out, k)
		}
	}
	if kept {
		withdrawKeptReviewTrust(rec.InstancePath)
		fmt.Fprintf(out, "niwa watch: discarding %s (handle %s): %s; the removal rule kept its instance\n",
			stagedLabel(rec), handle, reason)
	} else {
		fmt.Fprintf(out, "niwa watch: discarding %s (handle %s): %s\n",
			stagedLabel(rec), handle, reason)
		if rec.InstancePath != "" {
			// A review's record goes even when the destroy fails, so the line
			// says what removes the instance then. A document session's record
			// stays while its instance does. So does the session's settings
			// file: no job entry found doesn't show that the session is over.
			if err := destroyInstanceFunc(rec.InstancePath); err != nil {
				if _, statErr := os.Lstat(rec.InstancePath); !errors.Is(statErr, fs.ErrNotExist) {
					why := removal.ScrubEvidence(err.Error(), 400)
					if rec.IsDocument() {
						return keepDocument("its instance couldn't be removed: " + why)
					}
					fmt.Fprintf(out, "niwa watch: the instance %s of %s (handle %s) couldn't be removed: %s. Once that is cleared, a later niwa reap tries again, or a person runs niwa destroy %s from a terminal, at the workspace root\n",
						rec.InstancePath, stagedLabel(rec), handle, why, filepath.Base(rec.InstancePath))
				}
			}
		}
	}
	deleteReviewMapping(out, root, rec)
	if err := deleteStagedRecordFunc(root, handle); err != nil {
		fmt.Fprintf(out, "niwa watch: warning: could not delete staged record %s: %v\n", handle, err)
	} else {
		older.settle(out, root, rec)
	}
	return !kept
}

// keptUnreadSession reports whether Claude Code's jobs directory leaves open if
// rec's session is over, and says why. Nothing of the record is removed then.
func keptUnreadSession(out io.Writer, handle string, rec watch.StagedRecord) bool {
	verdict, why := sessionlist.State("claude", rec.SessionID, defaultJobsDir(), rec.InstancePath, timeNow(), nil)
	if verdict != sessionlist.IsUnreadable || !workspace.ValidSessionID(rec.SessionID) {
		return false
	}
	fmt.Fprintf(out, "niwa watch: kept %s (handle %s): %s\n", stagedLabel(rec), handle, removal.ScrubEvidence(why, 400))
	return true
}

// recordSessionIDs is the session ids the pre-removal command is told about
// for rec: its session id when it holds a valid one, none otherwise.
func recordSessionIDs(rec watch.StagedRecord) []string {
	if workspace.ValidSessionID(rec.SessionID) {
		return []string{rec.SessionID}
	}
	return nil
}

// currentHeads fetches the current head SHA of every previously-handled, in-scope
// PR so Decide can compare it against the last-dispatched SHA. It re-checks only
// PRs already in the handled-set: a never-handled PR stages fresh regardless of
// its head, so re-polling it here would be wasted work. The returned map is keyed
// by PR identity (HandledIdentity). A fetch failure is returned as an error so the
// pass fails loud rather than treating an unconfirmed head as unchanged.
func currentHeads(ctx context.Context, client *github.APIClient, prs []github.PRRef, scope *watch.WorkspaceScope, handled map[string]string) (map[string]string, error) {
	heads := map[string]string{}
	for _, pr := range prs {
		if !scope.Contains(pr.Owner, pr.Repo) {
			continue
		}
		id := watch.HandledIdentity(pr.Owner, pr.Repo, pr.Number)
		if _, ok := handled[id]; !ok {
			continue // never handled: Decide stages fresh without a head comparison
		}
		if _, done := heads[id]; done {
			continue // the same PR can appear once per page; fetch its head once
		}
		head, err := client.GetPullHead(ctx, pr.Owner, pr.Repo, pr.Number)
		if err != nil {
			return nil, fmt.Errorf("%s/%s#%d: %w", pr.Owner, pr.Repo, pr.Number, err)
		}
		heads[id] = head.SHA
	}
	return heads, nil
}

// headNotReviewed adds to a refusal over a pull request's own files what
// becomes of the head, which is recorded as handled.
func headNotReviewed(err error, sha string) error {
	return fmt.Errorf("%w. This pull request's head %s won't be reviewed; its next commit will be tried", err, sha)
}

// stageReview provisions an instance, fetches the PR head as inert data, and
// launches a detached review agent under the resolved plan. The session always
// runs under the developer's real environment and Claude daemon so the agent can
// read the surrounding context; when plan.sandbox is true the OS no-egress
// sandbox stanza is applied. In both cases the post-guard ask rule is applied and
// the agent only drafts and waits -- it never posts. The staged-review record
// is written only on success. The handled-set is written on success, and also
// by a failed stage whose instance the removal rule keeps: that head is not
// staged into a new instance beside the kept one, and the PR is staged again
// once its head moves. A failed stage whose instance the rule passes is
// destroyed and records nothing, so a later pass re-attempts it. A review
// refused over its pull request's own files (removal.ErrReviewFiles) records
// its head either way.
func stageReview(cmd *cobra.Command, root, cwd, token string, client *github.APIClient, pr github.PRRef, plan reviewPlan) (retErr error) {
	ctx := cmd.Context()

	// A host without claude can't launch the review, so the stage fails as
	// the launch would, before anything is fetched or provisioned: nothing is
	// built only to be rolled back, nothing is recorded, and the head stays
	// unrecorded for the pass after the host is fixed.
	if err := preflightLaunchBinary(claudeLaunchSpec()); err != nil {
		return &launchSetupFailedError{err: err}
	}

	head, err := client.GetPullHead(ctx, pr.Owner, pr.Repo, pr.Number)
	if err != nil {
		return err
	}
	// A PR whose launch Claude Code refused at this head waits out the
	// refusal's backoff before anything is provisioned again.
	id := watch.HandledIdentity(pr.Owner, pr.Repo, pr.Number)
	failures, err := watch.LoadLaunchFailures(root)
	if err != nil {
		return err
	}
	if f, ok := failures[id]; ok && f.Waiting(head.SHA, timeNow()) {
		return &launchBackoffError{failure: f}
	}
	cloneURL := head.CloneURL
	if cloneURL == "" {
		cloneURL = fmt.Sprintf("https://github.com/%s/%s.git", pr.Owner, pr.Repo)
	}
	// The PR's metadata and diff are read now, before anything is
	// provisioned, so a GitHub failure fails the stage with nothing on disk
	// and the PR unrecorded; a later pass tries again. They're written into
	// the instance once the clone is in place.
	prContext, err := fetchPRContextFunc(ctx, client, pr, head.SHA)
	if err != nil {
		return err
	}

	// The review's one name: the end of its instance folder's, its record's
	// handle, its session's name, and what the pass prints.
	name, err := provision.NameSuffix(reviewSlug(pr.Owner, pr.Repo, pr.Number))
	if err != nil {
		return fmt.Errorf("generating the review's name: %w", err)
	}

	reapOpportunistically(root)
	// The launch floor: under it the PR is deferred, nothing is provisioned, and
	// the caller leaves the PR unrecorded. The machine config was checked at the
	// start of the pass; a load error here still stops the stage.
	gc, err := config.LoadGlobalConfig()
	if err != nil {
		return fmt.Errorf("error: loading %s: %w", globalConfigPathForError(), err)
	}
	if err := admitWatchStage(cmd.ErrOrStderr(), gc, root); err != nil {
		return err
	}
	// The review's model is the machine's [global] dispatch_model, resolved the
	// way niwa dispatch resolves it. With nothing configured the launch carries
	// no --model and the review runs on Claude Code's own default, as a
	// dispatch does.
	reviewModel, modelWarning := launchplan.ResolveModel(claudeLaunchSpec(), gc.Global.DispatchModel)
	if modelWarning != "" {
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa watch: %s\n", modelWarning)
	}
	instancePath, err := provisionContainedInstance(ctx, cmd.ErrOrStderr(), root, cwd, name)
	if err != nil {
		return err
	}

	// A failed stage's instance is destroyed only when the removal rule passes
	// it; the destroy also withdraws the Claude trust grant its state records.
	// The rule is told no session is live there: whatever the agent did, the
	// stage failed and leaves no record to continue it, and the rule's process
	// listing still keeps an instance a live process works in. The rule judges
	// the review's pull-request clone against the review-head record written
	// before the fetch: a clone holding only the pull request's commits doesn't
	// keep the instance, a commit made on top of them does, and a clone with
	// no record keeps. When the rule keeps the instance, it stays, its trust
	// grants are withdrawn as the destroy would have withdrawn them, and the PR
	// is recorded handled at this head, so no later pass stages the same head
	// into a new instance beside it. A refused launch never produced a
	// session: its head stays unrecorded and the caller records the refusal
	// for a later pass to retry; a kept instance goes back to the caller on
	// the error so it can be named. A launch the host's setup stopped never
	// produced a session either, so its rollback is the same, but nothing is
	// recorded for it and nothing backs it off.
	//
	// Once the launch worked, the session's settings file stays while the
	// instance does: the session may be running. It stays too with a protected
	// instance, and with one whose lock the undo couldn't get.
	success, launched := false, false
	defer func() {
		if success {
			return
		}
		stderr := cmd.ErrOrStderr()
		var refused *launchRefusedError
		isRefused := errors.As(retErr, &refused)
		var setup *launchSetupFailedError
		isSetup := errors.As(retErr, &setup)
		release, stays := lockForUndo(stderr, root, instancePath, "watch")
		defer release()
		if !launched && !stays {
			defer removeLaunchSettings(instancePath)
		}
		// Not JustCreated: a session store that can't be read still keeps it.
		u := rollbackUnit{InstancePath: instancePath, Liveness: removal.LivenessGone, RegisteredOnly: true}
		reviewFiles := errors.Is(retErr, removal.ErrReviewFiles)
		if !stays && !keptByRule(stderr, root, u) {
			_ = destroyInstanceFunc(instancePath)
			if !reviewFiles {
				return
			}
			// The same head would be refused again, so it counts as handled
			// with its instance gone too.
			if err := watch.AppendHandled(root, pr.Owner, pr.Repo, pr.Number, head.SHA); err != nil {
				fmt.Fprintf(stderr, "niwa watch: warning: could not record the head %s of %s/%s#%d as handled, so a later pass may stage it again: %v\n",
					head.SHA, pr.Owner, pr.Repo, pr.Number, err)
				return
			}
			retErr = headNotReviewed(retErr, head.SHA)
			return
		}
		withdrawKeptReviewTrust(instancePath)
		if isRefused {
			refused.kept = instancePath
			return
		}
		if isSetup {
			setup.kept = instancePath
			return
		}
		if err := watch.AppendHandled(root, pr.Owner, pr.Repo, pr.Number, head.SHA); err != nil {
			fmt.Fprintf(stderr, "niwa watch: warning: kept the failed stage's instance for %s/%s#%d, but could not record its head %s as handled, so a later pass may stage it again: %v\n",
				pr.Owner, pr.Repo, pr.Number, head.SHA, err)
			return
		}
		fmt.Fprintf(stderr, "niwa watch: kept the failed stage's instance for %s/%s#%d; its PR head %s won't be staged again until it moves\n",
			pr.Owner, pr.Repo, pr.Number, head.SHA)
		// The check's refusal says what to put right, so it also says that this
		// head isn't reviewed once that is done.
		switch {
		case reviewFiles:
			retErr = headNotReviewed(retErr, head.SHA)
		case errors.Is(retErr, removal.ErrStoredLogin):
			retErr = fmt.Errorf("%w. The review's instance was kept, so this pull request's head %s won't be reviewed, even once that's put right; its next commit will be", retErr, head.SHA)
		}
	}()

	// Mark the instance as a review instance, and take back any Claude trust
	// for its repository directories, before any of the PR's code is on disk.
	if err := markReviewInstance(cmd.ErrOrStderr(), instancePath); err != nil {
		return err
	}
	// The review has no parent session, so it starts from the root share;
	// its record is written before anything of the PR's is on disk.
	if err := writeWatchAuthorityRecordFunc(cmd.ErrOrStderr(), root, instancePath); err != nil {
		return err
	}

	// Record the PR head in the review-head record before anything of the
	// PR's is fetched, so the removal rule can tell the pull request's
	// commits in the clone from a reviewer's. A failed write stops the stage
	// with no fetch.
	if err := recordReviewHeadFunc(root, instancePath, head.SHA); err != nil {
		return err
	}
	// Fetch the PR head as inert data (hardened) into the clone subdir.
	cloneDir := filepath.Join(instancePath, watch.DefaultCloneRelDir)
	if err := fetchPRHeadFunc(ctx, cloneURL, head.SHA, cloneDir, token); err != nil {
		return fmt.Errorf("fetching PR head: %w", err)
	}
	// The PR's title, body and diff go into pr-context/ beside the clone, so
	// a session with no network can read them. They're PR-author text, kept
	// in files only and never in the prompt.
	if err := watch.WritePRContext(instancePath, prContext); err != nil {
		return err
	}

	// Mark a sandboxed review's instance trusted when it can be. The settings
	// are the same either way.
	seedReviewInstanceTrust(cmd.ErrOrStderr(), instancePath, plan.sandbox)

	// Apply the review-session settings: always the post-guard rule, plus the OS
	// no-egress sandbox stanza when plan.sandbox, with the permission mode and the
	// tool list in both. First every env value goes out of the instance's
	// settings files; the model credentials among them reach the session
	// through the settings file it is launched with, outside the instance. The
	// session launches from the developer's real environment and Claude daemon,
	// less every secret-named variable but the model credentials
	// (watchLaunchEnv). The agent only ever drafts and waits.
	prName := fmt.Sprintf("%s/%s#%d", pr.Owner, pr.Repo, pr.Number)
	creds, err := withholdContainedSecrets(cmd.ErrOrStderr(), instancePath, prName)
	if err != nil {
		return err
	}
	places, err := newSessionPlaces(ctx, root, instancePath, plan.sandbox, nil, "", "")
	if err != nil {
		return err
	}
	if err := watch.ApplyReviewSettings(instancePath, plan.sandbox, places); err != nil {
		return err
	}
	if err := watch.MakeBuildCacheDir(instancePath); err != nil {
		return err
	}
	// The digest of what Claude Code loads from the instance root, taken right
	// after the settings are applied and before the session can touch anything.
	// A continuation compares against it and won't wake a record without one, so
	// a digest that can't be taken fails the stage rather than saving a review
	// that could never be continued.
	if err := checkInstanceForSession(ctx, instancePath); err != nil {
		return err
	}
	settingsDigest, err := watch.ReviewSettingsDigest(instancePath)
	if err != nil {
		return fmt.Errorf("recording the review instance's settings digest: %w", err)
	}

	prompt := watch.BuildReviewPrompt(pr, watch.DefaultCloneRelDir, watch.DefaultContextRelDir, watch.DefaultDraftRelPath)

	// The review's reap key, minted here and kept in its staged record, which
	// is its source: the watch mapping written after the launch copies it
	// from the record, never mints its own.
	reapKey, err := launchreg.NewDispatchID(provision.RandReader)
	if err != nil {
		return fmt.Errorf("generating the review's reap key: %w", err)
	}

	// Launch detached (no terminal attach) with the real environment, shaped
	// as a dispatch's is.
	// A launch error means no session was handed off: the launcher returns
	// nil once Claude Code backgrounds the worker.
	// One the host's setup stopped (no claude, a launcher that crashed) is
	// a setup failure, never a refusal (see launchSetupError).
	req, err := watchReviewLaunch(instancePath, name, prompt, reviewModel, plan.sandbox, places, creds, watchLaunchEnv(root, reapKey))
	if err != nil {
		return err
	}
	if err := launchContainedSession(ctx, req, places); err != nil {
		var setup *launchSetupError
		if errors.As(err, &setup) {
			return &launchSetupFailedError{err: err}
		}
		return &launchRefusedError{err: err, head: head.SHA}
	}
	launched = true

	// Best-effort capture of the review session's resume-usable ids (Issue 5) by
	// jobs-dir cwd correlation -- the same path `niwa dispatch` uses. The full
	// UUID is what `claude --resume` accepts; the short id is what `claude stop`
	// accepts. A capture MISS is non-fatal: the record saves without ids and that
	// PR can never be Continued (it stays Defer), never a crash. Both ids are
	// charset-validated before they are persisted (and again before they become a
	// CLI argument in continueReview): the UUID against workspace.ValidSessionID,
	// the short id against isSafeHandle.
	sessionID, shortID := captureReviewSession(instancePath)
	launchDigest := stagedLaunchOptionsDigest(sessionID, instancePath, plan.sandbox, places)

	// The staged record is saved only on success. A failed stage whose
	// instance the removal rule passes records nothing, so a re-attempt isn't
	// suppressed; one whose instance the rule keeps records its head as
	// handled in the deferred rollback above. The save goes through
	// saveStagedRecordFunc, the continuation's seam, so a test can fail the
	// stage after the launch.
	rec := watch.StagedRecord{
		Handle:         name,
		Owner:          pr.Owner,
		Repo:           pr.Repo,
		Number:         pr.Number,
		URL:            pr.URL,
		DraftPath:      filepath.Join(instancePath, watch.DefaultDraftRelPath),
		InstancePath:   instancePath,
		DispatchedSHA:  head.SHA,
		DraftEpochSHA:  head.SHA,
		SessionID:      sessionID,
		ShortID:        shortID,
		ReapKey:        reapKey,
		SettingsDigest: settingsDigest,
		GuardPath:      watch.GuardPath(),
		ReadPlaces:     places,
		Source:         watch.SourceGitHub,
		CreatedAt:      pr.CreatedAt,
		Draft:          pr.Draft,
		State:          watch.StateFresh,

		LaunchOptionsDigest: launchDigest,
	}
	setStagedReviewFacts(&rec, prContext.Title, head.SHA)
	if err := saveStagedRecordFunc(root, rec); err != nil {
		return err
	}
	if err := watch.AppendHandled(root, pr.Owner, pr.Repo, pr.Number, head.SHA); err != nil {
		return err
	}
	success = true
	// The review's session is found by its watch mapping from here on. A
	// write that fails is said and retried at the next pass's sync.
	writeReviewMapping(cmd.OutOrStdout(), root, rec)
	if err := watch.ClearLaunchFailure(root, id); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa watch: warning: staged %s/%s#%d, but could not clear its earlier refused launches: %s\n",
			pr.Owner, pr.Repo, pr.Number, watch.SanitizeErrorLine(err.Error()))
	}
	fmt.Fprintf(cmd.OutOrStdout(),
		"niwa watch: staged review for %s/%s#%d (handle %s)%s\n",
		pr.Owner, pr.Repo, pr.Number, name, reviewWritePosture(plan.sandbox))
	printOpenHint(cmd.OutOrStdout(), name)
	return nil
}

// reviewSlug is the readable part of a review's name,
// watch_<owner>_<repo>_<number>. The owner and repository are cut so that the
// whole number always fits. Two pull requests can still share a slug, since
// the cut drops letters and provision.Slug turns each run of punctuation into
// one underscore, so a review is only ever named with NameSuffix's random
// digits after it.
func reviewSlug(owner, repo string, number int) string {
	end := fmt.Sprintf("_%d", number)
	slug := provision.Slug(fmt.Sprintf("watch-%s-%s", owner, repo))
	if room := provision.MaxSlugRunes - len(end); len(slug) > room {
		slug = strings.TrimRight(slug[:room], "_")
	}
	return slug + end
}

// provisionContainedInstance provisions the instance a watch session (a
// review or a staged document) runs in, on the review allowlist: it gets no
// workspace env but the model credentials and no env-output file (see
// config.ReviewInstanceEnvAllowlist). Both sources go through it, so a change
// to how a contained instance is provisioned reaches both.
func provisionContainedInstance(ctx context.Context, stderr io.Writer, root, cwd, namePrefix string) (string, error) {
	// cloneWorkers is 0: watch takes the [global] clone_workers config or the
	// built-in default.
	provRes, err := provisionInstanceFunc(withReviewProvisioning(ctx), root, cwd, namePrefix, "+", 0)
	// Watch runs unattended, so this lands in whatever captures its stderr; the
	// alternative is an agent working in an instance whose missing keys
	// nothing recorded. Rendered before the error returns, so a strict refusal
	// leaves the same enumeration behind that a partial provision does.
	fmt.Fprint(stderr, keyreport.RenderText(provRes.Keys))
	renderNotices(stderr, provRes.Notices)
	if err != nil {
		return "", fmt.Errorf("provisioning contained instance: %w", err)
	}
	// Create recorded the files provisioning left outside the repositories as
	// niwa's (workspace.RecordProvisionedFiles), so the removal rule doesn't
	// keep a discarded or rolled-back session's instance on them while they
	// still hold those bytes.
	return provRes.Path, nil
}

// withholdContainedSecrets empties the settings files of a contained instance
// of every env value (watch.WithholdReviewSecrets), and reports by name what
// the session goes without: what was off the allowlist the instance was
// provisioned on, and what the launch will withhold from the caller's
// environment. label names the session's subject in the report. It returns the
// model credentials the instance root's file held, which the launch's own
// settings file carries instead.
func withholdContainedSecrets(stderr io.Writer, instancePath, label string) (map[string]any, error) {
	settingsWithheld, creds, err := watch.WithholdReviewSecrets(instancePath)
	if err != nil {
		return nil, err
	}
	reportWithheldEnv(stderr, label, "variable(s) off the review allowlist", "the instance settings", settingsWithheld)
	reportWithheldEnv(stderr, label, "secret-named variable(s)", "your environment", withheldEnvNames(os.Environ()))
	return creds, nil
}

// removeLaunchSettings removes the settings file the session of an instance
// was launched with, when that session never started or is over. The destroy
// does it for an instance it removes; this is for one that stays. A file that
// can't be removed is warned about, with its path, and nothing stops for it.
// The error is niwa's own path and the system's reason, so only control
// characters are taken out: ScrubEvidence takes a long instance name for a
// secret.
//
// When a file was there and its instance still is, a line says that niwa
// won't start a session in it again: an open and a wake refuse without it.
// A protected instance keeps its file, also when its folder isn't there: the list
// knows it by its name too.
func removeLaunchSettings(instancePath string) {
	root, name := filepath.Dir(instancePath), filepath.Base(instancePath)
	if workspace.CheckProtected(root, instancePath) != nil {
		return
	}
	home, err := reviewHomeDir()
	had := false
	if err == nil {
		_, statErr := os.Lstat(hostdir.WatchSettingsPath(home, root, name))
		had = statErr == nil
		err = hostdir.RemoveWatchSettings(home, root, name)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "niwa watch: warning: couldn't remove the settings file of a session: %s\n",
			removal.StripControls(removal.StripBidi(err.Error())))
		return
	}
	if _, err := os.Lstat(instancePath); had && err == nil {
		fmt.Fprintf(os.Stderr, "niwa watch: deleted the settings file for the session in %s; the instance is still there, but niwa won't start a session in it again\n",
			removal.StripControls(removal.StripBidi(instancePath)))
	}
}

// watchReviewLaunch builds the launch request for a fresh review session
// (stageReview). It is the only place that launch's argv is assembled, so a
// test can build it exactly as production does. A continuation launches
// nothing: it wakes the staged session with no flags of its own, which
// re-applies the options this launch saved with the job (see continueReview).
//
// The launch names watch.ReviewPermissionMode, the mode the instance's
// settings name too, and never the one dispatch derives from the instance's
// recorded permissions posture. Claude Code saves the flag with the job, so a
// continuation's wake runs in the same mode, and its saved-options check
// refuses a job without it.
//
// model is the already-resolved --model value (see launchplan.ResolveModel), or
// "" for none. Claude Code saves it with the job, so a continuation's wake
// keeps it.
//
// creds are the model credentials the session's settings file carries
// (withholdContainedSecrets). An error means that file couldn't be written.
func watchReviewLaunch(instancePath, name, prompt, model string, sandbox bool, places *watch.ReadPlaces, creds map[string]any, env launchplan.EnvShape) (launchRequest, error) {
	passthrough := buildDispatchPassthrough(claudeLaunchSpec().Flags, name, model, watch.ReviewPermissionMode)
	if sandbox {
		// Belt-and-suspenders: reduce MCP server loading so the egress-deny hook
		// is not the only thing standing between an MCP tool and the network.
		passthrough = append(passthrough, "--strict-mcp-config")
	}
	return watchLaunchRequest(instancePath, prompt, passthrough, nil, places, creds, env)
}

// launchContainedSession is the one way niwa watch launches a review or a
// document session. It refuses a request whose options don't set
// watch.ReviewPermissionMode, so a session never starts in a mode niwa didn't
// name: buildDispatchPassthrough drops an option the agent has no flag for. It
// refuses one that doesn't set watch.SettingSources, and one whose settings
// file changed since it was written, too.
func launchContainedSession(ctx context.Context, req launchRequest, places *watch.ReadPlaces) error {
	if err := watch.CheckSessionOptions(req.Passthrough); err != nil {
		return fmt.Errorf("niwa can't set the session's permission mode and settings, so it wasn't started: %w", err)
	}
	if err := places.CheckLaunchFile(); err != nil {
		return err
	}
	return dispatchLaunch(ctx, req)
}

// watchDocumentLaunch builds the launch request for a staged document
// session: the sandboxed review launch (watchReviewLaunch) plus the one
// plugin directory its prompt's command comes from (documentPluginDir). Only
// a document launch carries a plugin directory. A review is woken later with
// the options this launch saved, and its saved-options check refuses a
// plugin directory, while a document session is never continued.
func watchDocumentLaunch(instancePath, slug, prompt, model, pluginDir string, store watch.KotoStore, places *watch.ReadPlaces, creds map[string]any, env launchplan.EnvShape) (launchRequest, error) {
	spec := claudeLaunchSpec()
	passthrough := buildDispatchPassthrough(spec.Flags, slug, model, watch.ReviewPermissionMode)
	passthrough = append(passthrough, "--strict-mcp-config", spec.Flags.PluginDir, pluginDir)
	return watchLaunchRequest(instancePath, prompt, passthrough, &store, places, creds, env)
}

// watchLaunchEnv is the environment shaping a review launch gets: the
// workspace's [session.dispatch_env] lists and the review's reap key, the same
// shaping `niwa dispatch` applies, and on top of it every credential-shaped
// name but the model's withheld (config.ReviewWithheldEnvName). A review
// carries no lineage.
func watchLaunchEnv(root, reapKey string) launchplan.EnvShape {
	passthrough, unset := loadDispatchEnvLists(root)
	return launchplan.EnvShape{Passthrough: passthrough, Unset: unset, ReapKey: reapKey, WithholdCredentials: true, WakeWatcherOn: launchplan.WakeWatcherOnPath()}
}

// reportWithheldEnv tells the operator which variables a review session was
// launched without, by name only. kind says which rule withheld them, and from
// where they were (the caller's environment, or the review instance's
// settings). Nothing is printed when none were withheld.
func reportWithheldEnv(w io.Writer, pr, kind, from string, names []string) {
	if len(names) == 0 {
		return
	}
	fmt.Fprintf(w, "niwa watch: kept %d %s from %s out of the review session for %s: %s\n",
		len(names), kind, from, pr, strings.Join(names, ", "))
}

// watchLaunchRequest is the review stage's launch request: Claude
// Code, backgrounded, in the review instance. Its environment goes through
// launchplan.ApplyEnv, the path `niwa dispatch` uses. The settings it produces, with
// creds, the session's own build cache and what watch.ReviewLaunchSettings
// gives, go into the file places names, and the launch carries that file's
// path, so no value is on a command line. Claude Code saves the path with the
// session, and a continuation's saved-options check holds the file to what was
// written here. The option that leaves the instance's settings out goes with
// the file, which holds the session's hooks and limits.
func watchLaunchRequest(instancePath, prompt string, passthrough []string, store *watch.KotoStore, places *watch.ReadPlaces, creds map[string]any, env launchplan.EnvShape) (launchRequest, error) {
	spec := claudeLaunchSpec()
	workerEnv := launchplan.ApplyEnv(spec, map[string]any{}, os.Environ(), env)
	// The settings are shaped on their own, with creds as further declared
	// names, so creds are in the file and not in the process environment.
	// A workspace's unset list can't take out creds or the build cache, which
	// the session needs whatever that list says.
	base, inFile := os.Environ(), env
	inFile.Passthrough = slices.Clone(env.Passthrough)
	inFile.Unset = slices.DeleteFunc(slices.Clone(env.Unset), func(n string) bool { return creds[n] != nil || n == watch.BuildCacheEnv })
	for _, name := range slices.Sorted(maps.Keys(creds)) {
		base = append(base, fmt.Sprintf("%s=%v", name, creds[name]))
		inFile.Passthrough = append(inFile.Passthrough, name)
	}
	base = append(base, watch.AttachmentsOffEnv+"=1", watch.WithheldNamesEnv+"="+strings.Join(places.Withheld, " "))
	// go test writes to the build cache, and the person's own can't be written
	// to here.
	base = append(base, watch.BuildCacheEnv+"="+watch.BuildCacheDir(instancePath))
	inFile.Passthrough = append(inFile.Passthrough, watch.AttachmentsOffEnv, watch.WithheldNamesEnv, watch.BuildCacheEnv)
	doc := watch.ReviewLaunchSettings(instancePath, store, places)
	launchplan.ApplyEnv(spec, doc, base, inFile)
	if err := places.WriteLaunchSettings(doc); err != nil {
		return launchRequest{}, err
	}
	passthrough = append(passthrough, watch.SettingSourcesFlag, watch.SettingSources, spec.Flags.Settings, places.Settings)
	return launchRequest{
		Spec: spec,
		// This agent's runner backgrounds its own session, so the process
		// model is the same whether or not anything asks to detach; a sweep
		// has no terminal to run a turn in either way.
		Mode:        spec.Runner.ModeFor(true),
		InstanceDir: instancePath,
		Body:        prompt,
		Passthrough: passthrough,
		Env:         workerEnv,
	}, nil
}

// reviewWritePosture returns a human-readable suffix naming how a sandboxed
// session's out-of-instance write is handled. It is empty without the sandbox,
// which no session is started without (errSandboxOff).
func reviewWritePosture(sandbox bool) string {
	if !sandbox {
		return ""
	}
	return " -- out-of-instance writes are hard-denied"
}

// reviewHomeDir and saveReviewState are seams so a test can drive
// seedReviewInstanceTrust against a temporary HOME and inject a failed state save.
var (
	reviewHomeDir   = os.UserHomeDir
	saveReviewState = workspace.SaveState
)

// seedReviewInstanceTrust seeds Claude Code trust for a sandboxed review's instance
// root and reports whether the root is trusted. The review's settings are the
// same either way. Trust is still seeded because Claude Code can refuse a
// background launch in a directory it doesn't trust. No launch reads the
// result: the tests do, to tell a seeded root from each way of not seeding one.
// It returns false when the sandbox is off,
// HOME cannot be resolved, CLAUDE_CONFIG_DIR is relative, the instance lives under
// the Claude config home (a location Claude Code protects independently of mode/trust/hooks), or the root doesn't end up trusted: the trust
// write was skipped, or its grant couldn't be saved and the write was undone. An
// entry someone else already trusted counts as trusted and is used with no record,
// since niwa didn't write it and won't withdraw it. A relative
// CLAUDE_CONFIG_DIR, an instance root that can't be resolved and a skipped trust
// write are reported on w.
func seedReviewInstanceTrust(w io.Writer, instancePath string, sandbox bool) bool {
	if !sandbox {
		return false
	}
	home, err := reviewHomeDir()
	if err != nil || home == "" {
		return false
	}
	// One Env for the guard and the write, so both agree on where Claude Code
	// keeps its data.
	env := claudetrust.EnvFor(home)
	claudeHome, err := claudetrust.ConfigHome(env)
	if err != nil {
		fmt.Fprintf(w, "niwa watch: warning: review instance not trusted: %v\n", err)
		return false
	}
	// Both sides are compared with symlinks resolved, so a config home reached
	// through a link (or an instance path that goes through one) can't slip
	// past the prefix check. A config home that doesn't exist yet can't hold
	// the instance, so its cleaned path is enough.
	key, err := claudetrust.Key(instancePath)
	if err != nil {
		fmt.Fprintf(w, "niwa watch: warning: review instance not trusted: %v\n", err)
		return false
	}
	if resolved, err := filepath.EvalSymlinks(claudeHome); err == nil {
		claudeHome = filepath.Clean(resolved)
	}
	if key == claudeHome || strings.HasPrefix(key, claudeHome+string(os.PathSeparator)) {
		// Under the config home: the sensitive-location protection would block the
		// review's own in-instance writes regardless of trust, so autonomy cannot be
		// guaranteed.
		return false
	}
	return seedReviewTrust(w, env, instancePath)
}

// seedReviewTrust marks the review instance's root trusted through claudetrust and
// records the grant, with source review, in the instance state, so destroying the
// instance withdraws it. It reports whether the entry is trusted afterwards.
//
// A review takes precedence for its own instance: a workspace grant already there
// (the instance was created with trust_instances on) is re-labeled review, so an
// apply in the instance with the option off can't pull trust out from under the
// review. If the state can't be saved, this call's write is undone, so trust is never left without the record that removes it.
//
// Only the root is trusted. Every workspace grant for a repository directory is
// withdrawn and its record cleared (see markReviewInstance): a review instance gets
// no repository-directory trust.
//
// Only hasTrustDialogAccepted is written. The hasTrustDialogHooksAccepted flag an
// earlier writer also set is deliberately left out: the Claude Code 2.1.295 and
// 2.1.296 binaries contain no such string, so there is no separate hooks-trust
// prompt to pre-answer.
//
// env is the one seedReviewInstanceTrust guarded with, so the entry is written to the
// file its config-home check was made against.
func seedReviewTrust(w io.Writer, env claudetrust.Env, instancePath string) bool {
	state, err := workspace.LoadState(instancePath)
	if err != nil {
		fmt.Fprintf(w, "niwa watch: warning: Claude trust for %s not written: %v\n", instancePath, err)
		return false
	}
	// An instance applied with [claude] leave_user_config gets no write to
	// the Claude Code user config, trust included.
	if state.LeaveUserConfig {
		fmt.Fprintf(w, "niwa watch: note: review instance not trusted because [claude] leave_user_config is on\n")
		return false
	}
	// stageReview has already withdrawn the repository grants; this repeats
	// it for any other route into the review's trust, since a review instance
	// must hold none, and saves the state below whenever it changed anything.
	reposWithdrawn := withdrawReviewRepoTrust(w, instancePath, state)
	out := claudetrust.Ensure(env, instancePath, state.ClaudeTrust, claudetrust.SourceReview)
	if out.Warning != "" {
		fmt.Fprintf(w, "niwa watch: warning: %s\n", out.Warning)
	}
	// An entry already trusted by someone else comes back trusted with no
	// grant, and is used without a record.
	trusted := out.Trusted

	grant := out.Grant
	if trusted && grant != nil && grant.Source == claudetrust.SourceWorkspace {
		// Outside a skip, the grant Ensure returns names this instance's
		// current key and config file.
		relabeled := *grant
		relabeled.Source = claudetrust.SourceReview
		grant = &relabeled
	}
	if sameGrant(grant, state.ClaudeTrust) && !reposWithdrawn {
		return trusted
	}
	state.ClaudeTrust = grant
	if err := saveReviewState(instancePath, state); err != nil {
		fmt.Fprintf(w, "niwa watch: warning: recording Claude trust for %s: %v\n", instancePath, err)
		if uw := out.Undo(); uw != "" {
			fmt.Fprintf(w, "niwa watch: warning: the Claude trust written for %s could not be removed: %s\n", instancePath, uw)
		}
		return false
	}
	return trusted
}

// markReviewInstance records in the instance state at instancePath that the
// instance holds a review, so no later apply trusts its repository
// directories, and withdraws the repository-directory Claude trust the
// instance was created with (trust_instances on). The pull request's head is
// fetched into its own clone directory, not into the repository directories,
// but the reviewing agent can check the pull request out in a repository
// directory of the same repository, and in a trusted directory the .claude
// settings and hooks committed there would run without a prompt.
//
// An instance with no state file has nothing recorded and can't be applied,
// so there is nothing to mark. Any other failure to read or save the state
// is an error: the review must not go ahead in an instance a later apply
// would trust. So is a repository record still standing after the
// withdrawal, normally one whose withdrawal was skipped: the marker is saved
// first, the stage fails, and destroying the instance retries the
// withdrawal.
func markReviewInstance(w io.Writer, instancePath string) error {
	state, err := workspace.LoadState(instancePath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("marking the review instance: %w", err)
	}
	// Under [claude] leave_user_config nothing in the user config is
	// withdrawn. A repository record an earlier apply carried forward still
	// fails the check below, so the review doesn't run in a directory that
	// may be trusted.
	withdrawn := false
	if !state.LeaveUserConfig {
		withdrawn = withdrawReviewRepoTrust(w, instancePath, state)
	}
	if !state.ReviewInstance || withdrawn {
		state.ReviewInstance = true
		if err := saveReviewState(instancePath, state); err != nil {
			return fmt.Errorf("marking the review instance: %w", err)
		}
	}
	// A record still standing is a withdrawal that was skipped (a config lock
	// held too long, say), so its repository directory is still trusted. The
	// review must not run there; destroying the instance retries it.
	for _, rel := range slices.Sorted(maps.Keys(state.ClaudeTrustRepos)) {
		if state.ClaudeTrustRepos[rel].Source != claudetrust.SourceReview {
			return fmt.Errorf("marking the review instance: the Claude trust for repository directory %s is still recorded, so its directory may still be trusted", rel)
		}
	}
	return nil
}

// withdrawReviewRepoTrust withdraws the workspace grants state records for
// the instance's repository directories, reporting each one left behind on
// w, and reports whether it changed state.ClaudeTrustRepos. The caller saves
// the state.
func withdrawReviewRepoTrust(w io.Writer, instancePath string, state *workspace.InstanceState) bool {
	before := len(state.ClaudeTrustRepos)
	for _, warning := range workspace.WithdrawRepoClaudeTrust(instancePath, state) {
		fmt.Fprintf(w, "niwa watch: warning: %s\n", warning)
	}
	return len(state.ClaudeTrustRepos) != before
}

// sameGrant reports whether a and b record the same grant.
func sameGrant(a, b *claudetrust.Grant) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// sandboxCapabilityCheck is the preflight capability probe (a seam so tests can
// substitute it). Production wires it to checkSandboxCapability.
var sandboxCapabilityCheck = checkSandboxCapability

// checkSandboxCapability actively verifies that the Claude Code OS sandbox can
// be enforced on this host right now, and returns a descriptive error (never
// nil-on-doubt) when it cannot. This is Decision 7's active probe: it catches
// the silent-degradation cases the design refuses to tolerate -- a missing
// sandbox backend or dependency, or a kernel/container that cannot create the
// network namespace -- so `watch --once` never dispatches uncontained on a
// non-Windows-but-incapable host.
func checkSandboxCapability(ctx context.Context) error {
	switch runtime.GOOS {
	case "linux":
		// The sandbox backend and the dependency the harness itself requires
		// (and names when it disables the sandbox): bubblewrap + socat.
		// The bwrap resolved the way setup-sandbox resolves it, so the probe
		// runs the binary its AppArmor profile was written for, or names the
		// mismatch.
		bwrap, err := sandboxbin.Resolve("bwrap", exec.LookPath)
		if err != nil {
			return fmt.Errorf("the OS sandbox backend 'bwrap' (bubblewrap) is not on PATH; this host cannot enforce no-egress")
		}
		if _, err := exec.LookPath("socat"); err != nil {
			return fmt.Errorf("the OS sandbox dependency 'socat' is not on PATH; the harness cannot enable the sandbox without it")
		}
		// A glob profile was written only because the bubblewrap tree was
		// private to one user; if that stopped holding after setup, the
		// profile grants the capability more widely than setup-sandbox
		// agreed to. Refuse and name the command that narrows it.
		if loosened := sandboxbin.CheckPrivate(apparmorProfilePath, bwrap, os.Lstat, sandboxbin.Owner); loosened != nil {
			return loosened
		}
		// Functional probe: can a network-isolated namespace actually be created
		// here? On a locked-down/nested container that denies user namespaces,
		// bwrap exits non-zero and we refuse.
		pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(pctx, bwrap, "--ro-bind", "/", "/", "--unshare-net", "--die-with-parent", "true")
		if err := cmd.Run(); err != nil {
			// A profile installed for a binary that moved (a bubblewrap
			// upgrade under an exact-path profile, or another bwrap earlier
			// on PATH) is the common cause on a hardened host: say exactly
			// that rather than the generic refusal.
			if uncovered := sandboxbin.CheckCovered(apparmorProfilePath, bwrap); uncovered != nil {
				return fmt.Errorf("the OS sandbox cannot create a network namespace on this host (%v): %w; until niwa runs a bwrap the profile covers, it cannot enforce no-egress", err, uncovered)
			}
			return fmt.Errorf("the OS sandbox cannot create a network namespace on this host with %s (%v); it cannot enforce no-egress", bwrap, err)
		}
		return nil
	case "darwin":
		if _, err := exec.LookPath("sandbox-exec"); err != nil {
			return fmt.Errorf("the macOS sandbox tool 'sandbox-exec' is not on PATH; this host cannot enforce no-egress")
		}
		return nil
	default:
		return fmt.Errorf("the OS sandbox is unavailable on GOOS=%s (Linux, macOS, and WSL2 are supported)", runtime.GOOS)
	}
}

// workspaceScope builds the workspace-membership matcher from the discovered
// workspace config (scopeFromConfig). It also returns the config's [watch]
// table, which says which sources the pass runs.
func workspaceScope(cwd string) (*watch.WorkspaceScope, config.WatchConfig, error) {
	configPath, _, err := config.Discover(cwd)
	if err != nil {
		return nil, config.WatchConfig{}, err
	}
	res, err := config.Load(configPath)
	if err != nil {
		return nil, config.WatchConfig{}, err
	}
	return scopeFromConfig(res.Config), res.Config.Watch, nil
}

// scopeFromConfig is the workspace-membership matcher of cfg: sources with an
// explicit repo list contribute exact owner/repo keys, sources without one
// contribute their whole org, and per-repo overrides with a URL contribute
// the parsed owner/repo. niwa watch and the wake pass's checks items share
// this rule.
func scopeFromConfig(cfg *config.WorkspaceConfig) *watch.WorkspaceScope {
	var exact, orgs []string
	for _, s := range cfg.Sources {
		if s.Org == "" {
			continue
		}
		if len(s.Repos) == 0 {
			orgs = append(orgs, s.Org)
			continue
		}
		for _, r := range s.Repos {
			exact = append(exact, s.Org+"/"+r)
		}
	}
	for _, ov := range cfg.Repos {
		if owner, repo, ok := ownerRepoFromGitURL(ov.URL); ok {
			exact = append(exact, owner+"/"+repo)
		}
	}
	return watch.NewWorkspaceScope(exact, orgs)
}

// ownerRepoFromGitURL parses "owner/repo" from a git remote URL of the form
// git@host:owner/repo(.git) or https://host/owner/repo(.git).
func ownerRepoFromGitURL(u string) (owner, repo string, ok bool) {
	if u == "" {
		return "", "", false
	}
	s := strings.TrimSuffix(u, ".git")
	switch {
	case strings.Contains(s, "://"):
		// scheme://host/owner/repo -- drop scheme and host.
		s = s[strings.Index(s, "://")+3:]
		i := strings.Index(s, "/")
		if i < 0 {
			return "", "", false
		}
		s = s[i+1:]
	case strings.Contains(s, "@"):
		// scp-like: user@host:owner/repo -- drop user@host:.
		s = s[strings.Index(s, "@")+1:]
		i := strings.Index(s, ":")
		if i < 0 {
			return "", "", false
		}
		s = s[i+1:]
	case strings.Contains(s, ":"):
		// host:owner/repo (no user).
		s = s[strings.Index(s, ":")+1:]
	}
	s = strings.Trim(s, "/")
	parts := strings.Split(s, "/")
	if len(parts) < 2 {
		return "", "", false
	}
	repo = parts[len(parts)-1]
	owner = parts[len(parts)-2]
	if owner == "" || repo == "" {
		return "", "", false
	}
	return owner, repo, true
}
