package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/fallbacknotice"
	"github.com/tsukumogami/niwa/internal/gitexclude"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/guardrail"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/keyreport"
	"github.com/tsukumogami/niwa/internal/mirror"
	"github.com/tsukumogami/niwa/internal/pluginrecord"
	"github.com/tsukumogami/niwa/internal/scrub"
	"github.com/tsukumogami/niwa/internal/secret"
	"github.com/tsukumogami/niwa/internal/shownurl"
	"github.com/tsukumogami/niwa/internal/tomlread"
	"github.com/tsukumogami/niwa/internal/vault"
	"github.com/tsukumogami/niwa/internal/vault/resolve"
	"github.com/tsukumogami/niwa/internal/vault/store"
	"github.com/tsukumogami/niwa/internal/vault/storefallback"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// PersonalConfigDir is the personal config directory a workspace uses: dir, or
// "" when none is registered or the workspace was made with --skip-global.
// Apply and the removal commands' secrets both decide through it.
func PersonalConfigDir(dir string, skipGlobal bool) string {
	if skipGlobal {
		return ""
	}
	return dir
}

// Applier orchestrates the apply pipeline.
type Applier struct {
	GitHubClient    github.Client
	Cloner          *Cloner
	Materializers   []Materializer
	NoPull          bool
	AllowDirty      bool
	GlobalConfigDir string // empty string means global config not registered

	// CloneWorkers bounds how many repos are cloned concurrently. Values <= 0
	// mean "use the built-in default" (cloneWorkers). Lowering it helps on slow
	// or unreliable links where many parallel git transports saturate the
	// connection. The CLI wires this from the --parallel flag and the [global]
	// clone_workers config (flag > config > default).
	CloneWorkers int

	// There is deliberately no agent field here. An apply prepares the
	// workspace for every agent niwa enumerates, and which capabilities each
	// one receives is the declaration table's answer rather than a caller's
	// choice -- so there is nothing for an entry point to select between, and a
	// field to select it with would be a way for one to try.

	// DeveloperHome is the developer's own home directory, and the only thing
	// that lets this apply write outside the instance it is preparing. The
	// procedure-routed deliveries -- today, the directory-trust entry a Codex
	// session needs before it can write anything at all -- resolve their
	// targets under it.
	//
	// It is empty by default and every such delivery is skipped while it is.
	// The unit suites build Appliers by the dozen against temp directories,
	// and a default that resolved the real home would have each of them edit
	// the developer's own files. Every CLI surface that constructs an Applier
	// sets it (see provision.ConfigureDeveloperHome), so a real create or apply
	// delivers what a session needs.
	DeveloperHome string

	// mirrorsChecked holds, by stable path, the host mirrors this Applier
	// has already checked or seeded and what came of it, so a root-level
	// apply that runs the pipeline once per instance checks and logs each
	// mirror once per command, and a later instance's new clones borrow or
	// not on the same result. A mirror whose restore or seed failed or was
	// busy is not retried by a later instance in the same command: the next
	// command tries again. It is written without a lock, since the pipeline
	// runs one instance at a time and only its own goroutine writes it
	// (mirrorPlan).
	mirrorsChecked map[string]mirrorCheck

	// pluginStoresRepaired holds the plugin store directories this Applier
	// has already run the repair pass over, so a root-level apply that runs
	// the pipeline once per instance repairs each workspace's store once per
	// command. pluginUnrestored holds, by release id, the releases that pass
	// refused or could not restore, with the reason: an instance that links
	// one is told why instead of trying again in the same command. The next
	// command tries again. Like mirrorsChecked, both are written without a
	// lock, since the pipeline runs one instance at a time.
	pluginStoresRepaired map[string]bool
	pluginUnrestored     map[string]string

	// pluginStoresSwept holds the plugin store directories this Applier has
	// already swept, once per command per store like the repair pass, but
	// on a guard of its own: repair marks its store before the sweep runs in
	// the same pipeline pass, and the sweep runs on a run that does no
	// fetching too. pluginScanErr holds, by store directory, the instance
	// listing error repair's scan met, so it is printed once: by the sweep
	// when the sweep succeeds, not at all when the sweep's own notice names
	// the failure, and by flushPluginScanWarnings when the pass ends without
	// a sweep. Both are written without a lock, like the maps above.
	pluginStoresSwept map[string]bool
	pluginScanErr     map[string]error

	// MirrorCommand names the command in the mirror log when set, in place of
	// the pipeline's own create or apply: a SessionStart hook or a dispatch
	// provisions through Create but logs as itself.
	MirrorCommand string

	// MirrorLockWait bounds how long a mirror restore waits for another
	// command's; zero keeps mirror.DefaultLockWait. The SessionStart hook
	// sets a short one, since a session waits on it.
	MirrorLockWait time.Duration

	// BorrowNotices collects the warning line for each new clone that was to
	// borrow from its host mirror and was made in full instead, for a caller
	// that reports them somewhere other than Reporter, such as the
	// SessionStart hook's context. Like MirrorResults it is caller-supplied;
	// nil collects nothing, and the warnings go to Reporter either way.
	BorrowNotices *[]string

	// MirrorResults collects every mirror result other than healthy, and a
	// healthy one whose mirror log couldn't be written (LogErr), for a caller
	// that reports them somewhere other than Reporter, such as the
	// SessionStart hook's context. A healthy result with a working log is
	// never collected. Like Keys it is caller-supplied, so the results
	// survive a failed Create. nil collects nothing; the warnings go to
	// Reporter either way.
	MirrorResults *[]mirror.Result

	// Harness is a probe result the caller already holds, so a command that
	// writes several settings documents (the workspace root and each
	// instance) makes one hook-or-deny choice for all of them. nil means the
	// Applier probes once itself, before the first settings document it
	// writes; every Applier caller that doesn't set it (create, reset, the
	// provisioning path) still gets the worktree integration.
	Harness *HarnessSupport

	// Keys collects the declared keys this run could not supply, for the
	// caller to render once the run returns. It is caller-supplied rather
	// than returned because Create removes its instance directory and
	// returns a bare error on failure: a report handed back up the call
	// stack would be dropped on exactly the path where the user most
	// needs every key enumerated. A nil collector disables collection.
	Keys *keyreport.Collector

	// Notices collects what the store fallback did this run: values it
	// served from the store of last-resolved values, identities it had
	// nothing stored for, and store writes it could not make. Like Keys it
	// is caller-supplied, so the notices survive a failed Create. Unlike
	// Keys, nil does not disable it: the run collects into a collector of
	// its own and writes the rendering through Reporter (stderr when
	// Reporter is nil) as it ends, so a caller that forgets to wire one
	// can't have stale values served silently. Nothing in it counts toward
	// strict mode or the required-key check, which read only Keys.
	Notices *fallbacknotice.Collector

	// StrictSecrets is the run's resolved strictness: the --strict-secrets
	// flag when it was explicitly present, else the workspace's
	// strict_secrets setting, else false. The CLI resolves it once, through
	// config.ResolveStrictSecrets, so every command surface answers the
	// question the same way.
	//
	// It is read at two places for one decision. The gate beside the
	// post-merge required-key check turns every collected shortfall fatal;
	// the promote branch reads the same field because promotion runs later
	// and per-repo, after that gate has already passed. Nothing threads it
	// into worktree re-materialization: that path resolves no secrets, so it
	// reaches neither consult site.
	StrictSecrets bool

	// ReviewInstance marks a Create as the provisioning of an instance niwa
	// watch stages a pull-request review in. The run resolves no workspace env
	// but config.ReviewInstanceEnvAllowlist, writes no env-output file, and
	// records the marker in the instance state, so a later apply of the
	// instance keeps to the same rule (see MaterializeContext.ReviewEnv).
	ReviewInstance bool

	// ClaimedInstance says the caller made the instance directory for this
	// Create, to hold its name, so a Create that fails may remove it. It is
	// honored only while the directory holds nothing but the claim marker.
	ClaimedInstance bool

	// MachineConfig is the developer's machine config, the authority
	// policy's machine layer for the warnings apply prints. nil means the
	// pipeline loads it itself when it reaches that step; a config that
	// can't be loaded is skipped there, since its own loader reports it.
	MachineConfig *config.GlobalConfig

	// Reporter receives all progress and diagnostic output for this applier.
	// NewApplier initializes it with NewReporter(os.Stderr). Callers may
	// replace it (e.g., with NewReporterWithTTY) before calling Apply or Create.
	Reporter *Reporter

	// Stderr takes what a create or an apply writes past the Reporter: the
	// reports on the instance root's settings document. nil means the
	// process's standard error.
	Stderr io.Writer

	// SetupTerminal tells setup scripts a terminal is available by exporting
	// SetupTerminalEnv=1 to them. Only `niwa apply` and `niwa create` set it,
	// and only when their stdin and stderr are both terminals. Every
	// provisioning path (the SessionStart hook, dispatch, watch, reap) leaves
	// it false, as does every other constructor of an Applier. It changes
	// nothing about where script output goes.
	SetupTerminal bool

	// AllowPlaintextSecrets threads through to the public-repo
	// plaintext-secrets guardrail
	// (internal/guardrail.CheckGitHubPublicRemoteSecrets). When true,
	// the guardrail downgrades a blocking error to a loud stderr
	// warning and allows the apply to proceed. One-shot by contract:
	// no state is written, so the next apply re-runs the check. The
	// CLI --allow-plaintext-secrets flag (Issue 10) populates this
	// field; default false preserves the block-on-public-GitHub
	// behavior.
	AllowPlaintextSecrets bool

	// ConfigSourceURL is the original source URL used to clone the workspace
	// config (e.g., from RegistryEntry.Source or --from at init time). When
	// set and no OverlayURL is stored in InstanceState, runPipeline uses this
	// URL for convention overlay discovery (derives "<org>/<repo>-overlay").
	// Empty string disables convention discovery.
	ConfigSourceURL string

	// SkipPluginInstall mirrors --no-install-plugins (and the
	// auto_install_plugins = false global config). When true, the
	// plugin installer emits the skip-notice instead of materializing
	// the embedded plugin. The CLI wires this from flag + global config.
	SkipPluginInstall bool

	// PrewarmDeclaredPlugins resolves the instance's workspace-declared Claude
	// marketplaces/plugins (the github-sourced ones) to disk after the pipeline
	// materializes .claude/settings.json, so the FIRST Claude session started in
	// the instance finds them already installed when it enumerates skills. This
	// closes the race where a github marketplace is cloned asynchronously during
	// that session's own startup and finishes AFTER enumeration, leaving its
	// skills uninvocable. It runs for every provisioned instance, not just the
	// dispatch path: `niwa create` followed by a manual `claude` launch hits the
	// same race. Wired from cli (where the claude exec lives) via NewApplier's
	// callers; nil means no-op (tests, or a surface that didn't wire it). ctx is
	// the create's or apply's own.
	PrewarmDeclaredPlugins func(ctx context.Context, instanceRoot string, reporter *Reporter, skipInstall bool)

	// cloneOrSync materializes or refreshes the overlay snapshot at dir.
	// Returns wasFreshClone=true when no marker/.git was present (fresh
	// materialization), so callers can distinguish "overlay doesn't
	// exist — silent skip" from "previously cloned overlay failed —
	// hard error". Defaults to defaultCloneOrSync (which forwards to
	// EnsureOverlaySnapshot wired to this Applier's fetcher + reporter).
	// Overridable in tests.
	cloneOrSync func(ctx context.Context, url, dir string) (wasFreshClone bool, rank int, err error)

	// headSHA is the function used to read the HEAD commit SHA of a repo.
	// Defaults to HeadSHA. Overridable in tests.
	headSHA func(ctx context.Context, dir string) (string, error)

	// cloneRepo performs a single clone of one repo (no retry). When nil it
	// falls back to a.Cloner.CloneWithBranch. Overridable in tests so the
	// retry loop in cloneWithRetry can be exercised against simulated transient
	// and permanent failures without invoking git.
	cloneRepo func(ctx context.Context, url, targetDir, branch string, r *Reporter) (bool, error)

	// prunePluginRecords removes dangling records from Claude Code's global
	// plugin install registry. It is the test seam for the automatic heal
	// step in runPipeline: production wires it (via NewApplier) to
	// pluginrecord.Prune(pluginrecord.Dangling), which targets the real
	// ~/.claude registry; tests override it to point at a temp HOME via
	// pluginrecord.WithPruneBaseDir so the heal never touches the user's
	// home directory. When nil, the heal is a silent no-op — useful for
	// unit tests that don't exercise the registry at all.
	prunePluginRecords func() (pluginrecord.PruneReport, error)

	// reconcileMarketplaces brings the entries of Claude Code's global
	// known_marketplaces.json for the marketplaces niwa manages to the
	// configured autoUpdate policy and, for a repo: marketplace, to the
	// workspace's managed copy, so an already-registered marketplace adopts
	// both instead of keeping values Claude Code does not refresh from project
	// settings. Production wires it (via NewApplier) to reconcileMarketplacesAt
	// against the real home; tests override it to a temp HOME or a fake. When
	// nil, the reconcile is a silent no-op.
	reconcileMarketplaces func(desired map[string]pluginrecord.MarketplaceWant) (pluginrecord.ReconcileReport, error)

	// syncMarketplaces brings the workspace's managed copy of each repo:
	// marketplace to its configured ref (see marketplace_clone.go). Production
	// wires it (via NewApplier) to syncManagedMarketplaces, which fetches from
	// the repo's remote; tests whose clones are stand-ins with no remote set
	// it to nil, which skips the sync and leaves those marketplaces resolving
	// against the instance's clones.
	syncMarketplaces func(ctx context.Context, workspaceRoot string, marketplaces []managedMarketplace) []string

	// saveState persists the instance state at the end of Create and Apply.
	// Nil means SaveStateInPlace. Tests set it to inject a failure after every
	// other step, including the Claude trust write, has run.
	saveState func(dir string, state *InstanceState) error

	// afterPipeline, when set, runs as the pipeline's last step, and an error
	// from it fails the pipeline the way a real late failure would. It is a
	// test seam for proving nothing outside the instance is written before
	// the pipeline has succeeded; production leaves it nil.
	afterPipeline func() error

	// vaultRegistry overrides vault.DefaultRegistry for vault bundle building.
	// Nil means use the process-wide DefaultRegistry (production behaviour).
	// Tests set this to a fresh *vault.Registry with the fake backend registered
	// so they can inject known secrets without touching DefaultRegistry.
	vaultRegistry *vault.Registry
}

// applierWriter is an io.Writer that always delegates to whatever
// a.Reporter is at the time of the Write call. This lets callers
// replace a.Reporter after construction (e.g., to inject a TTY-aware
// reporter) without leaving materializer Stderr fields pointing at a
// stale reporter instance.
type applierWriter struct{ a *Applier }

func (aw *applierWriter) Write(p []byte) (int, error) {
	s := string(p)
	if len(s) > 0 && s[len(s)-1] == '\n' {
		s = s[:len(s)-1]
	}
	if s != "" && !aw.a.Reporter.collect("%s", s) {
		aw.a.Reporter.Log("%s", s)
	}
	return len(p), nil
}

// NewApplier creates an Applier with the given GitHub client.
func NewApplier(gh github.Client) *Applier {
	a := &Applier{
		GitHubClient: gh,
		Cloner:       &Cloner{},
		Reporter:     NewReporter(os.Stderr),
		headSHA:      HeadSHA,
	}
	// The automatic dangling-record heal (runPipeline) prunes Claude Code's
	// global plugin registry. Default to the real ~/.claude location;
	// dangling-only keeps this broadly-run step from removing live records.
	a.prunePluginRecords = func() (pluginrecord.PruneReport, error) {
		return pluginrecord.Prune(pluginrecord.Dangling)
	}
	// Reconcile the global marketplace registry to the configured
	// per-marketplace policy and managed paths. Defaults to the real ~/.claude.
	a.reconcileMarketplaces = func(desired map[string]pluginrecord.MarketplaceWant) (pluginrecord.ReconcileReport, error) {
		home, err := os.UserHomeDir()
		if err != nil {
			return pluginrecord.ReconcileReport{}, err
		}
		return reconcileMarketplacesAt(home, desired)
	}
	a.syncMarketplaces = syncManagedMarketplaces
	a.cloneOrSync = func(ctx context.Context, url, dir string) (bool, int, error) {
		fetcher, _ := a.GitHubClient.(FetchClient)
		return EnsureOverlaySnapshot(ctx, url, dir, fetcher, a.Reporter)
	}
	aw := &applierWriter{a: a}
	a.Materializers = defaultRepoMaterializers(aw)
	return a
}

// DefaultMaxRepos is the threshold for auto-discovered repos per source.
// When an org returns more repos than this limit and the source has no
// explicit repos list, discovery fails with a clear error.
const DefaultMaxRepos = 10

// GlobalConfigOverrideFile is the filename for global config overrides in
// the global config repo.
const GlobalConfigOverrideFile = "niwa.toml"

// noticeProviderShadow is the one-time notice key for the personal-overlay
// provider shadow disclosure. After the first apply that detects a provider
// shadow, the notice is recorded in DisclosedNotices and suppressed on
// subsequent runs.
const noticeProviderShadow = "provider-shadow"

// noticeConfigConverted is the one-time notice key for the PRD R28 lazy
// conversion (legacy `.git/`-backed config dir converted to a snapshot).
// After the first apply that performs the conversion, the notice is
// recorded in DisclosedNotices and suppressed on subsequent runs.
const noticeConfigConverted = "config-converted-to-snapshot"

// noticeWorktreeFallback is the one-time first-encounter explainer key for the
// worktree-delegation deny fallback. It fires once per workspace instance,
// pointing developers at `niwa worktree create`. It is DISTINCT from the
// every-apply current-state warning: per docs/guides/one-time-notices.md, the
// "harness does not support worktree hooks" fact is a current-state condition
// surfaced on every apply, while this explainer is the one-time orientation.
const noticeWorktreeFallback = "worktree-fallback"

// worktreeFallbackWarning is the every-apply current-state message shown when
// the harness does not support per-repo worktree hooks and niwa installs the
// permissions.deny fallback instead. It surfaces on EVERY apply (not via a
// one-time notice) because an unsupported harness stays unsupported across
// applies — a current-state condition, not a first-encounter fact.
const worktreeFallbackWarning = "worktree delegation unavailable: this Claude Code harness does not support per-repo worktree hooks; niwa denied native worktree creation. Use `niwa worktree create` instead."

// worktreeFallbackExplainer is the one-time first-encounter orientation shown
// alongside the every-apply warning the first time the deny fallback is
// installed for a workspace instance.
const worktreeFallbackExplainer = "note: agent-initiated worktree creation is disabled on this harness. Run `niwa worktree create` to get a niwa-managed worktree with secrets and CLAUDE context."

// cloneWorkers is the default maximum number of repos cloned concurrently
// when neither Applier.CloneWorkers nor the [global] clone_workers config
// overrides it.
const cloneWorkers = 8

// cloneBackoff is the wait schedule between clone retries. Its length is the
// number of retries on top of the initial attempt (len==3 -> up to 4 attempts
// total). A transient clone failure (network blip, saturated link) is retried
// after the corresponding wait; permanent failures (see isPermanentCloneError)
// and successes return immediately. Tests override this slice to skip real
// waits. Mirrors driftCheckBackoff in snapshotwriter.go.
var cloneBackoff = []time.Duration{
	1 * time.Second,
	2 * time.Second,
	4 * time.Second,
}

// permanentCloneErrorMarkers are lowercased substrings that identify a clone
// failure as permanent (not worth retrying): a missing/inaccessible repo, an
// auth failure, or a bad ref. Anything not matching is treated as transient.
//
// Caveat: over SSH a genuinely-missing repo prints "ERROR: Repository not
// found." which niwa's git-output filter drops (uppercase, non-"fatal:"
// prefix), leaving only the ambiguous "fatal: Could not read from remote
// repository." — indistinguishable from a transient timeout. That case is
// retried a few times before surfacing the error. HTTPS clones and bad-branch
// refs do carry a "fatal:"-prefixed permanent marker and fail fast.
var permanentCloneErrorMarkers = []string{
	"repository not found",
	"not found in upstream",
	"permission denied",
	"authentication failed",
	"invalid username or password",
	"could not read username",
	"does not appear to be a git repository",
}

// isPermanentCloneError reports whether err is a clone failure that should not
// be retried. A nil error is not permanent (there is nothing to classify).
func isPermanentCloneError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(childoutput.Text(err))
	for _, marker := range permanentCloneErrorMarkers {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

// cloneJob carries per-repo inputs to a clone worker.
type cloneJob struct {
	cr            ClassifiedRepo
	cloneURL      string
	branch        string
	targetDir     string
	defaultBranch string
	noPull        bool
	// borrow is the mirror step's choice (mirrorPlan) for a new clone of
	// the repo: borrow from a host mirror, or clone in full with a reason
	// (see cloneNew).
	borrow borrowChoice
	// gone is the host mirror's half of the proof that a stale ref in the
	// clone can be dropped (clearStaleRefs); nil drops none.
	gone goneFromMirror
	// announce makes the worker send a started message before it clones,
	// so the orchestrator can report the repository as started. Set only
	// when a progress sink is. A repository whose host mirror was checked or
	// seeded was already reported then, and its started message is dropped.
	announce bool
	// target is what was at targetDir before anything was borrowed or cloned
	// into it. cloneWorker sets it, once, and every removal after a failed
	// attempt follows it.
	target cloneTarget
}

// cloneResult carries per-repo outputs back to the orchestrator.
type cloneResult struct {
	name      string
	cloneURL  string // echoed from job so the orchestrator can populate RepoState.URL
	targetDir string // echoed from job so the orchestrator can call repoAlreadyCloned
	cloned    bool
	syncWarn  string // non-empty if sync produced a deferred warning
	// dropped are the stale refs the sync deleted, and blocked is set when
	// refs it left keep the clone from ever being fetched.
	dropped  []unreadableRef
	blocked  *blockedClone
	retries  int    // number of transient-failure retries before this clone succeeded
	fallback string // why a clone that was to borrow was made in full; "" otherwise
	err      error  // non-nil on clone failure; does not include sync errors
	// started marks the message an announcing job sends before it clones;
	// it carries only name, and the job's own result follows it.
	started bool
	// target is the job's target, echoed for the removals the orchestrator
	// makes. It allows none when the clone failed on an occupied directory.
	target cloneTarget
}

// pipelineOpts configures shared pipeline behavior for Create vs Apply.
type pipelineOpts struct {
	command              string // "create" or "apply"; names the command in the mirror log
	existingState        *InstanceState
	skipGlobal           bool
	overlayURL           string   // from InstanceState.OverlayURL (empty = no overlay URL in state)
	noOverlay            bool     // from InstanceState.NoOverlay
	noWorktreeDelegation bool     // from InstanceState.NoWorktreeDelegation
	configSourceURL      string   // original source URL for convention overlay discovery
	disclosedNotices     []string // workspace-root-level notices already shown to the user
	// progress receives the repository list, each cloned repository's start
	// and finish, and the clone step's finish and the content step's start;
	// nil for every caller but niwa workspace make (CreateWith) and niwa
	// workspace retry (RetryRepo), whose streams both depend on this order.
	// It is called only from the goroutine running the pipeline.
	progress ProgressSink
	// withholdTrust is CreateOptions.WithholdTrust: the run turns
	// trust_instances off in its effective config, which withholds the
	// repository MCP approvals and the Claude trust write, and skips
	// directory trust delivery. False for every caller but niwa workspace
	// make and RetryRepo.
	withholdTrust bool
	// keepGoing is CreateOptions.KeepGoing: a failed clone is recorded,
	// classified and reported, the other clones finish, and the
	// per-repository steps skip the repository. False for every caller but
	// niwa workspace make and RetryRepo.
	keepGoing bool
	// recordAsWritten is CreateOptions.RecordAsWritten.
	recordAsWritten bool
	// hookNiwa is the link the written hooks and NIWA_BIN name in an instance a
	// program prepared (HookNiwaLink), empty in any other.
	hookNiwa string
	// scriptsRan, when set, is set to true once a setup script may have run.
	scriptsRan *bool
	// onlyRepos, when set, names the repositories this run clones: the
	// others are still discovered and classified, so the instance-level
	// steps see every repository, but the mirror step, the clone loop and
	// every per-repository step skip them. A name classification doesn't
	// hold, or one whose directory isn't missing or an empty directory, or
	// whose group directory or directory is a symlink, is an error before any
	// clone. nil for every caller but RetryRepo.
	onlyRepos map[string]bool
	// cloneTargets, when set, gets each directory a run limited by onlyRepos
	// clones into, mapped to what was there before, so RetryRepo can take back
	// what a failed run put there. A directory a failed clone left clear isn't
	// in it. nil for every caller but RetryRepo.
	cloneTargets map[string]cloneTarget
	// writes is where each step logs what it writes or removes at the
	// instance level, so RetryRepo can take a failed run's writes back. nil,
	// which logs nothing, for every caller but RetryRepo.
	writes *retryWrites
	// reviewEnv is true for an instance niwa watch stages a review in:
	// Applier.ReviewInstance on create, the state's review marker on apply
	// and retry. It sets MaterializeContext.ReviewEnv for every resolution.
	reviewEnv bool
}

// pipelineResult holds the outputs of the shared pipeline.
type pipelineResult struct {
	classified   []ClassifiedRepo
	repoStates   map[string]RepoState
	managedFiles []ManagedFile
	warnings     []string
	// prewarmDeclared is the plugins and marketplaces this run put in the
	// instance root's settings, which the plugin pre-warm installs (see
	// prewarmDeclarations).
	prewarmDeclared map[string]any
	// rootWorktreeHooks reports that the instance root's settings got the
	// worktree integration, so Create and Apply check, after delivering
	// trust, whether Claude Code will run it there.
	rootWorktreeHooks bool
	// shadows carries the personal-overlay-vs-team key conflicts
	// detected during this apply invocation. Empty when no overlay
	// is active or no keys overlapped. Persisted into
	// InstanceState.Shadows by Create/Apply.
	shadows []Shadow
	// authSources carries the credential-source audit decisions the
	// CredentialPool recorded across all injectProviderTokens calls
	// during this apply (machine-identity-vault-sync I3). Persisted
	// into InstanceState.AuthSources by Create/Apply so `niwa status
	// --audit-auth` can render fully offline. nil/empty when no
	// vault providers were referenced (e.g., single-org setups).
	authSources map[string]AuthSourceRecord
	// blocked are the clones that get no updates until a person deals with an
	// unreadable ref in them. Apply fails for them once its state is saved.
	blocked []blockedClone
	// setupIncomplete names the repos whose setup scripts did not all
	// finish, in classification order. A sibling of warnings: the pipeline
	// carries the outcome out as data rather than as an error, so that
	// Create and Apply can attach a verdict line to their summary without
	// the failure reaching the pipeline's error path — which on create
	// removes an instance root the create made.
	setupIncomplete  []string
	overlayURL       string   // set when convention discovery succeeds; empty otherwise
	overlayCommit    string   // HEAD SHA when overlayURL was set; empty otherwise
	disclosedNotices []string // one-time notices emitted during this run
	// trustKeys is the record of directory-trust entries niwa has written
	// into the developer's own agent configuration, this apply or an earlier
	// one. Persisted into InstanceState.TrustKeys by Create/Apply; it is the
	// sole authority for what a later apply may retract.
	trustKeys []string
	// claudePermissions is the instance's resolved permission posture
	// ("bypass", "ask", or ""), computed from this run's effective config.
	// Persisted into InstanceState.ClaudePermissions by CreateWith, Apply and
	// RetryRepo.
	claudePermissions string
	// approvedMCPServers is the instance root's approval list as the settings
	// materializer writes it, or nil when niwa did not write the instance
	// root's payload or the instance is a review instance (see
	// recordedMCPApprovals). Persisted into InstanceState.ApprovedMCPServers
	// by Create/Apply.
	approvedMCPServers []string
	// worktreeDefault is the config's [workspace].default_worktree_repo.
	// Persisted into InstanceState.DefaultWorktreeRepo by Create/Apply, where
	// the WorktreeCreate hook reads it.
	worktreeDefault string
	// trustInstances is the effective [claude] trust_instances, after the
	// overlay merge. trustFromOverlay reports that it is true only because
	// the overlay set it. Create and Apply hand both to deliverClaudeTrust
	// and its notice once the pipeline has succeeded.
	trustInstances   bool
	trustFromOverlay bool
	// claudeTrustRepos are the instance-relative paths ("<group>/<repo>") of
	// the repositories whose Claude settings gate is open, the directories
	// deliverClaudeTrust trusts when trustInstances is set.
	claudeTrustRepos []string
	// leaveUserConfig is the effective [claude] leave_user_config, after the
	// overlay merge. Create and Apply skip the plugin prewarm and the trust
	// step on it and record it in the instance state.
	leaveUserConfig bool
	// procedureErr is a procedure-routed delivery's failure carried out as
	// data rather than as the pipeline's error return. The record above has to
	// reach the state file before the failure reaches the user: a run that
	// wrote entries and then failed must not also forget which entries it
	// wrote. Create and Apply save state, then surface this.
	procedureErr error
	// exemptPaths names the paths this run refused to write because something
	// niwa did not write occupies them. They are deliberately not in
	// managedFiles: the state must stop claiming niwa owns them. Only the
	// deletion is exempted, which is what cleanRemovedFiles reads them for.
	// Apply also adds each file provisioning recorded outside the
	// repositories (carryProvisionedFiles), files the pipeline never writes.
	exemptPaths []string
	// failed names the repositories whose clone failed in a keepGoing run,
	// in the order their clones finished. Their repoStates entries say
	// Cloned: false. Always empty without keepGoing.
	failed []RepoFailure
}

// logSetupIncomplete prints the counted verdict line naming the repos whose
// setup did not finish, or nothing at all when every repo's setup completed.
//
// Callers place this directly below their summary line and above the deferred
// warning block. That placement is the substance of the fix rather than the
// wording: deferred messages print below the summary by contract, so a setup
// failure that surfaced only there read as trailing noise under a verdict that
// said the apply succeeded. It is a plain Log rather than a Warn and is not
// deferred, so it stays attached to the verdict; the per-script warnings still
// carry the detail below it.
func (a *Applier) logSetupIncomplete(locations []string) {
	// Entries are locations rather than repo names, because one repo can fail
	// in its clone and in each of its worktrees. Naming them all "niwa" would
	// render as "setup incomplete for 3 repos: niwa, niwa, niwa" and tell the
	// operator nothing about which tree is unprovisioned.
	//
	// The noun follows the contents: a clone-only failure still reads "repo",
	// which keeps the wording the clone path has always had, and a run
	// involving worktrees reads "location" because that is what the entries
	// then are.
	noun, nounPlural := "repo", "repos"
	for _, l := range locations {
		if strings.Contains(l, worktreeLocationMarker) {
			noun, nounPlural = "location", "locations"
			break
		}
	}

	switch len(locations) {
	case 0:
		return
	case 1:
		a.Reporter.Log("setup incomplete for 1 %s: %s", noun, locations[0])
	default:
		a.Reporter.Log("setup incomplete for %d %s: %s", len(locations), nounPlural, strings.Join(locations, ", "))
	}
}

// worktreeLocationMarker distinguishes a worktree entry from a clone entry in
// the setup-incomplete list. It is a substring rather than a separate field
// because the list is rendered verbatim into one line; the marker is what
// logSetupIncomplete keys its noun on.
const worktreeLocationMarker = " (worktree "

// worktreeSetupLocation labels a repo's worktree for the setup-incomplete
// verdict, so the operator can tell which of a repo's trees failed.
func worktreeSetupLocation(repo, worktreePath string) string {
	return repo + worktreeLocationMarker + filepath.Base(worktreePath) + ")"
}

// Create creates a new workspace instance under workspaceRoot, runs the full
// pipeline (discover, classify, clone, install content), assigns an instance
// number, and writes fresh state. Returns the instance directory path.
// instanceName is the directory name for the new instance (e.g. "myws-2");
// cfg.Workspace.Name is the config identity and must not be mutated by the
// caller — it is used for personal overlay scope lookup and InstanceState.ConfigName.
//
// CALLER CONTRACT: cfg must have been read AFTER the config snapshot was
// reconciled from its source. Create refreshes the snapshot itself (below), but
// it materializes from this cfg, so a caller that read before the refresh gets
// a run-late materialization — issues #214 and #227. Satisfy this by passing
// the config ReconcileAndReloadConfig returns.
// The reconcile is not done here because cfg is the caller's value: the caller
// also derives instanceName and the resolved agent from it, and silently
// swapping it underneath would leave those disagreeing with what is written.
//
// A create that fails removes the instance directory only when this call made
// it, or when ClaimedInstance is set and it held nothing but the claim marker.
// Any other directory is kept, and the error is a KeptInstanceError.
//
// Create is CreateWith with zero-valued options; niwa create, niwa reset and
// niwa init go through it. niwa workspace make and provision.Instance call
// CreateWith themselves.
func (a *Applier) Create(ctx context.Context, cfg *config.WorkspaceConfig, configDir, workspaceRoot, instanceName string) (string, error) {
	outcome, err := a.CreateWith(ctx, cfg, configDir, workspaceRoot, instanceName, CreateOptions{})
	return outcome.InstanceRoot, err
}

// CreateWith is Create with options. A zero CreateOptions runs exactly what
// Create runs; each option changes only what its own field documents. The
// outcome's InstanceRoot is set where Create returns the instance path: on
// success, and on a procedure-routed delivery failure that leaves the
// instance on disk. A PendingMarker that fails at the end leaves it too.
func (a *Applier) CreateWith(ctx context.Context, cfg *config.WorkspaceConfig, configDir, workspaceRoot, instanceName string, opts CreateOptions) (outcome CreateOutcome, failed error) {
	// A marked create has one redactor from here to its end, so that what the
	// pipeline resolves is known to the plugin installs that follow it.
	ctx = childoutput.Hide(ctx)
	if opts.RemoveOnFailure {
		// What fails is removed, so it has to be this create's own. The caller
		// holds the lock of the instance's name.
		path := filepath.Join(workspaceRoot, instanceName)
		if _, err := os.Lstat(path); err == nil {
			return CreateOutcome{}, foundAtCreatePath(path)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return CreateOutcome{}, fmt.Errorf("looking for the instance directory: %w", err)
		}
		if err := createStepHook(createStepLooked); err != nil {
			return CreateOutcome{}, err
		}
	}
	now := time.Now()

	// The clone step covers the snapshot refresh and the pipeline's reading
	// and classifying, so it starts before any of them.
	if opts.Progress != nil {
		opts.Progress.StepStarted(StepClone)
	}

	instanceRoot := filepath.Join(workspaceRoot, instanceName)
	folder, err := openCreateFolder(instanceRoot, a.ClaimedInstance)
	if err != nil {
		if _, statErr := os.Lstat(instanceRoot); statErr == nil && opts.RemoveOnFailure {
			return CreateOutcome{}, foundAtCreatePath(instanceRoot)
		}
		return CreateOutcome{}, fmt.Errorf("creating instance directory: %w", err)
	}
	var undo failedCreate
	if opts.RemoveOnFailure {
		// Something can appear there after the look above. The clean-up is set
		// only once the folder is known to be this create's.
		if !folder.owned {
			return CreateOutcome{}, foundAtCreatePath(instanceRoot)
		}
		folder.later = true
		undo.linked, undo.keep = opts.NiwaPath != "", opts.KeepOnFailure
		defer func() {
			if failed != nil {
				undo.delivered = outcome.InstanceRoot != ""
				failed = a.removeFailedCreate(workspaceRoot, instanceRoot, undo, failed)
				outcome = CreateOutcome{}
			}
		}()
	}

	// The marker comes first, before anything else is written: a create
	// killed from here on leaves a directory `niwa list` shows as half-made
	// and `niwa destroy` can name, where a marker written last would leave
	// clones nothing lists. It goes in before the claim marker is dropped
	// below, because a kill between the two would otherwise leave a directory
	// holding a .gitignore and nothing a later create reclaims. The marker is
	// atomic, so a kill before its rename leaves only the claim marker (and
	// perhaps an empty .niwa/ or a temp file in it), which a later create
	// reclaims. The caller holds the instance lock for the whole create.
	if err := MarkProvisioning(instanceRoot, now, opts.NiwaPath != ""); err != nil {
		return CreateOutcome{}, folder.discard(fmt.Errorf("recording the instance as being made: %w", err))
	}
	if opts.PendingMarker != nil {
		if err := opts.PendingMarker(instanceRoot); err != nil {
			return CreateOutcome{}, folder.discard(fmt.Errorf("marking the instance as not yet registered: %w", err))
		}
	}
	if err := createStepHook(createStepMarker); err != nil {
		return CreateOutcome{}, folder.discard(err)
	}
	var hookNiwa string
	if opts.NiwaPath != "" {
		hookNiwa, err = writeHookNiwa(workspaceRoot, instanceName, opts.NiwaPath, now)
		if err != nil {
			return CreateOutcome{}, folder.discard(err)
		}
	}

	// Ensure the instance root's .gitignore covers *.local* and the
	// generated-configuration names that cannot carry the infix
	// because they have to sit where their agent reads them; running
	// create twice on the same instance is a no-op after the first run.
	if err := EnsureInstanceGitignore(instanceRoot, instanceExcludePatterns()...); err != nil {
		return CreateOutcome{}, folder.discard(fmt.Errorf("preparing instance .gitignore: %w", err))
	}
	if err := createStepHook(createStepGitignore); err != nil {
		return CreateOutcome{}, folder.discard(err)
	}
	// The directory now holds the marker and the .gitignore, so it is no
	// longer a bare claim a later create could take for a killed one's: the
	// claim marker has done its job and goes.
	RemoveInstanceClaimMarker(instanceRoot)
	if err := createStepHook(createStepClaimDropped); err != nil {
		return CreateOutcome{}, folder.discard(err)
	}

	// Load init-time state from the workspace root. `niwa init` writes
	// overlay URL, SkipGlobal, and NoOverlay to {workspaceRoot}/.niwa/instance.json
	// before any instance directory exists. Reading it here lets create honour
	// everything init discovered (overlay clone, flags) without re-running
	// discovery and without depending on workspace repos being cloned.
	initState, _ := LoadState(workspaceRoot)

	// Refresh the team config snapshot (PRD R10-R13). This was
	// previously only done by Apply(); doing it here too means
	// `niwa create` picks up upstream maintainer changes AND emits
	// the rank-2 deprecation notice for users upgrading from a
	// pre-discovery niwa release.
	fetcher, _ := a.GitHubClient.(FetchClient)
	configConverted, teamConfigRank, err := EnsureConfigSnapshotWithStatus(ctx, configDir, config.TeamConfigMarkerSet(), fetcher, a.Reporter)
	if err != nil {
		return CreateOutcome{}, folder.discard(fmt.Errorf("refreshing team config: %w", err))
	}

	// Resolve the effective workspace name early. Doing this before
	// runPipeline gives two benefits: a tampered ConfigNameOverride
	// (defense in depth per Security §4) fails immediately rather than
	// after a long clone attempt, and the same value can flow into
	// instanceNumberFromName below without being recomputed.
	configName, err := EffectiveConfigName(initState, cfg)
	if err != nil {
		return CreateOutcome{}, folder.discard(fmt.Errorf("resolving effective workspace name: %w", err))
	}

	var initOverlayURL string
	var initNoOverlay bool
	var initSkipGlobal bool
	var initNoWorktreeDelegation bool
	var initDisclosedNotices []string
	if initState != nil {
		initOverlayURL = initState.OverlayURL
		initNoOverlay = initState.NoOverlay
		initSkipGlobal = initState.SkipGlobal
		initNoWorktreeDelegation = initState.NoWorktreeDelegation
		initDisclosedNotices = initState.DisclosedNotices
	}

	result, err := a.runPipeline(ctx, cfg, configDir, instanceRoot, now, &pipelineOpts{
		command:              "create",
		existingState:        nil,
		overlayURL:           initOverlayURL,
		noOverlay:            initNoOverlay,
		skipGlobal:           initSkipGlobal,
		noWorktreeDelegation: initNoWorktreeDelegation,
		configSourceURL:      a.ConfigSourceURL,
		disclosedNotices:     initDisclosedNotices,
		progress:             opts.Progress,
		withholdTrust:        opts.WithholdTrust,
		keepGoing:            opts.KeepGoing,
		reviewEnv:            a.ReviewInstance,
		recordAsWritten:      opts.RecordAsWritten,
		hookNiwa:             hookNiwa,
		scriptsRan:           &undo.scripts,
	})
	if err != nil {
		return CreateOutcome{}, folder.discard(err)
	}

	// PRD R28: emit the lazy-conversion `note:` once per workspace.
	if configConverted && !sliceContains(initDisclosedNotices, noticeConfigConverted) {
		a.Reporter.Log("note: %s converted from working tree to snapshot. Edits to files the config source supplies will no longer persist; files the source does not supply are kept.", configDir)
		result.disclosedNotices = append(result.disclosedNotices, noticeConfigConverted)
	}

	// PRD R10: emit the rank-2 deprecation notice for the team config
	// once per workspace when the source resolves to the legacy
	// whole-repo layout. The notice is all this does now. The plugin carrying
	// /niwa:migrate-config used to be installed from here; it is a capability
	// delivery the pipeline makes once per apply, for whichever agents the
	// contract declares it for, so a workspace on the deprecated layout is no
	// longer the thing that triggers it.
	if teamConfigRank == 2 && !sliceContains(initDisclosedNotices, NoticeIDRank2TeamConfig) {
		identifier := a.ConfigSourceURL
		if identifier == "" {
			identifier = configDir
		}
		childoutput.HideURL(ctx, identifier)
		EmitRank2Notice(NoticeIDRank2TeamConfig, childoutput.ShownURL(ctx, shownurl.Source(identifier)), a.Reporter)
		result.disclosedNotices = append(result.disclosedNotices, NoticeIDRank2TeamConfig)
	}

	// Resolve the workspace-declared marketplaces/plugins to disk now, while the
	// just-materialized settings.json is fresh, so the first Claude session in this
	// instance enumerates them without losing the async-clone race. Runs for every
	// instance create (dispatch and plain `niwa create` alike); best-effort.
	// Resolving installs into the developer's Claude Code config, so
	// leave_user_config skips it.
	if a.PrewarmDeclaredPlugins != nil && !result.leaveUserConfig {
		a.PrewarmDeclaredPlugins(ctx, instanceRoot, a.Reporter, a.SkipPluginInstall)
	}

	// Use the effective configName (resolved earlier above) for the
	// instance-number derivation so `niwa init my-name --from upstream`
	// correctly resolves the first instance to InstanceNumber=1 (not 0).
	// instanceNumberFromName does string comparison against instanceName;
	// passing the raw upstream name when an override is in play would
	// fail the equality check.
	instanceNumber := instanceNumberFromName(configName, instanceName)

	saveWorkspaceRootDisclosures(workspaceRoot, result.disclosedNotices)

	// Claude trust is the last thing written, once nothing but the state save
	// can fail: the failure path above removes a directory this create made and
	// saves no state, so trust written earlier would be left with no record
	// to withdraw it. A new instance has no earlier grant, and initState is
	// the workspace root's state, whose grant (if any) names the root's key,
	// not this instance's. With leave_user_config on nothing is written.
	// WithholdTrust writes nothing either.
	trust := carriedClaudeTrust(nil)
	if !result.leaveUserConfig && !opts.WithholdTrust {
		trust = a.deliverClaudeTrust(instanceRoot, result.trustInstances, result.claudeTrustRepos, nil)
	}
	result.warnings = append(result.warnings, trust.warnings...)
	result.warnings = append(result.warnings, a.rootTrustWarnings(instanceRoot, result.rootWorktreeHooks)...)

	state := &InstanceState{
		SchemaVersion:    SchemaVersion,
		ConfigName:       &configName,
		InstanceName:     instanceName,
		InstanceNumber:   instanceNumber,
		Root:             instanceRoot,
		Created:          now,
		LastApplied:      now,
		ReviewInstance:   a.ReviewInstance,
		ManagedFiles:     result.managedFiles,
		Repos:            result.repoStates,
		Shadows:          result.shadows,
		OverlayURL:       result.overlayURL,
		OverlayCommit:    result.overlayCommit,
		AuthSources:      result.authSources,
		TrustKeys:        result.trustKeys,
		ClaudeTrust:      trust.root,
		ClaudeTrustRepos: trust.repos,
		LeaveUserConfig:  result.leaveUserConfig,
		// Carried from the workspace root's init state so apply, and the
		// worktree hooks that read it at runtime, keep honoring the opt-outs.
		// Apply reads only the instance's own state: without these it adds the
		// layers this create left out.
		SkipGlobal:           initSkipGlobal,
		NoOverlay:            initNoOverlay,
		NoWorktreeDelegation: initNoWorktreeDelegation,
		HookNiwa:             opts.NiwaPath != "",
		// Recomputed from this run's config alone, like Shadows.
		ClaudePermissions:   result.claudePermissions,
		ApprovedMCPServers:  result.approvedMCPServers,
		DefaultWorktreeRepo: result.worktreeDefault,
		// The last write of a create: everything it makes is on disk, and the
		// instance is ready.
		Lifecycle: LifecycleReady,
	}

	if err := createStepHook(createStepBeforeReady); err != nil {
		return CreateOutcome{}, folder.discard(err)
	}
	if err := a.saveInstanceState(instanceRoot, state); err != nil {
		if errors.Is(err, errSimulatedKill) {
			return CreateOutcome{}, err
		}
		a.undoClaudeTrust(trust.undos)
		undo.unsaved = state
		return CreateOutcome{}, folder.discard(fmt.Errorf("saving instance state: %w", err))
	}
	// Provisioning is done: the pipeline, the plugin pre-warm and the setup
	// scripts have run, and nothing else has written into the instance yet.
	// Every command that makes an instance comes through here (create, init,
	// reset, workspace make, resume's restore, and the dispatch, session-start
	// hook and watch provisioner), so this is the one place the files
	// provisioning left outside the repositories are recorded as niwa's
	// (RecordProvisionedFiles). The record must not move later than this: a
	// caller writes into the instance after Create returns. A failure only
	// warns, since a file left unrecorded keeps the instance, which loses
	// nothing. The error's text is cleaned of controls and bidi marks before
	// it is printed, as the warning was when each command printed its own.
	if err := RecordProvisionedFiles(instanceRoot); err != nil {
		a.Reporter.DeferWarn("%s; the removal rule will keep this instance on any file left unrecorded", scrub.StripControls(scrub.StripBidi(err.Error())))
	}
	a.discloseOverlayTrust(workspaceRoot, result.trustFromOverlay, trust.wrote, trust.root, trust.repos)

	n := len(result.repoStates)
	if n == 1 {
		a.Reporter.Log("created %s (1 repo) → %s", instanceName, instanceRoot)
	} else {
		a.Reporter.Log("created %s (%d repos) → %s", instanceName, n, instanceRoot)
	}
	a.logSetupIncomplete(result.setupIncomplete)
	for _, w := range result.warnings {
		a.Reporter.DeferWarn("%s", w)
	}
	a.Reporter.FlushDeferred()

	// A procedure-routed delivery that failed is surfaced here rather than
	// from the pipeline's error return: the instance is prepared and stays on
	// disk, the record of what niwa wrote outside it is already in the state
	// file, and the failure still reaches the user as a named error (R20).
	// Returning it from the pipeline instead would discard an instance whose
	// only problem is outside it.
	made := CreateOutcome{InstanceRoot: instanceRoot, Failed: result.failed}
	if !folder.owned {
		made.KeepFound = folder.keep
	}
	if opts.PendingMarker != nil && result.procedureErr == nil {
		if err := opts.PendingMarker(instanceRoot); err != nil {
			return made, fmt.Errorf("marking the instance as not yet registered: %w", err)
		}
	}
	return made, result.procedureErr
}

// Apply runs the full apply pipeline on an existing instance: discover repos,
// classify, clone, install content, clean up removed repos, and update state.
//
// Same caller contract as Create: cfg must have been read after the config
// snapshot was reconciled from its source (see ReconcileAndReloadConfig). Apply
// is called in a loop over the instances of one workspace, so resolving the cfg
// once above the loop also keeps every instance in a run on the same parsed
// config. Note this narrows rather than closes cross-instance skew: the
// EnsureConfigSnapshotWithStatus call below still runs per instance, so the
// config DIRECTORY runPipeline reads can rotate mid-run if upstream moves.
func (a *Applier) Apply(ctx context.Context, cfg *config.WorkspaceConfig, configDir, instanceRoot string) error {
	now := time.Now()

	hookNiwa, err := hookNiwaToKeep(instanceRoot)
	if err != nil {
		return err
	}

	// Snapshot path (PRD R10-R13, R28). When the config dir holds a
	// provenance marker, refresh via the drift-check + tarball pipeline
	// (GitHub) or shallow-clone fallback (everything else). When it
	// holds a legacy `.git/` working tree, perform R28 lazy conversion
	// in place. When it holds neither, no-op.
	fetcher, _ := a.GitHubClient.(FetchClient)
	configConverted, teamConfigRank, err := EnsureConfigSnapshotWithStatus(ctx, configDir, config.TeamConfigMarkerSet(), fetcher, a.Reporter)
	if err != nil {
		return err
	}

	// Ensure the instance root's .gitignore covers *.local* and the
	// generated-configuration names beside it. Applier.Create already runs
	// this during initial scaffolding, but an instance created before a given
	// pattern landed won't carry it; running it here closes the upgrade-path
	// gap. The helper is idempotent, so no-op on subsequent applies.
	if err := EnsureInstanceGitignore(instanceRoot, instanceExcludePatterns()...); err != nil {
		return fmt.Errorf("preparing instance .gitignore: %w", err)
	}

	// Load existing state (required for Apply).
	existingState, err := LoadState(instanceRoot)
	if err != nil {
		return fmt.Errorf("loading existing state: %w", err)
	}

	// Load workspace root state for workspace-level disclosures. The workspace
	// root is the parent of the instance directory. Errors are silently ignored:
	// a missing workspace root state just means no notices have been disclosed yet.
	workspaceRoot := filepath.Dir(instanceRoot)
	wsRootState, _ := LoadState(workspaceRoot)

	// Check drift on existing managed files before overwriting.
	for _, mf := range existingState.ManagedFiles {
		drift, err := CheckDrift(mf)
		if err != nil {
			a.Reporter.DeferWarn("could not check drift for %s: %v", mf.Path, err)
			continue
		}
		if drift.Drifted() && !drift.FileRemoved {
			a.Reporter.DeferWarn("managed file %s has been modified outside niwa", mf.Path)
		}
	}

	var wsDisclosedNotices []string
	if wsRootState != nil {
		wsDisclosedNotices = wsRootState.DisclosedNotices
	}

	result, err := a.runPipeline(ctx, cfg, configDir, instanceRoot, now, &pipelineOpts{
		command:              "apply",
		existingState:        existingState,
		skipGlobal:           existingState.SkipGlobal,
		overlayURL:           existingState.OverlayURL,
		noOverlay:            existingState.NoOverlay,
		noWorktreeDelegation: existingState.NoWorktreeDelegation,
		configSourceURL:      a.ConfigSourceURL,
		disclosedNotices:     wsDisclosedNotices,
		reviewEnv:            a.ReviewInstance || existingState.isReviewInstance(),
		hookNiwa:             hookNiwa,
	})
	if err != nil {
		return err
	}

	// PRD R28: emit the lazy-conversion `note:` once per workspace.
	// `configConverted` is true only when EnsureConfigSnapshot actually
	// rotated a legacy `.git/` working tree into a snapshot during this
	// apply. The DisclosedNotices check ensures subsequent applies don't
	// re-emit; the append records the disclosure into the next save.
	if configConverted && !sliceContains(wsDisclosedNotices, noticeConfigConverted) {
		a.Reporter.Log("note: %s converted from working tree to snapshot. Edits to files the config source supplies will no longer persist; files the source does not supply are kept.", configDir)
		result.disclosedNotices = append(result.disclosedNotices, noticeConfigConverted)
	}

	// PRD R10: emit the rank-2 deprecation notice for the team config
	// once per workspace when the source resolves to the legacy
	// whole-repo layout.
	if teamConfigRank == 2 && !sliceContains(wsDisclosedNotices, NoticeIDRank2TeamConfig) {
		identifier := a.ConfigSourceURL
		if identifier == "" {
			identifier = configDir
		}
		childoutput.HideURL(ctx, identifier)
		EmitRank2Notice(NoticeIDRank2TeamConfig, childoutput.ShownURL(ctx, shownurl.Source(identifier)), a.Reporter)
		result.disclosedNotices = append(result.disclosedNotices, NoticeIDRank2TeamConfig)
	}

	// Pre-warm the workspace-declared marketplaces/plugins to disk on every apply
	// too, so a re-applied instance picks up newly declared plugins before its next
	// Claude session enumerates skills. Best-effort; see Create for the
	// rationale, and for why leave_user_config skips it. The pre-warm writes
	// the plugins' versions into the instance's settings.local.json, so that
	// file is watched across it and its new hash recorded below. It is watched
	// with no record of it too: that is how an instance whose record an earlier
	// apply dropped gets one again. A failure before the state is saved loses
	// the hash with the rest of the run.
	var prewarmed *ManagedFile
	if a.PrewarmDeclaredPlugins != nil && !result.leaveUserConfig {
		var watch *prewarmWatch
		if !a.SkipPluginInstall {
			watch = watchPrewarm(instanceRoot, existingState, result)
		}
		a.PrewarmDeclaredPlugins(ctx, instanceRoot, a.Reporter, a.SkipPluginInstall)
		prewarmed = watch.written()
	}

	// Emit `rotated <path>` to stderr for every managed file whose
	// SourceFingerprint changed against the previous state AND whose
	// change includes a vault source token flip. First-time
	// materializations (no prior state entry for the path) are NOT
	// rotations — they're the initial write of that file. See PRD
	// Rotation AC.
	emitRotatedFiles(existingState, result, a.Reporter.Writer())

	// The files provisioning recorded are not the pipeline's, so they are
	// carried rather than cleaned up below.
	carryProvisionedFiles(instanceRoot, existingState, result, prewarmed)

	// Clean up managed files from previous state that are no longer produced.
	a.cleanRemovedFiles(instanceRoot, existingState, result)

	// Clean up empty group directories for repos that were removed.
	a.cleanRemovedGroupDirs(existingState, result, instanceRoot)

	// Determine overlay fields for the final state. Convention discovery in
	// runPipeline returns the discovered URL/commit via pipelineResult; carry
	// those forward into the final SaveState. If not updated, preserve the
	// values from existingState. NoOverlay is never cleared by apply.
	finalOverlayURL := existingState.OverlayURL
	finalOverlayCommit := existingState.OverlayCommit
	if result.overlayURL != "" {
		finalOverlayURL = result.overlayURL
		finalOverlayCommit = result.overlayCommit
	}

	saveWorkspaceRootDisclosures(workspaceRoot, result.disclosedNotices)

	// Resolve the effective workspace name from the workspace-root init
	// state on every apply so a user-given override (set by
	// `niwa init <name>`) keeps surfacing through `niwa status` and
	// `niwa apply` output. wsRootState was loaded earlier; re-using it
	// avoids a second LoadState call.
	configName, err := EffectiveConfigName(wsRootState, cfg)
	if err != nil {
		return fmt.Errorf("resolving effective workspace name: %w", err)
	}

	// Claude trust is the last thing written before the state, for the same
	// reason as in Create: no failure may follow it except the save, which
	// undoes it. With leave_user_config on nothing is written or withdrawn,
	// and the recorded grants are carried forward.
	trust := carriedClaudeTrust(existingState)
	if !result.leaveUserConfig {
		trust = a.deliverClaudeTrust(instanceRoot, result.trustInstances, result.claudeTrustRepos, existingState)
	}
	result.warnings = append(result.warnings, trust.warnings...)
	result.warnings = append(result.warnings, a.rootTrustWarnings(instanceRoot, result.rootWorktreeHooks)...)

	// InstanceName comes from the on-disk instance directory, not from
	// configName or cfg.Workspace.Name. For numbered ("my-name-2") and
	// custom-suffix ("my-name-hotfix") instances, the suffix is part of
	// the instance identity; rewriting to either name string silently
	// corrupts that suffix. filepath.Base(instanceRoot) mirrors the
	// authority used by Create (where the instance directory is created
	// from the caller-supplied instanceName parameter) and keeps the
	// state file's InstanceName field aligned with the directory.
	state := &InstanceState{
		SchemaVersion:        SchemaVersion,
		ConfigName:           &configName,
		InstanceName:         filepath.Base(instanceRoot),
		InstanceNumber:       existingState.InstanceNumber,
		Root:                 instanceRoot,
		Created:              existingState.Created,
		LastApplied:          now,
		SkipGlobal:           existingState.SkipGlobal,
		NoOverlay:            existingState.NoOverlay,
		NoWorktreeDelegation: existingState.NoWorktreeDelegation,
		HookNiwa:             existingState.HookNiwa,
		ReviewInstance:       existingState.ReviewInstance,
		OverlayURL:           finalOverlayURL,
		OverlayCommit:        finalOverlayCommit,
		ManagedFiles:         result.managedFiles,
		Repos:                result.repoStates,
		Shadows:              result.shadows,
		AuthSources:          result.authSources,
		TrustKeys:            result.trustKeys,
		// The grants deliverClaudeTrust settled on: the existing ones carried,
		// new ones, or none once a withdrawal cleared them.
		ClaudeTrust:      trust.root,
		ClaudeTrustRepos: trust.repos,
		LeaveUserConfig:  result.leaveUserConfig,
		// Taken from this run's result, never from existingState: a posture
		// removed from the config must stop being recorded on the next apply.
		// The same holds for the approved servers and the default worktree
		// repo.
		ClaudePermissions:   result.claudePermissions,
		ApprovedMCPServers:  result.approvedMCPServers,
		DefaultWorktreeRepo: result.worktreeDefault,
	}

	if err := a.saveInstanceState(instanceRoot, state); err != nil {
		a.undoClaudeTrust(trust.undos)
		return fmt.Errorf("saving instance state: %w", err)
	}
	a.discloseOverlayTrust(workspaceRoot, result.trustFromOverlay, trust.wrote, trust.root, trust.repos)

	n := len(result.repoStates)
	if n == 1 {
		a.Reporter.Log("applied %s (1 repo)", filepath.Base(instanceRoot))
	} else {
		a.Reporter.Log("applied %s (%d repos)", filepath.Base(instanceRoot), n)
	}
	a.logSetupIncomplete(result.setupIncomplete)
	for _, w := range result.warnings {
		a.Reporter.DeferWarn("%s", w)
	}
	a.Reporter.FlushDeferred()

	// Same posture as Create: the record reaches the state file first, then the
	// failure reaches the user (R20).
	if len(result.blocked) > 0 {
		slices.SortFunc(result.blocked, func(x, y blockedClone) int { return strings.Compare(x.Dir, y.Dir) })
		return errors.Join(result.procedureErr, &FetchBlockedError{clones: result.blocked})
	}
	return result.procedureErr
}

// contextChainKey identifies one composed context chain inside an apply: one
// agent's documents in one repository's working tree. It is keyed by both
// because the chains are per-agent -- two agents compose different layers into
// different filenames in the same directory -- and the budget one of them
// declares must be sized from its own.
type contextChainKey struct {
	agent agent.Agent
	dir   string
}

// provisioningBundle builds one of the vault bundles provisioning resolves
// through (the workspace overlay, team and personal layers) with its
// providers wrapped in the run's store fallback. It is the only place
// apply.go may call resolve.BuildBundle, so no provisioning layer can
// miss the fallback; a test scans this file to hold that. Credential
// sync builds its provider elsewhere and stays unwrapped. CloseAll on
// the returned bundle closes the underlying providers.
func provisioningBundle(ctx context.Context, session *storefallback.Session, registry *vault.Registry, vaultCfg *config.VaultRegistry, label string) (*vault.Bundle, error) {
	bundle, err := resolve.BuildBundle(ctx, registry, vaultCfg, label)
	if err != nil {
		return nil, err
	}
	return bundle.Wrap(session.Wrap), nil
}

// renderUnwiredNotices writes the fallback notices runPipeline collected
// for a caller that left Notices nil: through the reporter when there is
// one, else straight to stderr. It writes nothing when the run needed no
// fallback.
func (a *Applier) renderUnwiredNotices(c *fallbacknotice.Collector) {
	text := c.RenderText()
	if text == "" {
		return
	}
	if a.Reporter != nil {
		fmt.Fprint(a.Reporter.Writer(), text)
		return
	}
	fmt.Fprint(os.Stderr, text)
}

// runPipeline executes the shared pipeline steps: discover repos, classify,
// clone, and install content. It returns the pipeline results without writing
// state.
func (a *Applier) runPipeline(ctx context.Context, cfg *config.WorkspaceConfig, configDir, instanceRoot string, now time.Time, opts *pipelineOpts) (*pipelineResult, error) {
	// Build a redactor for this apply invocation and attach it to ctx so
	// every secret.Errorf / Wrap call downstream scrubs resolved values
	// automatically.
	//
	// This is the first statement of the pipeline for a reason. It used to
	// sit next to the resolver stage, which is after the personal-overlay
	// pre-pass has already resolved the overlay's env — and those values
	// were therefore never registered. They merge into the effective config,
	// the later resolution pass skips them because they are already marked
	// resolved, and they are then materialized into the very working
	// directory setup scripts run in. So on any workspace using an overlay,
	// a class of secrets reached the script's cwd having never been seen by
	// the redactor. Constructing it here closes that: by the time setup
	// scripts run, the fragment set is the set of values materialized into
	// the repo working trees.
	//
	// A caller that runs children of its own outside the pipeline, as the
	// plugin installs of a collecting run are, gives the context a redactor
	// to have the same set for their output. No command does.
	redactor := secret.RedactorFrom(ctx)
	if redactor == nil {
		redactor = secret.NewRedactor()
		ctx = secret.WithRedactor(ctx, redactor)
	}

	// The run state lets a vault backend replay an earlier verdict on an
	// unreachable domain or a logged-out principal instead of failing the
	// same way again. The store-fallback session wraps the providers of
	// the three provisioning bundles below; its deferred Flush writes what
	// they resolved once the pipeline ends, on success and on every error
	// return alike. A store directory that can't be located comes back
	// empty, and the session reports that as an unwritable store when it
	// first needs one.
	ctx = vault.WithRunState(ctx)
	storeDir, _ := store.Dir()
	notices := a.Notices
	if notices == nil {
		// A caller that wired no collector would otherwise have stale
		// values served with nobody told. Collect them here and write
		// the rendering through the reporter once the run ends. This
		// defer is registered before Flush's, so it runs after Flush
		// and sees the store writes Flush couldn't make.
		notices = fallbacknotice.New(nil)
		defer a.renderUnwiredNotices(notices)
	}
	fallbackSession := storefallback.NewSession(storeDir, notices, nil)
	defer fallbackSession.Flush()

	// overlayDir is the local clone path of the overlay repo when one is active.
	// It is local to this pipeline run; downstream steps that need it receive it
	// as a function argument rather than reading it from the Applier.
	var overlayDir string

	var writtenFiles []string
	// recordWritten records the files written since it was last called
	// (CreateOptions.RecordAsWritten). It is called before each step that can
	// take long, so little time passes between a file's write and its record.
	recorded := 0
	recordWritten := func() error {
		if !opts.recordAsWritten {
			return nil
		}
		since := writtenFiles[recorded:]
		recorded = len(writtenFiles)
		if err := recordWrittenFiles(instanceRoot, since, now); err != nil {
			return err
		}
		return createStepHook(createStepRecorded)
	}
	var allWarnings []string
	// exemptPaths collects the paths this run refused to write because
	// something niwa did not write occupies them. cleanRemovedFiles consults
	// them: a refused path is by definition one this apply did not produce, so
	// without the exemption the deletion pass would remove the very file the
	// refusal promised to leave alone.
	var exemptPaths []string
	// contentExcludes collects, per repository working tree, the git-exclude
	// patterns the context documents written into it imply. The exclude call
	// runs in the materializer loop below, after every document has landed, so
	// the patterns are held here rather than applied where they are produced.
	contentExcludes := map[string][]string{}
	// plans accumulates every plan applied during this run. It is what the
	// bookkeeping steps read: Step 7 takes Managed and Sources off the applied
	// entries, the per-repo git-exclude call takes the patterns entries in that
	// repo implied, and the warnings join the pipeline's own.
	plans := &planRun{}
	// sourceTuples aggregates per-file source provenance across every
	// materializer call. The key is the absolute on-disk path of the
	// written file; the value is the ordered list of SourceEntry
	// tuples reported by the materializer that produced it. Used in
	// Step 7 below to populate ManagedFile.Sources and compute
	// SourceFingerprint. Files not recorded here (content files,
	// hook scripts, etc.) get empty Sources and an empty
	// SourceFingerprint, which is semantically "no upstream to
	// attribute" — drift for those files is pure content-hash drift.
	sourceTuples := map[string][]SourceEntry{}

	// Multi-org auth: read the local credential file once for the whole
	// pipeline. authEntries is consumed by every layer that builds a vault
	// bundle — the overlay (Step 0.6), the team config (Step 6), and the
	// personal global overlay (Step 6). The file lives at
	// ~/.config/niwa/provider-auth.toml (same directory that holds the
	// global config clone). When the file is absent, authEntries is nil
	// and every injection call is a no-op (single-org path unchanged).
	// newDisclosures collects one-time notice keys first shown during this run.
	// Returned in pipelineResult so callers can merge them into DisclosedNotices.
	var newDisclosures []string

	var authEntries []ProviderAuthEntry
	if niwaConfigDir, err := NiwaConfigDir(); err == nil {
		entries, err := LoadProviderAuth(niwaConfigDir)
		if err != nil {
			return nil, err
		}
		authEntries = entries
	}

	// I6 captures the syncSpec produced by Step 0.4 so the post-
	// overlay R9 check (Step 0.5/0.6) can re-run validation with the
	// workspace overlay's vault specs in scope. nil when the personal
	// overlay declares no anonymous [global.vault.provider] (and
	// therefore credential sync is inactive for this apply).
	var credentialSyncSpec *vault.ProviderSpec
	// I7 captures the credential-sync provider opened at Step 0.4 so
	// the credential pool's lazy vault loader can fetch from it on
	// file-miss Lookups. nil when credential sync is inactive.
	var credentialSyncLoader *vaultCredLoader

	// credentialPool is constructed AFTER Step 0.4 so the loader can
	// be wired in when credential sync is active. Declared here as a
	// forward-reference so apply.go's reads stay textually adjacent
	// to the pre-Step-0.3 authEntries load.
	var credentialPool *CredentialPool

	// Step 0.3: refresh the personal-overlay snapshot and parse niwa.toml.
	//
	// The snapshot refresh (formerly Step 2a) and the niwa.toml parse
	// (formerly between the redactor setup and the resolver stage) run
	// here as a single phase, in their original sync-then-parse order.
	// They are hoisted together so personal-overlay [global.vault.*]
	// declarations — which act as the implicit machine-identity
	// credential-sync source — are detectable before
	// injectProviderTokens runs against the workspace-overlay vault
	// registry. The sync-then-parse pairing is preserved verbatim:
	// EnsureConfigSnapshotWithStatus may swap the directory contents on
	// upstream drift, and the parse must observe the post-refresh
	// niwa.toml to keep AC-28 byte-identicality for users whose global
	// config tracks a remote.
	//
	// All inputs (a.GlobalConfigDir, opts.skipGlobal, a.GitHubClient,
	// a.Reporter, opts.disclosedNotices) are Applier or pipelineOpts
	// fields available from the start of runPipeline.
	//
	// Downstream consumers of globalOverride read it unchanged:
	//   - CheckVaultScopeAmbiguity (Step 3a region)
	//   - injectProviderTokens against globalOverride.Global.Vault
	//     (the personal-overlay leg; the team-config leg reads
	//     cfg.Vault and is not a globalOverride consumer)
	//   - resolve.BuildBundle for the personal-overlay vault registry
	//   - DetectShadows
	//   - resolve.ResolveGlobalOverride (vault resolver) and the
	//     workspace.ResolveGlobalOverride helper (per-workspace
	//     overlay flatten); both run on the resolved value
	//   - MergeGlobalOverride
	var globalOverride *config.GlobalConfigOverride
	if PersonalConfigDir(a.GlobalConfigDir, opts.skipGlobal) != "" {
		// Step 0.3a: sync the personal global config overlay snapshot.
		// This is the user's [global_config] repo (e.g. dangazineu/dot-niwa),
		// registered via `niwa config set global` — applied across ALL
		// workspaces on the machine. It is NOT the workspace's
		// auto-discovered overlay (<owner>/<repo>-overlay) that
		// PRD-config-source-discovery's rank-1/rank-2 model covers.
		//
		// The personal global config has its own file convention — see
		// GlobalConfigOverrideFile = "niwa.toml" below — that pre-dates
		// the workspace-config-sources discovery model.
		// EnsureGlobalConfigSnapshot passes an empty MarkerSet to skip
		// probing and clone the entire repo verbatim,
		// matching the pre-PR-#139 behaviour. Migrating this path into
		// the rank-1/rank-2 model is tracked separately; this PR is
		// scoped to the workspace overlay.
		a.Reporter.Status("syncing config...")
		fetcher, _ := a.GitHubClient.(FetchClient)
		converted, syncErr := EnsureGlobalConfigSnapshot(ctx, a.GlobalConfigDir, fetcher, a.Reporter)
		if syncErr != nil {
			a.Reporter.Warn("could not sync config: %v", syncErr)
			return nil, fmt.Errorf("syncing global config: %w", syncErr)
		}
		// PRD R28: emit the global-config conversion notice once per
		// workspace, gated on DisclosedNotices.
		if converted && !sliceContains(opts.disclosedNotices, noticeConfigConverted) {
			a.Reporter.Log("note: %s converted from working tree to snapshot. Edits to files the config source supplies will no longer persist; files the source does not supply are kept.", a.GlobalConfigDir)
			newDisclosures = append(newDisclosures, noticeConfigConverted)
		}

		// Step 0.3b: parse the (possibly just-refreshed) niwa.toml.
		overridePath := filepath.Join(a.GlobalConfigDir, GlobalConfigOverrideFile)
		data, readErr := tomlread.ReadFile(overridePath)
		if readErr == nil {
			parsed, parseErr := config.ParseGlobalConfigOverrideFrom(overridePath, data)
			if parseErr != nil {
				return nil, fmt.Errorf("parsing global config override: %w", parseErr)
			}
			for _, w := range parsed.Warnings {
				a.Reporter.Warn("%s", w)
			}
			globalOverride = parsed
		} else if !os.IsNotExist(readErr) {
			return nil, fmt.Errorf("reading global config override: %w", readErr)
		}
	}

	// Step 0.4: open the personal-overlay credential-sync vault
	// provider (machine-identity-vault-sync, PRD R9) when the personal
	// overlay declares an anonymous [global.vault.provider]. That
	// declaration is itself the opt-in: any anonymous personal-overlay
	// vault provider serves both URI-resolution AND credential-sync.
	// Named providers under [global.vault.providers.<name>] stay
	// URI-resolution-only and never become the credential-sync source.
	//
	// Two-stage R9 enforcement:
	//
	//  - Pre-overlay (here): scan the local file plus the global
	//    override's own vault specs for a (kind, project) collision
	//    with the credential-sync provider. Failing fast here saves
	//    one provider Open + Close on the conflict path.
	//  - Post-overlay (Step 0.6 region): re-run the check against
	//    the workspace overlay's vault specs once they are parsed.
	//
	// The bundle's lifetime is scoped to this apply via
	// `defer syncBundle.CloseAll()`.
	if globalOverride != nil {
		if syncSpec := pickCredentialSyncSpec(globalOverride.Global); syncSpec != nil {
			// Pre-overlay R9 BEFORE Build so a conflict short-circuits
			// without opening the provider.
			if err := validateCredentialSyncBootstrapPreOverlay(authEntries, globalOverride.Global.Vault, *syncSpec); err != nil {
				return nil, err
			}
			syncBundle, syncProvider, err := openCredentialSyncProvider(ctx, *syncSpec)
			if err != nil {
				return nil, err
			}
			defer syncBundle.CloseAll()
			credentialSyncSpec = syncSpec
			// SelfKind/SelfProject populate the loader's R9 dynamic guard
			// against self-lookup. injectProviderTokens later iterates
			// globalOverride.Global.Vault, which contains this spec; without
			// the guard, lookupVault would Resolve the credential-sync
			// provider for its own (kind, project) and feed it back via
			// authenticateEntry — the chicken-and-egg cycle.
			syncProject, _ := syncSpec.Config["project"].(string)
			credentialSyncLoader = &vaultCredLoader{
				Provider:     syncProvider,
				ProviderName: syncSpec.Name,
				PathPrefix:   CredentialSyncPathPrefix,
				SelfKind:     syncSpec.Kind,
				SelfProject:  syncProject,
			}
		}
	}

	// Now that the (optional) loader is built, construct the
	// credential pool. With credential sync active: pool joins file
	// + lazy vault (I7). Without it: file-only pool (I2 behavior).
	// Lookups append AuditRecord values the pool's AuditLog
	// accumulates for state-save (I3) and R12 stderr emission (I9).
	credentialPool = NewCredentialPool(authEntries, credentialSyncLoader)

	// Step 0.5: overlay sync and merge — determine and sync the workspace overlay.
	// This must run BEFORE discoverAllRepos so that the merged config (base +
	// overlay) feeds into discovery — overlay sources can then contribute repos.
	// Three branches based on NoOverlay and OverlayURL from instance state:
	//   1. NoOverlay=true  → skip entirely; overlayDir stays empty.
	//   2. OverlayURL set  → sync existing clone; hard error on sync failure.
	//   3. Neither         → attempt convention discovery from ConfigSourceURL.
	var pipelineOverlayURL string    // non-empty when overlay sync or discovery records the current URL
	var pipelineOverlayCommit string // non-empty when overlay sync or discovery records the HEAD SHA
	if !opts.noOverlay {
		switch {
		case opts.overlayURL != "":
			// Branch 2: OverlayURL was set in state — sync the existing clone.
			dir, dirErr := config.OverlayDir(opts.overlayURL)
			childoutput.HideURL(ctx, opts.overlayURL)
			shown := childoutput.ShownURL(ctx, shownurl.Source(opts.overlayURL))
			if dirErr != nil && shown != opts.overlayURL {
				return nil, fmt.Errorf("resolving overlay directory for %q", shown)
			}
			if dirErr != nil {
				return nil, fmt.Errorf("resolving overlay directory: %w", dirErr)
			}
			_, overlayRank, syncErr := a.cloneOrSync(ctx, opts.overlayURL, dir)
			if syncErr != nil {
				// Any sync failure is a hard error when OverlayURL is registered.
				return nil, fmt.Errorf("workspace overlay sync failed. Use --no-overlay to skip.")
			}
			// Sync succeeded. Check whether the overlay has advanced.
			sha, shaErr := a.headSHA(ctx, dir)
			if shaErr == nil {
				if opts.existingState != nil && opts.existingState.OverlayCommit != "" && sha != opts.existingState.OverlayCommit {
					a.Reporter.DeferWarn("workspace overlay has new commits since last apply (was %s, now %s)",
						opts.existingState.OverlayCommit[:min(7, len(opts.existingState.OverlayCommit))],
						sha[:min(7, len(sha))],
					)
				}
				pipelineOverlayURL = opts.overlayURL
				pipelineOverlayCommit = sha
			}
			overlayDir = dir
			// PRD R10: emit the one-time rank-2 deprecation notice
			// when the overlay snapshot resolves to the legacy
			// whole-repo layout. Gated on DisclosedNotices so the
			// notice fires once per workspace.
			if overlayRank == 2 && !sliceContains(opts.disclosedNotices, NoticeIDRank2Overlay) {
				EmitRank2Notice(NoticeIDRank2Overlay, shown, a.Reporter)
				newDisclosures = append(newDisclosures, NoticeIDRank2Overlay)
			}

		case opts.configSourceURL != "":
			// Branch 3: Convention discovery from ConfigSourceURL.
			conventionURL, ok := config.DeriveOverlayURL(opts.configSourceURL)
			if ok {
				dir, dirErr := config.OverlayDir(conventionURL)
				if dirErr == nil {
					wasCloneAttempt, overlayRank, cloneErr := a.cloneOrSync(ctx, conventionURL, dir)
					if cloneErr != nil {
						if wasCloneAttempt {
							// Fresh clone failed: overlay repo likely doesn't exist — skip silently.
							break
						}
						// Pull failed on a previously-cloned overlay: hard error.
						return nil, fmt.Errorf("workspace overlay sync failed. Use --no-overlay to skip.")
					}
					// Clone/sync succeeded. Record URL and commit to return via
					// pipelineResult; Apply() will write them in the final SaveState.
					sha, _ := a.headSHA(ctx, dir)
					pipelineOverlayURL = conventionURL
					pipelineOverlayCommit = sha
					overlayDir = dir
					if overlayRank == 2 && !sliceContains(opts.disclosedNotices, NoticeIDRank2Overlay) {
						EmitRank2Notice(NoticeIDRank2Overlay, conventionURL, a.Reporter)
						newDisclosures = append(newDisclosures, NoticeIDRank2Overlay)
					}
				}
			}
		}
	}

	// Step 0.6: Parse and merge the overlay config when overlayDir is set.
	// The merged config replaces cfg for all subsequent pipeline steps, including
	// discoverAllRepos, so overlay sources contribute repos to discovery.
	//
	// Vault resolution for the overlay's env happens here (per-layer isolation,
	// R23): the overlay's [vault.provider] resolves its own [env.secrets] before
	// the overlay is merged into the base config. This mirrors how the personal
	// overlay (global config) resolves its own secrets against its own provider
	// bundle before MergeGlobalOverride runs.
	var authorityOverlay *config.WorkspaceOverlay
	if overlayDir != "" {
		overlayTOML := filepath.Join(overlayDir, "workspace-overlay.toml")
		overlay, parseErr := config.ParseOverlay(overlayTOML)
		if parseErr != nil {
			if errors.Is(parseErr, os.ErrNotExist) {
				return nil, fmt.Errorf("workspace overlay is missing workspace-overlay.toml")
			}
			return nil, fmt.Errorf("parsing workspace overlay: %w", parseErr)
		}
		authorityOverlay = overlay

		// Inert [workspace] settings the overlay declares are announced here
		// rather than rejected: a stale overlay must keep applying, and the
		// author who wrote the stanza is the one who needs to hear that it
		// does nothing. Deferred so it survives the spinner.
		for _, w := range overlay.TombstoneWarnings() {
			a.Reporter.DeferWarn("%s", w)
		}

		// PRD R9 stage 2: post-overlay credential-sync chicken-and-egg
		// check. Stage 1 (Step 0.4) couldn't see the workspace overlay's
		// vault specs because the overlay wasn't parsed yet. Now that
		// it is, re-run the check against overlay.Vault. The deferred
		// syncBundle.CloseAll() from Step 0.4 fires cleanly on this
		// error path; no Resolve has run on the credential-sync provider.
		if credentialSyncSpec != nil {
			if err := validateCredentialSyncBootstrapPostOverlay(overlay.Vault, *credentialSyncSpec); err != nil {
				return nil, err
			}
		}

		// Inject machine-identity tokens into the overlay's [vault.provider]
		// before building its bundle. Without this, multi-org users whose
		// secrets live in the workspace overlay fall through to the CLI
		// session for that provider.
		if err := injectProviderTokens(ctx, credentialPool, overlay.Vault); err != nil {
			return nil, err
		}

		// Build the overlay's own vault bundle. A nil Vault field produces an
		// empty bundle, which is still valid — overlay env without vault:// refs
		// passes through unchanged; any vault:// ref without a declared provider
		// fails with a clear "provider not declared" error.
		overlayVaultBundle, bundleErr := provisioningBundle(ctx, fallbackSession, a.vaultRegistry, overlay.Vault, "workspace-overlay.toml")
		if bundleErr != nil {
			return nil, fmt.Errorf("building overlay vault bundle: %w", bundleErr)
		}
		defer overlayVaultBundle.CloseAll()

		// An overlay MCP server the base config also declares is dropped here,
		// before resolution, so its vault:// references are never looked up:
		// the base declaration is the one used, and a stale overlay entry
		// naming a key its provider no longer holds must not fail the apply.
		// MergeWorkspaceOverlay enforces base-wins as well; this step is what
		// keeps the dropped entry's secrets unasked and names it to the user.
		for _, name := range dropShadowedOverlayMCPServers(cfg.MCP, &overlay.MCP) {
			a.Reporter.DeferWarn("workspace overlay declares MCP server %q, which the workspace config already declares; the workspace config's declaration is used", name)
		}

		// Resolve the overlay's env (top-level and per-repo) and its surviving
		// MCP servers against the overlay's own vault bundle. Wrap in a
		// temporary WorkspaceConfig so ResolveWorkspace can be reused without
		// duplicating the resolution walker. overlay.Env, overlay.Repos and
		// overlay.MCP carry the same types as WorkspaceConfig fields, so direct
		// assignment works; the resolver deep-copies each before writing.
		tmpCfg := &config.WorkspaceConfig{
			Env:   overlay.Env,
			Repos: overlay.Repos,
			MCP:   overlay.MCP,
		}
		// Values that resolve here are secrets and pass through the
		// second, whole-config resolve untouched; values that do not
		// come back marked, and the marks are what stop that second
		// pass re-asking with the wrong bundle. See resolveOne's
		// already-marked guard.
		resolvedTmp, resolveErr := resolve.ResolveWorkspace(ctx, tmpCfg, resolve.ResolveOptions{
			TeamBundle: overlayVaultBundle,
		})
		if resolveErr != nil {
			return nil, fmt.Errorf("resolving overlay vault references: %w", resolveErr)
		}
		overlay.Env = resolvedTmp.Env
		overlay.Repos = resolvedTmp.Repos
		overlay.MCP = resolvedTmp.MCP

		mergedWS, mergeErr := MergeWorkspaceOverlay(cfg, overlay, overlayDir)
		if mergeErr != nil {
			return nil, fmt.Errorf("merging workspace overlay: %w", mergeErr)
		}
		cfg = mergedWS
	}

	// Authority problems in any of the three layers (an invalid value, an
	// unknown [authority] key, a name this niwa doesn't know, an overlay
	// roles table) are warnings here and never fail the apply: apply is how
	// a workspace pulls the fix. Dispatch and the authority commands refuse
	// on the same problems. MergeWorkspaceOverlay leaves the base
	// [authority] table as it was, so cfg still carries it.
	for _, w := range config.AuthorityWarnings(cfg, authorityOverlay, a.authorityMachineConfig()) {
		a.Reporter.DeferWarn("%s", w)
	}

	// Gate policy problems are reported the same way: an invalid [gate]
	// value, an unknown key, or an overlay value that would widen and is
	// dropped. A workspace with no [gate] table gets no line here (see
	// GateWarnings); the built-in floor stands for it. The gate itself treats a policy it can't load as a failure for any
	// command that could be gated; apply only warns. MergeWorkspaceOverlay
	// leaves the base [gate] table as it was.
	for _, w := range config.GateWarnings(cfg, authorityOverlay, a.authorityMachineConfig()) {
		a.Reporter.DeferWarn("%s", w)
	}

	// Step 1: Discover repos from all sources (base + overlay after merge).
	// An overlay repo (e.g. <workspace>-overlay) picked up by org auto-scan
	// is treated as a normal workspace repo here. Do not re-introduce a
	// filter at this step — issue #137 deliberately removed one because it
	// conflated two distinct concerns: the canonical overlay config (read
	// from OverlayDir(overlayURL) in Step 0.6) and the workspace working
	// copy (a regular cloned repo under the instance root). A working copy
	// never affects apply until it is pushed and re-synced into the XDG
	// snapshot.
	allRepos, err := a.discoverAllRepos(ctx, cfg.Sources)
	if err != nil {
		return nil, err
	}

	// Step 2: Classify repos into groups.
	classified, classifyWarnings, err := Classify(allRepos, cfg.Groups)
	if err != nil {
		return nil, fmt.Errorf("classifying repos: %w", err)
	}
	allWarnings = append(allWarnings, classifyWarnings...)

	// Step 2.1: Inject explicit repos (url + group set, not from sources).
	classified, explicitWarnings, err := InjectExplicitRepos(classified, cfg.Repos, cfg.Groups)
	if err != nil {
		return nil, err
	}
	allWarnings = append(allWarnings, explicitWarnings...)

	// A run limited to some repositories needs each of them classified.
	if opts.onlyRepos != nil {
		for name := range opts.onlyRepos {
			if !slices.ContainsFunc(classified, func(cr ClassifiedRepo) bool { return cr.Repo.Name == name }) {
				return nil, fmt.Errorf("repository %s isn't in the workspace configuration", name)
			}
		}
	}

	// The repository list is known once classification is done; a progress
	// sink hears it before any clone starts. A limited run names only the
	// repositories it clones.
	if opts.progress != nil {
		names := make([]string, 0, len(classified))
		for _, cr := range classified {
			if opts.onlyRepos == nil || opts.onlyRepos[cr.Repo.Name] {
				names = append(names, cr.Repo.Name)
			}
		}
		opts.progress.Repos(names)
	}

	// Step 2.5: Warn about unknown repo names in [repos] overrides.
	discoveredNames := make([]string, len(allRepos))
	for i, r := range allRepos {
		discoveredNames[i] = r.Name
	}
	known := KnownRepoNames(cfg, discoveredNames)
	allWarnings = append(allWarnings, WarnUnknownRepos(cfg, known)...)
	// cfg here and effectiveCfg where the value is recorded carry the same
	// [workspace] table: the overlay merge never assigns it.
	if w := warnUnknownWorktreeDefault(cfg.Workspace.DefaultWorktreeRepo, classified); w != "" {
		allWarnings = append(allWarnings, w)
	}

	// (Step 2a — sync of the personal-overlay snapshot — moved to Step
	// 0.3a, alongside the niwa.toml parse at Step 0.3b. The hoist
	// preserves the original sync-then-parse pairing while making
	// globalOverride available before the workspace-overlay sync at
	// Step 0.5 and the workspace-overlay token injection at Step 0.6.)

	// Steps 3a–3c: Run the vault resolver stage against BOTH team (ws)
	// and personal (overlay) layers before the merge. The resolver
	// must run before merge so that each layer's provider bundle is
	// built from its own [vault] block only (file-local scoping, D-6
	// in the vault-integration design). Resolving post-merge would
	// flatten provider declarations and make R12 collision detection
	// impossible.
	//
	// The personal-overlay globalOverride was parsed earlier at Step
	// 0.3 so personal-overlay [global.vault.provider] declarations are
	// detectable before the workspace-overlay's injectProviderTokens
	// runs at Step 0.6.
	//
	// cfg remains the original for per-instance reads; effectiveCfg
	// carries the merge.
	effectiveCfg := cfg

	// (The redactor is built at the top of runPipeline — see the comment
	// there for why it cannot be built here.)

	// R5 enforcement: a workspace with more than one [[sources]] block
	// AND an active personal overlay must declare [workspace].vault_scope
	// to disambiguate which [workspaces.<scope>] block applies. Single-
	// source or zero-source workspaces are unaffected. Runs before the
	// resolver builds bundles so we fail fast without issuing provider
	// RPCs.
	if err := CheckVaultScopeAmbiguity(cfg, globalOverride); err != nil {
		return nil, err
	}

	// Multi-org auth: inject machine-identity tokens into the team config
	// and personal global overlay vault registries via the credential
	// pool. The pool was constructed at the top of runPipeline so the
	// overlay layer (Step 0.6) could see it; per-Lookup AuditRecord
	// values land in the pool's audit log for downstream consumers.
	if err := injectProviderTokens(ctx, credentialPool, cfg.Vault); err != nil {
		return nil, err
	}
	if globalOverride != nil {
		if err := injectProviderTokens(ctx, credentialPool, globalOverride.Global.Vault); err != nil {
			return nil, err
		}
	}

	// PRD R13.1 / AC-16: emit ONE aggregated warning per unique
	// vault provider seen unreachable during this apply, regardless
	// of how many (kind, project) pairs against that provider went
	// silent. PRD wording: "personal vault provider <name>
	// unreachable; falling back to local-file and cli-session
	// credentials." — name is the bare provider identifier (no
	// `vault:` prefix, but with anonymous-rendering when ProviderName
	// is "").
	//
	// The warning fires AFTER all three injectProviderTokens calls
	// and BEFORE the team / personal-overlay BuildBundle so even
	// an R13.2 path (no fallback → BuildBundle's universal-auth
	// failure → apply exits non-zero) still produces the warning
	// per AC-17.
	emittedProviders := map[string]struct{}{}
	for _, vue := range credentialPool.VaultUnreachableObservations() {
		if _, seen := emittedProviders[vue.ProviderName]; seen {
			continue
		}
		emittedProviders[vue.ProviderName] = struct{}{}
		nameForWarning := vue.ProviderName
		if nameForWarning == "" {
			nameForWarning = "(anonymous)"
		}
		a.Reporter.Warn(
			"personal vault provider %s unreachable; falling back to local-file and cli-session credentials.",
			nameForWarning,
		)
	}

	// PRD R12 / AC-13 / AC-14 / AC-15: emit one apply-time stderr
	// "auth:" line per (kind, project) pair sourced from the vault,
	// plus one fallback line per pair where local-file overrides
	// vault. cli-session and pure-local-file rows are silent. The
	// emit happens AFTER the R13.1 warning so users see the
	// unreachable warning first, then the per-pair audit lines for
	// pairs that did resolve.
	credentialPool.AuditLog().EmitR12Lines(a.Reporter)

	// Build provider bundles from each layer independently. Bundle
	// lifetime is scoped to this apply: defer CloseAll so providers
	// shut down cleanly even on error paths. The providers themselves
	// keep nothing on disk; what these bundles resolve reaches the store
	// of last-resolved values only through fallbackSession's Flush.
	teamBundle, err := provisioningBundle(ctx, fallbackSession, a.vaultRegistry, cfg.Vault, "workspace config")
	if err != nil {
		return nil, err
	}
	defer teamBundle.CloseAll()

	// BuildBundle is a safe no-op for a nil config.VaultRegistry, so
	// we always call it regardless of whether globalOverride is
	// present; that keeps the defer and the R12 check uniform.
	var overlayRegistry *config.VaultRegistry
	if globalOverride != nil {
		overlayRegistry = globalOverride.Global.Vault
	}
	personalBundle, err := provisioningBundle(ctx, fallbackSession, a.vaultRegistry, overlayRegistry, "global overlay")
	if err != nil {
		return nil, err
	}
	defer personalBundle.CloseAll()

	// Provider-level shadow detection (informational). Fires BEFORE
	// the R12 hard error so the user sees the shadow diagnostic
	// even though apply will fail on the collision. The
	// CheckProviderNameCollision call below is the enforcement; this
	// call only emits stderr. The shadow record itself is synthesized
	// at a higher layer (pipelineResult.shadows) from
	// DetectShadows; vault.ProviderShadow is not persisted as a
	// workspace.Shadow today because the pipeline rejects the apply
	// before it could reach SaveState.
	providerShadows := vault.DetectProviderShadows(teamBundle, personalBundle)
	if len(providerShadows) > 0 && !sliceContains(opts.disclosedNotices, noticeProviderShadow) {
		for _, sh := range providerShadows {
			label := sh.Name
			if label == "" {
				label = "(anonymous)"
			}
			a.Reporter.Defer("shadowed provider %q [personal-overlay shadows team: team=%s, personal=%s]",
				label, "workspace.toml", "niwa.toml")
		}
		newDisclosures = append(newDisclosures, noticeProviderShadow)
	}

	// R12 enforcement: personal overlay MUST NOT redeclare any
	// provider name present in the team bundle. This is checked
	// here (not in the resolver) because only this call site has
	// both bundles in scope.
	if err := resolve.CheckProviderNameCollision(teamBundle, personalBundle); err != nil {
		return nil, err
	}

	// R14/R30 enforcement: a workspace config repo with a public
	// GitHub remote MUST NOT carry plaintext values in its *.secrets
	// tables. The guardrail takes the pre-resolve cfg on purpose —
	// the resolver auto-wraps plaintext secrets-table values into
	// secret.Value (so downstream redaction/mode-0o600/Error wrapping
	// still apply even under --allow-plaintext-secrets), which means
	// the post-resolve cfg no longer distinguishes "was plaintext" from
	// "was a vault ref". The original cfg still has Plain populated
	// for plaintext entries and Secret populated only for vault-resolved
	// ones, which is exactly the signal the guardrail reads. Its last
	// argument is true only for apply: create has the same flag, but reset,
	// dispatch and others build an instance through it and don't.
	if err := guardrail.CheckGitHubPublicRemoteSecrets(ctx, configDir, cfg, a.AllowPlaintextSecrets, a.Reporter.Writer(), opts.command == "apply"); err != nil {
		return nil, err
	}

	// Env/files/settings shadow detection. Pure function over the
	// parsed team config and the parsed (pre-resolve) overlay so no
	// vault calls are needed. Emitted to stderr immediately so the
	// user sees the override-visibility hints during apply; also
	// collected for persistence into InstanceState.Shadows below.
	var pipelineShadows []Shadow
	if globalOverride != nil {
		pipelineShadows = DetectShadows(cfg, globalOverride)
		for _, sh := range pipelineShadows {
			a.Reporter.Defer("shadowed %s %q [personal-overlay shadows team: team=%s, personal=%s]",
				sh.Kind, sh.Name, sh.TeamSource, sh.PersonalSource)
		}
	}

	// Resolve the team workspace config and merge the personal overlay via
	// the shared helper. The same helper drives applyContentToWorktree in
	// internal/cli/session_lifecycle_cmd.go so the two apply paths cannot
	// drift on "what does an effective WorkspaceConfig look like after
	// personal overlay resolution"; see effective_config.go for the
	// drift-invariant rationale.
	//
	// globalEnvExamplePolicy is the resolved personal/global .env.example
	// failure policy for the active workspace, threaded into the materialize
	// context so the pre-pass can consult the global category rung. It stays
	// nil when no global override is loaded (skipGlobal or no niwa.toml), which
	// the resolver treats as "no global rung".
	//
	// The host-local env layer rides on the effective config so every
	// materializer applies it last. Each of its keys is reported with the
	// layer it won over, the same value-free way as the shadows above.
	hostEnv, err := a.hostEnv()
	if err != nil {
		return nil, err
	}
	if hostEnv != nil {
		var personal *config.GlobalOverride
		if globalOverride != nil {
			flat := ResolveGlobalOverride(globalOverride, cfg.Workspace.Name)
			personal = &flat
		}
		for _, o := range HostEnvOverrides(cfg, personal, hostEnv) {
			a.Reporter.Defer("%s", o.Line())
		}
	}
	effectiveCfg, globalEnvExamplePolicy, globalEnvOutput, err := ResolveAndMergeEffectiveConfig(
		ctx, cfg, globalOverride, teamBundle, personalBundle,
		EffectiveConfigOptions{
			GlobalConfigDir: a.GlobalConfigDir,
			Stderr:          a.Reporter.Writer(),
			Keys:            a.Keys,
			HostEnv:         hostEnv,
		},
	)
	if err != nil {
		return nil, err
	}
	if opts.withholdTrust {
		effectiveCfg = withTrustWithheld(effectiveCfg)
	}

	// Post-merge required/recommended enforcement. This is the single
	// place fatality is decided: the resolver marks shortfalls rather
	// than failing, and only a required key that a reachable provider
	// does not hold stops the apply here.
	if err := checkRequiredKeys(effectiveCfg, a.Reporter.Writer()); err != nil {
		return nil, err
	}

	// Strict mode reads the same picture immediately afterwards: whatever
	// checkRequiredKeys tolerated is fatal here when the operator asked for
	// fail-on-shortfall. It runs after, not instead: the strict-when-reachable
	// error above says which provider was asked and stays the better message
	// when both would fire.
	// A review instance gets no workspace env off its allowlist, so a key off
	// it is absent by design and never counts as a shortfall.
	if a.StrictSecrets {
		if err := strictShortfallError(a.Keys, opts.reviewEnv); err != nil {
			return nil, err
		}
	}

	// Step 2.9: Restore any host mirror the workspace's clones borrow from
	// before its repository's clone is made, fetched or read, so a deleted
	// mirror is back in place before a command depends on it, and seed the
	// mirror of each repo whose new clone is to borrow and has none yet. Each
	// repository waits only for its own mirror: the work is planned here and
	// runs alongside the clones in step 3. A limited run clones only its own
	// repositories, so it prepares only their mirrors.
	cloning := classified
	if opts.onlyRepos != nil {
		cloning = nil
		for _, cr := range classified {
			if opts.onlyRepos[cr.Repo.Name] {
				cloning = append(cloning, cr)
			}
		}
		if err := checkRetryTargets(instanceRoot, cloning); err != nil {
			return nil, err
		}
	}
	// A repository is reported started when niwa first fetches it: when its
	// host mirror is checked or seeded, which is where a new clone's network
	// transfer happens, or else when its clone starts. announced holds the
	// ones reported before the clone loop, which then doesn't report them
	// again. Both call repoStarted from this goroutine only.
	announced := map[string]bool{}
	var repoStarted func(name string)
	if opts.progress != nil {
		repoStarted = func(name string) {
			if announced[name] {
				return
			}
			announced[name] = true
			opts.progress.RepoStarted(name)
		}
	}
	// Each repository's mirror work is planned here and run alongside the
	// clones below: a repository's clone starts when its own mirror is ready,
	// so its finish is reported then, not once every mirror is
	// (tsukumogami/niwa#880).
	//
	// The clone URLs' user names and passwords are registered before any of it: a
	// clone keeps its URL, so a later child, such as a setup script, can print
	// one too.
	for _, cr := range classified {
		childoutput.HideURL(ctx, RepoCloneURL(effectiveCfg, cr.Repo.Name, cr.Repo.SSHURL, cr.Repo.CloneURL))
	}
	mirrors := a.planMirrors(effectiveCfg, cloning, instanceRoot, opts.command)
	if mirrors != nil && repoStarted != nil {
		for _, t := range mirrors.tasks {
			repoStarted(t.repo.ID)
		}
	}

	// Step 3: Create group directories and clone repos concurrently.
	//
	// Group directory creation runs sequentially (fast local I/O; repos in the
	// same group share a dir, so deduplication would be needed if parallelized).
	// Cloning then runs via a bounded worker pool — see cloneWorker for the
	// concurrency model. Both channels must be buffered to len(classified), not
	// to cloneWorkers: workers must always be able to send without blocking so
	// the cancel-then-drain path in the orchestrator cannot deadlock.
	//
	// If a partially-written .git dir survives a killed niwa apply, the next
	// apply will attempt git fetch on it via SyncRepo. Remove the affected repo
	// directory and re-run apply to recover. A clone that fails, or that another
	// repository's failure cancels, is cleared below.
	repoStates := map[string]RepoState{}
	// failed is what a keepGoing run records about each clone that failed;
	// failedNames holds the same names for repoSteps below.
	var failed []RepoFailure
	var blocked []blockedClone
	failedNames := map[string]bool{}
	for _, cr := range classified {
		groupDir := filepath.Join(instanceRoot, cr.Group)
		done := opts.writes.beginDir(groupDir)
		err := os.MkdirAll(groupDir, 0o755)
		done()
		if err != nil {
			return nil, fmt.Errorf("creating group directory %s: %w", groupDir, err)
		}
	}

	{
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()

		total := len(cloning)
		jobs := make(chan cloneJob, total)
		// An announcing job sends a started message before its result, so
		// the buffer holds two messages per job and no worker ever blocks.
		resultsCap := total
		if opts.progress != nil {
			resultsCap = 2 * total
		}
		results := make(chan cloneResult, resultsCap)

		workers := a.CloneWorkers
		if workers <= 0 {
			workers = cloneWorkers
		}
		workers = min(workers, total)
		for range workers {
			go a.cloneWorker(ctx, jobs, results)
		}
		newJob := func(cr ClassifiedRepo, borrow borrowChoice) cloneJob {
			groupDir := filepath.Join(instanceRoot, cr.Group)
			targetDir := filepath.Join(groupDir, cr.Repo.Name)
			return cloneJob{
				cr:            cr,
				cloneURL:      RepoCloneURL(effectiveCfg, cr.Repo.Name, cr.Repo.SSHURL, cr.Repo.CloneURL),
				branch:        RepoCloneBranch(effectiveCfg, cr.Repo.Name),
				targetDir:     targetDir,
				defaultBranch: DefaultBranch(effectiveCfg, cr.Repo.Name),
				noPull:        a.NoPull,
				borrow:        borrow,
				gone:          a.goneFromMirrorOf(instanceRoot, cr.Repo.Name),
				announce:      opts.progress != nil,
			}
		}
		// A repository with mirror work is queued when its task ends, with
		// the borrow choice the task made; every other one is queued now.
		// jobs is closed once every repository is queued. next reads the
		// next clone result, queueing each repository whose mirror task ends
		// while it waits, all from this goroutine, so mirrors.finish's
		// reporting stays here too. Once the run has failed, a task's result
		// is neither recorded nor reported: its clone is queued only to be
		// cut short by the cancelled ctx and drained below.
		var mirrorResults chan mirrorDone
		waiting := map[string][]ClassifiedRepo{}
		if mirrors != nil && len(mirrors.tasks) > 0 {
			mirrorResults = make(chan mirrorDone, len(mirrors.tasks))
			for _, t := range mirrors.tasks {
				waiting[t.repo.ID] = nil
			}
		}
		queued := 0
		queue := func(cr ClassifiedRepo, borrow borrowChoice) {
			jobs <- newJob(cr, borrow)
			queued++
			if queued == total {
				close(jobs)
			}
		}
		if total == 0 {
			close(jobs)
		}
		for _, cr := range cloning {
			if list, ok := waiting[cr.Repo.Name]; ok {
				waiting[cr.Repo.Name] = append(list, cr)
				continue
			}
			var borrow borrowChoice
			if mirrors != nil {
				borrow = mirrors.choices[cr.Repo.Name]
			}
			queue(cr, borrow)
		}
		if mirrorResults != nil {
			for _, t := range mirrors.tasks {
				go func() { mirrorResults <- mirrors.run(ctx, t) }()
			}
		}
		var cloneErr error
		next := func() cloneResult {
			for {
				select {
				case d := <-mirrorResults:
					var borrow borrowChoice
					if cloneErr == nil {
						borrow = mirrors.finish(d)
					}
					for _, cr := range waiting[d.task.repo.ID] {
						queue(cr, borrow)
					}
					delete(waiting, d.task.repo.ID)
				case r := <-results:
					return r
				}
			}
		}

		a.Reporter.Status(fmt.Sprintf("cloning repos... (0/%d done)", total))
		for done := 0; done < total; done++ {
			r := next()
			// A started message isn't a result: report it, unless the
			// mirror step already did, and read on.
			for opts.progress != nil && r.started {
				if cloneErr == nil {
					repoStarted(r.name)
				}
				r = next()
			}
			if r.err != nil {
				r.target.clear(r.targetDir)
			}
			if opts.cloneTargets != nil && (r.err == nil || checkStillFresh(r.targetDir) != nil) {
				// A failed clone is recorded only when something is left, so
				// the restore tries once more. A directory that is clear
				// already isn't the run's to clear again: what appears there
				// later isn't niwa's.
				opts.cloneTargets[r.targetDir] = r.target
			}
			if r.err != nil && opts.keepGoing && ctx.Err() == nil {
				// The failure is this repository's result, not the run's: the
				// other clones go on, and the per-repository steps skip it.
				// Nothing here cancels ctx, so an error on it means the caller
				// cancelled the run: then the clone error ends the run below,
				// as it does without keepGoing, rather than counting every
				// clone the cancellation cut short as a failed repository.
				repoStates[r.name] = RepoState{URL: r.cloneURL, Cloned: false}
				reason, detail := classifyCloneFailure(r.err)
				failed = append(failed, RepoFailure{Name: r.name, Reason: reason, Detail: detail})
				failedNames[r.name] = true
				if opts.progress != nil {
					opts.progress.RepoFinished(r.name, OutcomeFailed, reason, detail)
				}
				a.Reporter.Status(fmt.Sprintf("cloning repos... (%d/%d done)", done+1, total))
				continue
			}
			if r.err != nil && cloneErr == nil {
				cloneErr = fmt.Errorf("cloning repo %s: %w", r.name, r.err)
				cancel()
			}
			// A deleted ref is named even when another repo's clone has failed
			// the run by now.
			for _, ref := range r.dropped {
				a.Reporter.Log("%s", droppedRefLine(r.name, ref))
			}
			if cloneErr == nil {
				if r.retries > 0 {
					a.Reporter.DeferWarn("cloned %s after %d transient failure(s)", r.name, r.retries)
				}
				if r.fallback != "" {
					line := fallbackWarning(r.name, r.fallback)
					a.Reporter.Warn("%s", line)
					if a.BorrowNotices != nil {
						*a.BorrowNotices = append(*a.BorrowNotices, line)
					}
				}
				if r.blocked != nil {
					blocked = append(blocked, *r.blocked)
				}
				if r.syncWarn != "" {
					a.Reporter.DeferWarn("%s", r.syncWarn)
				}
				repoStates[r.name] = RepoState{
					URL:    r.cloneURL,
					Cloned: r.cloned || repoAlreadyCloned(r.targetDir),
				}
				if opts.progress != nil {
					opts.progress.RepoFinished(r.name, OutcomeCloned, "", "")
				}
				if opts.command == "create" {
					if hookErr := createStepHook(createStepClone); hookErr != nil {
						cloneErr = hookErr
						cancel()
					}
				}
			}
			a.Reporter.Status(fmt.Sprintf("cloning repos... (%d/%d done)", done+1, total))
		}
		if cloneErr != nil {
			return nil, cloneErr
		}
	}

	// classified is every repository the configuration names; repoSteps is
	// the ones whose clone is on disk. The instance-level steps read
	// classified: the root context documents, the repo index, the managed
	// marketplaces and the group content, so an instance missing a clone has
	// the same instance-level files as a full success. Every per-repository
	// loop reads repoSteps: repo content, plugin skills, payloads,
	// materializers and the git exclude, trust, setup scripts and the
	// worktree refresh. The two are the same slice unless keepGoing recorded
	// a failed clone. A marketplace that names a failed repository therefore
	// resolves to a path with nothing there, which is what it finds when a
	// repository is missing on any apply.
	// TestRunPipeline_PerRepositoryLoopsRangeOverRepoSteps fails when a loop
	// after this point ranges over classified for anything but the narrowing
	// below, the repo index or the group content. A run limited by onlyRepos
	// narrows repoSteps to its own repositories that cloned, so no
	// per-repository step touches the others.
	repoSteps := classified
	if len(failedNames) > 0 || opts.onlyRepos != nil {
		repoSteps = make([]ClassifiedRepo, 0, len(classified))
		for _, cr := range classified {
			if !failedNames[cr.Repo.Name] && (opts.onlyRepos == nil || opts.onlyRepos[cr.Repo.Name]) {
				repoSteps = append(repoSteps, cr)
			}
		}
	}

	// The entries every repository needs come before anything is written into
	// one, so a run that fails further on leaves the repositories it never
	// reached covered too. A failure isn't this step's to report: whatever
	// writes a value makes its own entry first and stops, and the call after
	// the materializers warns.
	for _, cr := range repoSteps {
		_ = gitexclude.EnsureRepoExclude(ctx, filepath.Join(instanceRoot, cr.Group, cr.Repo.Name))
	}

	// Every clone is done; what follows installs content.
	if opts.progress != nil {
		opts.progress.StepFinished(StepClone, true)
		opts.progress.StepStarted(StepContent)
	}

	// Step 4: Install the instance-root context document, for every agent.
	//
	// Every enumerated agent's plan is produced on every apply, here and at each
	// level below. There is no agent choice at create or apply time: an agent
	// that receives the document gets it, one that does not gets nothing, and
	// which is which is the declaration table's answer rather than a flag's. A
	// workspace prepared for one agent is prepared for the other at the same
	// time, so switching between them needs no re-apply.
	// The documents the root context document points at are resolved before it
	// is written, not after. Their own files land further down, at step 4.5 and
	// step 5c, in the order the @import lines need -- but an agent with no
	// import mechanism reads a reference as nothing at all, so the layers have
	// to be in hand here for the producer that folds them in.
	globalLayerDir := PersonalConfigDir(a.GlobalConfigDir, opts.skipGlobal)
	rootImports, err := InstanceRootImportedLayers(effectiveCfg, classified, overlayDir, globalLayerDir)
	if err != nil {
		return nil, fmt.Errorf("resolving instance-root context layers: %w", err)
	}

	for _, ag := range agent.All() {
		done := opts.writes.begin(filepath.Join(instanceRoot, ag.RootContextFileName()))
		wsFiles, wsWarnings, err := InstallWorkspaceContent(effectiveCfg, configDir, instanceRoot, ag, rootImports)
		done()
		if err != nil {
			return nil, fmt.Errorf("installing workspace content: %w", err)
		}
		writtenFiles = append(writtenFiles, wsFiles...)
		allWarnings = append(allWarnings, wsWarnings...)
	}
	if err := recordWritten(); err != nil {
		return nil, err
	}

	// Build repo name -> on-disk path index (used by marketplace resolution
	// and materializers).
	repoIndex := make(map[string]string, len(classified))
	for _, cr := range classified {
		repoIndex[cr.Repo.Name] = filepath.Join(instanceRoot, cr.Group, cr.Repo.Name)
	}

	// Step 4.4: Bring the workspace's managed copy of each repo: marketplace
	// to its configured ref, and resolve those marketplaces against it rather
	// than this instance's clone (see marketplace_clone.go). Every marketplace
	// consumer below reads marketplaceIndex, so the settings, the plugin skill
	// delivery and the global registry all name the same directory. Only a
	// multi-instance workspace has a root to keep the copies in (see
	// instanceMarketplaceIndex); a single-instance layout keeps its clones.
	workspaceRoot := filepath.Dir(instanceRoot)
	if a.syncMarketplaces != nil && workspaceRootHoldsState(workspaceRoot) {
		managed, managedWarnings := managedMarketplaces(effectiveCfg, classified)
		allWarnings = append(allWarnings, managedWarnings...)
		allWarnings = append(allWarnings, a.syncMarketplaces(ctx, workspaceRoot, managed)...)
	}
	marketplaceIndex := instanceMarketplaceIndex(instanceRoot, repoIndex)

	// Step 4.5: Install workspace-root context and settings.
	// Context file uses @import for level-scoped visibility.
	// Settings uses settings.json (not .local) since instance root is non-git.

	// Workspace context must be installed first so @workspace-context.md is
	// present in CLAUDE.md before overlay and global imports are injected.
	// This ensures the three-way ordering (@workspace-context.md →
	// @CLAUDE.overlay.md → @CLAUDE.global.md) is established on first apply.
	// The context, overlay and global installs each write their own document,
	// the rules file that imports it, and the root document an older niwa put
	// the import in.
	rulesPath := filepath.Join(instanceRoot, workspaceRulesFile)
	legacyRootPath := agentplan.LegacyRootContextPath(instanceRoot)
	done := opts.writes.begin(filepath.Join(instanceRoot, workspaceContextFile), rulesPath, legacyRootPath)
	ctxFiles, err := InstallWorkspaceContext(effectiveCfg, classified, instanceRoot)
	done()
	if err != nil {
		return nil, fmt.Errorf("installing workspace context: %w", err)
	}
	writtenFiles = append(writtenFiles, ctxFiles...)

	// Overlay CLAUDE.overlay.md is injected after @workspace-context.md
	// (now present) so that @CLAUDE.global.md (added at step 5c) ends up
	// after both — completing the required import order.
	if overlayDir != "" {
		done := opts.writes.begin(filepath.Join(instanceRoot, overlayClaudeFile), rulesPath, legacyRootPath)
		overlayCtxPath, overlayCtxErr := InstallOverlayClaudeContent(overlayDir, instanceRoot)
		done()
		if overlayCtxErr != nil {
			return nil, fmt.Errorf("installing overlay claude content: %w", overlayCtxErr)
		}
		if overlayCtxPath != "" {
			writtenFiles = append(writtenFiles, overlayCtxPath)
		}
	}

	// Decide the worktree-delegation integration ONCE per apply (design
	// Decisions 4 & 6), before the first settings document is written, then
	// thread it into the instance root's settings and every repo's
	// SettingsMaterializer below. The instance root needs it because a session
	// launched there reads only the instance root's settings. Hook and deny are
	// mutually exclusive; the materializer writes one based on Supported.
	//
	// The probe result comes from the caller when it already holds one
	// (a.Harness), so the workspace root and every instance a command touches
	// agree; otherwise it runs here, once.
	//
	// Gated on the init-time opt-out (Issue 6, design Decision 5): when
	// `niwa init --no-worktree-delegation` set InstanceState.NoWorktreeDelegation,
	// skip the entire block — no probe here, no hook, no deny, no disclosure.
	// (A caller that also writes the workspace root may already have probed.)
	// worktreeDelegation stays nil, so neither the instance root nor any repo
	// gets the hook or the deny entries. The opt-out is reversible: re-running
	// init without the flag clears the state field, and the next apply
	// re-enters this block and installs the integration.
	var worktreeDelegation *WorktreeDelegation
	if !opts.noWorktreeDelegation {
		harness := a.Harness
		if harness == nil {
			probed := ProbeHarness(ctx)
			harness = &probed
		}
		var niwaPathErr error
		worktreeDelegation, niwaPathErr = worktreeDelegationAt(*harness, opts.hookNiwa)
		if niwaPathErr != nil {
			a.Reporter.DeferWarn("could not resolve niwa binary path for worktree hooks (%v); installing deny fallback", niwaPathErr)
		}

		// Disclosure (design Decision 4): the deny fallback is a current-state
		// condition, so its warning fires on EVERY apply; a one-time explainer fires
		// only on first encounter. The decision is computed by the pure
		// worktreeFallbackDisclosure helper.
		warnFallback, explainFallback := worktreeFallbackDisclosure(
			worktreeDelegation.Supported,
			noticeDisclosed(opts.existingState, noticeWorktreeFallback),
		)
		if warnFallback {
			a.Reporter.Warn("%s", worktreeFallbackWarning)
		}
		if explainFallback {
			a.Reporter.Log("%s", worktreeFallbackExplainer)
			newDisclosures = append(newDisclosures, noticeWorktreeFallback)
		}
	}

	rootSettings := &RootSettingsMaterializer{}
	rootSettingsCtx := &MaterializeContext{
		Stderr:             a.Stderr,
		Config:             effectiveCfg,
		ConfigDir:          configDir,
		RepoDir:            instanceRoot,
		RepoIndex:          marketplaceIndex,
		WorktreeDelegation: worktreeDelegation,
		Context:            ctx,
		ReviewEnv:          opts.reviewEnv,
		HookNiwa:           opts.hookNiwa,
		writes:             opts.writes,
	}
	rootSettingsFiles, err := rootSettings.Materialize(rootSettingsCtx)
	if err != nil {
		return nil, fmt.Errorf("installing workspace root settings: %w", err)
	}
	writtenFiles = append(writtenFiles, rootSettingsFiles...)

	// Step 5: Install group-level CLAUDE.md files.
	installedGroups := map[string]bool{}
	for _, cr := range classified {
		if installedGroups[cr.Group] {
			continue
		}
		installedGroups[cr.Group] = true

		for _, ag := range agent.All() {
			done := opts.writes.begin(filepath.Join(instanceRoot, cr.Group, ag.RootContextFileName()))
			groupFiles, err := InstallGroupContent(effectiveCfg, configDir, instanceRoot, cr.Group, ag)
			done()
			if err != nil {
				return nil, fmt.Errorf("installing group content for %q: %w", cr.Group, err)
			}
			writtenFiles = append(writtenFiles, groupFiles...)
		}
	}

	// Step 5c: Install global CLAUDE.md content if global config is active.
	if PersonalConfigDir(a.GlobalConfigDir, opts.skipGlobal) != "" {
		done := opts.writes.begin(filepath.Join(instanceRoot, globalClaudeFile), rulesPath, legacyRootPath)
		globalFiles, err := InstallGlobalClaudeContent(a.GlobalConfigDir, instanceRoot)
		done()
		if err != nil {
			return nil, fmt.Errorf("installing global claude content: %w", err)
		}
		writtenFiles = append(writtenFiles, globalFiles...)
	}

	// Step 6: Install the repo-level orientation documents (and subdirectories).
	// Each agent's plan is produced behind that agent's own enabled gate, so a
	// repository that turns one agent off still receives the other's full
	// delivery.
	// What each agent's composed chain came to, per repository. Step 6.3 sizes
	// that agent's declared context budget from it, and the two steps are
	// separate loops over the same pairs, so the measurement is carried rather
	// than recomputed -- the payload producer sees the entries a plan declared,
	// not the layers they were folded from.
	contextChains := map[contextChainKey]int{}
	for _, cr := range repoSteps {
		repoDir := filepath.Join(instanceRoot, cr.Group, cr.Repo.Name)
		for _, ag := range agent.All() {
			producer := agentplan.For(ag).Gated(AgentEnabled(effectiveCfg, cr.Repo.Name, string(ag)))
			result, err := InstallRepoContentTo(ctx, effectiveCfg, configDir, overlayDir, instanceRoot, repoDir, cr.Group, cr.Repo.Name, producer)
			if err != nil {
				return nil, fmt.Errorf("installing repo content for %q: %w", cr.Repo.Name, err)
			}
			for _, w := range result.Warnings {
				allWarnings = append(allWarnings, w.String())
			}
			writtenFiles = append(writtenFiles, result.WrittenFiles...)
			exemptPaths = append(exemptPaths, result.Exempt...)
			contentExcludes[repoDir] = append(contentExcludes[repoDir], result.Excludes...)
			contextChains[contextChainKey{agent: ag, dir: repoDir}] = result.ChainBytes
		}
	}
	if err := recordWritten(); err != nil {
		return nil, err
	}

	// Step 6.2: Deliver the workspace's declared plugin skills into each
	// repository. The configured plugins are resolved to their trees once per
	// apply -- resolution reads marketplace manifests and fetches a remote
	// marketplace's content into this instance, neither of which belongs on a
	// per-repository path -- and the resolved set is then delivered for every
	// agent whose declaration says its skills arrive that way.
	//
	// Before this instance's own placement, the host plugin store's repair
	// pass restores any release an instance on disk links to that has gone
	// missing or lost its mark, once per command per workspace, so an older
	// instance's skills come back with no command run inside it.
	fetcher, _ := a.GitHubClient.(FetchClient)
	pluginInputs := PluginSkillsInputs{
		InstanceRoot: instanceRoot,
		Plugins:      MergeInstanceOverrides(effectiveCfg).Plugins,
		Marketplaces: effectiveCfg.Claude.Marketplaces,
		RepoIndex:    marketplaceIndex,
		Fetcher:      fetcher,
		Home:         a.DeveloperHome,
		SharingOff:   !effectiveCfg.Workspace.SharePluginReleasesEnabled(),
		Notices:      notices,
		writes:       opts.writes,
	}
	// Repair's scan warning is printed by the sweep below; a pass that
	// returns before reaching it prints the warning here.
	defer a.flushPluginScanWarnings()
	a.repairPluginStore(ctx, pluginInputs, notices)
	pluginInputs.Unrestored = a.pluginUnrestored
	pluginTrees, missingPlugins := ResolvePluginTrees(ctx, pluginInputs)
	for _, m := range missingPlugins {
		allWarnings = append(allWarnings, m.String())
	}
	for _, cr := range repoSteps {
		repoDir := filepath.Join(instanceRoot, cr.Group, cr.Repo.Name)
		for _, ag := range agent.All() {
			producer := agentplan.For(ag).Gated(AgentEnabled(effectiveCfg, cr.Repo.Name, string(ag)))
			skills, err := InstallRepoSkills(repoDir, pluginTrees, producer)
			if err != nil {
				return nil, fmt.Errorf("delivering plugin skills for %q: %w", cr.Repo.Name, err)
			}
			allWarnings = append(allWarnings, skills.Warnings...)
			contentExcludes[repoDir] = append(contentExcludes[repoDir], skills.Excludes...)
		}
	}

	// Step 6.2b: Deliver the same resolved trees into the instance root, for
	// each agent whose declaration says root-started sessions read skills from
	// there. It is a second delivery of the same bytes one directory higher,
	// answering to its own capability: who receives a delivery is what the two
	// rows differ on, and a session started at the instance root is not a
	// session started inside a repository.
	//
	// The gate is the workspace-level one -- the same AgentEnabled lookup asked
	// with no repository name -- because the instance root belongs to no
	// repository. Step 6.3's sibling payload call below gates the root the same
	// way.
	//
	// Nothing here feeds contentExcludes. That map is keyed by working tree and
	// consumed by the repository exclude writer, which searches upward for an
	// enclosing repository; the instance root has none of its own, so its
	// coverage is written at the root itself by EnsureInstanceGitignore.
	for _, ag := range agent.All() {
		rootSkills := &RootSkillsMaterializer{
			Plugins:  pluginTrees,
			Producer: agentplan.For(ag).Gated(AgentEnabled(effectiveCfg, "", string(ag))),
		}
		if _, err := rootSkills.Materialize(&MaterializeContext{RepoDir: instanceRoot, writes: opts.writes}); err != nil {
			return nil, fmt.Errorf("delivering %s at the instance root: %w", agentplan.RootProjectSkills, err)
		}
		allWarnings = append(allWarnings, rootSkills.Warnings...)
	}

	// With this instance linked, the host plugin store's sweep deletes the
	// held releases no instance on disk links to, except the newest of each
	// source, once per command per store. It runs with share_plugin_releases
	// set to false as well: the setting stops new links only, and the
	// releases that instances linked before it are kept by the sweep's own
	// link scan.
	a.sweepPluginStore(ctx, pluginInputs, notices)

	// Step 6.3: Generate the workspace's declared MCP servers and session
	// environment into each agent's own format. Both declarations are
	// agent-neutral and workspace-scoped, so each is resolved once and offered
	// to every producer, which decides whether it takes a configuration at a
	// given scope, where it goes, which of the declarations it carries, and
	// whether they can be expressed in its format at all.
	//
	// A declaration a producer cannot express fails the apply here rather than
	// landing as a file: a generated configuration that an agent refuses to
	// load takes every other server in it down with it, so the loud failure is
	// the one that leaves a working session behind.
	//
	// A review instance gets no servers (payloadMCPServers): its session
	// refuses every MCP call, and a continuation refuses any .mcp.json there.
	mcpServers, mcpWarnings := payloadMCPServers(effectiveCfg, opts.reviewEnv)
	allWarnings = append(allWarnings, mcpWarnings...)
	instanceOverrides := MergeInstanceOverrides(effectiveCfg)
	mcpDestinations := mcpVerbatimDestinations(instanceOverrides.Files, instanceOverrides.InstanceFiles, instanceOverrides.OverlayInstanceFiles, instanceOverrides.RootFiles)

	// One resolution of the session environment for the whole apply. The values
	// reach the generated payloads below and the settings documents at step
	// 6.5 through the same map, so no agent's session can end up carrying a
	// different value for a variable the workspace declared once. In a review
	// instance only the settings documents get them (payloadSessionEnv).
	sessionEnv, sessionEnvSources, err := SessionEnvVars(effectiveCfg, instanceOverrides, configDir)
	if err != nil {
		return nil, err
	}
	if opts.reviewEnv {
		sessionEnv = reviewEnvKeep(sessionEnv)
	}

	// The declared posture, read once for the apply. Nothing resolves and
	// nothing defaults: a workspace that declares none produces the zero value,
	// which every producer writes nothing for.
	sessionPosture := SessionPostureFromConfig(effectiveCfg)

	// Whether every agent that approves servers out of the instance root's
	// settings document had its instance-root payload written by this run.
	// It gates the approval list recorded in the instance state, never the
	// settings document itself.
	rootApprovalsBacked := true

	for _, ag := range agent.All() {
		// The instance root belongs to no repository, so the gate that applies
		// here is the workspace-level one -- the same lookup, asked with no
		// repository name.
		producer := agentplan.For(ag).Gated(AgentEnabled(effectiveCfg, "", string(ag)))

		// One posture line per agent per apply rather than one per generated
		// file: what a workspace changed about a session is a fact about the
		// workspace, and a developer who reads it once has read it. An agent
		// whose posture this document does not carry, and a workspace that
		// declared none, both report nothing.
		if report := producer.PostureReport(sessionPosture); report != "" {
			allWarnings = append(allWarnings, report)
		}

		// One read of the developer's own configuration per agent, before any
		// generation: a name it already defines merges with a generated one
		// field by field rather than being overridden by it.
		existingMCP, collisionWarning := ReadDeclaredMCPNames(ctx, a.DeveloperHome, producer.MCPCollisionSpec())
		if collisionWarning != "" {
			allWarnings = append(allWarnings, collisionWarning)
		}
		if report := producer.MCPVerbatimReport(mcpDestinations, len(mcpServers) > 0); report != "" {
			allWarnings = append(allWarnings, report)
		}

		rootPayload, err := InstallPayloadConfig(PayloadRequest{
			Context:  ctx,
			Scope:    agentplan.PayloadAtInstanceRoot,
			Dir:      instanceRoot,
			Servers:  mcpServers,
			Env:      payloadSessionEnv(sessionEnv, opts.reviewEnv),
			Posture:  sessionPosture,
			Existing: existingMCP,
			writes:   opts.writes,
		}, producer)
		if err != nil {
			return nil, fmt.Errorf("generating the payload configuration for the instance root: %w", err)
		}
		writtenFiles = append(writtenFiles, rootPayload.Written...)
		exemptPaths = append(exemptPaths, rootPayload.Exempt...)
		allWarnings = append(allWarnings, rootPayload.Warnings...)

		// The producer that approves servers at the instance root is the one
		// whose payload has to be niwa's for the recorded list to name what it
		// actually wrote. Asking every producer keeps the check agent-neutral:
		// an agent approving nothing there answers with nothing.
		rootApprovals, err := producer.MCPApprovals(agentplan.PayloadAtInstanceRoot, mcpServers)
		if err != nil {
			return nil, err
		}
		if len(rootApprovals) > 0 && !payloadBacksApprovals(rootPayload) {
			rootApprovalsBacked = false
		}

		// The per-repository gate is this agent's own, applied to this agent's
		// producer. A Claude-named switch in front of a loop that produces
		// every agent's payload would decide for an agent that has never heard
		// of it, which is why the gate arrives here as a producer input rather
		// than as a skip around the loop.
		for _, cr := range repoSteps {
			repoDir := filepath.Join(instanceRoot, cr.Group, cr.Repo.Name)
			repoProducer := agentplan.For(ag).Gated(AgentEnabled(effectiveCfg, cr.Repo.Name, string(ag)))
			repoPayload, err := InstallPayloadConfig(PayloadRequest{
				Context:           ctx,
				Scope:             agentplan.PayloadInRepo,
				Dir:               repoDir,
				Servers:           mcpServers,
				Env:               payloadSessionEnv(sessionEnv, opts.reviewEnv),
				Posture:           sessionPosture,
				Existing:          existingMCP,
				ContextChainBytes: contextChains[contextChainKey{agent: ag, dir: repoDir}],
			}, repoProducer)
			if err != nil {
				return nil, fmt.Errorf("generating the payload configuration for %q: %w", cr.Repo.Name, err)
			}
			writtenFiles = append(writtenFiles, repoPayload.Written...)
			exemptPaths = append(exemptPaths, repoPayload.Exempt...)
			allWarnings = append(allWarnings, repoPayload.Warnings...)
			contentExcludes[repoDir] = append(contentExcludes[repoDir], repoPayload.Excludes...)
		}
	}
	if err := recordWritten(); err != nil {
		return nil, err
	}

	// Step 6.5: Run materializers (hooks, settings, env) for each repo.
	discoveredHooks, _ := DiscoverHooks(configDir)
	wsEnvFile, repoEnvFiles, _ := DiscoverEnvFiles(configDir)

	// Convert discovered env paths to relative (the env materializer joins
	// file paths with configDir, so they must be relative).
	relWsEnv := wsEnvFile
	if relWsEnv != "" {
		if r, err := filepath.Rel(configDir, relWsEnv); err == nil {
			relWsEnv = r
		}
	}

	discoveredEnv := &DiscoveredEnv{
		WorkspaceFile: relWsEnv,
		RepoFiles:     repoEnvFiles,
	}

	for _, cr := range repoSteps {
		repoDir := filepath.Join(instanceRoot, cr.Group, cr.Repo.Name)
		files, envOutputs, err := runRepoMaterializers(a.Materializers, repoMaterializeInputs{
			HookNiwa:              opts.hookNiwa,
			Cfg:                   effectiveCfg,
			ConfigDir:             configDir,
			RepoName:              cr.Repo.Name,
			RepoDir:               repoDir,
			DiscoveredHooks:       discoveredHooks,
			DiscoveredEnv:         discoveredEnv,
			RepoIndex:             marketplaceIndex,
			SourceTuples:          sourceTuples,
			AllowPlaintextSecrets: a.AllowPlaintextSecrets,
			Stderr:                a.Reporter.Writer(),

			GlobalEnvExamplePolicy: globalEnvExamplePolicy,
			GlobalEnvOutput:        globalEnvOutput,
			WorktreeDelegation:     worktreeDelegation,
			Keys:                   a.Keys,
			StrictSecrets:          a.StrictSecrets,
			SessionEnv:             sessionEnv,
			SessionEnvSources:      sessionEnvSources,
			Context:                ctx,
			ReviewEnv:              opts.reviewEnv,
		})
		if err != nil {
			return nil, err
		}
		writtenFiles = append(writtenFiles, files...)

		// Record niwa's ignore coverage in the repo's .git/info/exclude so the
		// files just materialized stay invisible to the repo's git status,
		// independent of its committed .gitignore. Custom secret-output target
		// names (not matched by the base *.local* pattern) are passed so they
		// are covered too, along with the patterns plan entries written into
		// this repo declared. What can hold a value was covered before it was
		// written, so a failure here leaves only niwa's other files showing,
		// and is a warning. A program's call that was given up ends here
		// instead: later the undo would ask the removal rule, which keeps a
		// clone whose git shows those files.
		excludeExtras := make([]string, 0, len(envOutputs))
		excludeExtras = append(excludeExtras, envOutputs...)
		excludeExtras = append(excludeExtras, plans.excludesUnder(repoDir)...)
		excludeExtras = append(excludeExtras, contentExcludes[repoDir]...)
		if err := gitexclude.EnsureRepoExclude(ctx, repoDir, excludeExtras...); err != nil {
			if givenUp(ctx) {
				return nil, childoutput.For(ctx, err)
			}
			allWarnings = append(allWarnings, uncoveredWarning(cr.Repo.Name, childoutput.For(ctx, err)))
		}
	}
	if err := recordWritten(); err != nil {
		return nil, err
	}

	// Step 6.5: Deliver the procedure-routed capabilities -- today, directory
	// trust. It runs here, after the repositories are on disk, because the
	// entry is keyed by the canonical path of a directory that has to exist to
	// be canonicalized. Which agent receives it is a lookup in the declaration
	// table, not a branch here.
	repoRoots := make([]string, 0, len(repoSteps))
	// The repositories whose Claude settings gate is open: Claude's own
	// per-repository gate, the one the repository approval list follows too
	// (see repoMCPApprovals). Claude trust for them is written after the
	// pipeline, beside the instance root's. The settings materializer runs
	// behind hookOwningAgentsEnabled, which today is the same gate, since
	// Claude is the only agent that receives hooks; asking Claude's gate
	// directly keeps another agent's gate from ever opening Claude trust.
	var claudeTrustRepos []string
	for _, cr := range repoSteps {
		repoRoots = append(repoRoots, filepath.Join(instanceRoot, cr.Group, cr.Repo.Name))
		if claudeEnabled(effectiveCfg, cr.Repo.Name) {
			claudeTrustRepos = append(claudeTrustRepos, filepath.ToSlash(filepath.Join(cr.Group, cr.Repo.Name)))
		}
	}
	var trustKeys []string
	var procErr error
	if !opts.withholdTrust {
		trustKeys, procErr = a.deliverDirectoryTrust(ctx, repoRoots, opts.existingState, &allWarnings)
	}

	// Step 6.5b: Deliver niwa's own plugin, for whichever agents the contract
	// declares it implemented for. It runs after the root skills delivery
	// above, so the directory its per-instance half links into has already been
	// reconciled -- and the reconcile's Keep set carries this tree's name
	// wherever it is delivered, so the two passes never fight over it.
	//
	// Its failure joins the trust failure in the same carried-out error. The
	// first one wins: what both say is that this apply left something
	// undelivered, and the instance is on disk either way.
	//
	// The notices it emitted join newDisclosures, which is how every other
	// once-per-workspace notice in this pipeline stops repeating: the caller
	// persists them, and the next apply hands them back as already told.
	pluginDisclosures, pluginErr := a.deliverNiwaPlugin(instanceRoot, effectiveCfg, opts.disclosedNotices, opts.writes, &allWarnings)
	newDisclosures = append(newDisclosures, pluginDisclosures...)
	if pluginErr != nil && procErr == nil {
		procErr = pluginErr
	}

	// Step 6.5c: Under leave_user_config, niwa installs nothing into the
	// person's Claude Code configuration, so the declared plugins and niwa's
	// own reach a dispatched worker as plugin directories instead. The list
	// of their copies is written here for dispatch to read; with the setting
	// off, a list an earlier apply left is removed. A review instance gets the
	// list either way: a document session niwa watch stages there takes its
	// workflow plugin from it.
	if listErr := a.syncLaunchPlugins(instanceRoot, effectiveCfg, opts.reviewEnv, pluginInputs.Plugins, pluginTrees, opts.writes, &allWarnings); listErr != nil && procErr == nil {
		procErr = listErr
	}

	// Step 6.75: Run repo-provided setup scripts. A script failure is
	// carried out as data (setupIncomplete) and never returned as an error:
	// every repo gets its turn, and the pipeline's error path must not be
	// reached, since on create it deletes the instance root.
	//
	// ORDER: this step deliberately runs BEFORE Step 6.6's worktree fan-out
	// below, despite the numbering, which is historical -- 6.6 was inserted
	// above an existing 6.75 because its own constraint (after the materializer
	// loop) was already satisfied there, not because anything required it to
	// precede setup.
	//
	// The order matters once a worktree can run setup of its own: with the
	// fan-out first, every worktree is provisioned against the state the
	// PREVIOUS apply's clone setup left behind, so a per-tree step that
	// consumes something clone setup produces consumes a stale copy. Running
	// the clone's setup first makes a worktree see this apply's output.
	//
	// Nothing in Step 6.6's inputs comes from here: they are produced at or
	// before Step 6.5, and the load-bearing one -- the clone's materialized env
	// output that the worktree inherits -- is written by Step 6.5's
	// EnvMaterializer. Its []ManagedFile result is read once, in Step 7 below,
	// and exemptPaths has no read between the two steps and is flattened into a
	// map by its consumer, so the append order is irrelevant.
	//
	// TestPipeline_CloneSetupRunsBeforeWorktreeFanOut pins this. Without it the
	// ordering is established by analysis and held in place by nothing.
	var setupIncomplete []string
	for _, cr := range repoSteps {
		setupDir := ResolveSetupDir(effectiveCfg, cr.Repo.Name)
		repoDir := filepath.Join(instanceRoot, cr.Group, cr.Repo.Name)
		// The instance-root anchor goes to clone scripts too, so a script can
		// stop deriving it by walking up from its working directory. Doing this
		// only in worktrees would leave the fragile idiom load-bearing here.
		result := runSetupScripts(ctx, repoDir, setupDir, a.Reporter, redactor,
			cloneSetupEnv(instanceRoot, a.SetupTerminal)...)
		if opts.scriptsRan != nil && len(result.Scripts) > 0 {
			*opts.scriptsRan = true
		}

		if result.Disabled || result.Skipped {
			continue
		}

		repoFailed := false
		for _, sr := range result.Scripts {
			if sr.Error != nil {
				repoFailed = true
				a.Reporter.DeferWarn("setup script %s/%s failed for %s: %v",
					setupDir, sr.Name, cr.Repo.Name, sr.Error)
			}
		}
		// Count the repo once however many of its scripts errored. A
		// non-executable script is skipped rather than stopping the
		// repo, so a repo with several errors is a real case.
		if repoFailed {
			setupIncomplete = append(setupIncomplete, cr.Repo.Name)
		}
	}
	// Step 6.6: Refresh the env of the instance's existing worktrees, sourcing
	// from the clones just materialized above -- and, now, from the clone setup
	// that Step 6.75 ran immediately before this. See the ORDER note there for
	// why this step follows it despite the lower number.
	//
	// This is the apply-side fan-out of
	// the inherit primitive (DESIGN decision B2): after an apply no live worktree
	// holds a value different from its clone (R6). Locked/detached/missing
	// worktrees are skipped with a warning (R7); a skipped-but-live worktree's
	// prior managed-file entries are forward-carried so cleanRemovedFiles does
	// not delete its live secret file on the next apply.
	repoGroups := make(map[string]string, len(repoSteps))
	for _, cr := range repoSteps {
		repoGroups[cr.Repo.Name] = cr.Group
	}
	worktreeManaged, err := a.refreshWorktreeEnvs(worktreeRefreshInputs{
		instanceRoot:           instanceRoot,
		cfg:                    effectiveCfg,
		configDir:              configDir,
		overlayDir:             overlayDir,
		globalEnvOutput:        globalEnvOutput,
		globalEnvExamplePolicy: globalEnvExamplePolicy,
		repoIndex:              repoIndex,
		repoGroups:             repoGroups,
		existingState:          opts.existingState,
		now:                    now,
		allowPlaintextSecrets:  a.AllowPlaintextSecrets,
		worktreeDelegation:     worktreeDelegation,
		exempt:                 &exemptPaths,
		redactor:               redactor,
		setupIncomplete:        &setupIncomplete,
	})
	if err != nil {
		return nil, err
	}

	// Plan warnings: what the applied plans said the user needs to hear.
	// Reported alongside the pipeline's other deferred warnings.
	allWarnings = append(allWarnings, plans.warnings()...)
	exemptPaths = append(exemptPaths, plans.exempt()...)

	// Step 7: Build managed files with hashes and per-source
	// provenance. Sources come from two places. Materializers report
	// them out of band via MaterializeContext.SourceTuples, keyed by
	// the path they wrote; plan entries carry Managed and Sources on
	// the entry itself, so a plan-produced file needs no side map to
	// say whether it is recorded or what fed it. Files in neither --
	// content files, hook scripts -- have no recorded sources, which
	// is fine: their drift check falls back to the ContentHash-only
	// path.
	managedFiles := make([]ManagedFile, 0, len(writtenFiles))
	for _, path := range writtenFiles {
		mf, err := hashManagedFile(path, sourceTuples[path], now)
		if err != nil {
			return nil, err
		}
		managedFiles = append(managedFiles, mf)
	}
	for _, e := range plans.managedEntries() {
		mf, err := hashManagedFile(e.Path, e.Sources, now)
		if err != nil {
			return nil, err
		}
		managedFiles = append(managedFiles, mf)
	}

	// Merge the worktree-refresh managed files (Step 6.6). These are already
	// fully-formed ManagedFile values: freshly-written worktree env outputs
	// (hashed here) plus forward-carried entries copied verbatim from the prior
	// state for skipped-but-live worktrees. Including them keeps cleanRemovedFiles
	// from pruning a live worktree's secret file.
	managedFiles = append(managedFiles, worktreeManaged...)

	// Step 8: Automatic dangling plugin-record heal. Both Applier.Create and
	// Applier.Apply route through runPipeline, so this repairs accumulated
	// registry damage on every workspace create and update with no separate
	// command (Decision 2; R3, R5). It is dangling-only (never removes live
	// records), fail-safe (a malformed/absent registry is reported and
	// skipped, never failing create or update), and it reports what it
	// removed so the heal is never silent (R4).
	//
	// Step 9: Reconcile the global marketplace registry to the configured
	// per-marketplace policy and the managed marketplace copies. niwa writes
	// both into project settings, but Claude Code does not refresh an
	// already-registered marketplace's global entry from those, so this closes
	// the gap on every create and update (R18). Fail-safe like the heal above.
	//
	// Both rewrite files in the developer's Claude Code config, so
	// leave_user_config skips both.
	if !effectiveCfg.LeavesUserConfig() {
		a.healDanglingPluginRecords()
		a.reconcileMarketplaceRegistry(effectiveCfg, marketplaceIndex, workspaceRoot)
	}

	if a.afterPipeline != nil {
		if err := a.afterPipeline(); err != nil {
			return nil, err
		}
	}

	approvedMCPServers, err := recordedMCPApprovals(effectiveCfg, rootApprovalsBacked, opts.reviewEnv)
	if err != nil {
		return nil, err
	}

	return &pipelineResult{
		classified:         classified,
		repoStates:         repoStates,
		managedFiles:       managedFiles,
		prewarmDeclared:    rootSettingsCtx.PrewarmDeclared,
		warnings:           allWarnings,
		setupIncomplete:    setupIncomplete,
		shadows:            pipelineShadows,
		authSources:        credentialPool.AuditLog().AsMap(),
		overlayURL:         pipelineOverlayURL,
		overlayCommit:      pipelineOverlayCommit,
		disclosedNotices:   newDisclosures,
		trustKeys:          trustKeys,
		claudePermissions:  instancePermissionsPosture(effectiveCfg),
		approvedMCPServers: approvedMCPServers,
		worktreeDefault:    effectiveCfg.Workspace.DefaultWorktreeRepo,
		trustInstances:     trustInstancesOn(effectiveCfg),
		trustFromOverlay:   effectiveCfg.TrustInstancesFromOverlay,
		claudeTrustRepos:   claudeTrustRepos,
		leaveUserConfig:    effectiveCfg.LeavesUserConfig(),
		procedureErr:       procErr,
		exemptPaths:        exemptPaths,
		rootWorktreeHooks:  worktreeDelegation != nil,
		failed:             failed,
		blocked:            blocked,
	}, nil
}

// deliverDirectoryTrust runs the directory-trust delivery for whichever agents
// the contract declares it implemented for, and returns the record to persist
// plus the first failure to surface after materialization finishes.
//
// There is no agent named here on purpose. The loop asks the declaration table
// which agents receive the capability and the binding which registered
// procedure serves it, so delivering trust to a second agent -- or stopping
// delivering it to this one -- is an edit to the table rather than to the
// pipeline. That is the whole difference between a delivery under the contract
// and a hardcoded second pass beside it (R4, R5).
//
// The record is returned on every path, failure included. It is the sole
// authority for what niwa may later remove from the developer's configuration,
// so a run that could not write must still carry forward what earlier runs did.
// It is keyed by the capability rather than by the agent because what it holds
// is the set of repository paths niwa vouched for; a second agent keeping its
// own per-directory trust would vouch for the same paths in its own file, and
// each writer only ever retracts what it finds in the file it owns.
func (a *Applier) deliverDirectoryTrust(ctx context.Context, repoRoots []string, existing *InstanceState, warnings *[]string) ([]string, error) {
	var recorded []string
	if existing != nil {
		recorded = existing.TrustKeys
	}

	// An Applier with no developer home has not been wired to write outside
	// the instance, which is how every unit suite in this package is built: a
	// default that resolved the real home would have each of them edit the
	// developer's own files. The CLI sets the field on every surface that
	// constructs an Applier.
	if a.DeveloperHome == "" {
		return recorded, nil
	}

	var firstErr error
	for _, ag := range agent.All() {
		p, ok := procedureFor(agentplan.DirectoryTrust, ag)
		if !ok {
			continue
		}
		res, err := p.Deliver(procedureInput{
			Context:       ctx,
			DeveloperHome: a.DeveloperHome,
			RepoRoots:     repoRoots,
			Recorded:      recorded,
		})
		*warnings = append(*warnings, res.Warnings...)
		// The returned record replaces the prior one outright, empty included:
		// a retraction that cleared the last key must leave an empty record,
		// not the stale one it just withdrew.
		recorded = res.Recorded
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("delivering %s to %s: %w", agentplan.DirectoryTrust, ag, err)
		}
	}
	return recorded, firstErr
}

// deliverNiwaPlugin runs the delivery of niwa's own plugin for whichever agents
// the contract declares it implemented for, and returns the first failure.
//
// It replaces the pass that named the installer directly. There is no agent
// here and no installer call: the loop asks the declaration table which agents
// receive the capability and the binding which registered procedure serves it,
// exactly as deliverDirectoryTrust does. The two agents' deliveries are
// genuinely different acts -- one writes a global tree under the developer's
// home, the other extracts a per-instance tree and links it into the root
// skills directory -- and each is a procedure of its own, which is why nothing
// here has to know which one it just ran.
//
// It runs once per apply rather than off the rank-2 deprecation notice, which
// is where the previous pass hung. A per-instance tree that arrives only for
// workspaces on a deprecated config layout would be a capability the table
// declares and an ordinary apply never delivers.
//
// An Applier with no developer home has not been wired to write outside the
// instance, and the pass does not run at all. That is deliberately the whole
// gate rather than a per-procedure one: every unit suite in this package builds
// an Applier without a home, and a pass that ran the inside-the-instance half
// for them would have those suites extracting trees they never asked for. The
// CLI sets the field on every surface that constructs an Applier.
//
// The record is untouched by both procedures, so nothing is carried back. What
// a record is for is retraction, and neither delivery leaves an entry that
// could outlive what asked for it: the global tree owns its install path and
// replaces it wholesale, and the per-instance tree is reclaimed with the
// instance.
//
// What is carried back is the one-time notices a delivery emitted. The install
// runs on every apply, so without the disclosure record its notice would print
// on every apply for every workspace -- orientation the first time, noise
// forever after. disclosed is what the workspace has already been told; the
// returned ids are what this run added to that.
func (a *Applier) deliverNiwaPlugin(instanceRoot string, cfg *config.WorkspaceConfig, disclosed []string, writes *retryWrites, warnings *[]string) ([]string, error) {
	if a.DeveloperHome == "" {
		return nil, nil
	}

	var newDisclosures []string
	var firstErr error
	for _, ag := range agent.All() {
		p, ok := procedureFor(agentplan.NiwaPlugin, ag)
		if !ok {
			continue
		}
		res, err := p.Deliver(procedureInput{
			DeveloperHome: a.DeveloperHome,
			InstanceRoot:  instanceRoot,
			// The instance root belongs to no repository, so the gate is the
			// workspace-level lookup -- the same one the root skills delivery
			// and the root payload ask with no repository name.
			Producer:          agentplan.For(ag).Gated(AgentEnabled(cfg, "", string(ag))),
			SkipPluginInstall: a.SkipPluginInstall,
			// The Claude delivery installs into the developer's Claude Code
			// config, which leave_user_config leaves alone; it reads this and
			// does nothing. The other agents' deliveries stay inside the
			// instance and still run.
			LeaveUserConfig: cfg.LeavesUserConfig(),
			Reporter:        a.Reporter,
			// Notices this run has already emitted count as disclosed for the
			// agents after it, so two agents delivering the same global tree
			// report it once between them rather than once each.
			Disclosed: append(append([]string(nil), disclosed...), newDisclosures...),
			writes:    writes,
		})
		*warnings = append(*warnings, res.Warnings...)
		newDisclosures = append(newDisclosures, res.Disclosed...)
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("delivering %s to %s: %w", agentplan.NiwaPlugin, ag, err)
		}
	}
	return newDisclosures, firstErr
}

// hashManagedFile builds one managed-file record: the file's content hash, the
// sources reported for it, and the fingerprint those sources reduce to. Both of
// Step 7's inputs -- the materializers' path-keyed side map and the applied
// plan entries -- go through here so the two cannot record a file differently.
func hashManagedFile(path string, sources []SourceEntry, now time.Time) (ManagedFile, error) {
	hash, err := HashFile(path)
	if err != nil {
		return ManagedFile{}, fmt.Errorf("hashing managed file %s: %w", path, err)
	}
	mf := ManagedFile{
		Path:        path,
		ContentHash: hash,
		Generated:   now,
		Sources:     sources,
	}
	if len(sources) > 0 {
		mf.SourceFingerprint = ComputeSourceFingerprint(sources)
	}
	return mf, nil
}

// healDanglingPluginRecords prunes records from Claude Code's global plugin
// install registry whose referenced directories are already gone, then reports
// what it removed. It is invoked from runPipeline so it runs on every workspace
// create and update.
//
// The step is fail-safe by contract: a nil seam, a malformed registry, or any
// I/O error is reported via a deferred warning and never propagated, so a
// damaged or absent registry can never fail a create or update. A successful
// prune that removed at least one record logs the count and the affected
// plugin keys; a no-op prune is silent.
func (a *Applier) healDanglingPluginRecords() {
	if a.prunePluginRecords == nil {
		return
	}

	report, err := a.prunePluginRecords()
	if err != nil {
		a.Reporter.DeferWarn("could not heal dangling plugin records: %v", err)
		return
	}
	if report.Removed == 0 {
		return
	}

	affected := affectedPlugins(report)
	if len(affected) > 0 {
		a.Reporter.Log("healed %d dangling plugin record(s): %s", report.Removed, strings.Join(affected, ", "))
	} else {
		a.Reporter.Log("healed %d dangling plugin record(s)", report.Removed)
	}
}

// reconcileMarketplaceRegistry brings Claude Code's global
// known_marketplaces.json in line with the marketplaces niwa manages: each
// entry's autoUpdate flag to the configured policy, and each repo:
// marketplace's directory source to the workspace's managed copy. Claude Code
// never refreshes an existing entry from project settings, so without this an
// entry keeps a stale policy, and keeps naming whichever instance's clone
// registered it first. It runs from runPipeline on every create and update.
//
// marketplaceIndex is the pipeline's marketplace index (see
// managedMarketplaceIndex). A repo: marketplace is repointed only when that
// index resolves it to its managed copy, which exists only after a checkout
// succeeded, so the entry never names a directory that is missing or half
// written.
//
// Like the dangling-record heal, it is fail-safe: a nil seam or any registry
// error is reported via a deferred warning and never propagated, so a missing
// or malformed registry can never fail a create or update.
func (a *Applier) reconcileMarketplaceRegistry(cfg *config.WorkspaceConfig, marketplaceIndex map[string]string, workspaceRoot string) {
	if a.reconcileMarketplaces == nil || cfg == nil {
		return
	}

	desired := make(map[string]pluginrecord.MarketplaceWant, len(cfg.Claude.Marketplaces))
	for _, mc := range cfg.Claude.Marketplaces {
		name, err := marketplaceRegistrationName(mc.Source, marketplaceIndex)
		if err != nil || name == "" {
			continue
		}
		want := pluginrecord.MarketplaceWant{AutoUpdate: mc.AutoUpdate}
		if repo, _, ok := repoMarketplaceRef(mc.Source); ok && marketplaceIndex[repo] == managedMarketplaceCurrent(workspaceRoot, repo) {
			// The marketplace root is the directory holding
			// .claude-plugin/marketplace.json, which can sit below the repo
			// root; this is the same derivation the settings entry uses
			// (mapMarketplaceSourceWithIndex), so the two name one path.
			if resolved, err := ResolveMarketplaceSource(mc.Source, marketplaceIndex); err == nil {
				want.Path = filepath.Dir(filepath.Dir(resolved))
			}
		}
		desired[name] = want
	}
	if len(desired) == 0 {
		return
	}

	report, err := a.reconcileMarketplaces(desired)
	if err != nil {
		a.Reporter.DeferWarn("could not reconcile Claude Code's marketplace registry: %v", err)
		return
	}
	if len(report.Updated) > 0 {
		a.Reporter.Log("updated auto-update policy for %d marketplace(s): %s", len(report.Updated), strings.Join(report.Updated, ", "))
	}
	if len(report.Repointed) > 0 {
		a.Reporter.Log("registered %d marketplace(s) from the workspace's managed copy: %s", len(report.Repointed), strings.Join(report.Repointed, ", "))
	}
}

// reconcileMarketplacesAt runs pluginrecord.ReconcileMarketplaces against the
// registry under home, holding a lock beside niwa's other host-wide locks for
// the read-modify-write. Two applies running at once (in one workspace or two)
// then take turns rather than one writing back a registry it read before the
// other's change. Claude Code's own writes don't take this lock; the atomic
// rename still means it never reads a half-written file.
func reconcileMarketplacesAt(home string, desired map[string]pluginrecord.MarketplaceWant) (pluginrecord.ReconcileReport, error) {
	if strings.TrimSpace(home) == "" {
		return pluginrecord.ReconcileReport{}, fmt.Errorf("no home directory to resolve Claude Code's marketplace registry under")
	}
	locks := filepath.Join(home, ".niwa", "locks")
	if err := os.MkdirAll(locks, 0o700); err != nil {
		return pluginrecord.ReconcileReport{}, fmt.Errorf("creating the niwa lock directory %s: %w", locks, err)
	}
	unlock, err := acquireFileLock(filepath.Join(locks, "claude-known-marketplaces.lock"), "writing Claude Code's marketplace registry")
	if err != nil {
		return pluginrecord.ReconcileReport{}, err
	}
	defer unlock()
	return pluginrecord.ReconcileMarketplaces(desired, pluginrecord.WithBaseDir(home))
}

// affectedPlugins returns the sorted, de-duplicated set of plugin keys touched
// by a prune: every key with at least one record removed, plus every key
// dropped entirely because its record list became empty.
func affectedPlugins(report pluginrecord.PruneReport) []string {
	seen := make(map[string]struct{}, len(report.PerPlugin)+len(report.DroppedKeys))
	for key := range report.PerPlugin {
		seen[key] = struct{}{}
	}
	for _, key := range report.DroppedKeys {
		seen[key] = struct{}{}
	}
	keys := make([]string, 0, len(seen))
	for key := range seen {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// cleanRemovedFiles deletes the managed files of the previous state that this
// run no longer produces. It deletes only what lies in the instance: a
// recorded path that leads out of it, through a link that has moved say, names
// somebody else's file now, and one niwa can't follow could be anyone's. Both
// are left alone and named.
//
// The record of a file outside the instance goes with this run's state, so it
// is named once and is the person's from then on. The record of one niwa
// couldn't follow joins result.managedFiles, so a later run can decide.
func (a *Applier) cleanRemovedFiles(instanceRoot string, existingState *InstanceState, result *pipelineResult) {
	keep := newPlaceSet()
	for _, mf := range result.managedFiles {
		keep.add(mf.Path)
	}

	// A path this run refused to write is a path this run did not produce, so
	// it would be deleted below. That is exactly backwards: the refusal
	// happened because the file is the repository's own, and niwa promised to
	// leave it untouched. The record entry still goes -- the state must stop
	// claiming niwa owns the path -- and only the deletion is exempted.
	for _, path := range result.exemptPaths {
		keep.add(path)
	}

	stale := sortStaleFiles(instanceRoot, existingState.ManagedFiles, keep)
	for _, path := range stale.remove {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			a.Reporter.DeferWarn("could not remove managed file %s: %v", path, err)
		}
	}
	if len(stale.outside) > 0 {
		a.Reporter.DeferWarn("niwa recorded these paths as its own files, but they now lead outside this instance, so it left them alone and no longer tracks them: %s",
			strings.Join(stale.outside, ", "))
	}
	if len(stale.unknown) > 0 {
		names := make([]string, 0, len(stale.unknown))
		for _, u := range stale.unknown {
			names = append(names, u.String())
			result.managedFiles = append(result.managedFiles, u.file)
		}
		a.Reporter.DeferWarn("niwa can't tell where these recorded files are, so it left them alone and will look again on the next apply: %s",
			strings.Join(names, ", "))
	}
}

// worktreeRefreshInputs bundles the inputs the apply-time worktree-refresh step
// needs. It is a struct (rather than a long argument list) so refreshWorktreeEnvs
// can be unit-tested in isolation with a fabricated set of sessions and a
// stubbed git-registration check.
type worktreeRefreshInputs struct {
	instanceRoot           string
	cfg                    *config.WorkspaceConfig
	configDir              string
	overlayDir             string
	globalEnvOutput        config.OutputTargets
	globalEnvExamplePolicy *config.EnvExamplePolicy
	// repoIndex maps an in-scope repo name to its on-disk clone path. A worktree
	// whose repo is absent from this map belongs to a removed repo and is skipped
	// (no warning: a removed repo is not an edge state, it is out of scope).
	repoIndex map[string]string
	// repoGroups maps an in-scope repo name to its group, used to source the
	// clone dir ApplyToWorktree inherits from.
	repoGroups map[string]string
	// existingState supplies the prior managed-file entries used for the
	// forward-carry invariant. nil is tolerated (treated as no prior entries).
	existingState         *InstanceState
	now                   time.Time
	allowPlaintextSecrets bool
	// worktreeDelegation is the apply-time worktree-integration decision, passed
	// through so a refreshed worktree records the same hook or deny entries as
	// its clone (Decision 9). nil installs neither.
	worktreeDelegation *WorktreeDelegation
	// gitRegistered reports whether worktreePath is a worktree git still
	// registers against cloneDir. nil defaults to gitRegistersWorktree (the real
	// `git worktree list --porcelain` cross-check); injected in tests.
	gitRegistered func(cloneDir, worktreePath string) bool
	// exempt, when non-nil, collects the paths a refreshed worktree refused to
	// write because the checkout commits its own file at one of niwa's names.
	// The pipeline passes its own list so cleanRemovedFiles sees them; a test
	// that only cares about env output may leave it nil.
	exempt *[]string
	// redactor is the pipeline's own, threaded so a worktree's setup-script
	// output is scrubbed to the same standard the clone's is. The standalone
	// worktree commands cannot borrow it -- they resolve no secrets, so a
	// redactor built in those processes holds no fragments at all.
	redactor *secret.Redactor
	// setupIncomplete, when non-nil, receives a location label for each
	// worktree whose setup scripts did not all finish. Same output-sink idiom
	// as exempt above: the pipeline passes one so the failures reach the
	// counted verdict, and a caller that does not care passes nothing.
	setupIncomplete *[]string
}

// refreshWorktreeEnvs enumerates the instance's session-backed worktrees and, for
// each live worktree, re-runs the inherit primitive (via ApplyToWorktree) so its
// env matches the just-materialized clone (R6). It implements the inclusion
// pipeline and the managed-file forward-carry invariant from
// DESIGN-worktree-env-provisioning.
//
// A worktree is REFRESHED only when all hold: the session Status is active, its
// repo is in repoIndex (in-scope), its working dir exists, it is NOT attached
// (ReadAttachState with reapStale=false — apply never reaps another process's
// lock), and git still registers it against the clone. A worktree that is active
// and dir-present but fails the attach/git check is SKIPPED-BUT-LIVE: it gets a
// warning naming it and its prior managed-file entries are forward-carried
// verbatim, so the next cleanRemovedFiles does not delete its live secret file.
// A worktree whose dir is missing is treated as absent: its entries are NOT
// forward-carried, so cleanup prunes them.
//
// It returns the ManagedFile entries to merge into the pipeline result: the
// freshly-written worktree env outputs (hashed here) plus the forward-carried
// entries for skipped-but-live worktrees. It never fails the apply for an
// individual worktree edge state; only an unexpected enumeration error (which is
// already tolerated by ListSessionLifecycleStates returning nil) would bubble up.
func (a *Applier) refreshWorktreeEnvs(in worktreeRefreshInputs) ([]ManagedFile, error) {
	gitRegistered := in.gitRegistered
	if gitRegistered == nil {
		gitRegistered = gitRegistersWorktree
	}

	sessionsDir := filepath.Join(in.instanceRoot, StateDir, "sessions")
	sessions, err := worktree.ListSessionLifecycleStates(sessionsDir)
	if err != nil {
		// Enumeration failure is non-fatal: warn and refresh nothing. A worktree
		// that cannot be enumerated also cannot be forward-carried, but a genuine
		// directory-read error here is rare and apply should still succeed.
		a.Reporter.DeferWarn("could not enumerate worktrees for env refresh: %v", err)
		return nil, nil
	}

	// Index prior managed-file entries by the worktree dir they live under, so a
	// skipped-but-live worktree can forward-carry exactly its own entries.
	priorByWorktree := priorManagedFiles(in.existingState)

	var out []ManagedFile
	for _, s := range sessions {
		// Out-of-scope: a removed repo is not an edge state. Skip silently; its
		// entries drop so cleanup prunes them along with the removed clone.
		group, inScope := in.repoGroups[s.Repo]
		if s.Status != worktree.SessionStatusActive || !inScope {
			continue
		}
		if _, ok := in.repoIndex[s.Repo]; !ok {
			continue
		}

		wtPath := s.WorktreePath

		// Missing working dir -> absent. Warn, skip, do NOT forward-carry: the
		// files are gone, so cleanup pruning the stale entries is correct.
		if _, statErr := os.Stat(wtPath); statErr != nil {
			a.Reporter.DeferWarn("worktree %s (repo %s) directory is missing; skipping content and setup", wtPath, s.Repo)
			continue
		}

		// Attached -> another process holds the lock. Skip-but-live: forward-carry.
		// reapStale MUST be false; apply must never reap another process's lock.
		if _, avail, _ := worktree.ReadAttachState(wtPath, false); avail == worktree.AttachAttached {
			a.Reporter.DeferWarn("worktree %s (repo %s) is attached (locked) by another process; skipping content and setup", wtPath, s.Repo)
			out = append(out, forwardCarry(priorByWorktree, wtPath)...)
			continue
		}

		// Detached -> git no longer registers the path against its clone. Skip-but-
		// live: forward-carry. An undetectable worktree defaults to skip.
		cloneDir := filepath.Join(in.instanceRoot, group, s.Repo)
		if !gitRegistered(cloneDir, wtPath) {
			a.Reporter.DeferWarn("worktree %s (repo %s) is not registered with git (detached); skipping content and setup", wtPath, s.Repo)
			out = append(out, forwardCarry(priorByWorktree, wtPath)...)
			continue
		}

		// Included: refresh via the inherit path. Failure to refresh a single
		// worktree is non-fatal — warn, forward-carry its prior entries (it is
		// live), and move on rather than failing the whole apply.
		var setup SetupResult
		var delivered []string
		written, refreshErr := ApplyToWorktree(
			in.cfg, in.configDir, in.instanceRoot, wtPath, group, s.Repo,
			s.Purpose, s.EffectiveBranchName(),
			WorktreeApplyOptions{
				Exempt:                in.exempt,
				OverlayDir:            in.overlayDir,
				AllowPlaintextSecrets: in.allowPlaintextSecrets,
				Stderr:                a.Reporter.Writer(),
				// The pipeline's own reporter and redactor, so a worktree's
				// setup output is announced and scrubbed exactly as the clone's
				// is, and its failures land in the same deferred-warning stream.
				Reporter:               a.Reporter,
				Redactor:               in.redactor,
				Setup:                  &setup,
				DeliveredSkills:        &delivered,
				GlobalEnvExamplePolicy: in.globalEnvExamplePolicy,
				GlobalEnvOutput:        in.globalEnvOutput,
				DeveloperHome:          a.DeveloperHome,
				// Decision 9: give the worktree the same delegation configuration
				// the clone got on this apply, so the two do not drift.
				WorktreeDelegation: in.worktreeDelegation,
				SetupTerminal:      a.SetupTerminal,
			},
		)
		if refreshErr != nil {
			a.Reporter.DeferWarn("could not refresh env for worktree %s (repo %s): %v; retaining prior managed entries", wtPath, s.Repo, refreshErr)
			out = append(out, forwardCarry(priorByWorktree, wtPath)...)
			continue
		}

		// A setup failure in this worktree is data, not an error: it never
		// reached refreshErr above, so the worktree keeps its content and the
		// apply keeps going. It is reported here and counted in the verdict,
		// named by worktree so a repo failing in several trees does not render
		// as its own name repeated.
		var worktreeSetupFailed bool
		for _, sr := range setup.Scripts {
			if sr.Error != nil {
				worktreeSetupFailed = true
				a.Reporter.DeferWarn("setup script %s failed in worktree %s (repo %s): %v",
					sr.Name, wtPath, s.Repo, sr.Error)
			}
		}
		if worktreeSetupFailed && in.setupIncomplete != nil {
			*in.setupIncomplete = append(*in.setupIncomplete, worktreeSetupLocation(s.Repo, wtPath))
		}

		// The written paths reach the worktree's removal verdict through
		// managed_files below. The delivered plugin skills don't (a link or a
		// copied tree isn't hashed as a file there), so the worktree's own
		// record is refreshed for them, and only them. A failure leaves the
		// record as it was, which can only keep the worktree at removal.
		if len(delivered) > 0 {
			if err := worktree.RefreshIgnoredBaseline(context.Background(), sessionsDir, s.SessionID, wtPath, delivered, worktree.StdGitInvoker{}); err != nil {
				a.Reporter.DeferWarn("could not update the recorded ignored files of worktree %s (repo %s): %v", wtPath, s.Repo, err)
			}
		}

		for _, p := range written {
			hash, hashErr := HashFile(p)
			if hashErr != nil {
				a.Reporter.DeferWarn("could not hash refreshed worktree file %s: %v", p, hashErr)
				// Without a record the file would read as stale, and the
				// clean-up would delete what this run just wrote.
				out = append(out, recordsOf(priorByWorktree, p)...)
				continue
			}
			out = append(out, ManagedFile{
				Path:        p,
				ContentHash: hash,
				Generated:   in.now,
			})
		}
	}

	return out, nil
}

// priorManagedFiles returns the prior state's managed-file entries, or nil when
// no prior state exists. forwardCarry filters this list by worktree dir to carry
// a skipped-but-live worktree's own entries forward.
func priorManagedFiles(state *InstanceState) []ManagedFile {
	if state == nil {
		return nil
	}
	return state.ManagedFiles
}

// forwardCarry returns the prior managed-file entries that live under
// worktreePath, copied verbatim (no re-hash, no byte rewrite). This is the
// data-loss guard for skipped-but-live worktrees: re-adding their entries to the
// current result keeps cleanRemovedFiles from deleting their live secret files.
// An entry recorded under another spelling of the worktree's path is carried
// too.
func forwardCarry(prior []ManagedFile, worktreePath string) []ManagedFile {
	dir, dirErr := ResolvePath(worktreePath)
	var carried []ManagedFile
	for _, mf := range prior {
		under := pathUnder(worktreePath, mf.Path)
		if !under && dirErr == nil {
			place, err := recordedPlace(mf.Path)
			under = err == nil && pathUnder(dir, place)
		}
		if under {
			carried = append(carried, mf)
		}
	}
	return carried
}

// pathUnder reports whether candidate is at or under dir. Both are cleaned and
// compared via filepath.Rel; a candidate that escapes dir (rel begins with "..")
// is not under it.
func pathUnder(dir, candidate string) bool {
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(candidate))
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// gitRegistersWorktree reports whether git still registers worktreePath as a
// worktree of the clone at cloneDir, via a `git worktree list --porcelain`
// cross-check. A failed git invocation (clone not a git repo, git absent) makes
// the worktree undetectable; the caller defaults such cases to skip-with-warning.
// It is apply's own git call, not the destroy scan's, so it doesn't go through
// a scan's command builder.
func gitRegistersWorktree(cloneDir, worktreePath string) bool {
	out, err := gitCommand(context.Background(), "-C", cloneDir, "worktree", "list", "--porcelain").Output()
	if err != nil {
		return false
	}
	entries := parseWorktreeList(string(out))
	target, err := filepath.Abs(worktreePath)
	if err != nil {
		target = worktreePath
	}
	for _, e := range entries {
		p := e.path
		abs, err := filepath.Abs(p)
		if err != nil {
			abs = p
		}
		if filepath.Clean(abs) == filepath.Clean(target) {
			return true
		}
	}
	return false
}

// cleanRemovedGroupDirs removes empty group directories for repos that
// existed in the previous state but are no longer present.
func (a *Applier) cleanRemovedGroupDirs(existingState *InstanceState, result *pipelineResult, instanceRoot string) {
	// Build set of current group names.
	currentGroups := make(map[string]bool)
	for _, cr := range result.classified {
		currentGroups[cr.Group] = true
	}

	// Check previous classified repos by looking at managed file paths
	// to infer group directories. We check if group dirs that held repos
	// in the previous state are now empty.
	entries, err := os.ReadDir(instanceRoot)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if name == StateDir {
			continue
		}
		if currentGroups[name] {
			continue
		}
		groupDir := filepath.Join(instanceRoot, name)
		// Only remove if empty.
		subEntries, err := os.ReadDir(groupDir)
		if err != nil {
			continue
		}
		if len(subEntries) == 0 {
			os.Remove(groupDir)
		}
	}
}

// instanceNumberFromName derives the InstanceNumber to store from the instance
// directory name. For the base instance (name == configName) it returns 1.
// For numbered instances (configName-N) it returns N. For custom-suffix names
// (configName-hotfix) it returns 0 so the status display omits the number.
func instanceNumberFromName(configName, instanceName string) int {
	if instanceName == configName {
		return 1
	}
	if strings.HasPrefix(instanceName, configName+"-") {
		suffix := instanceName[len(configName)+1:]
		if n, err := strconv.Atoi(suffix); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

// worktreeFallbackDisclosure is the pure decision for what to disclose about
// the worktree-delegation fallback on a given apply. It is the single testable
// seam for the disclosure policy from design Decision 4:
//
//   - When the harness SUPPORTS worktree hooks (supported=true), nothing is
//     disclosed (warn=false, explain=false): the hooks are installed silently.
//   - When the harness does NOT support hooks (supported=false), the
//     every-apply current-state warning ALWAYS fires (warn=true), and the
//     one-time first-encounter explainer fires only when it has not already
//     been disclosed (explain = !alreadyDisclosed).
//
// alreadyDisclosed is noticeDisclosed(existingState, noticeWorktreeFallback)
// from the caller; passing the bool keeps this function pure and trivially
// testable without an InstanceState fixture.
func worktreeFallbackDisclosure(supported, alreadyDisclosed bool) (warn, explain bool) {
	if supported {
		return false, false
	}
	return true, !alreadyDisclosed
}

// sliceContains reports whether s contains elem.
func sliceContains(s []string, elem string) bool {
	for _, v := range s {
		if v == elem {
			return true
		}
	}
	return false
}

// saveWorkspaceRootDisclosures merges new notice keys into the workspace root
// state file. It is a best-effort call: errors are silently ignored because a
// failed write only means the notice reappears on the next run — a recoverable
// annoyance rather than a data-loss scenario.
//
// The keys go on top of what the state file holds now, not of a state the
// caller loaded earlier. A fresh state is only written when no root state file
// is there: one that exists but can't be read is left alone, so fields like
// OverlayURL and earlier disclosures are never overwritten by an empty state.
//
// The state is read, merged and written under the root's snapshot lock (see
// lockRootState), so a refresh can't replace .niwa/ in between. When the lock
// can't be had within noticeSaveWait, nothing is written.
func saveWorkspaceRootDisclosures(workspaceRoot string, newNotices []string) {
	if len(newNotices) == 0 {
		return
	}
	release, err := lockRootState(workspaceRoot, noticeSaveWait)
	if err != nil {
		return
	}
	defer release()
	if !workspaceRootHoldsState(workspaceRoot) {
		return
	}
	s, err := LoadState(workspaceRoot)
	if errors.Is(err, fs.ErrNotExist) {
		s = &InstanceState{}
	} else if err != nil {
		return
	}
	s.DisclosedNotices = mergeDisclosedNotices(s.DisclosedNotices, newNotices)
	_ = writeState(workspaceRoot, s)
}

// workspaceRootHoldsState reports whether workspaceRoot is a multi-instance
// workspace root, whose own state file carries workspace-level disclosures.
//
// It guards against single-instance layouts where workspaceRoot ==
// filepath.Dir(instanceRoot) escapes the actual workspace (e.g.,
// instanceRoot=/tmp/myws → workspaceRoot=/tmp). In those layouts
// the per-instance state file IS the workspace root state file —
// disclosures get carried by the instance's own save. We detect
// the layout by checking for the workspace.toml that init writes:
// multi-instance has it at workspaceRoot/.niwa/, single-instance
// does not.
func workspaceRootHoldsState(workspaceRoot string) bool {
	_, err := os.Stat(filepath.Join(workspaceRoot, StateDir, WorkspaceConfigFile))
	return err == nil
}

// emitRotatedFiles prints `rotated <path>` to stderrOut for every
// managed file in the new pipeline result whose SourceFingerprint
// differs from the previous state's entry for the same path AND whose
// difference is driven by at least one vault SourceEntry with a
// changed VersionToken (i.e., the upstream provider returned a new
// revision for a key this file depends on).
//
// Brand-new files (no entry in the previous state for the path) are
// SKIPPED: a first-time materialization is not a rotation.
// Plaintext-only changes (content edits in env.files, for example)
// also don't count as rotations — they surface through drift, not
// rotation. This mirrors the semantics described in PRD-vault-
// integration §Rotation AC and matches the user-visible `vault-rotated`
// output emitted by `niwa status --check-vault`.
func emitRotatedFiles(prev *InstanceState, result *pipelineResult, stderrOut io.Writer) {
	if prev == nil {
		return
	}

	// Index previous managed files by path for O(1) lookup. A nil
	// result or empty ManagedFiles list yields an empty map, in which
	// case the loop below finds no matches and emits nothing — the
	// correct "no rotations to report" path.
	prevByPath := make(map[string]ManagedFile, len(prev.ManagedFiles))
	for _, mf := range prev.ManagedFiles {
		prevByPath[mf.Path] = mf
	}

	for _, mfNew := range result.managedFiles {
		mfOld, existed := prevByPath[mfNew.Path]
		if !existed {
			// First-time materialization, not a rotation.
			continue
		}
		if mfNew.SourceFingerprint == mfOld.SourceFingerprint {
			continue
		}
		if !hasVaultRotation(mfOld.Sources, mfNew.Sources) {
			continue
		}
		fmt.Fprintf(stderrOut, "rotated %s\n", mfNew.Path)
	}
}

// hasVaultRotation reports whether any vault SourceEntry in newSources
// has a different VersionToken than the same-SourceID entry in
// oldSources. A new vault source (not present in oldSources) also
// counts as a rotation relative to the previous state because the file
// is now backed by a vault key it wasn't backed by before.
//
// Only vault sources drive rotation output. A plaintext-source change
// (different file content hash) is drift, not rotation, and is
// reported via the existing drift-check path in niwa status.
func hasVaultRotation(oldSources, newSources []SourceEntry) bool {
	oldTokens := make(map[string]string, len(oldSources))
	for _, s := range oldSources {
		if s.Kind == SourceKindVault {
			oldTokens[s.SourceID] = s.VersionToken
		}
	}
	for _, s := range newSources {
		if s.Kind != SourceKindVault {
			continue
		}
		oldToken, existed := oldTokens[s.SourceID]
		if !existed {
			return true
		}
		if oldToken != s.VersionToken {
			return true
		}
	}
	return false
}

// repoAlreadyCloned checks if a directory has a .git marker, indicating
// it was previously cloned.
func repoAlreadyCloned(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

// mirrorPlan is the pipeline's mirror step. It checks the host mirror of each
// classified repo that has one, or that a clone in any of the workspace's
// instances borrows from, restores a broken one and refreshes a healthy one
// from its remote, pruning nothing (every command that reaches here builds
// instances, so each brings its mirrors up to date once). Every clone on disk
// is passed, not just this instance's, because a mirror serves the whole
// workspace: the lenient walk (hostdir.Clones), with kept and half-created
// instances and repos the config doesn't name, for the check and the probe,
// and the strict walk (hostdir.StrictClones) as the scan that alone can
// authorize removing a retired store. Every result that isn't a healthy
// mirror, and a healthy one whose refresh or mirror log write failed, becomes
// a warning (ReportMirrorResult); none fails the command, which carries on
// whatever the result.
//
// A repo borrowEnabled turns off is checked only while a clone on disk
// borrows from its stable path (checksMirrorOf): once its last borrower is
// dissociated, apply neither checks nor restores its mirror (PRD R6).
//
// It also decides, for each repo this pipeline will clone new, whether the
// clone borrows (choice), seeding the mirror of a borrowing repo that has
// none.
//
// The work is split per repository so that each repository's clone can start
// the moment its own mirror is ready rather than once every mirror is, and so
// a program reading the progress stream sees each repository finish as its
// clone ends (tsukumogami/niwa#880). planMirrors builds the plan from the
// pipeline goroutine, run does one task's work and may run on any goroutine,
// and finish records and reports one task's result, from the pipeline
// goroutine only: the Applier's mirrorsChecked, the Reporter and
// MirrorResults are touched by planMirrors and finish alone.
//
// The tasks of different repositories run at once, the checks of existing
// mirrors included, which used to run one after another. That is what the
// split needs: a check refreshes its mirror from the remote, so a check
// waiting behind another repository's refresh would hold its clone, and its
// finish, behind that repository's download. Different repositories' mirrors
// are different mirrors under their own locks, and seeds already ran at once
// through the same code. A repository's clone still starts only after its own
// task ends.
//
// A layout with no workspace root still runs the check, keyed by the
// directory above the instance; only planMirrors stops it borrowing or
// seeding. That is deliberate. With nothing under that key the check only
// reads (mirror.Mirrored finds no mirror and no borrower) and creates
// nothing. A mirror that is there, such as one an older clone still borrows
// from, keeps being checked and restored, so that clone keeps reading its
// history.
//
// The mirrors live under the developer's home, so an Applier without
// DeveloperHome (the unit suites) skips the check rather than reach the real
// one, and every clone is full. A root-level apply reaches this once per
// instance with the same Applier; each mirror is checked on the first pass
// only, so the command logs one check line per mirror, and the later passes
// skip it and choose on the first pass's result.
//
// The command named in the log is the pipeline's own; MirrorCommand replaces
// it when set, and MirrorLockWait and MirrorResults pass through as described
// on the Applier.
type mirrorPlan struct {
	a    *Applier
	opts mirror.Options
	// tasks is one per repository whose mirror this pipeline checks, in
	// repo order. A task seeds the mirror too when the check finds none and
	// the repository's new clone is to borrow.
	tasks []mirrorTask
	// choices is the borrow choice of each repository this pipeline clones
	// new, by name. planMirrors fills in every choice it can make before any
	// mirror is touched; finish adds each remaining one as its task ends.
	choices map[string]borrowChoice
	// candidates holds the repositories whose choice waits on their task.
	candidates map[string]bool
}

// mirrorTask is one repository's mirror work: a check of its mirror
// (mirror.EnsureHealthy, which the mirror.Mirrored filter in it narrows to a
// mirror on disk or with a borrower), then, when that checked nothing and
// seed is set, a first build (mirror.Seed).
type mirrorTask struct {
	repo mirror.Repo
	seed bool
}

// mirrorDone is what one mirrorTask came to: the result, when the check or
// the seed gave one, and whether it was a seed's.
type mirrorDone struct {
	task   mirrorTask
	res    mirror.Result
	ok     bool
	seeded bool
}

// planMirrors decides each repository's mirror work and every borrow choice
// it can make before a mirror is touched. It returns nil when the Applier
// has no DeveloperHome or there is nothing to clone: then no mirror is
// checked and every clone is full with no notice.
func (a *Applier) planMirrors(cfg *config.WorkspaceConfig, classified []ClassifiedRepo, instanceRoot, command string) *mirrorPlan {
	if a.DeveloperHome == "" || len(classified) == 0 {
		return nil
	}
	workspaceRoot := filepath.Dir(instanceRoot)
	home := a.DeveloperHome
	// Every clone on disk, kept and half-created instances and repos the
	// config no longer names included, not the config's repos in the
	// instances with a state file: a borrower the config can't see still
	// breaks when its mirror does. A root that can't be listed still has this
	// instance, whose clones are added so a borrower here is found.
	clones := hostdir.Clones(home, workspaceRoot)
	for _, c := range hostdir.InstanceClones(instanceRoot) {
		if !slices.Contains(clones, c) {
			clones = append(clones, c)
		}
	}

	if a.mirrorsChecked == nil {
		a.mirrorsChecked = map[string]mirrorCheck{}
	}
	if a.MirrorCommand != "" {
		command = a.MirrorCommand
	}
	p := &mirrorPlan{
		a: a,
		opts: mirror.Options{
			Home:          home,
			WorkspaceRoot: workspaceRoot,
			Instances:     clones,
			Scan:          func() ([]string, error) { return hostdir.StrictClones(home, workspaceRoot) },
			LockWait:      a.MirrorLockWait,
			Command:       command,
			Refresh:       true,
		},
		choices:    map[string]borrowChoice{},
		candidates: map[string]bool{},
	}

	// A layout with no workspace root (workspaceRootHoldsState) gets no
	// choices and seeds nothing, so every new clone is full with no notice.
	// There the instance is the root, and the directory above it is no
	// workspace to key a mirror by. Its mirrors are still checked.
	borrowing := workspaceRootHoldsState(workspaceRoot)
	for _, cr := range classified {
		name := cr.Repo.Name
		stable := mirror.StablePath(home, workspaceRoot, name)
		_, checked := a.mirrorsChecked[stable]
		candidate := false
		if borrowing && borrowEnabled(cfg, name) && !repoAlreadyCloned(filepath.Join(instanceRoot, cr.Group, name)) {
			if !mirror.ValidRepoID(name) {
				p.choices[name] = borrowChoice{fallback: fallbackInvalidRepoID}
			} else if checked {
				p.choices[name] = p.choice(name)
			} else {
				candidate = true
				p.candidates[name] = true
			}
		}
		if checked || !checksMirrorOf(borrowEnabled(cfg, name), clones, home, workspaceRoot, name) {
			continue
		}
		p.tasks = append(p.tasks, mirrorTask{
			repo: mirror.Repo{ID: name, URL: RepoCloneURL(cfg, name, cr.Repo.SSHURL, cr.Repo.CloneURL)},
			seed: candidate,
		})
	}
	return p
}

// run does one task's mirror work. It touches nothing but the mirror, so any
// goroutine may run it, and tasks of different repositories at once.
func (p *mirrorPlan) run(ctx context.Context, t mirrorTask) mirrorDone {
	d := mirrorDone{task: t}
	if rs := mirror.EnsureHealthy(ctx, p.opts, []mirror.Repo{t.repo}); len(rs) > 0 {
		d.res, d.ok = rs[0], true
		return d
	}
	if t.seed {
		d.res, d.ok, d.seeded = mirror.Seed(ctx, p.opts, t.repo), true, true
	}
	return d
}

// finish records a task's result in the Applier's mirrorsChecked, reports it
// and, for a repository whose new clone was waiting on it, makes its borrow
// choice. It returns that choice; a repository with no choice gets the zero
// one, a full clone with no notice. Call it from the planning goroutine only.
//
// A check's result that isn't a healthy mirror, or whose log couldn't be
// written, is reported (ReportMirrorResult) and collected in MirrorResults. A
// seed prints nothing when it builds the mirror; one that fails is reported
// by the fallback warning its clone gets, with the seed's error as a log
// line, and a failed mirror log write is a warning. Seeds aren't added to
// MirrorResults: the hook carries the fallback line.
func (p *mirrorPlan) finish(d mirrorDone) borrowChoice {
	a := p.a
	name := d.task.repo.ID
	if d.ok {
		stable := d.res.StablePath
		if d.seeded || stable == "" {
			stable = mirror.StablePath(p.opts.Home, p.opts.WorkspaceRoot, name)
		}
		a.mirrorsChecked[stable] = mirrorCheck{res: d.res, seeded: d.seeded}
		if d.seeded {
			id := mirror.CleanText(d.res.RepoID)
			if !d.res.Usable() && d.res.Err != nil {
				a.Reporter.Log("mirror %s: building the first mirror failed: %s", id, mirror.CleanText(d.res.Err.Error()))
			}
			if d.res.LogErr != nil {
				a.Reporter.Warn("mirror %s: writing the mirror log failed: %s", id, mirror.CleanText(d.res.LogErr.Error()))
			}
		} else {
			// A healthy mirror is collected only when its log couldn't be
			// written, so the hook's context carries that warning too. One
			// whose refresh failed is still usable: it's reported, never
			// collected.
			if a.MirrorResults != nil && (d.res.Outcome != mirror.OutcomeHealthy || d.res.LogErr != nil) {
				*a.MirrorResults = append(*a.MirrorResults, d.res)
			}
			ReportMirrorResult(a.Reporter, d.res)
		}
	}
	if p.candidates[name] {
		p.choices[name] = p.choice(name)
	}
	return p.choices[name]
}

// choice is the borrow choice of a repository whose mirror was checked or
// seeded: borrow when the mirror is usable, and otherwise clone in full with
// the reason. mirror-busy is a mirror another command held,
// mirror-seed-failed a first build that failed, and mirror-restore-failed one
// the check found broken and couldn't restore.
func (p *mirrorPlan) choice(name string) borrowChoice {
	stable := mirror.StablePath(p.opts.Home, p.opts.WorkspaceRoot, name)
	mc := p.a.mirrorsChecked[stable]
	switch {
	case mc.res.Usable():
		return borrowChoice{source: &borrowSource{
			repoID:        name,
			home:          p.opts.Home,
			workspaceRoot: p.opts.WorkspaceRoot,
			stable:        stable,
			lockWait:      p.opts.LockWait,
		}}
	case mc.res.Outcome == mirror.OutcomeBusy:
		return borrowChoice{fallback: fallbackMirrorBusy}
	case mc.seeded:
		return borrowChoice{fallback: fallbackSeedFailed}
	default:
		return borrowChoice{fallback: fallbackRestoreFailed}
	}
}

// checksMirrorOf reports whether the mirror step (mirrorPlan) passes repo's
// mirror to the check. A repo with borrowing on (on) keeps the check it always had, which
// mirror.Mirrored narrows to repos with a mirror on disk or a borrower. A repo
// with borrowing off gets no mirror of its own, so it's checked only while a
// clone among clones still borrows from its stable path, through its
// alternates file or the one a dissociate sets aside (mirror.BorrowsFrom):
// that clone still breaks when the mirror does. After its last borrower is
// dissociated, this check leaves the mirror alone until the user deletes it.
//
// Only this check, the one every instance-building command runs, applies the
// rule. The SessionStart hook's check when it provisions nothing
// (checkRecordedMirrors) and niwa worktree create's (checkWorktreeMirror)
// still check any mirror they find on disk. They build no instance and seed
// no mirror, so keeping an off repo's mirror there costs a check, never a
// new mirror, and erring that way can't leave a borrower without one.
func checksMirrorOf(on bool, clones []string, home, workspaceRoot, repo string) bool {
	return on || mirror.BorrowsFrom(clones, home, workspaceRoot, repo)
}

// mirrorCheck is what an Applier's check or seed of one mirror came to.
// seeded says the result is a first build's (mirror.Seed), not a check of a
// mirror that was there.
type mirrorCheck struct {
	res    mirror.Result
	seeded bool
}

// ReportMirrorResult warns about a mirror that isn't healthy, in the one form
// every command that checks mirrors prints:
// "warning: mirror <id>: fault <fault>, result <result>", with the error
// after it when there is one. A healthy mirror whose refresh failed prints
// "warning: mirror <id>: refresh failed: <err>"; any other healthy mirror
// prints nothing.
//
// After a restore's warning come the borrower refs it left unrecoverable
// (Result.Unrecoverable): a warning for each lost local branch, tag or
// detached HEAD, then, at lower severity through Log, a line for each stale
// remote-tracking ref. Their names were cleaned when the LostRef was built.
//
// Last, when the mirror log couldn't be written (Result.LogErr), healthy
// mirrors included, comes "warning: mirror <id>: writing the mirror log
// failed: <err>".
//
// The repo id and the text of Err and LogErr are printed through
// mirror.CleanText: git, the system or a remote can put any byte in an
// error, and a config can give a repo any name, so each comes out as one
// bounded run of printable ASCII and can't forge or break a line.
func ReportMirrorResult(r *Reporter, res mirror.Result) {
	id := mirror.CleanText(res.RepoID)
	switch {
	case res.Outcome == mirror.OutcomeHealthy && res.Err != nil:
		r.Warn("mirror %s: refresh failed: %s", id, mirror.CleanText(res.Err.Error()))
	case res.Outcome == mirror.OutcomeHealthy:
	case res.Err != nil:
		r.Warn("mirror %s: fault %s, result %s: %s", id, res.Fault, res.Outcome, mirror.CleanText(res.Err.Error()))
	default:
		r.Warn("mirror %s: fault %s, result %s", id, res.Fault, res.Outcome)
	}
	for _, l := range res.Unrecoverable {
		if !l.RemoteTracking {
			r.Warn("%s", lostRefWarning(id, l))
		}
	}
	for _, l := range res.Unrecoverable {
		if !l.RemoteTracking {
			continue
		}
		next := "if it stops that clone's fetch, niwa apply drops the ref once the commit is proven gone; if the remote deleted the branch, git fetch --prune there drops it too"
		if !strings.HasPrefix(l.Ref, originRefs) {
			next = "it isn't origin's, so niwa leaves the ref to you"
		}
		r.Log("mirror %s: %s in %s is stale: commit %s is gone from the remote and the mirror that kept it was lost; %s",
			id, l.Ref, l.Instance, l.MissingCommit, next)
	}
	if res.LogErr != nil {
		r.Warn("mirror %s: writing the mirror log failed: %s", id, mirror.CleanText(res.LogErr.Error()))
	}
}

// lostRefWarning is the warning for a lost local branch, tag or detached
// HEAD, without the "warning: " prefix: the clone, the ref, the missing
// commit and why it's gone, then for a branch its unpushed commits, which
// are intact, and its lost files with whether the working tree holds each.
func lostRefWarning(repoID string, l mirror.LostRef) string {
	var b strings.Builder
	fmt.Fprintf(&b, "mirror %s: %s in %s is unrecoverable: it is built on commit %s, which was pushed and later deleted from the remote; the mirror that kept it was lost and the remote no longer serves it",
		repoID, l.Ref, l.Instance, l.MissingCommit)
	if len(l.OwnCommits) > 0 {
		fmt.Fprintf(&b, "; its unpushed commits are intact: %s", strings.Join(l.OwnCommits, ", "))
	}
	if len(l.LostFiles) > 0 {
		files := make([]string, 0, len(l.LostFiles))
		for _, f := range l.LostFiles {
			where := "not in the working tree"
			if f.InWorkingTree {
				where = "in the working tree"
			}
			files = append(files, fmt.Sprintf("%s (%s)", f.Path, where))
		}
		fmt.Fprintf(&b, "; lost files: %s", strings.Join(files, ", "))
	}
	return b.String()
}

// cloneWorker pulls jobs from the jobs channel until it is closed, clones or
// syncs each repo, and sends a cloneResult for each. Workers use a no-op
// reporter so all Reporter calls remain on the orchestrator goroutine.
func (a *Applier) cloneWorker(ctx context.Context, jobs <-chan cloneJob, results chan<- cloneResult) {
	noop := NewReporterWithTTY(io.Discard, false)
	for job := range jobs {
		if job.announce {
			results <- cloneResult{name: job.cr.Repo.Name, started: true}
		}
		// An unattended run bounds each clone, so one that never finishes
		// fails as a clone instead of holding the run.
		cloneCtx, cancelClone := unattendedCloneContext(ctx)
		var cloned bool
		var retries int
		var fallback string
		var err error
		if job.target, err = lookAtCloneTarget(job.targetDir); err == nil {
			cloned, retries, _, fallback, err = a.cloneNew(cloneCtx, job, noop)
		}
		cancelClone()
		if err != nil {
			var occupied *occupiedTargetError
			if errors.As(err, &occupied) {
				// Something niwa didn't put there may be in the directory, so
				// nothing later in the run removes anything from it.
				job.target = cloneTarget{}
			}
			results <- cloneResult{
				name:      job.cr.Repo.Name,
				cloneURL:  job.cloneURL,
				targetDir: job.targetDir,
				retries:   retries,
				err:       err,
				target:    job.target,
			}
			continue
		}
		var syncWarn string
		var dropped []unreadableRef
		var blocked *blockedClone
		if !cloned && !job.noPull {
			result, syncErr := SyncRepo(ctx, job.targetDir, job.defaultBranch, job.gone, noop)
			dropped = result.Dropped
			if len(result.Blocked) > 0 {
				blocked = &blockedClone{
					Repo: job.cr.Repo.Name, Dir: job.targetDir,
					MoveTo: result.MoveTo, Refs: result.Blocked,
				}
			}
			if result.Action == "fetch-failed" {
				syncWarn = fmt.Sprintf("could not fetch %s: %s", job.cr.Repo.Name, result.Reason)
			}
			if syncErr != nil {
				if syncWarn != "" {
					syncWarn += "; "
				}
				syncWarn += fmt.Sprintf("sync failed for %s: %v", job.cr.Repo.Name, syncErr)
			}
		}
		results <- cloneResult{
			name:      job.cr.Repo.Name,
			cloneURL:  job.cloneURL,
			targetDir: job.targetDir,
			target:    job.target,
			cloned:    cloned,
			retries:   retries,
			fallback:  fallback,
			syncWarn:  syncWarn,
			dropped:   dropped,
			blocked:   blocked,
		}
	}
}

// cloneWithRetry clones a single repo, retrying transient failures over
// cloneBackoff. It returns whether a fresh clone was performed, how many
// retries were spent before success (0 when the first attempt succeeded or the
// repo already existed), and the final error.
//
// A permanent failure (isPermanentCloneError) is not retried. Between attempts
// the partially-written target directory is removed so the next clone starts
// clean; a git clone that fails typically leaves a half-populated dir that
// would otherwise make the retry a no-op or fail on a non-empty target.
// Context cancellation aborts the wait and returns ctx.Err().
//
// Only a target that was missing or empty when the worker looked is cleared
// (job.target). It is checked to be so still (checkStillFresh) before each
// attempt, when the wait for one is cut short, and when git says the directory
// isn't empty, so a file that appeared after the last attempt was cleared and
// before the next one's git started is kept.
func (a *Applier) cloneWithRetry(ctx context.Context, job cloneJob, r *Reporter) (cloned bool, retries int, err error) {
	cloneOnce := a.cloneRepo
	if cloneOnce == nil {
		cloneOnce = a.Cloner.CloneWithBranch
	}
	// stillFresh is checkStillFresh for a target that was missing or empty,
	// with the last attempt's failure, if any, added to its error.
	stillFresh := func(before error) error {
		if !job.target.fresh {
			return nil
		}
		freshErr := checkStillFresh(job.targetDir)
		if freshErr != nil && before != nil {
			return fmt.Errorf("%w; the last attempt failed: %v", freshErr, before)
		}
		return freshErr
	}
	attempts := len(cloneBackoff) + 1
	for i := 0; i < attempts; i++ {
		if freshErr := stillFresh(err); freshErr != nil {
			return false, i, freshErr
		}
		cloned, err = cloneOnce(ctx, job.cloneURL, job.targetDir, job.branch, r)
		if err == nil {
			return cloned, i, nil
		}
		if gitFoundTargetOccupied(err) {
			if freshErr := stillFresh(err); freshErr != nil {
				return false, i, freshErr
			}
		}
		if isPermanentCloneError(err) || i == attempts-1 || ctx.Err() != nil {
			return false, i, err
		}
		// Clear the partial clone so the retry starts from a clean target. A
		// directory that was there before the run stays, emptied.
		job.target.clear(job.targetDir)
		select {
		case <-time.After(cloneBackoff[i]):
		case <-ctx.Done():
			// The caller clears a target whose clone failed, so what turned
			// up during the wait is looked for here too.
			if freshErr := stillFresh(err); freshErr != nil {
				return false, i, freshErr
			}
			return false, i, ctx.Err()
		}
	}
	return false, attempts - 1, err
}

// clearCloneTarget removes what a failed clone attempt left at dir. When keep
// is false it removes dir itself, as a failed clone always has. When keep is
// true dir was there before the run, so it stays: only the entries in it go,
// and the next attempt finds the empty directory git needs. A dir that is no
// longer a directory, a symlink included, is left alone. Callers go through
// cloneTarget.clear, which decides whether anything may be removed at all.
func clearCloneTarget(dir string, keep bool) {
	if !keep {
		_ = os.RemoveAll(dir)
		return
	}
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		_ = os.RemoveAll(filepath.Join(dir, e.Name()))
	}
}

// checkRetryTargets returns an error when a repository a limited run is to
// clone has something at its directory other than an empty directory, or
// when its group directory or its directory is a symlink, whether or not the
// link's target exists. The run then stops before any clone, so it never
// clones into, or removes, a directory holding someone's files, and never
// reaches outside the instance through a link.
func checkRetryTargets(instanceRoot string, repos []ClassifiedRepo) error {
	for _, cr := range repos {
		groupDir := filepath.Join(instanceRoot, cr.Group)
		gfi, err := os.Lstat(groupDir)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return fmt.Errorf("reading %s: %w", groupDir, err)
		case gfi.Mode()&fs.ModeSymlink != 0:
			return fmt.Errorf("%s is a symlink", groupDir)
		case !gfi.IsDir():
			return fmt.Errorf("%s isn't a directory", groupDir)
		}
		dir := filepath.Join(groupDir, cr.Repo.Name)
		fi, err := os.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("reading %s: %w", dir, err)
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s is a symlink", dir)
		}
		if !fi.IsDir() {
			return fmt.Errorf("%s isn't a directory", dir)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return fmt.Errorf("reading %s: %w", dir, err)
		}
		if len(entries) > 0 {
			return fmt.Errorf("%s isn't empty", dir)
		}
	}
	return nil
}

// discoverAllRepos collects repos from all sources, enforcing per-source
// thresholds and detecting cross-source duplicate repo names.
func (a *Applier) discoverAllRepos(ctx context.Context, sources []config.SourceConfig) ([]github.Repo, error) {
	var allRepos []github.Repo
	seen := map[string]string{} // repo name -> source org (for duplicate detection)

	for _, source := range sources {
		repos, err := a.discoverRepos(ctx, source)
		if err != nil {
			return nil, fmt.Errorf("discovering repos for org %q: %w", childoutput.ShownURL(ctx, shownurl.Source(source.Org)), err)
		}

		for _, r := range repos {
			if prevOrg, exists := seen[r.Name]; exists {
				return nil, fmt.Errorf(
					"duplicate repo name %q found in orgs %q and %q; rename or use explicit repos lists to resolve",
					r.Name, childoutput.ShownURL(ctx, shownurl.Source(prevOrg)), childoutput.ShownURL(ctx, shownurl.Source(source.Org)),
				)
			}
			seen[r.Name] = source.Org
		}

		allRepos = append(allRepos, repos...)
	}

	return allRepos, nil
}

// SourceSSHURL is the SSH URL apply records for a repository a source lists
// by name, the URL RepoCloneURL clones it from when no [repos.<name>] url
// overrides it. Reap's removal check builds the same URL through it, so the
// clone URL a unit is judged against is the one apply cloned from.
func SourceSSHURL(org, name string) string {
	return fmt.Sprintf("git@github.com:%s/%s.git", org, name)
}

// privateForkPattern matches the name of a temporary private fork: a repository's
// name, then an advisory id in the character set GitHub documents for one.
var privateForkPattern = regexp.MustCompile(`.-ghsa(-[23456789cfghjmpqrvwx]{4}){3}$`)

// isTemporaryPrivateFork reports whether r is one of GitHub's temporary
// private forks. A public or internal repository with such a name isn't.
func isTemporaryPrivateFork(r github.Repo) bool {
	return r.Visibility == "private" && privateForkPattern.MatchString(r.Name)
}

func (a *Applier) discoverRepos(ctx context.Context, source config.SourceConfig) ([]github.Repo, error) {
	// If the source specifies explicit repos, build the list directly
	// without calling the GitHub API.
	if len(source.Repos) > 0 {
		repos := make([]github.Repo, len(source.Repos))
		for i, name := range source.Repos {
			repos[i] = github.Repo{
				Name:     name,
				SSHURL:   SourceSSHURL(source.Org, name),
				CloneURL: fmt.Sprintf("https://github.com/%s/%s.git", source.Org, name),
			}
		}
		return repos, nil
	}

	// Auto-discover via API.
	repos, err := a.GitHubClient.ListRepos(ctx, source.Org)
	if err != nil {
		return nil, err
	}
	repos = slices.DeleteFunc(slices.Clone(repos), isTemporaryPrivateFork)

	maxRepos := source.MaxRepos
	if maxRepos == 0 {
		maxRepos = DefaultMaxRepos
	}

	if len(repos) > maxRepos {
		return nil, fmt.Errorf(
			"org %q has %d repos, which exceeds the max_repos threshold of %d; "+
				"set max_repos to a higher value in [[sources]] or provide an explicit repos list",
			childoutput.ShownURL(ctx, shownurl.Source(source.Org)), len(repos), maxRepos,
		)
	}

	return repos, nil
}
