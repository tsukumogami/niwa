package provision

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/fallbacknotice"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/githubclient"
	"github.com/tsukumogami/niwa/internal/keyreport"
	"github.com/tsukumogami/niwa/internal/mirror"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Options is what a caller asks of Instance.
type Options struct {
	WorkspaceRoot string
	// Dir is the folder the workspace's configuration is looked up from.
	Dir string
	// InstanceName turns the effective workspace name into the name of the
	// instance to create, and says whether it made that directory to claim the
	// name.
	InstanceName func(configName string) (name string, claimed bool, err error)
	// CheckFolder, when set, is asked about the instance's folder once its lock
	// is held; an error ends the run before anything is made.
	CheckFolder func(path string) error
	// CloneWorkers overrides the machine's clone concurrency when it is > 0.
	CloneWorkers int
	// TakeLock is false for a caller that already holds the instance's lock.
	TakeLock bool
	// Review creates the instance on the review allowlist
	// (workspace.Applier.ReviewInstance).
	Review bool
	// MirrorCommand is the name the mirror log gives this run, and
	// MirrorLockWait how long a restore waits for a mirror's lock. The zero
	// values keep the applier's defaults.
	MirrorCommand  string
	MirrorLockWait time.Duration
	// Output takes the run's progress and warnings.
	Output io.Writer
	// Collect keeps the run's warnings in the result instead: nothing is
	// written anywhere, Output is not used, and what a failed child process
	// printed is in no message, only in its failure.
	Collect bool
	// Create changes what the create does (workspace.CreateOptions).
	Create workspace.CreateOptions
}

// Result carries the outcome of an instance provision. On success it
// holds the instance directory name and its absolute path, mirroring the
// machine surface of `niwa create --json` ({name, path}), which the real
// provisioner reuses. When Create fails, Name and Path are empty but Keys and
// Notices still carry what the run recorded, so the caller can report it.
type Result struct {
	Name string
	Path string

	// Keys are the declared keys the provisioning run could not supply. On the
	// hook path they must travel inside the injected context: the hook's stderr
	// is discarded rather than shown to the agent, and a hook that exits
	// non-zero emits no structured output at all, so a report written anywhere
	// else on a partial provision reaches nobody.
	Keys []keyreport.Entry

	// Notices is what the run's store fallback served, missed or could not
	// write. Like Keys, it is returned on success and on a Create failure,
	// and on the hook's payload paths (success and strict refusal) it goes
	// into the injected context. Unlike Keys, the hook also prints it to
	// stderr on every failure return that writes no payload: its messages
	// tell the operator to run `infisical login`, and a failing hook's stderr
	// is where the operator looks, which PRD R21 requires. The key report
	// keeps its original behaviour there on purpose: nothing asks for it on
	// stderr, and a run with no fallback must print exactly what it did
	// before the store existed. Nil when the run failed before
	// Create; a nil collector renders nothing.
	Notices *fallbacknotice.Collector

	// Mirrors are the host mirrors the run found broken, with what it did
	// about each, and the healthy ones whose mirror log couldn't be written;
	// a healthy mirror with a working log isn't listed (see
	// Applier.MirrorResults). Like Keys they come back on success and on a
	// Create failure. The run has already warned about each on its
	// reporter, stderr unless Collect is set; the hook also puts their notices into the injected context, the only place
	// a session sees them.
	Mirrors []mirror.Result

	// BorrowNotices are the warning lines for the new clones that were to
	// borrow from their host mirror and were made in full instead (see
	// Applier.BorrowNotices). Like Mirrors they come back on success and on a
	// Create failure, have already been warned about on the run's reporter, and the hook puts
	// them into the injected context after the mirror notices.
	BorrowNotices []string

	// Warnings and StepFailures are what a run with Collect kept. They come
	// back on success and on a failure after the configuration was read.
	Warnings     []string
	StepFailures []*childoutput.Failure
}

// Instance creates an instance for a session, with no person attached: the
// SessionStart hook, dispatch, watch, resume and the library come through it.
func Instance(ctx context.Context, opts Options) (res Result, failed error) {
	reporter := workspace.NewReporter(opts.Output)
	if opts.Collect {
		ctx = childoutput.Apart(ctx)
		reporter = workspace.NewCollectingReporter()
		opts.Output = reporter.Writer()
		defer func() {
			kept := reporter.Collected()
			res.Warnings, res.StepFailures = kept.Warnings, kept.Failures
		}()
	}
	configPath, configDir, err := config.DiscoverTo(opts.Output, opts.Dir)
	if err != nil {
		return Result{}, fmt.Errorf("discovering workspace config from %q: %w", opts.Dir, err)
	}

	result, err := config.Load(configPath)
	if err != nil {
		return Result{}, err
	}

	gh, err := githubclient.New(GitHubToken)
	if err != nil {
		return Result{}, err
	}

	applier := newApplier(gh, opts.Output, reporter)
	ConfigureDeveloperHome(applier)
	applier.ReviewInstance = opts.Review
	// Collected rather than rendered: this path has no terminal. The caller
	// decides where the report and the fallback notices go — into the hook's
	// injected context, or onto dispatch's or watch's stderr.
	keys := keyreport.New()
	applier.Keys = keys
	notices := fallbacknotice.New(nil)
	applier.Notices = notices
	var mirrors []mirror.Result
	applier.MirrorResults = &mirrors
	var borrowNotices []string
	applier.BorrowNotices = &borrowNotices
	applier.MirrorCommand = opts.MirrorCommand
	applier.MirrorLockWait = opts.MirrorLockWait

	// Reconcile before the config drives materialization (issue #227). Every
	// dispatched session's instance comes up through here, once, with no apply
	// behind it to correct a stale read.
	result, err = workspace.ReconcileAndReloadConfig(ctx, configPath, gh, applier.Reporter, result)
	if err != nil {
		return Result{}, err
	}
	// No result.Warnings loop here, unlike apply/create/reset: this runs from a
	// Claude hook whose stdout is a protocol, and from the library, whose
	// caller's terminal isn't niwa's to write to.
	cfg := result.Config

	configName, err := removalpass.ResolveEffectiveWorkspaceName(opts.WorkspaceRoot, cfg)
	if err != nil {
		return Result{}, err
	}

	name, claimed, err := opts.InstanceName(configName)
	if err != nil {
		return Result{}, err
	}
	applier.ClaimedInstance = claimed

	ConfigurePluginInstall(applier, false)
	if opts.Collect {
		applier.PrewarmDeclaredPlugins = func(instanceRoot string, r *workspace.Reporter, skip bool) {
			PrewarmDeclaredPluginsWith(ctx, instanceRoot, r, skip)
		}
	}
	// cloneWorkers comes from `niwa dispatch --parallel`; the hook, watch,
	// resume and library callers pass 0 (auto). It wins over clone_workers when > 0.
	applier.CloneWorkers = opts.CloneWorkers

	if globalCfg, gErr := config.LoadGlobalConfig(); gErr == nil {
		if gDir, gErr := config.GlobalConfigDir(); gErr == nil {
			applier.GlobalConfigDir = gDir
		}
		if opts.CloneWorkers <= 0 {
			applier.CloneWorkers = globalCfg.CloneWorkers()
		}
		// The same lookup dispatch's authority step uses to find the overlay,
		// so the overlay provisioning applies is the one authority resolved
		// against. Its only error is a tampered name override, which
		// removalpass.ResolveEffectiveWorkspaceName above has already returned on.
		if url, err := removalpass.RegisteredConfigSourceURL(opts.WorkspaceRoot, cfg, globalCfg); err == nil {
			applier.ConfigSourceURL = url
		}
	}

	// This launch-coupled provisioning path (the Claude SessionStart hook,
	// `niwa dispatch`, `niwa watch`, a `niwa resume` that restores a missing
	// instance, and the library's PrepareInstance, whose caller starts the
	// session) launches a Claude worker into the instance, and it no longer has to say so: the instance is prepared for
	// every agent, so the Claude worker finds what it reads whatever else is
	// also there. Which agents can be launched into it is a separate question,
	// answered by the launch path's own declaration lookup.
	// This path has no command line, which is exactly why strict mode is a
	// workspace setting: `niwa dispatch`, the SessionStart hook, `niwa watch`,
	// `niwa resume` and the library all provision through here and all read it with no flag.
	// cfg is the reconciled config loaded above, so nothing further is needed
	// to make the setting reach them.
	applier.StrictSecrets = config.ResolveStrictSecrets(cfg.Workspace.StrictSecrets, false, false)
	// The create holds the instance's lock until the instance is ready (see
	// runCreate in internal/cli), unless the caller already holds it: resume takes the lock
	// before it restores a missing instance, and the lock isn't reentrant.
	// The name is already claimed or checked free by the caller.
	if opts.TakeLock {
		releaseInstance, lockErr := TakeLock(filepath.Join(opts.WorkspaceRoot, name), "create")
		if lockErr != nil {
			return Result{Keys: keys.Report(), Notices: notices, Mirrors: mirrors, BorrowNotices: borrowNotices}, BusyError(filepath.Join(opts.WorkspaceRoot, name), lockErr)
		}
		defer releaseInstance()
		// The name was checked before the wait for the lock, and its holder
		// may have built there since (a reset deletes the folder and makes it
		// again), so it is checked again now that nothing else can.
		if opts.CheckFolder != nil {
			if err := opts.CheckFolder(filepath.Join(opts.WorkspaceRoot, name)); err != nil {
				return Result{Keys: keys.Report(), Notices: notices, Mirrors: mirrors, BorrowNotices: borrowNotices}, err
			}
		}
	}
	created, err := applier.CreateWith(ctx, cfg, configDir, opts.WorkspaceRoot, name, opts.Create)
	if err != nil {
		// The keys collected before the failure travel with it. A strict
		// refusal is the one failure whose explanation is the report, and the
		// hook caller cannot read it off disk: Create removed the instance it made.
		return Result{Keys: keys.Report(), Notices: notices, Mirrors: mirrors, BorrowNotices: borrowNotices}, err
	}

	return Result{Name: name, Path: created.InstanceRoot, Keys: keys.Report(), Notices: notices, Mirrors: mirrors, BorrowNotices: borrowNotices}, nil
}

// newApplier builds the Applier for provisioning an instance with no
// person attached: the SessionStart hook, dispatch, watch, a resume that
// restores a missing instance and the library all come through Instance.
// SetupTerminal stays false regardless of what the descriptors look like. A hook's stdin is a protocol stream, and a
// dispatched worker may inherit a terminal it must not block on, so a setup
// script there must never be invited to prompt.
func newApplier(gh github.Client, out io.Writer, reporter *workspace.Reporter) *workspace.Applier {
	applier := workspace.NewApplier(gh)
	applier.Reporter = reporter
	applier.Stderr = out
	return applier
}
