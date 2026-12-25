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
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

func init() {
	sessionCmd.AddCommand(sessionFromHookCmd)
}

// sessionFromHookCmd is the thin entry Claude Code invokes DIRECTLY as the
// WorktreeCreate/WorktreeRemove hook command (`niwa worktree from-hook`, with
// NO shim script) written into each repo's settings and into the instance
// root's and workspace root's settings. A session launched at a root has no
// repo for its working directory, so the repo can come from a `<repo>/`
// prefix in the worktree name, a one-repo instance, a niwa worktree holding
// cwd, NIWA_WORKTREE_REPO or, for a bare name, the instance's first repo, as
// well as from cwd; see workspace.ResolveHookTarget. It reads the Claude hook JSON on
// stdin and dispatches on hook_event_name to the same create/destroy core the
// human `niwa worktree create`/`destroy` commands use.
//
// The hook I/O contract is the only thing this command owns:
//   - WorktreeCreate: print ONLY the absolute worktree path to stdout, exit 0
//     on success; exit non-zero on any error (Claude then fails creation,
//     which is correct: a partial/wrong worktree is worse than none).
//   - WorktreeRemove: non-blocking, ALWAYS exit 0 (errors are logged to
//     stderr but never fail teardown).
//   - SubagentStop: exit 0 with nothing on stdout once the payload parses,
//     and never exit 2, the code that would send the subagent back to work.
//     It removes the finished Agent-tool subagent's worktree when it is
//     unchanged. An unreadable payload exits 1 like any other event, which
//     Claude Code treats as a non-blocking hook error.
var sessionFromHookCmd = &cobra.Command{
	Use:    "from-hook",
	Short:  "Internal: dispatch a Claude Code worktree hook (reads JSON on stdin)",
	Hidden: true,
	Long: `Internal entry point invoked directly by Claude Code's
WorktreeCreate, WorktreeRemove and SubagentStop hooks. On SubagentStop it
removes the worktree it made for that Agent-tool subagent when the subagent
left it unchanged.

Reads the Claude hook JSON payload on stdin and dispatches on
hook_event_name. Not intended for direct human use; niwa apply writes the
hook command into each repo's settings.local.json and into the instance
root's and workspace root's settings.json. From an instance or workspace
root, name the worktree <repo>/<slug> to pick the repo. A bare name from
there goes to the repo NIWA_WORKTREE_REPO names, then to the workspace
config's [workspace] default_worktree_repo, or else to the instance's first
repo by group and name.`,
	Args:          cobra.NoArgs,
	SilenceErrors: true,
	SilenceUsage:  true,
	RunE:          runSessionFromHook,
}

// hookPayload is the subset of the Claude Code hook JSON that from-hook reads.
// The fields are a superset across the WorktreeCreate and WorktreeRemove
// events; absent fields decode to their zero value.
//
// WorktreeCreate stdin (from the spike): {session_id, transcript_path, cwd,
// hook_event_name, name}. `cwd` is the repo root; `name` is Claude's worktree
// name (untrusted).
//
// WorktreeRemove stdin schema was NOT exercised by the spike (design flagged
// this as a plan-time risk). We accept `worktree_path` as the primary carrier
// of the worktree directory and fall back to `cwd`. See runFromHookRemove.
//
// SubagentStop stdin (observed with Claude Code 2.1.305): `cwd` is the
// subagent's working directory, which for an Agent-tool subagent with
// worktree isolation is the worktree the WorktreeCreate hook made, and
// `agent_id` is the id Claude Code also used to name that worktree
// (`agent-<agent_id>`). A subagent without isolation reports its parent's
// directory, which is why the id, not the directory, picks the worktree.
type hookPayload struct {
	HookEventName  string `json:"hook_event_name"`
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	Cwd            string `json:"cwd"`
	Name           string `json:"name"`
	WorktreePath   string `json:"worktree_path"`
	AgentID        string `json:"agent_id"`
}

const (
	hookEventWorktreeCreate = "WorktreeCreate"
	hookEventWorktreeRemove = "WorktreeRemove"
	hookEventSubagentStop   = "SubagentStop"
)

func runSessionFromHook(cmd *cobra.Command, _ []string) error {
	raw, err := io.ReadAll(cmd.InOrStdin())
	if err != nil {
		return fmt.Errorf("niwa: error: reading hook payload from stdin: %w", err)
	}

	var payload hookPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return fmt.Errorf("niwa: error: parsing hook payload JSON: %w", err)
	}

	switch payload.HookEventName {
	case hookEventWorktreeCreate:
		return runFromHookCreate(cmd, payload)
	case hookEventWorktreeRemove:
		return runFromHookRemove(cmd, payload)
	case hookEventSubagentStop:
		return runFromHookSubagentStop(cmd, payload)
	default:
		// An unrecognized event is a configuration error on the create side
		// (we cannot know whether it should block), so fail loudly rather than
		// silently succeeding.
		return fmt.Errorf("niwa: error: unknown hook_event_name %q", payload.HookEventName)
	}
}

// runFromHookCreate handles a WorktreeCreate hook. It resolves the repo from
// the untrusted stdin cwd via the canonicalizing resolver (the SINGLE
// enforcement point for "reject out-of-workspace cwd"), derives a purpose from
// the untrusted name (control characters stripped), then runs the SAME
// two-step flow `niwa worktree create` uses: CreateSession (worktree + branch +
// state) THEN applyContentToWorktree (secrets + CLAUDE context; R10's
// warn-and-continue surfaced on stderr).
//
// On success it prints ONLY the absolute worktree path to stdout and exits 0.
// On any error it returns a non-zero exit so Claude fails creation (a partial
// worktree is worse than none).
//
// Security: `name` and `cwd` are passed as argv (never interpolated into a
// shell). The resolver canonicalizes both cwd and each candidate repo path
// before a prefix match, so `..`- or symlink-bearing cwd cannot escape the
// workspace. `name` is only persisted as the session purpose and never enters
// a git ref (branches are prefix + random-hex), so control-char stripping
// covers the residual stored/displayed-metadata concern.
func runFromHookCreate(cmd *cobra.Command, payload hookPayload) error {
	// Resolve the instance from the launch directory and the repo from a
	// `<repo>/` prefix in the name, the untrusted cwd, a one-repo instance,
	// NIWA_WORKTREE_REPO, the workspace's configured default, or the
	// instance's first repo for a bare name.
	// The instance is anchored on CLAUDE_PROJECT_DIR, which the harness fixes,
	// so a model-chosen cwd can't point the hook at a planted instance; the
	// canonicalizing cwd match stays the gate for picking a repo from cwd. On
	// no match we return an error (non-zero exit) whose text lists the repos,
	// so Claude's creation fails with guidance rather than producing a wrong
	// worktree.
	target, err := workspace.ResolveHookTarget(workspace.HookAnchor(), payload.Cwd, payload.Name)
	if err != nil {
		return fmt.Errorf("niwa: error: %w", err)
	}
	instanceRoot, repo := target.InstanceRoot, target.Repo
	if target.Defaulted {
		// stderr only: stdout carries nothing but the worktree path.
		fmt.Fprintf(cmd.ErrOrStderr(),
			"niwa: notice: worktree %q names no repo, so it was created in %s, this instance's first repo by group and name. "+
				"To choose another repo, name the worktree <repo>/<slug>, set %s=<repo> in the session's environment, "+
				"or set [workspace] %s in the workspace config and run niwa apply.\n",
			payload.Name, repo, workspace.WorktreeRepoEnv, workspace.DefaultWorktreeRepoKey)
	}

	purpose := purposeFromHookName(target.Slug)
	claudeSessionID, claudeJobListed := hookClaudeSession(defaultJobsDir(), payload.SessionID)

	sessionID, worktreePath, branch, err := worktree.CreateSession(context.Background(), worktree.CreateSessionParams{
		InstanceRoot: instanceRoot,
		Repo:         repo,
		Purpose:      purpose,
		GitInvoker:   worktree.StdGitInvoker{},
		// Marks the session as the hook's, which is what lets the
		// SubagentStop hook and the reap sweep remove it later.
		CreatedBy:            worktree.CreatedByWorktreeHook,
		ClaudeTranscriptPath: hookTranscriptPath(payload.TranscriptPath),
		ClaudeSessionID:      claudeSessionID,
		ClaudeJobListed:      claudeJobListed,
	})
	if err != nil {
		return fmt.Errorf("niwa: error: creating session for hook worktree: %w", err)
	}

	// Materialize secrets + CLAUDE context into the worktree, exactly as
	// runSessionCreate does. Without this step the delegated worktree would be
	// the degraded checkout this feature exists to eliminate. A key the vault
	// cannot supply is marked and carried through rather than failing here; a
	// hard failure still fails creation.
	// The setup outcome comes back as data and is reported on stderr below.
	// It must NOT reach stdout: the hook contract is that stdout carries only
	// the absolute worktree path, which Claude Code reads as the session's
	// working directory. And it must not become an error either -- that would
	// route into reconcileFailedHookCreate and destroy a worktree whose only
	// fault is a failing setup script.
	var setup workspace.SetupResult
	// The boundary: what the worktree holds once niwa has installed into it
	// and before the first workspace hook script runs. A rollback compares
	// the worktree with it to find what a failing script wrote.
	var boundary *worktree.WorktreeFingerprint
	recordBoundary := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), worktreeVerdictDeadline)
		defer cancel()
		fp, err := fingerprintWorktree(ctx, worktreePath, worktree.StdGitInvoker{})
		if err != nil {
			return err
		}
		boundary = &fp
		return nil
	}
	if _, err := applyContentToWorktree(instanceRoot, worktreePath, repo, purpose, branch, &setup, nil, recordBoundary, cmd.ErrOrStderr()); err != nil {
		// Reconcile rather than strand (design Decision 8). CreateSession is
		// already atomic — every failure after `git worktree add` cleans up after
		// itself — but content install is not, so without this the tool call fails
		// loudly while the git worktree and an `active` session record both
		// survive, and `niwa worktree list` reports an active worktree no process
		// is in. That contradicts R6's system-of-record premise, and the rows
		// accumulate for as long as the underlying cause persists.
		//
		// This deliberately diverges from runSessionCreate, which retains and
		// tells. A human is standing at the terminal, the worktree is a real place
		// they asked for, and re-syncing it is a genuine repair. An agent never
		// enters the directory on this path and will not come back to it.
		return reconcileFailedHookCreate(cmd.ErrOrStderr(), instanceRoot, sessionID, err, boundary)
	}

	// A setup failure is reported and the worktree is kept. The agent lands in
	// a tree that exists and is navigable, with the reason on stderr, rather
	// than having its worktree deleted for a script's failure.
	reportWorktreeSetup(cmd.ErrOrStderr(), worktreePath, &setup)

	recordIgnoredBaseline(cmd.ErrOrStderr(), instanceRoot, sessionID, worktreePath)

	// Hook contract: stdout carries ONLY the absolute worktree path. Claude
	// uses this as the session working directory.
	fmt.Fprintln(cmd.OutOrStdout(), worktreePath)
	return nil
}

// fingerprintWorktree is worktree.FingerprintWorktree, a variable so a test
// can make the boundary or rollback fingerprint fail.
var fingerprintWorktree = worktree.FingerprintWorktree

// reconcileFailedHookCreate undoes a partially-created delegated worktree after
// the create path failed past `git worktree add`, and returns the error the
// hook exits with. It removes the worktree only when nothing but niwa has
// written there, and keeps it, with the reason on stderr and in the error,
// otherwise.
//
// boundary is what the worktree held once niwa had installed into it, before
// the first workspace hook script ran; nil when the failure came before that
// point (in niwa's own install, or in the callback that takes the boundary).
// The rollback fingerprints the worktree first, and then:
//
//   - With a boundary, any difference is something a hook script wrote,
//     deleted or edited, and the worktree is kept whatever ignored_files
//     says, with a "setup output" kept line naming the first path.
//   - Otherwise, or when nothing differs, the removal rule judges the
//     worktree (worktreeVerdict) with a baseline: the boundary's files, or,
//     with no boundary, the rollback-time fingerprint, since no script ran
//     and only niwa has written there. A keep stays on disk.
//   - A fingerprint that can't be taken keeps the worktree too: without it
//     nothing shows the worktree holds only niwa's files.
//
// A worktree the rule lets go is removed through the swept remover with
// DestroySessionProving, so its `git status` guard still keeps a niwa file
// git doesn't ignore yet (a failure before niwa recorded its git excludes),
// and the session branch goes only on worktreeBranchProver's proof.
//
// The returned error always names the original cause; the outcome is
// appended as "(the worktree was kept: <reason>)" or "(the partially created
// worktree was rolled back)" so the developer reading the failed tool call
// knows whether anything was left behind.
func reconcileFailedHookCreate(stderr io.Writer, instanceRoot, sessionID string, cause error, boundary *worktree.WorktreeFingerprint) error {
	base := fmt.Errorf("niwa: error: installing content into worktree %s: %w", sessionID, cause)

	state, err := worktree.ReadSessionLifecycleState(filepathJoinSessions(instanceRoot), sessionID)
	if err != nil {
		fmt.Fprintf(stderr,
			"niwa: warning: rolling back session %s after a failed create: %v\n", sessionID, err)
		return fmt.Errorf("%w (rollback incomplete: %v)", base, err)
	}
	name := worktreeKeptName(instanceRoot, state.WorktreePath)
	kept := func(reason string) error {
		reportKeptUnit(stderr, removalpass.KeptUnit{Name: name, Reason: reason})
		return fmt.Errorf("%w (the worktree was kept: %s)", base, removal.ScrubEvidence(reason, 400))
	}

	ctx, cancel := context.WithTimeout(context.Background(), worktreeVerdictDeadline)
	now, err := fingerprintWorktree(ctx, state.WorktreePath, worktree.StdGitInvoker{})
	cancel()
	if err != nil {
		return kept("the worktree's files can't be read to tell what setup wrote: " + err.Error())
	}
	baseline := now.Files
	if boundary != nil {
		if d := boundary.Diff(now); !d.Empty() {
			return kept("setup output: " + d.First())
		}
		baseline = boundary.Files
	}

	swept, done, reason := worktreeVerdict(stderr, instanceRoot, state, baseline, worktreeVerdictDeadline)
	if swept == nil {
		// worktreeVerdict has printed the kept line.
		return fmt.Errorf("%w (the worktree was kept: %s)", base, removal.ScrubEvidence(reason, 400))
	}
	// The fresh branch goes only on worktreeBranchProver's proof, as in
	// `niwa worktree destroy`: nothing is fetched, so a branch made at a
	// clone's HEAD the live default has moved past stays, with the warning.
	prover, closeProver := newWorktreeBranchProver(context.Background(), instanceRoot, state.Repo)
	state, err = worktree.DestroySessionProving(context.Background(), instanceRoot, sessionID, swept, swept, prover)
	if err != nil || state.BranchWarning != "" {
		prover.takeBack(stderr)
	}
	closeProver()
	done()
	if err != nil {
		if errors.Is(err, worktree.ErrWorktreeDirty) {
			fmt.Fprintf(stderr,
				"niwa: notice: worktree for session %s has uncommitted changes; "+
					"retaining it (not deleted). Reclaim it with `niwa worktree destroy %s --force` once reviewed.\n",
				sessionID, sessionID)
			return fmt.Errorf("%w (the worktree was kept: it has uncommitted changes)", base)
		}
		fmt.Fprintf(stderr,
			"niwa: warning: rolling back session %s after a failed create: %v\n", sessionID, err)
		return fmt.Errorf("%w (rollback incomplete: %v)", base, err)
	}

	// A cause that says how the worktree stands would describe one that's gone.
	var hooks *workspace.WorktreeHooksError
	if errors.As(cause, &hooks) {
		base = fmt.Errorf("niwa: error: installing content into worktree %s: %w", sessionID, hooks.Gone)
	}

	// DestroySession reports a branch it declined to delete through
	// BranchWarning rather than an error, so carry it: otherwise the message
	// below asserts a clean rollback while a session branch survives.
	return rolledBackError(base, state.BranchWarning, branchHint(state, prover))
}

// rolledBackError is the error a rolled-back create returns: the cause, and
// the kept-branch warning when DestroySession left the branch. root.go prints
// the error as it is, and the warning names a branch and path from a record,
// so it is cleaned first. hint, from branchHint, follows it as it is.
func rolledBackError(base error, branchWarning, hint string) error {
	if branchWarning != "" {
		return fmt.Errorf("%w (the partially created worktree was rolled back; %s%s)", base, stripControlChars(branchWarning), hint)
	}
	return fmt.Errorf("%w (the partially created worktree was rolled back)", base)
}

// runFromHookRemove handles a WorktreeRemove hook. WorktreeRemove is
// non-blocking, and Claude's session_id is NOT niwa's session id, so the
// worktree is mapped to a niwa session BY WORKTREE PATH
// (resolveSessionIDByPath scans ListSessionLifecycleStates for the matching
// WorktreePath).
//
// WorktreeRemove stdin schema assumption: the spike did not exercise this
// event, so we accept the worktree directory from `worktree_path` and fall
// back to `cwd`. If a future Claude release names the field differently, only
// this mapping needs to change.
//
// Reconciliation follows design Decision 3 (defense-in-depth):
//  1. Release the agent's OWN attach lock (the exiting agent is its own holder,
//     so bypassing only the attach-lock guard is safe).
//  2. Attempt DestroySession(force=false) — the dirty guard stays armed.
//  3. If the destroy is rejected ONLY because the worktree is dirty
//     (ErrWorktreeDirty), do NOT force-delete: log-and-retain, leaving the
//     worktree for the developer. NEVER force past the dirty guard.
//
// This path ALWAYS returns nil (exit 0): WorktreeRemove is non-blocking, so a
// failed reconciliation is logged to stderr but never fails teardown.
func runFromHookRemove(cmd *cobra.Command, payload hookPayload) error {
	stderr := cmd.ErrOrStderr()

	// Prefer worktree_path; fall back to cwd. See the schema-assumption note
	// above.
	wantPath := payload.WorktreePath
	if wantPath == "" {
		wantPath = payload.Cwd
	}
	if wantPath == "" {
		fmt.Fprintln(stderr, "niwa: warning: WorktreeRemove hook carried neither worktree_path nor cwd; nothing to reconcile")
		return nil
	}

	// The instance comes from the launch directory and the worktree path, so
	// a remove sent from the workspace root (where the process's own working
	// directory is in no instance) still finds it. When that fails, fall back
	// to NIWA_INSTANCE_ROOT or the process's working directory, as before.
	// The fallback deliberately does not enforce the anchor refusal that create
	// does ("outside the instance this session was launched in"). That is safe
	// for remove in a way it wouldn't be for create: remove only tears down a
	// worktree that matches a session record in the instance it found, and
	// keeps any worktree with uncommitted work. Don't copy this into create.
	instanceRoot, err := workspace.ResolveHookInstance(workspace.HookAnchor(), wantPath)
	if err != nil {
		var fallbackErr error
		instanceRoot, fallbackErr = resolveInstanceRoot()
		if fallbackErr != nil {
			fmt.Fprintf(stderr, "niwa: warning: WorktreeRemove could not resolve instance root: %v (fallback: %v)\n", err, fallbackErr)
			return nil
		}
	}
	if state, stateErr := workspace.LoadState(instanceRoot); stateErr == nil && state.NoWorktreeDelegation {
		// The workspace root's hooks are shared by every instance; an
		// opted-out instance's worktrees aren't niwa's to reconcile here.
		return nil
	}

	sessionID, err := resolveSessionIDByPath(instanceRoot, wantPath)
	if err != nil {
		// Unknown path: the worktree was never a niwa session (or already
		// reconciled). Non-blocking — log and exit 0.
		fmt.Fprintf(stderr, "niwa: warning: WorktreeRemove found no niwa session for worktree %q: %v\n", wantPath, err)
		return nil
	}

	teardownHookSession(stderr, instanceRoot, sessionID, hookEventWorktreeRemove)
	return nil
}

// teardownHookSession is the guarded teardown both WorktreeRemove and
// SubagentStop run. It never forces past a guard and never fails: errors are
// logged to stderr.
//
//  1. Release the agent's own attach lock so the attach-lock guard in
//     DestroySession does not block this teardown. Both events come from
//     the agent that is leaving the worktree, so it is the only holder the
//     lock can name, and bypassing only this guard is safe. force=true is
//     NOT passed, since it would also bypass the dirty guard. The reap sweep
//     acts for no agent and so leaves the lock, and its guard, alone.
//     The release runs before DestroySession validates the record, so
//     releaseHookAttachLock checks the recorded worktree path first: it must
//     be absolute, pass worktree.ValidateRecordFields, and reach the lock
//     with no symbolic link below the instance root. A record that fails
//     keeps every lock where it is, with a warning, and DestroySession then
//     refuses the record or the still-attached worktree.
//  2. A record that can't be read keeps the worktree: the hook names the
//     read error, runs no git call and no DestroySession, and leaves the
//     record, the branch and the directory as they were.
//  3. For an active record, settle a worktree directory confirmed gone (the
//     record ends, no git call), then ask the removal rule about the worktree
//     (worktreeVerdict). A kept worktree stays with its record active and a
//     kept line on stderr. The removal itself goes through the swept
//     worktree, so what the rule read is read again right before the delete.
//  4. Destroy without force. The dirty guard stays armed, and the branch is
//     deleted only on worktreeBranchProver's proof; a kept branch gets a
//     `niwa: kept branch` line.
//  5. A dirty rejection means real uncommitted work: log and retain rather
//     than force-delete. The developer reclaims it with `niwa worktree
//     destroy --force`; the session record persists, so this is a surfaced
//     orphan, not a silent one.
func teardownHookSession(stderr io.Writer, instanceRoot, sessionID, event string) {
	state, readErr := worktree.ReadSessionLifecycleState(
		filepathJoinSessions(instanceRoot), sessionID)
	if readErr != nil {
		// A record that can't be read says nothing about the worktree it
		// names, so the worktree stays: the record, the branch and the
		// directory are left as they were, and no git call or DestroySession
		// runs. The hook still succeeds.
		fmt.Fprintf(stderr, "niwa: warning: keeping the worktree of session %s on %s: the session record can't be read: %v\n",
			stripControlChars(sessionID), event, removal.ScrubEvidence(readErr.Error(), 400))
		return
	}
	releaseHookAttachLock(stderr, instanceRoot, sessionID, state)

	var err error
	if state.Status == worktree.SessionStatusActive {
		// The removal rule judges the worktree before anything is deleted,
		// as `niwa worktree destroy` does. A kept worktree stays on disk
		// with its record active and a kept line on stderr; the hook still
		// succeeds, so a teardown never blocks the agent.
		if verr := worktree.ValidateRecordFields(instanceRoot, state.WorktreePath, state.EffectiveBranchName()); verr != nil {
			fmt.Fprintf(stderr, "niwa: warning: reconciling session %s on %s: %v\n", sessionID, event, verr)
			return
		}
		if handleGoneActive(stderr, instanceRoot, state) != goneNotGone {
			return
		}
		swept, done, _ := worktreeVerdict(stderr, instanceRoot, state, recordedFingerprints(state), worktreeVerdictDeadline)
		if swept == nil {
			return
		}
		// The branch goes only on worktreeBranchProver's proof, as in `niwa
		// worktree destroy`; a kept branch gets a line saying why, and the
		// hook still succeeds.
		prover, closeProver := newWorktreeBranchProver(context.Background(), instanceRoot, state.Repo)
		var ended worktree.SessionLifecycleState
		ended, err = worktree.DestroySessionProving(context.Background(), instanceRoot, sessionID, swept, swept, prover)
		if err != nil || ended.BranchWarning != "" {
			prover.takeBack(stderr)
		}
		closeProver()
		done()
		if err == nil {
			printKeptBranch(stderr, state, ended.BranchWarning, branchHint(ended, prover))
		}
	} else {
		// An already-terminal record: DestroySession
		// answers it with no git call.
		_, err = worktree.DestroySession(context.Background(), instanceRoot, sessionID, false /* force */, worktree.StdGitInvoker{},
			worktree.DiscardingGitWorktreeRemover{Ctx: context.Background(), Git: worktree.StdGitInvoker{}})
	}
	if err == nil {
		return
	}
	if errors.Is(err, worktree.ErrWorktreeDirty) {
		fmt.Fprintf(stderr,
			"niwa: notice: worktree for session %s has uncommitted changes; "+
				"retaining it (not deleted). Reclaim it with `niwa worktree destroy %s --force` once reviewed.\n",
			sessionID, sessionID)
		return
	}
	fmt.Fprintf(stderr, "niwa: warning: reconciling session %s on %s: %v\n", sessionID, event, err)
}

// releaseHookAttachLock removes the attach lock of the worktree that the
// session record (state) names, only once that path is shown to lie inside
// the instance. The
// record is a file any process running as the user can write, so its path is
// untrusted: an empty or relative path is refused, the path must pass
// worktree.ValidateRecordFields, and the lock's path below the instance root
// must resolve through removal.ResolveRecorded, which refuses a ".." component
// and a symbolic link at any component, attach.state included. The instance
// root is taken as the caller gave it or, when the record spells it with its
// links resolved, in that resolved form; both name the same directory. Any refusal
// prints one warning naming the session and deletes nothing. A lock that
// isn't there is silent. The removal takes the path ResolveRecorded returned,
// right after the check, to keep the window for a swapped component small.
func releaseHookAttachLock(stderr io.Writer, instanceRoot, sessionID string, state worktree.SessionLifecycleState) {
	lock, err := hookAttachLockPath(instanceRoot, state)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return
		}
		fmt.Fprintf(stderr, "niwa: warning: not releasing attach lock for session %s: %v\n", sessionID, err)
		return
	}
	if err := os.Remove(lock); err != nil && !errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(stderr, "niwa: warning: releasing attach lock for session %s: %v\n", sessionID, err)
	}
}

// hookAttachLockPath returns the on-disk path of the attach lock of the
// worktree the session record (state) names, checked as releaseHookAttachLock
// describes. An error wrapping
// fs.ErrNotExist means the path checks out but the lock, or a directory on the
// way to it, isn't there.
func hookAttachLockPath(instanceRoot string, state worktree.SessionLifecycleState) (string, error) {
	p := state.WorktreePath
	if p == "" {
		return "", errors.New("the record's worktree_path is empty")
	}
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("the record's worktree_path %q is not absolute", p)
	}
	if err := worktree.ValidateRecordFields(instanceRoot, p, state.BranchName); err != nil {
		return "", err
	}
	// The record may spell the instance root as given or with its links
	// resolved (a symlinked temp directory or home), so a path that climbs
	// out of the root as given is measured again against the resolved root.
	// Any other spelling still leaves a ".." in the relative path, which
	// ResolveRecorded refuses, so the lock is kept.
	lock := worktree.AttachStatePath(p)
	root := instanceRoot
	rel, err := filepath.Rel(root, lock)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		if resolved, evalErr := filepath.EvalSymlinks(instanceRoot); evalErr == nil {
			if r, relErr := filepath.Rel(resolved, lock); relErr == nil {
				root, rel, err = resolved, r, nil
			}
		}
	}
	if err != nil {
		return "", fmt.Errorf("the record's worktree_path %q is not below the instance %s: %v", p, instanceRoot, err)
	}
	return removal.ResolveRecorded(removal.Base{Instance: root}, filepath.ToSlash(rel))
}

// runFromHookSubagentStop removes the worktree an Agent-tool subagent ran in,
// once it finishes, when the subagent left it unchanged. Claude Code doesn't
// send WorktreeRemove for a worktree a WorktreeCreate hook made when that
// worktree is a git checkout, so without this every isolated subagent leaves
// its niwa worktree behind.
//
// It acts on one session only: the active session this hook created whose
// purpose is `agent-<agent_id>` (the name Claude Code gave the worktree) and
// whose worktree contains the payload's cwd. Matching on the id rather than
// on cwd alone matters, because a subagent without isolation reports its
// parent's directory, which can itself be a hook-made worktree the parent
// session is still working in. The worktree must also be unchanged
// (worktree.WorktreeUnchanged); a changed one is kept and said so on stderr.
//
// SubagentStop must never send the subagent back to work, so this returns nil
// on every path: exit 2 is the code that would.
func runFromHookSubagentStop(cmd *cobra.Command, payload hookPayload) error {
	stderr := cmd.ErrOrStderr()
	if payload.AgentID == "" || payload.Cwd == "" {
		return nil
	}
	instanceRoot, err := workspace.ResolveHookInstance(workspace.HookAnchor(), payload.Cwd)
	if err != nil {
		// Not in a niwa instance: no worktree of ours to look at.
		return nil
	}
	// The workspace root's hooks are shared by every instance; an opted-out
	// instance's worktrees aren't niwa's to tear down, as on WorktreeRemove.
	if state, stateErr := workspace.LoadState(instanceRoot); stateErr == nil && state.NoWorktreeDelegation {
		return nil
	}

	state, ok := findAgentWorktreeSession(instanceRoot, payload.Cwd, "agent-"+payload.AgentID)
	if !ok {
		return nil
	}
	// A worktree directory that is confirmed gone has nothing left to
	// check for changes: its record is ended here, before the unchanged
	// check, which would only fail on the missing directory.
	if handleGoneActive(stderr, instanceRoot, state) != goneNotGone {
		return nil
	}
	unchanged, reason, err := worktree.WorktreeUnchanged(context.Background(), state, worktree.StdGitInvoker{})
	if err != nil {
		fmt.Fprintf(stderr, "niwa: warning: keeping worktree %s: could not check it for changes: %s\n",
			stripControlChars(state.WorktreePath), stripControlChars(err.Error()))
		return nil
	}
	if !unchanged {
		// The record was found by its file name; its session_id field is
		// what the command would name, so it is used only in the form niwa
		// writes. The reason can name a file in the worktree.
		remove := "Remove it with niwa worktree destroy when it's no longer needed; its record's session id isn't one niwa writes, so no command is printed."
		if worktree.ValidSessionID(state.SessionID) {
			remove = "Remove it with `niwa worktree destroy " + state.SessionID + "` when it's no longer needed."
		}
		fmt.Fprintf(stderr, "niwa: notice: keeping worktree %s because %s. %s\n",
			stripControlChars(state.WorktreePath), stripControlChars(reason), remove)
		return nil
	}
	teardownHookSession(stderr, instanceRoot, state.SessionID, hookEventSubagentStop)
	return nil
}

// findAgentWorktreeSession returns the active, hook-made session with the
// given purpose whose worktree contains cwd.
func findAgentWorktreeSession(instanceRoot, cwd, purpose string) (worktree.SessionLifecycleState, bool) {
	states, err := worktree.ListSessionLifecycleStates(filepathJoinSessions(instanceRoot))
	if err != nil {
		return worktree.SessionLifecycleState{}, false
	}
	canonCwd := canonicalizeWorktreePath(cwd)
	for _, st := range states {
		if st.Status != worktree.SessionStatusActive || st.CreatedBy != worktree.CreatedByWorktreeHook ||
			st.Purpose != purpose || st.WorktreePath == "" {
			continue
		}
		wt := canonicalizeWorktreePath(st.WorktreePath)
		if canonCwd == wt || strings.HasPrefix(canonCwd, wt+string(filepath.Separator)) {
			return st, true
		}
	}
	return worktree.SessionLifecycleState{}, false
}

// recordIgnoredBaseline fingerprints the git-ignored files the worktree holds
// now that niwa has finished setting it up (its materialized content and any
// setup-script output), so automatic teardown can tell them, and their
// contents, from what the agent changes later. The hook runs it before it
// prints the path, and `niwa worktree create` before it prints its own, so
// nobody has touched the worktree yet. On any failure the record keeps no
// fingerprints, which only means the worktree is kept at removal.
func recordIgnoredBaseline(stderr io.Writer, instanceRoot, sessionID, worktreePath string) {
	err := worktree.RecordIgnoredBaseline(context.Background(), filepathJoinSessions(instanceRoot), sessionID, worktreePath, worktree.StdGitInvoker{})
	if err != nil {
		fmt.Fprintf(stderr, "niwa: warning: recording the worktree's ignored files: %v; it won't be removed automatically\n", err)
	}
}

// refreshIgnoredBaseline updates the worktree's recorded ignored files for
// the paths a re-sync wrote (see worktree.RefreshIgnoredBaseline). A failure
// is a warning: the record keeps what it held, which can only keep the
// worktree at removal, never remove one.
func refreshIgnoredBaseline(stderr io.Writer, instanceRoot, sessionID, worktreePath string, written []string) {
	err := worktree.RefreshIgnoredBaseline(context.Background(), filepathJoinSessions(instanceRoot), sessionID, worktreePath, written, worktree.StdGitInvoker{})
	if err != nil {
		fmt.Fprintf(stderr, "niwa: warning: updating the worktree's recorded ignored files: %v; a removal may keep it\n", err)
	}
}

// hookTranscriptPath keeps the payload's transcript path only when it is an
// absolute, clean path. The reap sweep only ever stats it, but a value that
// isn't a plain absolute path is not one Claude Code wrote.
func hookTranscriptPath(p string) string {
	if p == "" || !filepath.IsAbs(p) || filepath.Clean(p) != p {
		return ""
	}
	return p
}

// hookClaudeSession returns the payload's session id when it is a well-formed
// Claude session id, and whether that session has a Claude Code job entry
// under jobsDir now. A malformed id records neither, so the reap sweep goes by
// the transcript for that worktree. A job entry this hook can't find, the jobs
// directory included, records none, which is also the transcript rule: the
// sweep keeps a worktree for its job only on positive evidence of one.
func hookClaudeSession(jobsDir, id string) (string, *bool) {
	if !workspace.ValidSessionID(id) {
		return "", nil
	}
	listed := sessionLive(jobsDir, id, time.Now())
	return id, &listed
}

// purposeFromHookName derives a session purpose from Claude's untrusted
// worktree `name`. Control characters are STRIPPED (security: the name is
// untrusted and is persisted/displayed as session metadata; this prevents
// control-character injection into stored/displayed values). When the name is
// empty or strips to nothing, the generic default purpose is used so
// CreateSession's non-empty-purpose precondition still holds.
func purposeFromHookName(name string) string {
	sanitized := stripControlChars(name)
	sanitized = strings.TrimSpace(sanitized)
	if sanitized == "" {
		return defaultSessionPurpose
	}
	return sanitized
}

// stripControlChars cleans an untrusted value for one line of terminal
// output, through watch.CleanLine: it removes every escape sequence whole
// (only the introducer of one that breaks off), every C0 and C1 control
// character (tab, newline and carriage return too: a purpose is one line of
// metadata), the line and paragraph separators, the bidi marks and the
// zero-width and other default-ignorable characters, keeps at most 30
// combining marks after each base character, shows a byte that isn't UTF-8
// as U+FFFD, and keeps the rest, ordinary spaces included. It is the sanitizer for the
// hook's `name` and for values from the session mapping store and worktree
// lifecycle records that reach a terminal, including the kept-branch
// warning, which carries a record-supplied branch name. The command a
// kept-branch line ends with isn't cleaned here: pasteWord prints it only
// when this cleaner would leave every word of it as it is.
func stripControlChars(s string) string {
	return watch.CleanLine(s)
}

// filepathJoinSessions returns the per-instance sessions directory. It is a
// tiny helper mirroring the literal used across the lifecycle commands
// (filepath.Join(instanceRoot, ".niwa", "sessions")) so the from-hook remove
// path reads the same location ReadSessionLifecycleState expects.
func filepathJoinSessions(instanceRoot string) string {
	return filepath.Join(instanceRoot, ".niwa", "sessions")
}
