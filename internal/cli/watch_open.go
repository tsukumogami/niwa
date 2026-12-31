package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

func init() {
	watchCmd.AddCommand(watchOpenCmd)
}

// watchOpenCmd is the host-side way to open or resume a staged review. Before it
// attaches to the review session it runs the same freshness check the watcher
// pass's prune runs, here in the developer's own niwa process, so a review that
// went stale since the last pass is caught before the developer acts on it.
//
// The check runs here, never inside the review session: a required-sandbox
// session has no egress to reach GitHub, and nothing the session runs is part
// of it. niwa had no host-side open path before this one (a staged review has
// no launch record, so niwa resume can't name it, and the developer attached
// through Claude Code directly), which is why it is its own subcommand. An
// attach made straight through Claude Code still skips the check.
var watchOpenCmd = &cobra.Command{
	Use:   "open <handle>",
	Short: "Check a staged review is still fresh, then attach to its session",
	Long: `Open or resume a staged review: check on this host that it is still
worth reviewing, then attach to its review session with claude attach.

The handle is the one niwa watch printed when it staged the review. The
check is the one the watcher pass's prune runs: the pull request must still
be open and requesting your review, and its head must not have been
force-pushed off the commit the review was staged against.

A stale review is not opened. Its session is still live, so it is kept, as
the prune keeps it, and the reason is printed with how to dismiss the
session. A review whose session is gone is discarded the way the prune
discards it. When another program or terminal has it open, or niwa can't tell,
open keeps it and says why. In each case open exits non-zero and attaches
nothing. A review whose
continuation halted is refused too, as the prune keeps it.

open also checks that the session still runs under what niwa gave it, and
attaches nothing when its settings or saved options aren't the ones this niwa
gives a session, when a settings file in its instance has an env entry it may
not have, when watch_sandbox is off, when the niwa its hooks run is gone, when this host's sandbox or niwa's configuration
keeps open from checking, or, for a document session, when KOTO_HOME names
another koto home. The refusal says what to do and discards nothing.

open refuses while another command or program (a watcher pass, a resume, a
destroy or a reap, say) holds the review instance, and when GitHub can't be
read: it never opens a review it could not check.`,
	Args: cobra.ExactArgs(1),
	RunE: runWatchOpen,
}

// watchOpenClient is the GitHub client the open path needs: the poll inputs
// (who is logged in, which pull requests still request their review) and the
// freshness inputs. *github.APIClient satisfies it.
type watchOpenClient interface {
	prFreshnessClient
	CurrentLogin(ctx context.Context) (string, error)
	SearchReviewRequestedPRs(ctx context.Context, login string) ([]github.PRRef, error)
}

// newWatchOpenClientFunc builds the open path's GitHub client, a seam so a test
// drives the check without a server.
var newWatchOpenClientFunc = func(token string) watchOpenClient { return github.NewAPIClient(token) }

// watchOpenAttachFunc attaches the terminal to a review session by its short
// id, a seam so a test sees the attach without a claude binary.
var watchOpenAttachFunc = realAttachSession

// realAttachSession runs claude attach <shortID> with the terminal's stdio and
// returns when the developer detaches. The short id is checked again before it
// becomes an argument.
func realAttachSession(ctx context.Context, shortID string) error {
	if !safeShortID(shortID) {
		return fmt.Errorf("refusing to attach: unsafe short id %q", shortID)
	}
	bin, err := exec.LookPath("claude")
	if err != nil {
		return fmt.Errorf("claude binary not found in PATH")
	}
	c := exec.CommandContext(ctx, bin, "attach", shortID)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	return c.Run()
}

// printOpenHint prints the command that opens a staged review, on its own line
// after a line that reports the review, so watch open is the way a developer is
// pointed to: an attach made straight through Claude Code skips the freshness
// check. It is a line of its own, not a suffix, so the report lines before it
// keep their shape.
func printOpenHint(out io.Writer, handle string) {
	if watch.IsSafeHandle(handle) {
		fmt.Fprintf(out, "niwa watch: open it with niwa watch open %s\n", handle)
	}
}

// safeShortID reports whether a recorded short id may become a claude argument:
// the staged-record charset, and no leading dash that claude could read as a flag.
func safeShortID(id string) bool {
	return watch.IsSafeHandle(id) && !strings.HasPrefix(id, "-")
}

func runWatchOpen(cmd *cobra.Command, args []string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("watch open: getting working directory: %w", err)
	}
	class, err := workspace.ClassifyCwd(cwd)
	if err != nil {
		return fmt.Errorf("watch open: classifying working directory: %w", err)
	}
	if class.WorkspaceRoot == "" {
		return fmt.Errorf("watch open: not inside a niwa workspace")
	}
	return openStagedReview(cmd.Context(), cmd.OutOrStdout(), class.WorkspaceRoot, args[0],
		newWatchOpenClientFunc(provision.GitHubToken()))
}

// watchOpenContainedFunc is the check openStagedReview makes before it
// attaches; a seam so a test of the rest needs no instance on disk.
var watchOpenContainedFunc = checkOpenContained

// checkOpenContained refuses to open a session whose settings or saved options
// don't hold the permission mode and tool list this niwa gives every session,
// as the wake gate refuses to wake one (runReviewWakeGate). Attaching runs an
// idle session again. It writes nothing. The saved options are read only for a
// record with a short id, since open attaches to no other.
//
// The errors of the settings checks can quote a value, so the refusal names
// the file instead.
func checkOpenContained(ctx context.Context, rec watch.StagedRecord, store *watch.KotoStore) error {
	if rec.ReadPlaces == nil {
		return errStagedEarlier
	}
	if err := rec.ReadPlaces.CheckTop(); err != nil {
		return err
	}
	merged, err := readReviewSettings(rec.InstancePath)
	if err != nil {
		return fmt.Errorf("its .claude/settings.json %w", errCannotRead)
	}
	// Before the root's settings are judged, so that a file in a repository is
	// named where both are off. This error names files and entries, no value.
	if err := watch.CheckReviewSecrets(rec.InstancePath); err != nil {
		// A repository's file has its folder, not a space, before that name.
		if strings.Contains(err.Error(), " "+reviewLocalSettingsRel) && localSettingsAdded(rec) {
			return fmt.Errorf("%w. Of %s: %w", err, reviewLocalSettingsRel, errLocalSettingsAdded)
		}
		return fmt.Errorf("%w: %w", errSettingsFiles, err)
	}
	if err := acceptRecordedGuardPath(rec, merged); err != nil {
		return err
	}
	plan, err := reviewFollowupPlanFunc(ctx)
	if err != nil {
		return fmt.Errorf("%w (%v)", errPostureUnresolved, err)
	}
	var checkOptions func([]string) error
	if store != nil {
		if watch.VerifyDocumentSettings(merged, rec.InstancePath, *store, rec.ReadPlaces) != nil {
			return errOtherSettings
		}
		if staged := rec.ReadPlaces.OtherKotoHome(*store); staged != "" {
			return fmt.Errorf("%w: %s", errOtherKotoHome, otherKotoHomeAdvice(staged, store.KotoHome, "open"))
		}
		checkOptions = func(opts []string) error {
			if err := watch.CheckLaunchSettings(opts, rec.InstancePath, store, rec.ReadPlaces); err != nil {
				return err
			}
			return watch.CheckSessionOptions(opts)
		}
	} else {
		if watch.VerifyReviewSettings(merged, rec.InstancePath, plan.sandbox, rec.ReadPlaces) != nil {
			return errOtherSettings
		}
		checkOptions = func(opts []string) error {
			return watch.CheckReviewSavedOptions(opts, rec.InstancePath, plan.sandbox, rec.ReadPlaces)
		}
	}
	// settings.json passed above, so what this refuses is settings.local.json.
	// An empty one is a mount point Claude Code's Linux sandbox keeps there
	// while a command runs, so a session at work isn't refused for it.
	local, err := os.Lstat(filepath.Join(rec.InstancePath, ".claude", "settings.local.json"))
	empty := err == nil && local.Mode().IsRegular() && local.Size() == 0
	if !empty && watch.CheckReviewSettingsSources(rec.InstancePath) != nil {
		refusal := errors.New("its .claude/settings.local.json can't be read, turns hooks off or names another permission mode")
		if localSettingsAdded(rec) {
			return fmt.Errorf("%w, and %w", refusal, errLocalSettingsAdded)
		}
		return refusal
	}
	if err := checkOpenRoot(ctx, rec); err != nil {
		return err
	}
	if !safeShortID(rec.ShortID) {
		return nil
	}
	opts, err := readSavedOptionsFunc(defaultJobsDir(), rec.SessionID)
	if err != nil {
		return fmt.Errorf("the options saved with its session %w", errCannotRead)
	}
	if err := checkOptions(opts); err != nil {
		return errors.New(savedOptionsReason(err))
	}
	return nil
}

// checkOpenRoot refuses a session whose instance root changed since staging in
// what Claude Code loads from it, or holds a link there, or whose instance
// stores a login, as the wake does. The two settings files are left to
// checkOpenContained, which judges what they say. An empty file under .claude
// is a mount point, as an empty settings.local.json is.
func checkOpenRoot(ctx context.Context, rec watch.StagedRecord) error {
	current, err := watch.ReviewSettingsDigest(rec.InstancePath)
	if err != nil {
		return fmt.Errorf("what its instance's root holds %w", errCannotRead)
	}
	changed, err := watch.ReviewSettingsDigestChanges(rec.SettingsDigest, current)
	if err != nil {
		return errors.New("its staged record holds no digest its instance's root can be compared with")
	}
	changed = slices.DeleteFunc(changed, func(p string) bool {
		if p == ".claude/settings.json" || p == reviewLocalSettingsRel {
			return true
		}
		fi, err := os.Lstat(filepath.Join(rec.InstancePath, filepath.FromSlash(p)))
		return strings.HasPrefix(p, ".claude/") && err == nil && fi.Mode().IsRegular() && fi.Size() == 0
	})
	if len(changed) > 0 {
		return fmt.Errorf("%w (%s)", errRootChanged, digestPathList(changed))
	}
	return checkInstanceForSession(ctx, rec.InstancePath)
}

// errRootChanged is checkOpenRoot's refusal for files that differ from the
// staged ones.
var errRootChanged = errors.New("files Claude Code loads from its instance's root changed since the session was staged")

// errPostureUnresolved is checkOpenContained's refusal when this host's sandbox
// or niwa's configuration keeps it from checking a review at all. Nothing is
// known to be wrong with the review, so the way on is to fix that, not discard.
var errPostureUnresolved = errors.New("the sandbox posture a session's settings are checked under can't be resolved")

// errOtherKotoHome is checkOpenContained's refusal when only KOTO_HOME keeps a
// document session's settings from passing. The session is as niwa staged it,
// so the way on is to set the variable, not discard.
var errOtherKotoHome = errors.New("KOTO_HOME differs from when it was staged")

// otherKotoHomeAdvice says which koto home a document session was staged under
// and how to run command, open or decide, so that its settings pass.
func otherKotoHomeAdvice(staged, current, command string) string {
	return fmt.Sprintf("niwa staged the session with your koto home at %q, and here it is %q. The session is kept: run niwa watch %s again with KOTO_HOME set to %q", staged, current, command, staged)
}

// errRecordedNiwaGone is acceptRecordedGuardPath's refusal when the niwa a
// session's hooks run is gone. Only open needs that niwa: decide runs no hook.
var errRecordedNiwaGone = errors.New("is gone or can't be run, so they would refuse every tool call")

// errOtherSettings is checkOpenContained's refusal for a .claude/settings.json
// that isn't what this niwa writes.
var errOtherSettings = errors.New("the settings in its .claude/settings.json aren't the ones this niwa gives a session")

// errCannotRead is checkOpenContained's refusal for a file it couldn't read.
// Another program may be writing it, so the way on is to try again.
var errCannotRead = errors.New("can't be read")

// errSettingsFiles is checkOpenContained's refusal over a settings file in the
// instance that watch.CheckReviewSecrets refuses. A retask refuses it too, so
// the way on is to put that file right.
var errSettingsFiles = errors.New("a settings file in its instance doesn't pass")

// errLocalSettingsAdded is checkOpenContained's refusal over a
// .claude/settings.local.json added after staging, or replaced since by a link
// or another kind of file.
// Open goes on without that file, and discard keeps a session that has it.
var errLocalSettingsAdded = errors.New("the file was added or replaced since the session was staged")

// localSettingsAdded reports whether .claude/settings.local.json was added to
// rec's instance after staging, or replaced since by a link or another kind of
// file.
func localSettingsAdded(rec watch.StagedRecord) bool {
	current, err := watch.ReviewSettingsDigest(rec.InstancePath)
	if err != nil {
		return false
	}
	// A digest that can't be compared gives no paths.
	added, _ := watch.ReviewSettingsDigestNewPaths(rec.SettingsDigest, current)
	return slices.Contains(added, reviewLocalSettingsRel)
}

// openRefusalAdvice is what to do about a refusal of checkOpenContained:
// what may repair the session first, and discard, the caller's words for it,
// only for when that doesn't.
func openRefusalAdvice(rec watch.StagedRecord, err error, discard string) string {
	again := "niwa watch open " + rec.Handle
	switch {
	case errors.Is(err, errStagedEarlier):
		return stagedEarlierAdvice(rec)
	case errors.Is(err, errCannotRead):
		return fmt.Sprintf("Run %s again first. If it still can't be read: %s", again, discard)
	case errors.Is(err, errLocalSettingsAdded):
		return fmt.Sprintf("Look at the file first: someone may have put it there on purpose. Once it's moved out of the instance or deleted, run %s again", again)
	case errors.Is(err, errRootChanged):
		return fmt.Sprintf("Look at them first: someone may have changed them on purpose. Once an added one is moved out of the instance or deleted, run %s again. If that doesn't help: %s", again, discard)
	case errors.Is(err, errSettingsFiles):
		return fmt.Sprintf("Take what it names out of that file, or move the file out of the instance, then run %s again. If that doesn't help: %s", again, discard)
	case errors.Is(err, removal.ErrReviewFiles) && hasOlderList(rec):
		return fmt.Sprintf("If the check ran out of time, run %s again. A new commit alone doesn't help this review: %s. niwa starts no review at a commit whose own files can't be checked, so if they are the cause, only a new commit helps then", again, discard)
	case errors.Is(err, removal.ErrReviewFiles):
		return fmt.Sprintf("If the check ran out of time, run %s again. Otherwise a pass continues this review once the pull request has a new commit whose files can all be checked. If you don't want to wait: %s", again, discard)
	case errors.Is(err, removal.ErrStoredLogin) && hasOlderList(rec):
		return fmt.Sprintf("Put that right first, where it comes from too, or the next review can be refused for it as well. Then you can run %s again, but no pass continues this review: %s", again, discard)
	case errors.Is(err, removal.ErrStoredLogin):
		return fmt.Sprintf("Put that right first, then run %s again. If that doesn't help: %s", again, discard)
	case rec.IsDocument() && errors.Is(err, errRecordedNiwaGone):
		return fmt.Sprintf("If its question is open, first try niwa watch decide %s with accept or discard: it doesn't need that niwa. If not: %s", rec.Handle, discard)
	case rec.IsDocument():
		return discard
	case hasOlderList(rec):
		return discard // retask refuses such a review (reviewGuard)
	case errors.Is(err, errRecordedNiwaGone), errors.Is(err, errOtherSettings):
		return "First " + retaskFirst(rec, discard)
	}
	return discard
}

// retaskFirst is the advice for a review whose settings an earlier niwa wrote.
// A follow-up writes this niwa's own in their place before it wakes the review
// (reviewFollowup.preWake). Some of its refusals pass or can be put right, such
// as the one for a review at work, so discard is for what stays refused.
func retaskFirst(rec watch.StagedRecord, discard string) string {
	return fmt.Sprintf("try niwa retask %s \"<text>\": it gives the review this niwa's settings and sends it the text as its next turn. If retask refuses, its message says why: wait until a review at work is idle, or fix what it names, and try again. Only if that doesn't help: %s", rec.Handle, discard)
}

// acceptRecordedGuardPath lets the settings check pass guard hooks that name
// niwa by the path the staged record holds, as after an upgrade, while
// .claude/settings.json is still the file recorded with it. An edited file is
// left as it is and checked against the running niwa's path. A recorded niwa
// that's gone is an error: its hooks would refuse the session's every call.
func acceptRecordedGuardPath(rec watch.StagedRecord, merged map[string]any) error {
	if rec.GuardPath == "" || rec.GuardPath == watch.GuardPath() {
		return nil
	}
	current, err := watch.ReviewSettingsDigest(rec.InstancePath)
	if err != nil {
		return nil
	}
	if same, err := watch.ReviewSettingsDigestKeepsFile(rec.SettingsDigest, current, ".claude/settings.json"); err != nil || !same {
		return nil
	}
	if _, err := exec.LookPath(rec.GuardPath); err != nil {
		return fmt.Errorf("the niwa its hooks run, %s, %w", rec.GuardPath, errRecordedNiwaGone)
	}
	watch.RenameGuardPath(merged, rec.GuardPath)
	return nil
}

// openStagedReview is watch open's decision for one staged review. It follows
// pruneStagedRecord's order: lock, liveness, halted, freshness. It differs in
// what a keep means: the prune keeps a record and moves on, open keeps it and
// refuses to attach. A review with an older list whose session is gone is left
// to the prune, since removing it can change the handled list and open doesn't
// hold the workspace's pass lock. Whether a program has the review or the
// document in use, by a registered hold or in a process of Claude Code, is asked
// only when its session is gone (stagedOpenHold), and one that is, or that niwa
// can't tell about, is kept whole, as the prune keeps it. Not asking about one
// whose session is live is
// a known gap (niwa#1713): the attach can start a second process for a session
// a program holds.
//
// The lock is held through the check and released before the attach, which
// lasts as long as the developer stays attached and must not block a watcher
// pass meanwhile.
func openStagedReview(ctx context.Context, out io.Writer, root, handle string, client watchOpenClient) error {
	rec, err := watch.LoadStagedRecord(root, handle)
	if err != nil {
		return fmt.Errorf("watch open: loading staged record: %w", err)
	}
	pr := fmt.Sprintf("%s/%s#%d", rec.Owner, rec.Repo, rec.Number)
	// A decided document's session was stopped by decide; its record and
	// instance are kept, as the prune keeps them, and there is nothing to
	// open.
	if rec.IsDocument() && rec.Decided != nil {
		return fmt.Errorf("watch open: the document %s/%s:%s (handle %s) was %s with niwa watch decide; its session is ended and there is nothing to open",
			rec.Owner, rec.Repo, rec.Path, handle, rec.Decided.Outcome)
	}

	// The lock's release is safe to call once, and open releases early on the
	// fresh path, so every return goes through this one guarded release.
	release := func() {}
	if rec.InstancePath != "" {
		unlock, err := instancelock.Take(rec.InstancePath, "watch open")
		if err != nil {
			return fmt.Errorf("watch open: not opening the staged review for %s (handle %s): %s", pr, handle, instancelock.Reason(err))
		}
		var once sync.Once
		release = func() { once.Do(unlock) }
	}
	defer release()

	if !stagedInstanceLiveFunc(defaultJobsDir(), rec.InstancePath) {
		if why := stagedProtected(root, rec); why.Reason != "" {
			return fmt.Errorf("watch open: the session of %s is gone; nothing to open. It was kept (handle %s): %s", stagedLabel(rec), handle, why.Reason)
		}
		// The hold is asked before the first thing that changes anything, and
		// before the next pass is said to remove the review, which it won't.
		if why := stagedOpenHold(root, rec, defaultJobsDir(), false); why.Reason != "" {
			session, kept := "the review session for "+pr, "review"
			if rec.IsDocument() {
				session, kept = fmt.Sprintf("the session for %s/%s:%s", rec.Owner, rec.Repo, rec.Path), "document"
			}
			return fmt.Errorf("watch open: Claude Code no longer lists %s; nothing to open. The %s (handle %s) was kept: %s", session, kept, handle, programHoldText(why))
		}
		gate := removalpass.NewRemovalGate(root, removeStepWatchDiscard, out)
		if rec.IsDocument() {
			endStagedDocument(ctx, out, root, handle, rec, removalpass.NewOnReapStep(root, out), gate)
			return fmt.Errorf("watch open: the session for %s/%s:%s is gone; nothing to open", rec.Owner, rec.Repo, rec.Path)
		}
		if hasOlderList(rec) {
			// Removing it can change the handled list, which only a holder of
			// the workspace's pass lock may write, and open holds the
			// instance's lock alone.
			return fmt.Errorf("watch open: the review session for %s is gone; nothing to open. The next niwa watch pass removes the review (handle %s)", pr, handle)
		}
		if discardStagedRecord(out, root, handle, rec, "session no longer live", gate) {
			reapDiscardedReview(removalpass.NewOnReapStep(root, out), root, rec)
		}
		return fmt.Errorf("watch open: the review session for %s is gone; nothing to open", pr)
	}

	// A document session has no pull request whose freshness could retire
	// it: a live one is opened as it is, unless its koto store was staged
	// before the config seed, which no attach can make work.
	if rec.IsDocument() {
		label := rec.Owner + "/" + rec.Repo + ":" + rec.Path
		_, store, ok := documentStoreFor(root, handle, rec)
		if !ok {
			return fmt.Errorf("watch open: not opening the document session for %s (handle %s): its koto store can't be placed, so its settings can't be checked, and niwa watch discard keeps it for the same reason. What it wrote is in %s", label, handle, rec.InstancePath)
		}
		if !store.HasSeed() {
			return fmt.Errorf("watch open: not opening the document session for %s (handle %s): %s", label, handle, store.UnseededStoreReason())
		}
		if err := watchOpenContainedFunc(ctx, rec, &store); err != nil {
			if errors.Is(err, errOtherKotoHome) {
				return fmt.Errorf("watch open: not opening the document session for %s (handle %s): %w", label, handle, err)
			}
			if errors.Is(err, errPostureUnresolved) {
				return fmt.Errorf("watch open: not opening the document session for %s (handle %s): %w; the session is kept: fix that, then run niwa watch open %s again", label, handle, err, handle)
			}
			return fmt.Errorf("watch open: not opening the document session for %s (handle %s): %w. %s", label, handle, err, openRefusalAdvice(rec, err, discardDocumentAdvice(rec)))
		}
		release()
		if !safeShortID(rec.ShortID) {
			fmt.Fprintf(out, "niwa watch: the document session for %s is live; its session id wasn't captured, so niwa can't attach to it: a person opens it from Claude Code's agent view\n", label)
			return nil
		}
		fmt.Fprintf(out, "niwa watch: the document session for %s is live; attaching to %s\n", label, rec.ShortID)
		return watchOpenAttachFunc(ctx, rec.ShortID)
	}

	if rec.ContinuationHalted != "" {
		return fmt.Errorf("watch open: not opening the staged review for %s (handle %s): its continuation is halted; %s, and %s",
			pr, handle, dismissReviewHint(rec), freshReviewAfterDiscard)
	}

	login, err := client.CurrentLogin(ctx)
	if err != nil {
		return fmt.Errorf("watch open: resolving GitHub login (check auth): %w", err)
	}
	prs, err := client.SearchReviewRequestedPRs(ctx, login)
	if err != nil {
		return fmt.Errorf("watch open: searching review-requested PRs: %w", err)
	}
	if ok, reason := evalRecordFreshness(ctx, client, requestedIdentities(prs), rec); !ok {
		// Stale, and the session is live (the branch above handled a gone
		// one): kept, record and instance, exactly as the prune keeps it, so
		// a later pass never stages a second review beside a listed session.
		return fmt.Errorf("watch open: the staged review for %s (handle %s) is stale: %s, and its review session is still live; the record is discarded only once that session's job entry is gone, so %s",
			pr, handle, reason, dismissReviewHint(rec))
	}

	if err := watchOpenContainedFunc(ctx, rec, nil); err != nil {
		if errors.Is(err, errPostureUnresolved) {
			return fmt.Errorf("watch open: not opening the staged review for %s (handle %s): %w; the review is kept: fix that, then run niwa watch open %s again", pr, handle, err, handle)
		}
		discard := fmt.Sprintf("Read its draft in %s, then %s, and %s", rec.InstancePath, dismissReviewHint(rec), freshReviewAfterDiscard)
		if hasOlderList(rec) {
			discard = olderListText(rec)
		}
		advice := openRefusalAdvice(rec, err, discard)
		return fmt.Errorf("watch open: not opening the staged review for %s (handle %s): %w. %s", pr, handle, err, strings.ToUpper(advice[:1])+advice[1:])
	}

	release()
	if !safeShortID(rec.ShortID) {
		fmt.Fprintf(out, "niwa watch: the staged review for %s is fresh; its session id wasn't captured, so niwa can't attach to it: a person opens it from Claude Code's agent view\n", pr)
		return nil
	}
	fmt.Fprintf(out, "niwa watch: the staged review for %s is fresh; attaching to %s\n", pr, rec.ShortID)
	return watchOpenAttachFunc(ctx, rec.ShortID)
}
