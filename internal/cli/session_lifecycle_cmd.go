package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/mirror"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

func init() {
	sessionCmd.AddCommand(sessionCreateCmd)
	sessionCmd.AddCommand(sessionApplyCmd)
	sessionCmd.AddCommand(sessionDestroyCmd)
}

var sessionApplyCmd = &cobra.Command{
	Use:   "apply <session-id>",
	Short: "Re-sync an existing worktree's CLAUDE content",
	Long: `Re-sync an existing worktree's CLAUDE content.

The worktree analog of ` + "`niwa apply`" + `: resolves an existing worktree from
its session lifecycle state and re-installs the owning repo's CLAUDE content
(plus the worktree rules import and the purpose/branch layer) idempotently.
Unlike create, it does not scaffold a new worktree; the session must already
exist and be active.`,
	// Same reasoning as sessionCreateCmd/sessionDestroyCmd: RunE validates the
	// arg count itself and returns an *sessionattach.ExitCodeError with Code=2.
	Args:              cobra.MaximumNArgs(1),
	ValidArgsFunction: completeSessionIDs,
	RunE:              runSessionApply,
}

var sessionCreateCmd = &cobra.Command{
	Use:   "create [repo] [purpose]",
	Short: "Create a new git worktree for a repo",
	Long: `Create a new git worktree for a repo.

Scaffolds a git worktree under .niwa/worktrees/<repo>-<session-id>/ and
writes the worktree lifecycle state.

Both arguments are optional. When <repo> is omitted, it is inferred from the
process working directory (the repo whose checkout contains the cwd). When
<purpose> is omitted, a generic "session" purpose is used.

On success the shell wrapper navigates to the new worktree directory. Pass
--json to print a stable JSON object with the worktree path and session id
instead of the human-readable summary.`,
	// We don't use cobra.ExactArgs because its default error exits 1 with a
	// generic message. RunE validates arg count itself and returns an
	// *sessionattach.ExitCodeError with Code=2 on overflow. Both positionals
	// are optional: a bare `niwa worktree create` infers the repo from cwd.
	Args:              cobra.MaximumNArgs(2),
	ValidArgsFunction: completeSessionCreateArgs,
	RunE:              runSessionCreate,
}

var sessionDestroyCmd = &cobra.Command{
	Use:   "destroy <target>",
	Short: "Destroy a worktree, or every worktree of a session",
	Long: `Destroy a worktree: mark its lifecycle state ended, remove the working
directory, and delete the worktree branch (only if already merged; use
--force to delete regardless).

<target> is one of four things. A worktree id, or --by-path <path>, names one
worktree. A session id, or the short handle niwa list shows, names a session
and destroys every active worktree of that session's instance, in worktree-id
order, continuing past a refusal. A session with no recorded handle can also be
named by the first eight characters of its session id.

A session target never removes the session mapping, the instance directory, or
the repositories cloned inside it, and it resolves from anywhere in the
workspace. A worktree id only means something inside the instance that owns it.

Refuses to destroy a worktree that holds uncommitted changes, or one with a
live attach lock, unless --force is passed. --force applies to one worktree, so
it is a usage error with a session id or handle: pass a worktree id or
--by-path to force one at a time.

Exit codes (destroy's own; attach and detach use 3 and 4 for other things):
  0  destroyed, or nothing left to destroy
  1  a guard refused at least one worktree, or the session cannot be torn down
  2  usage error, including --force with a session
  3  the target matched no worktree and no session
  4  the target is ambiguous; the message names the matches

--json, for one worktree (a worktree id or --by-path), prints a
niwa.worktree.destroy/v1 document in place of the destroyed line, listing
every item a release let go, or a niwa.refusal/v1 document when destroy
refuses. It isn't taken with a session target.`,
	// Same reasoning as sessionCreateCmd: RunE handles missing-arg with a
	// usage string and exit code 2 via *sessionattach.ExitCodeError.
	Args:              cobra.MaximumNArgs(1),
	ValidArgsFunction: completeSessionIDs,
	RunE:              runSessionDestroy,
}

// completeSessionCreateArgs returns repo completions for the first
// positional argument and suppresses filename completion for the second
// (<purpose> is freeform text).
//
// The switch shape is intentional: each case represents a positional slot,
// so adding a future positional means adding a case rather than rewriting
// the dispatcher. The single-arg completers in this file use a plain
// `if len(args) > 0` guard instead because they only have one slot.
func completeSessionCreateArgs(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	switch len(args) {
	case 0:
		return completeRepoNames(cmd, args, toComplete)
	default:
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
}

var (
	sessionDestroyForce  bool
	sessionDestroyByPath string
	sessionDestroyJSON   bool
	sessionCreateJSON    bool
)

// worktreeDestroyDoc is the niwa.worktree.destroy/v1 document: the worktree
// session destroyed and every item a release let go with it.
type worktreeDestroyDoc struct {
	Schema    string            `json:"schema"`
	SessionID string            `json:"session_id,omitempty"`
	Released  []clidoc.Released `json:"released,omitempty"`
}

// defaultSessionPurpose is used when `niwa worktree create` is run without an
// explicit <purpose>. It mirrors the create-flow's existing freeform purpose
// field; a generic value keeps a bare invocation working without prompting.
const defaultSessionPurpose = "session"

func init() {
	sessionDestroyCmd.Flags().BoolVar(&sessionDestroyForce, "force", false, "Destroy even with uncommitted changes, and delete the branch regardless of merge status")
	sessionDestroyCmd.Flags().StringVar(&sessionDestroyByPath, "by-path", "", "Resolve the worktree at this path to its session and destroy it (instead of passing a session id)")
	sessionDestroyCmd.Flags().BoolVar(&sessionDestroyJSON, "json", false, "For one worktree, print a niwa.worktree.destroy/v1 document, or a niwa.refusal/v1 document on a refusal")
	sessionCreateCmd.Flags().BoolVar(&sessionCreateJSON, "json", false, "Print a JSON object with the worktree path and session id instead of the human-readable summary")
}

// sessionCreateJSONOutput is the stable wire shape emitted by
// `niwa worktree create --json`. It is deliberately minimal and additive: the
// absolute worktree path and the niwa session id are the two fields the hook
// integration (and any scripting caller) depends on. Additional fields may be
// appended later without breaking consumers that read these two keys.
type sessionCreateJSONOutput struct {
	SessionID    string `json:"session_id"`
	WorktreePath string `json:"worktree_path"`
	Repo         string `json:"repo"`
	Purpose      string `json:"purpose"`
	Branch       string `json:"branch"`
}

func runSessionCreate(cmd *cobra.Command, args []string) error {
	if len(args) > 2 {
		return &sessionattach.ExitCodeError{
			Code: 2,
			Msg: "niwa: usage: niwa worktree create [repo] [purpose]. " +
				"Run `niwa worktree create --help` for details.",
		}
	}
	instanceRoot, err := resolveInstanceRoot()
	if err != nil {
		return err
	}

	// <repo> is optional: when omitted, infer it from the process working
	// directory (the repo whose checkout contains cwd). The resolver is the
	// security boundary — a cwd outside every workspace repo is rejected, so a
	// bare create cannot fabricate an arbitrary repo name.
	var repo string
	if len(args) >= 1 {
		repo = args[0]
	} else {
		cwd, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("niwa: error: getting working directory: %w", err)
		}
		repo, err = workspace.ResolveRepoNameFromCwd(instanceRoot, cwd)
		if err != nil {
			return &sessionattach.ExitCodeError{
				Code: 2,
				Msg: fmt.Sprintf("niwa: error: could not infer repo from working directory: %v. "+
					"Pass the repo explicitly: niwa worktree create <repo> [purpose].", err),
			}
		}
	}

	// <purpose> is optional: a bare create uses a generic purpose so the flow
	// (which carries purpose into the worktree-context layer) still has a value.
	purpose := defaultSessionPurpose
	if len(args) >= 2 {
		purpose = args[1]
	}

	// The repo's host mirror is checked before `git worktree add` runs: a
	// clone that borrows from a deleted mirror has no objects to check the
	// worktree out from. Whatever the check finds, the worktree is attempted.
	checkWorktreeMirror(cmd.Context(), instanceRoot, repo, cmd.ErrOrStderr())

	sessionID, worktreePath, branch, err := worktree.CreateSession(context.Background(), worktree.CreateSessionParams{
		InstanceRoot: instanceRoot,
		Repo:         repo,
		Purpose:      purpose,
		GitInvoker:   worktree.StdGitInvoker{},
	})
	if err != nil {
		if errors.Is(err, worktree.ErrSessionUnknownRole) {
			return fmt.Errorf("niwa: error: %v", err)
		}
		return fmt.Errorf("niwa: error: creating session: %w", err)
	}

	// Install the owning repo's CLAUDE content (and the worktree-context
	// rules import + purpose/branch layer) into the new worktree, so a
	// worktree ends up with the same class of accessories a repo checkout
	// gets from `niwa apply`. The worktree already exists at this point; an
	// install failure is surfaced but does not unwind the worktree (it can
	// be re-synced later).
	var setup workspace.SetupResult
	written, err := applyContentToWorktree(instanceRoot, worktreePath, repo, purpose, branch, &setup, nil, nil, cmd.ErrOrStderr())
	if err != nil {
		// No baseline is recorded: the worktree holds part of niwa's install,
		// and a removal keeps it until a re-sync records one.
		return fmt.Errorf("niwa: error: installing content into worktree %s (the worktree exists; re-sync it later): %w", sessionID, err)
	}
	// Reported on stderr so --json mode's stdout object stays the only thing
	// on stdout, exactly as the content-file lines below are suppressed there.
	reportWorktreeSetup(cmd.ErrOrStderr(), worktreePath, &setup)

	// Record the ignored files niwa just installed, as the WorktreeCreate
	// hook does, so a removal reads them as niwa's.
	recordIgnoredBaseline(cmd.ErrOrStderr(), instanceRoot, sessionID, worktreePath)

	// --json mode emits a single stable object and suppresses the human
	// summary / content-file lines. The landing-path side effects below still
	// run so the shell wrapper's cd target works identically in both modes.
	if sessionCreateJSON {
		out := sessionCreateJSONOutput{
			SessionID:    sessionID,
			WorktreePath: worktreePath,
			Repo:         repo,
			Purpose:      purpose,
			Branch:       branch,
		}
		data, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			return fmt.Errorf("niwa: error: marshaling create output: %w", err)
		}
		fmt.Fprintln(cmd.OutOrStdout(), string(data))
	} else {
		// Issue 10: success summary on stdout so callers can pipe it.
		// Landing-path delivery uses NIWA_RESPONSE_FILE separately; the
		// shell wrapper's stdout-cd target is unaffected.
		fmt.Fprintf(cmd.OutOrStdout(), "session: created %s at %s\n", sessionID, worktreePath)
		printWorktreeContentFiles(cmd, written)
	}

	noticeWorktreeSwitch(cmd.ErrOrStderr(), worktreePath)

	if err := validateLandingPath(worktreePath); err != nil {
		return err
	}
	if err := writeLandingPath(worktreePath); err != nil {
		return err
	}
	if !sessionCreateJSON {
		hintShellInit(cmd)
	}
	return nil
}

// runSessionApply re-syncs an existing worktree's CLAUDE content. It resolves
// the worktree path / repo / purpose / branch from the session's lifecycle
// state (NO CreateSession), then runs the same shared content helper create
// uses against the existing worktree. It is idempotent by construction
// (workspace.ApplyToWorktree re-points the rules import and replaces the
// worktree-context section rather than appending duplicates).
func runSessionApply(cmd *cobra.Command, args []string) error {
	if len(args) != 1 {
		return &sessionattach.ExitCodeError{
			Code: 2,
			Msg: "niwa: usage: niwa worktree apply <session-id>. " +
				"Run `niwa worktree list` to discover existing worktrees.",
		}
	}
	instanceRoot, err := resolveInstanceRoot()
	if err != nil {
		return err
	}
	sessionID := args[0]

	sessionsDir := filepath.Join(instanceRoot, ".niwa", "sessions")
	state, err := worktree.ReadSessionLifecycleState(sessionsDir, sessionID)
	if err != nil {
		return fmt.Errorf("niwa: error: resolving session %s: %w", sessionID, err)
	}
	if state.Status == worktree.SessionStatusEnded || state.Status == worktree.SessionStatusAbandoned {
		return &sessionattach.ExitCodeError{
			Code: 1,
			Msg: fmt.Sprintf("niwa: error: session %s is %s; cannot re-sync a terminal worktree",
				sessionID, state.Status),
		}
	}
	if state.WorktreePath == "" {
		return &sessionattach.ExitCodeError{
			Code: 1,
			Msg:  fmt.Sprintf("niwa: error: session %s has no recorded worktree path", sessionID),
		}
	}

	var setup workspace.SetupResult
	var delivered []string
	written, err := applyContentToWorktree(instanceRoot, state.WorktreePath, state.Repo, state.Purpose, state.EffectiveBranchName(), &setup, &delivered, nil, cmd.ErrOrStderr())
	if err != nil {
		return fmt.Errorf("niwa: error: re-syncing content into worktree %s: %w", sessionID, err)
	}
	reportWorktreeSetup(cmd.ErrOrStderr(), state.WorktreePath, &setup)
	refreshIgnoredBaseline(cmd.ErrOrStderr(), instanceRoot, sessionID, state.WorktreePath, slices.Concat(written, delivered))

	fmt.Fprintf(cmd.OutOrStdout(), "session: applied %s at %s\n", sessionID, state.WorktreePath)
	printWorktreeContentFiles(cmd, written)
	return nil
}

// applyContentToWorktree loads the workspace config the way create/apply do
// (walk up from the instance root to find .niwa/workspace.toml), resolves the
// repo's group from the on-disk instance layout, and installs the repo's CLAUDE
// content into the worktree via workspace.ApplyToWorktree. It mirrors the
// init.go/RunBootstrap composition: the leaf internal/worktree stays a leaf
// (the content install lives in internal/workspace), and the CLI orchestrates
// the two.
//
// This is the one config reader that deliberately does NOT call
// reconcileConfigFromSource first, so it is not a fifth site someone forgot
// (issues #214, #227). A worktree is a derived view of its instance under the
// inherit model: it takes the environment its instance already materialized,
// and converging it must not advance it past the instance it belongs to.
// Reconcile by converging the instance.
// reportWorktreeSetup writes a setup-script failure to stderr, naming the
// worktree and the failing script.
//
// It is deliberately not on stdout. The delegated WorktreeCreate path's stdout
// carries ONLY the absolute worktree path, which Claude Code reads as the
// session working directory -- so a diagnostic printed there would satisfy
// "report the failure" while breaking the hook contract. Every surface reports
// through this one function so that property holds on all of them.
//
// It names the worktree rather than the repo because a repo can have several
// worktrees plus its clone, and "setup failed for app" does not say which tree
// is unprovisioned.
func reportWorktreeSetup(stderr io.Writer, worktreePath string, result *workspace.SetupResult) {
	if result == nil {
		return
	}
	for _, s := range result.Scripts {
		if s.Error != nil {
			fmt.Fprintf(stderr, "niwa: warning: setup script %s failed in worktree %s: %v\n",
				s.Name, worktreePath, s.Error)
		}
	}
}

func applyContentToWorktree(instanceRoot, worktreePath, repo, purpose, branch string, setup *workspace.SetupResult, delivered *[]string, beforeHooks func() error, stderr io.Writer) ([]string, error) {
	if stderr == nil {
		stderr = os.Stderr
	}
	configPath, configDir, err := config.Discover(instanceRoot)
	if err != nil {
		return nil, fmt.Errorf("locating workspace config: %w", err)
	}
	result, err := config.Load(configPath)
	if err != nil {
		return nil, fmt.Errorf("loading workspace config: %w", err)
	}
	cfg := result.Config

	group, err := workspace.FindRepoGroup(instanceRoot, repo)
	if err != nil {
		return nil, err
	}

	// stderr is the caller's stream rather than os.Stderr, so a worktree-hook
	// or setup diagnostic reaches the same place every other message from the
	// command does -- and can be observed by a test rather than escaping to the
	// process's own stderr.
	opts := workspace.WorktreeApplyOptions{Stderr: stderr, Setup: setup, DeliveredSkills: delivered, BeforeWorktreeHooks: beforeHooks}

	// Decision 9: record the same worktree-delegation configuration the clone
	// carries, so a worktree's settings do not drift from its clone's. The
	// decision is recomputed here rather than read from state because this path
	// runs outside an apply -- `niwa worktree create` and the WorktreeCreate hook
	// both land here. Resolution mirrors the apply pipeline: probe the harness,
	// take this binary's path as the hook command's fallback arm, and degrade to
	// the deny branch if that path cannot be resolved.
	if delegation, dErr := resolveWorktreeDelegation(instanceRoot); dErr != nil {
		fmt.Fprintf(os.Stderr, "niwa: warning: %v; worktree settings will carry no delegation entries\n", dErr)
	} else {
		opts.WorktreeDelegation = delegation
	}

	// No agent is resolved here. A worktree is prepared for every agent niwa
	// enumerates, the same way an instance is: which documents each one receives
	// is the capability declaration table's answer, so there is nothing for a
	// caller to select between.

	// Resolve and merge the workspace overlay the same way `niwa apply` does, so
	// a worktree of an overlay-augmented repo gets the overlay-merged CLAUDE
	// content a repo checkout would. config.Load does NOT run the overlay merge,
	// so the loaded cfg has no OverlaySource set; without this step an
	// overlay-augmented repo would silently miss its overlay content. The
	// overlay dir is recorded in InstanceState.OverlayURL by apply/create.
	// When no overlay is configured (empty OverlayURL or NoOverlay), opts.OverlayDir
	// stays empty and the no-overlay path runs exactly as before.
	//
	// This runs only the vault-free structural merge: the worktree path no
	// longer resolves secrets at all. It INHERITS the instance clone's
	// already-materialized env output by byte-copy (workspace.inheritEnvOutputs),
	// so there is no need to rebuild vault bundles or re-run
	// ResolveAndMergeEffectiveConfig here. Removing that fork is the fix for the
	// failures where a worktree create depended on a reachable/correctly-scoped
	// secret source the instance had already satisfied at apply time.
	if cfgWithOverlay, overlayDir, oErr := mergeWorktreeOverlay(cfg, instanceRoot); oErr != nil {
		return nil, oErr
	} else if overlayDir != "" {
		cfg = cfgWithOverlay
		opts.OverlayDir = overlayDir
	}

	// The global env_output rung is plain config (a list of target paths +
	// formats), not secret-bearing, so it is read directly from the parsed
	// personal global override rather than from a resolve+merge pass. The
	// inherit primitive uses it (via config.EffectiveEnvOutput) to resolve which
	// clone targets to copy. A nil override means there is none to use; if one
	// is there and can't be used, the loader has warned.
	if globalOverride := loadGlobalConfigOverride(stderr); globalOverride != nil {
		opts.GlobalEnvOutput = globalOverride.Global.EnvOutput
	}

	// The host-local env layer is plain machine config too. The worktree's env
	// files inherit it from the clone, which applied it; the Claude session env
	// is re-materialized here, so it needs the layer itself.
	if gc, gErr := config.LoadGlobalConfig(); gErr == nil {
		hostEnv := gc.HostEnv()
		if err := hostEnv.Validate(); err != nil {
			return nil, fmt.Errorf("machine config host-local env: %w", err)
		}
		cfg.HostEnv = hostEnv
	}

	return workspace.ApplyToWorktree(cfg, configDir, instanceRoot, worktreePath, group, repo, purpose, branch, opts)
}

// loadGlobalConfigOverride reads the already-synced personal global config
// override (niwa.toml under the registered global config dir) and returns the
// parsed value. It does NOT sync the snapshot (apply/create already did) and
// never itself fails the worktree apply: it returns nil whenever there is no
// override to use. Going on without one can still fail later, when only the
// override named the clone's env files (workspace.inheritEnvOutputs); the
// warning is then what tells the reader why.
//
// With no global config registered or no niwa.toml it says nothing. An override
// that is there and can't be read or parsed, or a global config dir that can't
// be determined, is one warning on stderr, which quotes nothing from the file.
func loadGlobalConfigOverride(stderr io.Writer) *config.GlobalConfigOverride {
	const unused = "its env_output, if it has one, wasn't used for this worktree"
	gDir, err := config.GlobalConfigDir()
	if err != nil {
		fmt.Fprintf(stderr, "niwa: warning: the personal config could not be looked for: %v; %s\n", err, unused)
		return nil
	}
	parsed, path, err := workspace.ReadPersonalConfig(gDir)
	if err != nil {
		fmt.Fprintf(stderr, "niwa: warning: %s: %v; %s\n", path, err, unused)
		return nil
	}
	return parsed
}

// printWorktreeContentFiles surfaces the written-files list returned by
// applyContentToWorktree on stdout, so create and apply both report the
// content they installed/updated. A nil/empty list prints nothing.
func printWorktreeContentFiles(cmd *cobra.Command, written []string) {
	for _, f := range written {
		fmt.Fprintf(cmd.OutOrStdout(), "session: content %s\n", f)
	}
}

// mergeWorktreeOverlay resolves the active workspace overlay (recorded in
// InstanceState.OverlayURL) and merges its config into cfg, mirroring the
// overlay merge `niwa apply` runs. It returns the merged config and the
// resolved overlay clone directory. When no overlay is active (no recorded
// URL, NoOverlay set, or the clone is absent), it returns the original cfg and
// an empty overlay dir so the caller takes the no-overlay path.
//
// This runs only the structural config merge (which populates OverlaySource on
// content entries); it deliberately does not re-run the overlay's vault
// resolution, which the apply pipeline needs for env/secrets but the worktree
// content install does not. Overlay [mcp.servers] entries merge in with base
// wins on name collision (the merge enforces that itself, since the apply
// pipeline's pre-resolution filter does not run here) and are generated into
// the worktree like base servers: a value still carrying vault:// is left out
// with a report, exactly as an unresolved base value is on this path.
func mergeWorktreeOverlay(cfg *config.WorkspaceConfig, instanceRoot string) (*config.WorkspaceConfig, string, error) {
	state, err := workspace.LoadState(instanceRoot)
	if err != nil {
		// No readable state means no recorded overlay; fall back to the
		// no-overlay path rather than failing the create.
		return cfg, "", nil
	}
	if state.NoOverlay || state.OverlayURL == "" {
		return cfg, "", nil
	}

	overlayDir, err := config.OverlayDir(state.OverlayURL)
	if err != nil {
		return nil, "", fmt.Errorf("resolving overlay directory: %w", err)
	}
	overlayTOML := filepath.Join(overlayDir, "workspace-overlay.toml")
	overlay, err := config.ParseOverlay(overlayTOML)
	if err != nil {
		if os.IsNotExist(err) {
			// The overlay clone is missing locally (e.g. never synced on this
			// machine). Fall back to base content rather than hard-failing.
			return cfg, "", nil
		}
		return nil, "", fmt.Errorf("parsing workspace overlay: %w", err)
	}

	merged, err := workspace.MergeWorkspaceOverlay(cfg, overlay, overlayDir)
	if err != nil {
		return nil, "", fmt.Errorf("merging workspace overlay: %w", err)
	}
	return merged, overlayDir, nil
}

// resolveSessionIDByPath scans the instance's session lifecycle states for the
// one whose WorktreePath matches wantPath, returning its session id. It is the
// reverse lookup `niwa worktree destroy --by-path` (and the from-hook remove
// path) need: a worktree directory -> its owning niwa session.
//
// Both the requested path and each recorded WorktreePath are canonicalized
// (EvalSymlinks + Clean) before comparison, so a path passed with `..`
// components, a trailing slash, or through a symlink still matches the session
// that owns the same on-disk directory. A recorded path that no longer exists
// on disk falls back to a lexical Clean so an already-removed worktree's
// session can still be resolved (e.g. when destroy is retried).
//
// Terminal sessions (ended/abandoned) are skipped: their worktree directory is
// gone, and matching one would attempt to destroy an already-destroyed session.
// An unmatched path is an explicit, actionable error (exit code 1).
func resolveSessionIDByPath(instanceRoot, wantPath string) (string, error) {
	sessionsDir := filepath.Join(instanceRoot, ".niwa", "sessions")
	states, err := worktree.ListSessionLifecycleStates(sessionsDir)
	if err != nil {
		return "", fmt.Errorf("niwa: error: listing sessions: %w", err)
	}

	wantCanon := canonicalizeWorktreePath(wantPath)
	for _, st := range states {
		if st.WorktreePath == "" {
			continue
		}
		if st.Status == worktree.SessionStatusEnded || st.Status == worktree.SessionStatusAbandoned {
			continue
		}
		if canonicalizeWorktreePath(st.WorktreePath) == wantCanon {
			return st.SessionID, nil
		}
	}

	// Exit 3 is destroy's "nothing matched", shared with the positional form.
	// Two routes to the same outcome should not differ by which one located the
	// target: a cleanup script calling --by-path after a reap is exactly the
	// caller that needs to tell "already gone" from a guard refusal. This moved
	// from exit 1 and is announced as a behavior change.
	return "", &sessionattach.ExitCodeError{
		Code: 3,
		Msg: fmt.Sprintf("niwa: error: no active worktree found at path %q. "+
			"Run `niwa worktree list` to see worktrees and their paths.", wantPath),
	}
}

// canonicalizeWorktreePath resolves symlinks and cleans path for comparison.
// When the path does not exist on disk (EvalSymlinks fails), it falls back to
// the absolute, lexically-cleaned form so an already-removed worktree still
// compares equal to the same lexical path recorded in its session state.
func canonicalizeWorktreePath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(resolved)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	// A path that is gone resolves through its nearest existing ancestor,
	// so it is spelled as the same directory was while it existed.
	var rest []string
	for dir := filepath.Clean(abs); ; {
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		rest = append([]string{filepath.Base(dir)}, rest...)
		if resolved, rerr := filepath.EvalSymlinks(parent); rerr == nil {
			return filepath.Join(append([]string{resolved}, rest...)...)
		}
		dir = parent
	}
	return filepath.Clean(abs)
}

// printBranchWarning writes a destroy's branch warning, when there is one,
// as a "warning:" line on w. The warning names the repository's path, so
// control characters are stripped from it. hint, from branchHint, ends the
// line as it is.
func printBranchWarning(w io.Writer, warning, hint string) {
	if warning != "" {
		fmt.Fprintln(w, "warning:", stripControlChars(warning)+hint)
	}
}

func runSessionDestroy(cmd *cobra.Command, args []string) error {
	request := map[string]string{}
	if len(args) > 0 {
		request["target"] = args[0]
	}
	if sessionDestroyByPath != "" {
		request["by_path"] = sessionDestroyByPath
	}
	if sessionDestroyForce {
		request["force"] = "true"
	}
	return emitRefusalIfJSON(sessionDestroyJSON, cmd.OutOrStdout(), "worktree destroy", request, sessionDestroy(cmd, args))
}

// sessionDestroy is niwa worktree destroy's body; runSessionDestroy prints
// the refusal document for the error it returns under --json. Its usage
// errors exit 2 and have the reason usage.
func sessionDestroy(cmd *cobra.Command, args []string) error {
	// Exactly one identifier is required: either a positional <session-id> OR
	// --by-path <path>, but not both and not neither.
	if sessionDestroyByPath != "" && len(args) >= 1 {
		return &usageRefusal{err: &sessionattach.ExitCodeError{
			Code: 2,
			Msg: "niwa: usage: niwa worktree destroy takes either <session-id> or --by-path <path>, not both. " +
				"Run `niwa worktree list` to discover existing worktrees.",
		}}
	}
	if sessionDestroyByPath == "" && len(args) != 1 {
		return &usageRefusal{err: &sessionattach.ExitCodeError{
			Code: 2,
			Msg: "niwa: usage: niwa worktree destroy <session-id> [--force]. " +
				"Run `niwa worktree list` to discover existing worktrees.",
		}}
	}
	// --by-path names a directory, not an id, so it keeps its own resolution.
	// It still needs an instance to resolve against, which at a multi-instance
	// root is a refusal.
	if sessionDestroyByPath != "" {
		instanceRoot, err := resolveInstanceRoot()
		if err != nil {
			return err
		}
		sessionID, err := resolveSessionIDByPath(instanceRoot, sessionDestroyByPath)
		if err != nil {
			return err
		}
		return destroyOneWorktree(cmd, instanceRoot, sessionID)
	}

	// The positional value is resolved against both readings: a worktree id of
	// the instance we are standing in, and a session in the workspace's mapping
	// store. Resolution runs from anywhere in the workspace, which is the point
	// of #292 -- the id a developer holds is a session id or a handle, and
	// neither appears in the worktree lifecycle store at all.
	scope, err := resolveDestroyScope()
	if err != nil {
		return err
	}
	mappings, err := loadMappingsForDestroy(scope.workspaceRoot)
	if err != nil {
		return err
	}
	target, err := resolveDestroyTarget(scope, args[0], mappings)
	if err != nil {
		return err
	}

	if target.mapping != nil {
		// --force applies to one worktree. A session can back several, and a
		// mistyped or prefix-matched id that forced its way through would
		// discard every uncommitted change and unmerged branch in the instance.
		if sessionDestroyForce {
			return &usageRefusal{err: &sessionattach.ExitCodeError{
				Code: 2,
				Msg:  "niwa: error: --force applies to one worktree; pass a worktree id or --by-path <worktree path>",
			}}
		}
		if sessionDestroyJSON {
			return &usageRefusal{err: &sessionattach.ExitCodeError{
				Code: 2,
				Msg:  "niwa: error: --json applies to one worktree; pass a worktree id or --by-path <worktree path>",
			}}
		}
		instanceDir, gone, checkErr := checkSessionInstance(scope.workspaceRoot, *target.mapping, mappings)
		if checkErr != nil {
			return &sessionattach.ExitCodeError{Code: 1, Msg: checkErr.Error()}
		}
		if gone {
			fmt.Fprintf(cmd.OutOrStdout(),
				"session: nothing to destroy: instance %s for session %s no longer exists\n",
				filepath.Clean(target.mapping.InstancePath), target.mapping.SessionID)
			return nil
		}
		return destroySessionWorktrees(cmd, instanceDir, *target.mapping)
	}

	return destroyOneWorktree(cmd, scope.instanceDir, target.worktreeID)
}

// destroyOneWorktree is the pre-existing single-worktree path: a worktree id
// or a --by-path lookup still prints the bare destroyed line. Only
// session-resolved teardown prints the enriched one, because only there does
// a caller need to know which worktrees of which instance were removed.
//
// Without --force, an Active session whose worktree directory is confirmed
// gone (handleGoneActive) is settled first: its record is ended with no
// verdict and no git call, and its branch and admin directory stay. An
// unreadable path keeps the record and exits 1. This is separate from the
// forced "already gone" path below. Otherwise the worktree is judged by the
// removal rule (worktreeVerdict): a kept worktree prints its kept line and
// stays, its record Active, and the command exits 1; otherwise DestroySession
// runs with the SweptWorktree the rule returned as git invoker and remover.
//
// The forced path passes the discarding remover, as before, except on a
// forced destroy of an Active session whose worktree directory is already
// gone. There judgeGoneWorktree first judges the session branch against the proof
// remotes and keeps it, with the record Active, unless it is fully held,
// git positively answers that it doesn't exist, or the session's repository
// is positively absent from the instance. Those go on with
// GoneWorktreeRemover, which keeps git's exit code and, for the two
// absences, has DestroySession run no branch delete; a failing branch -D on
// that path is reported and returned.
func destroyOneWorktree(cmd *cobra.Command, instanceRoot, sessionID string) error {
	judged, err := judgeGoneWorktree(cmd, instanceRoot, sessionID)
	if err != nil {
		return err
	}
	gone := judged.gone
	var state worktree.SessionLifecycleState
	// prover is the branch prover the destroy used, when it used one; the
	// kept-branch line takes its release command from it.
	var prover *worktreeBranchProver
	// Without --force an active worktree whose directory is confirmed gone
	// is ended by handleGoneActive below, before any verdict. Otherwise it
	// is judged by the removal rule
	// first and removed through what the rule judged; a kept one stays with
	// its record active. A terminal record (or one that can't be read) goes
	// on to DestroySession below, which returns it unchanged (or the read
	// error) with no git call, as before.
	var active *worktree.SessionLifecycleState
	if !sessionDestroyForce {
		if st, readErr := worktree.ReadSessionLifecycleState(filepath.Join(instanceRoot, ".niwa", "sessions"), sessionID); readErr == nil && st.Status == worktree.SessionStatusActive {
			active = &st
		}
	}
	if active != nil {
		if verr := worktree.ValidateRecordFields(instanceRoot, active.WorktreePath, active.EffectiveBranchName()); verr != nil {
			return fmt.Errorf("niwa: error: destroying session %s: %w", sessionID, verr)
		}
		switch handleGoneActive(cmd.ErrOrStderr(), instanceRoot, *active) {
		case goneEnded:
			if sessionDestroyJSON {
				return clidoc.Encode(cmd.OutOrStdout(), worktreeDestroyDoc{
					Schema:    clidoc.KindWorktreeDestroy,
					SessionID: cleanOrEmpty(sessionID),
				})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "session: destroyed %s\n", sessionID)
			return nil
		case goneKept:
			return &sessionattach.ExitCodeError{Code: 1}
		}
		swept, done, _ := worktreeVerdict(cmd.ErrOrStderr(), instanceRoot, *active, recordedFingerprints(*active), worktreeVerdictDeadline)
		if swept == nil {
			return &sessionattach.ExitCodeError{Code: 1}
		}
		// The branch goes only on a proof that loses nothing: the default
		// branch's live tip on the repository's URL holds its tip, or a
		// release or a merged pull request does (worktreeBranchProver), as
		// in the hook's teardown and rollback and the reap sweep.
		var closeProver func()
		prover, closeProver = newWorktreeBranchProver(context.Background(), instanceRoot, active.Repo)
		state, err = worktree.DestroySessionProving(context.Background(), instanceRoot, sessionID, swept, swept, prover)
		if err != nil || state.BranchWarning != "" {
			// The branch a release proved wasn't deleted, so the removal
			// record naming it goes too.
			prover.takeBack(cmd.ErrOrStderr())
		}
		judged.released = append(judged.released, prover.releasedNow()...)
		closeProver()
		done()
	} else {
		var remover worktree.WorktreeRemover = worktree.DiscardingGitWorktreeRemover{Ctx: context.Background(), Git: worktree.StdGitInvoker{}}
		if gone {
			remover = worktree.GoneWorktreeRemover{Ctx: context.Background(), Git: worktree.StdGitInvoker{},
				BranchAbsent: judged.branchAbsent, RepoAbsent: judged.repoAbsent}
		}
		state, err = worktree.DestroySession(context.Background(), instanceRoot, sessionID, sessionDestroyForce, worktree.StdGitInvoker{}, remover)
	}
	if err != nil || (gone && state.BranchDeleteError != "") {
		// The record goes too, unless the branch went all the same.
		takeBackGoneRecord(cmd.ErrOrStderr(), instanceRoot, judged)
	}
	if err != nil {
		// A live attach holds the worktree and --force was not passed: surface
		// the guard message verbatim (it carries the holder PID and recovery
		// command) rather than burying it under a generic destroy prefix.
		if errors.Is(err, worktree.ErrSessionAttached) {
			return &sessionattach.ExitCodeError{Code: 1, Msg: "niwa: error: " + err.Error()}
		}
		// The worktree holds uncommitted work and --force was not passed:
		// surface the actionable guard message verbatim (it names the worktree
		// path and the commit/stash/--force recovery options) rather than
		// burying it under a generic destroy prefix.
		if errors.Is(err, worktree.ErrWorktreeDirty) {
			return &sessionattach.ExitCodeError{Code: 1, Msg: "niwa: error: " + err.Error()}
		}
		return fmt.Errorf("niwa: error: destroying session %s: %w", sessionID, err)
	}
	printBranchWarning(cmd.ErrOrStderr(), state.BranchWarning, branchHint(state, prover))
	if gone && state.BranchDeleteError != "" {
		// The gone-worktree path keeps git's exit codes: the record is ended,
		// but the branch delete failed, and that is the command's result.
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa: error: session %s ended, but branch %s was not deleted: %s\n",
			stripControlChars(sessionID), stripControlChars(state.EffectiveBranchName()), stripControlChars(state.BranchDeleteError))
		return &sessionattach.ExitCodeError{Code: 1}
	}

	// Issue 10: destroy success on stdout, matching create.
	if sessionDestroyJSON {
		return clidoc.Encode(cmd.OutOrStdout(), worktreeDestroyDoc{
			Schema:    clidoc.KindWorktreeDestroy,
			SessionID: cleanOrEmpty(sessionID),
			Released:  removalpass.ReleasedDocs(judged.released),
		})
	}
	fmt.Fprintf(cmd.OutOrStdout(), "session: destroyed %s\n", sessionID)
	return nil
}

// runSessionLifecycleList lists per-session lifecycle states, filtering by
// repo, status, and attach availability. Called by sessionListCmd when at
// least one filter flag is present.
//
// Each row's AVAILABILITY value is projected from the per-worktree
// attach.state sentinel via worktree.ReadAttachState (with reapStale=true so
// the listing pass naturally cleans up dead-holder sentinels).
//
// Sort order matches PRD R17: attached first (the operator's hot question
// "is anyone in there?"), then active before terminal status, then
// creation_time descending.
func runSessionLifecycleList(cmd *cobra.Command, repo, status string, onlyAttached, onlyAvailable bool) error {
	if onlyAttached && onlyAvailable {
		return fmt.Errorf("--attached and --available are mutually exclusive")
	}
	instanceRoot, err := resolveInstanceRoot()
	if err != nil {
		// At a multi-instance root there are no worktrees to list, which is a
		// fact about where the command ran rather than a failure. Print the
		// redirect and exit 0, so a script looping over directories is not
		// derailed by hitting the root. --json still gets a parseable empty
		// array on stdout, with the redirect kept on stderr.
		if errors.Is(err, errAtWorkspaceRoot) {
			fmt.Fprintln(cmd.ErrOrStderr(), "niwa: "+atWorkspaceRootMessage)
			if sessionListJSON {
				fmt.Fprintln(cmd.OutOrStdout(), "[]")
			}
			return nil
		}
		return err
	}

	sessionsDir := filepath.Join(instanceRoot, ".niwa", "sessions")
	all, err := worktree.ListSessionLifecycleStates(sessionsDir)
	if err != nil {
		return fmt.Errorf("listing sessions: %w", err)
	}

	rows := make([]lifecycleRow, 0, len(all))
	for _, st := range all {
		if repo != "" && st.Repo != repo {
			continue
		}
		if status != "" && st.Status != status {
			continue
		}
		attachState, avail, _ := worktree.ReadAttachState(st.WorktreePath, true /* reap dead-holder sentinels */)
		if onlyAttached && avail != worktree.AttachAttached {
			continue
		}
		if onlyAvailable && avail != worktree.AttachAvailable {
			continue
		}
		// Project the live attach state onto the embedded
		// SessionLifecycleState so the CLI JSON wire shape carries the
		// `attach` key (the full AttachState struct, absent when no live
		// lock is held).
		if avail == worktree.AttachAttached && attachState != nil {
			st.Attach = attachState
		}
		rows = append(rows, lifecycleRow{
			state: st,
			avail: avail,
		})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return rowSortLess(rows[i], rows[j])
	})

	if sessionListJSON {
		// JSON mode: emit a fresh array (not null) when empty. The wire
		// shape carries the full AttachState struct via the embedded
		// SessionLifecycleState's `attach` key (absent when no live lock).
		// The `availability` key is a CLI-specific projection.
		out := cmd.OutOrStdout()
		jsonRows := make([]sessionListJSONRow, 0, len(rows))
		for _, r := range rows {
			jsonRows = append(jsonRows, sessionListJSONRow{
				SessionLifecycleState: r.state,
				Availability:          availabilityForTable(r.avail),
			})
		}
		if len(jsonRows) == 0 {
			fmt.Fprintln(out, "[]")
			return nil
		}
		data, err := json.MarshalIndent(jsonRows, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal sessions: %w", err)
		}
		_, _ = out.Write(data)
		fmt.Fprintln(out)
		return nil
	}

	writeSessionLifecycleTable(cmd.OutOrStdout(), rows)
	if len(rows) == 0 {
		fmt.Fprintln(cmd.OutOrStdout(), "(no sessions match the current filter)")
	}
	return nil
}

// rowSortLess implements PRD R17's composite sort:
//  1. attached first (the operator's hot question: "is anyone in there?")
//  2. status: active before terminal
//  3. creation_time descending (newest first)
func rowSortLess(a, b lifecycleRow) bool {
	// Key 1: attached < others.
	aAttached := a.avail == worktree.AttachAttached
	bAttached := b.avail == worktree.AttachAttached
	if aAttached != bAttached {
		return aAttached // true sorts first
	}
	// Key 2: active < ended < abandoned.
	if a.state.Status != b.state.Status {
		return statusRank(a.state.Status) < statusRank(b.state.Status)
	}
	// Key 3: creation_time descending (newer first).
	return a.state.CreationTime > b.state.CreationTime
}

func statusRank(s string) int {
	switch s {
	case worktree.SessionStatusActive:
		return 0
	case worktree.SessionStatusEnded:
		return 1
	case worktree.SessionStatusAbandoned:
		return 2
	default:
		return 3
	}
}

// availabilityForTable reduces an AttachAvailability to one of the three
// values rendered in the AVAILABILITY column.
func availabilityForTable(a worktree.AttachAvailability) string {
	switch a {
	case worktree.AttachAttached:
		return string(worktree.AttachAttached)
	case worktree.AttachStale:
		return string(worktree.AttachStale)
	default:
		return string(worktree.AttachAvailable)
	}
}

// lifecycleRow bundles a persisted SessionLifecycleState with the computed
// attach-availability projection (from .niwa/attach.state) needed at
// table-render time. The projection is not persisted; it is read on every
// list.
type lifecycleRow struct {
	state worktree.SessionLifecycleState
	avail worktree.AttachAvailability
}

// sessionListJSONRow is the wire shape returned by
// `niwa session list --json`. The `attach` key (via the embedded
// SessionLifecycleState.Attach pointer field) carries the full AttachState
// struct when a live lock is held, absent otherwise. The `availability` key
// is a CLI-side projection that lets callers distinguish `stale` (sentinel
// present but reaped) from `available` (no sentinel) without having to walk
// PIDs themselves.
type sessionListJSONRow struct {
	worktree.SessionLifecycleState
	Availability string `json:"availability"`
}

func writeSessionLifecycleTable(out interface{ Write([]byte) (int, error) }, rows []lifecycleRow) {
	fmt.Fprintf(out, "  %-12s %-12s %-10s %-12s %-20s %s\n",
		"SESSION_ID", "REPO", "STATUS", "AVAILABILITY", "CREATED", "PURPOSE")
	for _, r := range rows {
		s := r.state
		created := "-"
		if s.CreationTime != "" {
			if t, err := time.Parse(time.RFC3339, s.CreationTime); err == nil {
				created = formatRelativeTime(t)
			}
		}
		purpose := s.Purpose
		if len(purpose) > 40 {
			purpose = purpose[:37] + "..."
		}
		availability := availabilityForTable(r.avail)
		fmt.Fprintf(out, "  %-12s %-12s %-10s %-12s %-20s %s\n",
			s.SessionID, s.Repo, s.Status, availability, created, purpose)
	}
}

// resolveWorktreeDelegation computes the worktree-delegation decision for a
// worktree content install, mirroring what the apply pipeline computes per
// apply (DESIGN-niwa-default-worktree.md Decisions 4, 5, 7, and 9).
//
// It returns (nil, nil) when the instance opted out at init time: the opt-out
// means no hook AND no deny anywhere, so a worktree must not reintroduce either.
// It returns an error only when this binary's own path cannot be resolved, in
// which case the caller warns and installs neither rather than writing a hook
// whose fallback arm points nowhere.
func resolveWorktreeDelegation(instanceRoot string) (*workspace.WorktreeDelegation, error) {
	// Fail CLOSED on an unreadable instance state. LoadState errors on a missing
	// or corrupt file and on a schema_version newer than this binary
	// understands, and that last case is reachable here: the hook command
	// resolves niwa from PATH, so an older niwa can run against state a newer
	// one wrote. Treating a read failure as "not opted out" would let that older
	// binary quietly re-enable an integration the workspace disabled with
	// `niwa init --no-worktree-delegation`. The apply pipeline fails closed on a
	// state-read error; so does this path.
	state, err := workspace.LoadState(instanceRoot)
	if err != nil {
		return nil, fmt.Errorf("reading instance state to check the worktree-delegation opt-out: %w", err)
	}
	if state != nil && state.NoWorktreeDelegation {
		return nil, nil
	}

	niwaPath, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("resolving niwa binary path for worktree hooks: %w", err)
	}

	// Bound the probe. It runs on every worktree create and apply -- including
	// inside a hook subprocess -- so a `claude` wrapper that hangs would
	// otherwise block worktree creation until the harness's own hook timeout
	// fires, which is a much worse failure than an unprobed harness.
	ctx, cancel := context.WithTimeout(context.Background(), worktreeProbeTimeout)
	defer cancel()

	return &workspace.WorktreeDelegation{
		Supported: workspace.SupportsWorktreeHooks(ctx),
		NiwaPath:  niwaPath,
	}, nil
}

// worktreeProbeTimeout bounds the `claude --version` support probe on the
// worktree paths. The probe is a single fast subprocess; this is a hang guard,
// not a performance budget.
const worktreeProbeTimeout = 5 * time.Second

// checkWorktreeMirror checks repo's host mirror for `niwa worktree create`,
// restoring it when it's broken, and warns on stderr about a result other
// than healthy in the form every mirror check prints. Whether the repo has a
// mirror at all is told from the instance's own clone of repo; once it has
// one, the borrowers the check and probe look at are every clone on disk
// (hostdir.Clones), since a restore here replaces the store every instance
// reads, and the strict walk (hostdir.StrictClones) is the scan that alone
// can authorize removing a retired store. The workspace root is the
// instance's parent, as for the pipeline's check. A repo with no mirror, or
// a clone or home it can't find, checks nothing and writes nothing.
func checkWorktreeMirror(ctx context.Context, instanceRoot, repo string, stderr io.Writer) {
	if ctx == nil {
		ctx = context.Background()
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return
	}
	clone, err := findRepoDir(instanceRoot, repo)
	if err != nil {
		return
	}
	workspaceRoot := filepath.Dir(instanceRoot)
	// The config is read for the URL only once the repo turns out to have a
	// mirror; most worktrees are of repos that have none.
	if len(mirror.Mirrored(home, workspaceRoot, []string{clone}, []mirror.Repo{{ID: repo}})) == 0 {
		return
	}
	clones := hostdir.Clones(home, workspaceRoot)
	if !slices.Contains(clones, clone) {
		clones = append(clones, clone)
	}
	opts := mirror.Options{
		Home:          home,
		WorkspaceRoot: workspaceRoot,
		Instances:     clones,
		Scan:          func() ([]string, error) { return hostdir.StrictClones(home, workspaceRoot) },
		Command:       mirrorCommandWorktree,
	}
	reporter := workspace.NewReporter(stderr)
	for _, res := range mirror.EnsureHealthy(ctx, opts, mirrorRepos(workspaceRoot, []string{instanceRoot}, []string{repo})) {
		workspace.ReportMirrorResult(reporter, res)
	}
}
