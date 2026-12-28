package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/githubclient"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/secret"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/shownurl"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	// verbWorkspaceMake names the command in its refusals.
	verbWorkspaceMake = "workspace make"

	workspaceMakeRepoFlag = "repo"

	// defaultListGroup is the group a repository given no group= goes into.
	defaultListGroup = "repos"
)

func newWorkspaceMakeCmd() *cobra.Command {
	// specs is bound to --repo and read directly: GetStringArray turns a lone
	// --repo "" into an empty list, which would hide the usage error behind
	// repos-empty.
	var specs []string
	cmd := &cobra.Command{
		Use:         "make [--json] --repo <spec> [--repo <spec> ...] <name> <folder>",
		Annotations: map[string]string{applyPipelineAnnotation: "true"},
		Short:       "Make a workspace from a list of repositories",
		Long: `Make a workspace in a folder from a list of repositories, register it under
its name and create its first instance, <folder>/<name>, with every repository
cloned.

Each --repo is a bare URL or name=<n>,group=<g>,url=<url>, where name= and
group= are optional and come first and url= takes the rest of the value. A
repository given no name is named after its URL's last path element without a
trailing .git; one given no group goes into "repos".

The folder is created when it is missing and used when it is an empty
directory. The configuration is written to <folder>/.niwa/workspace.toml with
setup_dir = "" on every repository, so no repository's setup scripts run.

A repository that fails to clone doesn't stop the run: the workspace is kept
with that repository not cloned, the result lists it failed with a reason, and
the run exits 7. Any other failure takes back everything the run made, and so
does a Ctrl-C or a SIGTERM, which stops the clones first. An instance folder
something else was already using is kept, with what the run put there.

--json prints niwa.create.progress/v1 lines as the run goes, then one
niwa.workspace.make/v1 document, or a niwa.refusal/v1 document on a refusal.
Without it the progress goes to standard error and standard output stays
empty. A usage error prints nothing on standard output and exits 2.`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runWorkspaceMake(cmd, args, specs)
		},
	}
	cmd.Flags().Bool(workspaceJSONFlag, false, "print the progress stream and a niwa.workspace.make/v1 document, or a niwa.refusal/v1 document on a refusal")
	cmd.Flags().StringArrayVar(&specs, workspaceMakeRepoFlag, nil, "a repository to clone: a URL, or name=<n>,group=<g>,url=<url> (repeat for each repository)")
	// A usage error prints no document: standard output stays empty.
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return &usageRefusal{err: usageError("niwa: error: %s: %v", verbWorkspaceMake, err)}
	})
	return cmd
}

func runWorkspaceMake(cmd *cobra.Command, args, specs []string) error {
	jsonOut, _ := cmd.Flags().GetBool(workspaceJSONFlag)
	if err := checkWorkspaceMakeArgs(args, specs); err != nil {
		return err
	}
	name, folder := args[0], args[1]
	request := map[string]string{"name": name, "folder": folder}

	out := cmd.OutOrStdout()
	var sink progressSink
	if jsonOut {
		js := newJSONLinesSink(out, nil)
		sink = js
		out = js
	} else {
		sink = newTextSink(cmd.ErrOrStderr())
	}

	err := makeWorkspace(cmd, sink, out, jsonOut, name, folder, specs)
	if err == nil {
		return nil
	}
	// A workspace made with a repository missing isn't a refusal: the result
	// is already printed, and the run exits 7.
	var incomplete *makeIncomplete
	if errors.As(err, &incomplete) {
		return &exitCodeError{code: clidoc.ExitIncomplete, err: incomplete}
	}
	if open := sink.OpenStep(); open != "" {
		sink.StepFinished(open, false)
	}
	err = emitRefusalIfJSON(jsonOut, out, verbWorkspaceMake, request, err)
	reason, _ := refusalReasonAndDetail(err)
	return &reasonLine{err: err, reason: reason}
}

// reasonLine is a make refusal whose human line ends with its reason word, so
// standard error names the word the document carries under --json. Its
// unwrapped error is the refusal itself, so the exit code doesn't change.
type reasonLine struct {
	err    error
	reason string
}

func (e *reasonLine) Error() string { return e.err.Error() + " (" + e.reason + ")" }

func (e *reasonLine) Unwrap() error { return e.err }

// makeFailure is an error a make run met after it claimed its folder. Its
// reason is failed whatever the error inside it says: the run had started
// work, and the step-finished line before the refusal names where it stopped.
type makeFailure struct{ err error }

func (e *makeFailure) Error() string { return e.err.Error() }

func (e *makeFailure) Unwrap() error { return e.err }

// RefusalReason is always failed.
func (e *makeFailure) RefusalReason() string { return clidoc.ReasonFailed }

// makeFailureDetail is the refusal detail of every make failure. The error
// can carry what git or another child printed, which must not reach a field
// a program parses; standard error still has the whole message.
const makeFailureDetail = "the run stopped at the step the last step-finished line names; standard error says why"

// RefusalDetail is the fixed makeFailureDetail, never the error's text.
func (e *makeFailure) RefusalDetail() string { return makeFailureDetail }

// makeIncomplete ends a make run that made the workspace with at least one
// repository not cloned. The result is printed by then; its message is the
// line standard error gets, naming each such repository and its reason.
type makeIncomplete struct {
	name   string
	total  int
	failed []workspace.RepoFailure
}

func (e *makeIncomplete) Error() string {
	parts := make([]string, 0, len(e.failed))
	for _, f := range e.failed {
		parts = append(parts, fmt.Sprintf("%s (%s)", f.Name, f.Reason))
	}
	return fmt.Sprintf("niwa: error: %s: made workspace %s, but %d of %d repositories didn't clone: %s",
		verbWorkspaceMake, e.name, len(e.failed), e.total, strings.Join(parts, ", "))
}

// checkWorkspaceMakeArgs refuses a wrong command line. Every refusal here is
// a usage error, which prints no document.
func checkWorkspaceMakeArgs(args, specs []string) error {
	switch {
	case len(args) < 2:
		return &usageRefusal{err: usageError("niwa: error: %s needs a name and a folder", verbWorkspaceMake)}
	case len(args) > 2:
		return &usageRefusal{err: usageError("niwa: error: %s takes a name and a folder, got %d arguments", verbWorkspaceMake, len(args))}
	}
	for _, a := range args {
		if a == "" {
			return &usageRefusal{err: usageError("niwa: error: %s needs a name and a folder", verbWorkspaceMake)}
		}
		if strings.HasPrefix(a, "-") {
			return &usageRefusal{err: usageError("niwa: error: %s: an argument can't start with '-': %q", verbWorkspaceMake, a)}
		}
	}
	for _, s := range specs {
		if s == "" {
			return &usageRefusal{err: usageError("niwa: error: %s: --repo needs a value", verbWorkspaceMake)}
		}
	}
	return nil
}

// makeWorkspace runs the make: the list's and the folder's checks, the
// claim, then the config, register, clone and content steps, then the result.
// A makeIncomplete it returns comes after the result, which lists a
// repository that didn't clone; every other error is the refusal
// runWorkspaceMake reports. An error after the claim is a makeFailure, and by
// the time it returns the run has rolled back what it recorded making. A
// SIGINT or SIGTERM after the claim is such an error, and niwa then ends by
// that signal (see Execute).
func makeWorkspace(cmd *cobra.Command, sink progressSink, out io.Writer, jsonOut bool, name, folder string, specs []string) error {
	repos, err := listedRepos(name, specs)
	if err != nil {
		return err
	}
	if js, ok := sink.(*jsonLinesSink); ok {
		for _, r := range repos {
			js.order = append(js.order, r.Name)
		}
	}

	if strings.IndexFunc(folder, unicode.IsControl) >= 0 {
		return enginebase.Refuse(clidoc.ReasonFolderInvalid, "the folder path holds a control character")
	}
	globalCfg, err := enginebase.LoadRegistry()
	if err != nil {
		return err
	}
	root, err := resolveMakeFolder(folder)
	if err != nil {
		return err
	}
	if err := checkMakeFolder(root); err != nil {
		return err
	}
	if entry := globalCfg.LookupWorkspace(name); entry != nil && filepath.Clean(entry.Root) != root {
		return enginebase.Refuse(clidoc.ReasonNameRegistered, "workspace name %q is registered at %s", name, entry.Root)
	}
	// The last check before the claim, the run's first write.
	gh, err := githubclient.New(provision.GitHubToken)
	if err != nil {
		return enginebase.Refuse(clidoc.ReasonGitHubAPIURLInvalid, "%v", err)
	}
	// From the claim on, a signal stops the run's git commands and fails the
	// run, so the rollback below takes back what it made, inside the
	// handler's grace period.
	ctx, releaseInterrupt := interruptOnSignal(contextOrBackground(cmd.Context()))
	defer releaseInterrupt()
	rb, err := claimMakeFolder(root)
	if err != nil {
		return err
	}

	instancePath, failed, err := runClaimedMake(ctx, cmd, sink, rb, gh, globalCfg, name, repos)
	// Not every step watches ctx, so a signal that came in one is read here,
	// and the finished workspace goes too. From the release on, a signal ends
	// niwa at once: one that falls between here and the result leaves a
	// finished workspace whose result wasn't printed.
	if err == nil && !dispatchInterrupted(ctx) {
		releaseInterrupt()
	}
	if dispatchInterrupted(ctx) {
		made, notice := "what it made", ""
		var kept *workspace.KeptInstanceError
		if errors.As(err, &kept) {
			made, notice = "what it made outside the instance folder", "\n"+kept.Notice()
			err = kept.Err
		}
		// The run's own error is shown too: it can be a failure that the
		// signal didn't cause.
		own := ""
		if err != nil {
			own = fmt.Sprintf(" (%v)", err)
		}
		err = fmt.Errorf("niwa: error: %s %w; %s is taken back%s%s", verbWorkspaceMake, context.Cause(ctx), made, own, notice)
	}
	if err != nil {
		rb.run(cmd.ErrOrStderr())
		return &makeFailure{err: err}
	}

	// The workspace is made; a repository that didn't clone is listed failed
	// with its reason, and the run then exits 7 instead of 0.
	failures := make(map[string]workspace.RepoFailure, len(failed))
	for _, f := range failed {
		failures[f.Name] = f
	}
	doc := clidoc.WorkspaceMake{
		Schema:        clidoc.KindWorkspaceMake,
		Workspace:     name,
		WorkspaceRoot: root,
		InstanceName:  name,
		InstancePath:  instancePath,
		Repos:         make([]clidoc.RepoResult, 0, len(repos)),
	}
	for _, r := range repos {
		result := clidoc.RepoResult{Name: r.Name, Group: r.Group, Outcome: clidoc.OutcomeCloned}
		if f, ok := failures[r.Name]; ok {
			result.Outcome = clidoc.OutcomeFailed
			result.Reason = f.Reason
			if cleaned, ok := clidoc.Clean(f.Detail); ok {
				result.Detail = cleaned
			}
		}
		doc.Repos = append(doc.Repos, result)
	}
	var incomplete error
	if len(failed) > 0 {
		incomplete = &makeIncomplete{name: name, total: len(repos), failed: failed}
	}
	if jsonOut {
		if err := clidoc.Encode(out, doc); err != nil {
			return err
		}
		return incomplete
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "made workspace %s at %s\n", name, root)
	return incomplete
}

// runClaimedMake runs the config, register, clone and content steps in the
// folder rb claimed, recording in rb each thing it makes there and the
// registry entry it writes. It returns the instance's path and the
// repositories that didn't clone, in the order their clones finished. Ending
// parent stops the git commands it runs.
func runClaimedMake(parent context.Context, cmd *cobra.Command, sink progressSink, rb *makeRollback, gh *github.APIClient, globalCfg *config.GlobalConfig, name string, repos []workspace.ListedRepo) (string, []workspace.RepoFailure, error) {
	root := rb.root
	// A program started this run and nobody is there to answer: every git
	// process and plugin command it starts runs with the unattended settings
	// (no prompt, the null device as standard input, an askpass that always
	// fails), each clone has a deadline, and each git process stops with its
	// whole process group.
	ctx := workspace.WithUnattendedGit(workspace.WithDisposableGit(parent))
	niwaDir := filepath.Join(root, workspace.StateDir)
	configPath := filepath.Join(niwaDir, workspace.WorkspaceConfigFile)

	// config: the workspace configuration and the root's state, as a named
	// niwa init writes them.
	sink.StepStarted(clidoc.StepConfig)
	if err := workspace.ScaffoldFromList(root, name, repos); err != nil {
		return "", nil, err
	}
	state := &workspace.InstanceState{
		SchemaVersion:        workspace.SchemaVersion,
		EphemeralSessionMode: true,
		ConfigNameOverride:   name,
	}
	// SaveState, not SaveStateInPlace: that one takes the configuration's
	// lock and so makes its lock file, which rb.makeFile below has to make
	// itself for a rollback to know the run made it.
	if err := workspace.SaveState(root, state); err != nil {
		return "", nil, fmt.Errorf("writing the workspace root's state: %w", err)
	}
	result, err := config.Load(configPath)
	if err != nil {
		return "", nil, fmt.Errorf("reading the written configuration: %w", err)
	}
	rb.addFiles(materializeMakeRoot(cmd, result.Config, root)...)
	sink.StepFinished(clidoc.StepConfig, true)

	// register: the registry entry, as niwa init writes it. A failed write
	// fails the run: a workspace nobody can find by its name isn't made.
	sink.StepStarted(clidoc.StepRegister)
	if err := registerMadeWorkspace(rb, globalCfg, name, config.RegistryEntry{Root: root, Source: configPath}); err != nil {
		return "", nil, err
	}
	sink.StepFinished(clidoc.StepRegister, true)

	// clone and content: CreateWith reports clone's start and finish and
	// content's start; content finishes here, once the instance is saved.
	applier := workspace.NewApplier(gh)
	applier.Reporter = workspace.NewReporterWithTTY(os.Stderr, false)
	provision.ConfigureDeveloperHome(applier)
	defer wireKeyReport(applier, cmd.ErrOrStderr())()
	provision.ConfigurePluginInstall(applier, false)
	applier.PrewarmDeclaredPlugins = func(made context.Context, instanceRoot string, r *workspace.Reporter, skipInstall bool) {
		provision.PrewarmDeclaredPluginsWith(secret.WithRedactor(ctx, secret.RedactorFrom(made)), instanceRoot, r, skipInstall)
	}
	applier.CloneWorkers = globalCfg.CloneWorkers()
	if gDir, gErr := config.GlobalConfigDir(); gErr == nil {
		applier.GlobalConfigDir = gDir
	}

	result, err = workspace.ReconcileAndReloadConfig(ctx, configPath, gh, applier.Reporter, result)
	if err != nil {
		return "", nil, err
	}
	for _, w := range result.Warnings {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", w)
	}
	// The command has no --strict-secrets flag, so the workspace setting
	// decides, as it does for every other provisioning surface.
	applier.StrictSecrets = strictSecretsFor(cmd, false, result.Config)

	// The create holds the lock of the path it builds in until it is ready.
	instancePath := filepath.Join(root, name)
	releaseInstance, lockErr := provision.TakeLock(instancePath, "workspace make")
	if lockErr != nil {
		return "", nil, provision.BusyError(instancePath, lockErr)
	}
	defer releaseInstance()
	// The instance directory, and the lock file beside .niwa that refreshing
	// the configuration snapshot takes, are made here so that the run knows
	// it made them. One something else put there first is used as it is, and
	// a rollback leaves it.
	applier.ClaimedInstance, err = rb.makeTree(instancePath)
	if err != nil {
		return "", nil, fmt.Errorf("making the instance directory: %w", err)
	}
	if err := rb.makeFile(config.SnapshotLockPath(niwaDir)); err != nil {
		return "", nil, fmt.Errorf("making the configuration's lock file: %w", err)
	}
	// A program listed the repositories, so the run trusts none of them,
	// whatever trust_instances says. KeepGoing: a repository that fails to
	// clone is recorded as not cloned and the run goes on; any other failure
	// still stops it.
	outcome, err := applier.CreateWith(ctx, result.Config, niwaDir, root, name, workspace.CreateOptions{Progress: sink, WithholdTrust: true, KeepGoing: true})
	// The create can finish though a signal came during its last step. The
	// run is failing then, so the step mustn't be reported as done.
	if err == nil {
		err = ctx.Err()
	}
	if err != nil && outcome.KeepFound != nil {
		err = outcome.KeepFound(err)
	}
	if err != nil {
		// A create that fails has usually removed the directory itself, and
		// what is put there from then on isn't the run's; only something put
		// there before this look would still be taken for it. A create that
		// found something else's file in the directory has kept it.
		var kept *workspace.KeptInstanceError
		if _, statErr := os.Lstat(instancePath); errors.Is(statErr, fs.ErrNotExist) || errors.As(err, &kept) {
			rb.dropTree(instancePath)
		}
		return "", nil, err
	}
	// A signal between the look at ctx above and makeWorkspace's own still
	// fails the run. A directory that isn't the create's stays then too, but
	// as a finished instance, though the error says what the run made is taken
	// back. The gap is too short to be worth more code.
	if outcome.KeepFound != nil {
		rb.dropTree(instancePath)
	}
	sink.StepFinished(clidoc.StepContent, true)
	return outcome.InstanceRoot, outcome.Failed, nil
}

// registerMadeWorkspace writes the registry entry and records in rb what the
// registry file held before and after, so a rollback can put it back. It
// holds the user config lock from the read to the read-back, and writes the
// entry into the file as it is under the lock, not into globalCfg's earlier
// copy, so a change another niwa command wrote meanwhile is kept. globalCfg
// gets the entry too, for the caller's later reads.
func registerMadeWorkspace(rb *makeRollback, globalCfg *config.GlobalConfig, name string, entry config.RegistryEntry) error {
	path, err := config.GlobalConfigPath()
	if err != nil {
		return fmt.Errorf("finding the registry: %w", err)
	}
	release, err := config.LockGlobalConfig(path)
	if err != nil {
		return fmt.Errorf("writing the registry entry: %w", err)
	}
	defer release()
	before, err := os.ReadFile(path)
	existed := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("reading the registry: %w", err)
	}
	current, err := config.LoadGlobalConfigFrom(path)
	if err != nil {
		return fmt.Errorf("reading the registry: %w", err)
	}
	current.SetRegistryEntry(name, entry)
	globalCfg.SetRegistryEntry(name, entry)
	// The write is atomic: when it fails the file still holds what it held,
	// so there is nothing to record.
	if err := config.SaveGlobalConfigTo(path, current); err != nil {
		return fmt.Errorf("writing the registry entry: %w", err)
	}
	// A read-back that fails leaves written nil, and the rollback then takes
	// out the entry by name instead of restoring the file.
	written, _ := os.ReadFile(path)
	rb.registry = &registryUndo{
		path:    path,
		existed: existed,
		before:  before,
		written: written,
		name:    name,
		entry:   entry,
	}
	return nil
}

// materializeMakeRoot installs the workspace root's session configuration,
// as a named niwa init does, and returns the files it wrote. A failure is a
// warning, as it is for init: the workspace works without it and niwa apply
// at the root puts it back.
func materializeMakeRoot(cmd *cobra.Command, cfg *config.WorkspaceConfig, root string) []string {
	errOut := cmd.ErrOrStderr()
	delegation, err := rootWorktreeDelegation(cfg, workspace.ProbeHarness(contextOrBackground(cmd.Context())))
	if err != nil {
		fmt.Fprintf(errOut, "warning: could not resolve niwa binary path for worktree hooks (%v); installing deny fallback\n", err)
	}
	written, err := workspace.MaterializeWorkspaceRoot(cfg, root, workspace.RootMaterializeOptions{
		EphemeralSessionMode: true,
		ConfigDir:            filepath.Join(root, workspace.StateDir),
		WorktreeDelegation:   delegation,
	})
	if err != nil {
		fmt.Fprintf(errOut, "warning: could not install workspace-root session config: %v\n", err)
		return nil
	}
	if delegation != nil {
		if home, err := os.UserHomeDir(); err == nil {
			if w := workspace.RootTrustWarning(home, root); w != "" {
				fmt.Fprintf(errOut, "warning: %s\n", w)
			}
		}
	}
	return written
}

// listedRepos turns the --repo specs into the repositories to clone, in the
// order given, refusing an empty list, an empty URL, a URL git could be made
// to run a command from or that carries a secret, a name or group outside
// the name grammar and two repositories with one name. A URL is checked
// before any name is derived from it, so no refusal quotes a refused URL.
func listedRepos(name string, specs []string) ([]workspace.ListedRepo, error) {
	if !workspace.ValidListName(name) {
		return nil, enginebase.Refuse(clidoc.ReasonNameInvalid, "workspace name %q breaks the name grammar (letters, digits, '.', '_' and '-', starting with a letter or digit, never .git or .niwa)", name)
	}
	if len(specs) == 0 {
		return nil, enginebase.Refuse(clidoc.ReasonReposEmpty, "no --repo was given")
	}
	repos := make([]workspace.ListedRepo, 0, len(specs))
	derived := map[string]bool{}
	byName := map[string]int{}
	for _, spec := range specs {
		s := parseRepoSpec(spec)
		if s.url == "" {
			return nil, enginebase.Refuse(clidoc.ReasonURLEmpty, "--repo %q has an empty URL", spec)
		}
		switch repoURLReason(s.url) {
		case clidoc.ReasonURLInvalid:
			return nil, enginebase.Refuse(clidoc.ReasonURLInvalid, "the URL of repository %d has a shape that could make git run a command", len(repos)+1)
		case clidoc.ReasonURLCredentials:
			return nil, enginebase.Refuse(clidoc.ReasonURLCredentials, "the URL of repository %d carries a password, user information or a query string; give it without them and let git's credential helper supply what the host needs", len(repos)+1)
		}
		if s.hasName {
			if !workspace.ValidListName(s.name) {
				return nil, enginebase.Refuse(clidoc.ReasonRepoNameInvalid, "repository name %q breaks the name grammar", s.name)
			}
		} else {
			s.name = deriveRepoName(s.url)
			if !workspace.ValidListName(s.name) {
				return nil, enginebase.Refuse(clidoc.ReasonDerivedNameInvalid, "the name %q derived from %q breaks the name grammar; give one with name=", s.name, shownurl.Or(s.url, "the repository's URL"))
			}
		}
		if s.group == "" && !s.hasGroup {
			s.group = defaultListGroup
		}
		if !workspace.ValidListName(s.group) {
			return nil, enginebase.Refuse(clidoc.ReasonGroupNameInvalid, "group %q breaks the name grammar", s.group)
		}
		if i, ok := byName[s.name]; ok {
			if derived[s.name] || !s.hasName {
				return nil, enginebase.Refuse(clidoc.ReasonDerivedNameDuplicate, "repositories %d and %d are both named %q; give one a name with name=", i+1, len(repos)+1, s.name)
			}
			return nil, enginebase.Refuse(clidoc.ReasonRepoNameDuplicate, "repositories %d and %d are both named %q", i+1, len(repos)+1, s.name)
		}
		byName[s.name] = len(repos)
		derived[s.name] = !s.hasName
		repos = append(repos, workspace.ListedRepo{Name: s.name, Group: s.group, URL: s.url})
	}
	return repos, nil
}

// repoSpec is one --repo value taken apart.
type repoSpec struct {
	name, group, url  string
	hasName, hasGroup bool
}

// parseRepoSpec takes a --repo value apart. A value that doesn't start with
// name=, group= or url= is a bare URL. Otherwise name= and group= come
// first, each up to the next comma, and url= takes the rest verbatim; a
// keyed value with no url= has an empty URL.
func parseRepoSpec(spec string) repoSpec {
	var s repoSpec
	keyed := strings.HasPrefix(spec, "name=") || strings.HasPrefix(spec, "group=") || strings.HasPrefix(spec, "url=")
	if !keyed {
		s.url = spec
		return s
	}
	rest := spec
	if v, ok := strings.CutPrefix(rest, "name="); ok {
		s.hasName = true
		s.name, rest, _ = strings.Cut(v, ",")
	}
	if v, ok := strings.CutPrefix(rest, "group="); ok {
		s.hasGroup = true
		s.group, rest, _ = strings.Cut(v, ",")
	}
	if v, ok := strings.CutPrefix(rest, "url="); ok {
		s.url = v
	}
	return s
}

// deriveRepoName names a repository after its URL: the URL's path, or the
// text after the first ':' for an scp-like URL, with trailing '/' dropped,
// then the text after the last '/', without a trailing .git.
func deriveRepoName(url string) string {
	p := url
	if i := strings.Index(p, "://"); i >= 0 {
		p = p[i+len("://"):]
		if j := strings.IndexByte(p, '/'); j >= 0 {
			p = p[j:]
		} else {
			p = ""
		}
	} else if i := strings.IndexByte(p, ':'); i >= 0 {
		p = p[i+1:]
	}
	p = strings.TrimRight(p, "/")
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		p = p[i+1:]
	}
	return strings.TrimSuffix(p, ".git")
}

// repoURLReason returns the reason a --repo URL is refused for, or "" when it
// passes. url-invalid is a shape that could make git run a command: a leading
// '-', which git reads as an option; a <helper>:: transport, which runs
// git-remote-<helper>; whitespace or a control character; or a host, or the
// login@host git hands to ssh, that starts with '-'. url-credentials is a URL
// carrying a secret: a password in the login of any scheme, or any login or
// query string in an http or https URL. A bare login name, as in
// ssh://git@host/o/r or git@host:o/r, passes.
func repoURLReason(url string) string {
	if strings.HasPrefix(url, "-") {
		return clidoc.ReasonURLInvalid
	}
	if strings.IndexFunc(url, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return clidoc.ReasonURLInvalid
	}
	if i := strings.Index(url, "::"); i >= 0 && !strings.Contains(url[:i], "/") {
		return clidoc.ReasonURLInvalid
	}

	var scheme, authority, rest string
	if i := strings.Index(url, "://"); i >= 0 {
		scheme = strings.ToLower(url[:i])
		after := url[i+len("://"):]
		end := strings.IndexAny(after, "/?#")
		if end < 0 {
			end = len(after)
		}
		authority, rest = after[:end], after[end:]
	} else {
		// An scp-like URL, login@host:path, is one with a ':' before any '/'.
		// Anything else, a local path, has no host.
		colon := strings.IndexByte(url, ':')
		slash := strings.IndexByte(url, '/')
		if colon < 0 || (slash >= 0 && slash < colon) {
			return ""
		}
		authority = url
		if slash >= 0 {
			authority = url[:slash]
		}
	}

	login, host := "", authority
	at := strings.LastIndexByte(authority, '@')
	if at >= 0 {
		login, host = authority[:at], authority[at+1:]
	}
	if scheme == "" {
		// scp-like: the host ends at the ':' that starts the path.
		if c := strings.IndexByte(host, ':'); c >= 0 {
			host = host[:c]
		}
	}
	if strings.HasPrefix(authority, "-") || strings.HasPrefix(host, "-") {
		return clidoc.ReasonURLInvalid
	}
	if strings.Contains(login, ":") {
		return clidoc.ReasonURLCredentials
	}
	if scheme == "http" || scheme == "https" {
		if at >= 0 || strings.Contains(rest, "?") {
			return clidoc.ReasonURLCredentials
		}
	}
	return ""
}

// resolveMakeFolder returns the folder's absolute path with its parent's
// symlinks resolved, so the root the run records is a real path once the
// folder exists. A parent that doesn't exist fails the run.
func resolveMakeFolder(folder string) (string, error) {
	abs, err := filepath.Abs(folder)
	if err != nil {
		return "", fmt.Errorf("resolving %s: %w", folder, err)
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return "", fmt.Errorf("resolving the folder's parent: %w", err)
	}
	return filepath.Join(parent, filepath.Base(abs)), nil
}

// checkMakeFolder refuses a folder the run can't use, before anything is
// written: one that is a symlink or isn't a directory, a directory holding
// any entry, and a folder inside an existing workspace or instance. The
// claim checks the first two again, since the folder can change in between.
func checkMakeFolder(root string) error {
	fi, err := os.Lstat(root)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("reading %s: %w", root, err)
	default:
		if err := checkExistingMakeFolder(root, fi); err != nil {
			return err
		}
	}
	return checkMakeFolderPlace(root)
}

// checkExistingMakeFolder refuses root, which exists with fi, unless it is a
// directory that holds nothing, a hidden entry included.
func checkExistingMakeFolder(root string, fi fs.FileInfo) error {
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		return enginebase.Refuse(clidoc.ReasonFolderInvalid, "%s is a symlink", root)
	case !fi.IsDir():
		return enginebase.Refuse(clidoc.ReasonFolderInvalid, "%s isn't a directory", root)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return fmt.Errorf("reading %s: %w", root, err)
	}
	if len(entries) > 0 {
		return enginebase.Refuse(clidoc.ReasonFolderNotEmpty, "%s isn't empty", root)
	}
	return nil
}

// checkMakeFolderPlace refuses a root inside an existing workspace or
// instance. It walks up from root's parent, and the nearest directory with a
// .niwa that says what it is decides: a workspace configuration (or one an
// interrupted refresh left in .niwa.prev) is a workspace root, and a .niwa
// holding only an instance's state is an instance. It only stats, and a stat
// that fails counts as nothing there.
func checkMakeFolderPlace(root string) error {
	for dir := filepath.Dir(root); ; {
		ws, _ := sessionlist.ProbeConfigFile(filepath.Join(dir, config.ConfigDir, config.ConfigFile))
		prev, _ := sessionlist.ProbeConfigFile(filepath.Join(dir, config.ConfigDir+config.PrevSuffix, config.ConfigFile))
		if ws || prev {
			return enginebase.Refuse(clidoc.ReasonFolderInWorkspace, "%s is inside the workspace at %s", root, dir)
		}
		if inst, _ := sessionlist.ProbeConfigFile(filepath.Join(dir, workspace.StateDir, workspace.StateFile)); inst {
			return enginebase.Refuse(clidoc.ReasonFolderInInstance, "%s is inside the instance at %s", root, dir)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		dir = parent
	}
}

// claimMakeFolder makes root when it is missing, or checks again that it is
// an empty directory, then makes root/.niwa. Making .niwa is the claim: a
// second make into the same folder finds it there and refuses. It returns
// the rollback record of the claim: root's identity, whether the run made
// root, and .niwa.
func claimMakeFolder(root string) (*makeRollback, error) {
	made := false
	fi, err := os.Lstat(root)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := os.Mkdir(root, 0o755); err != nil {
			if errors.Is(err, fs.ErrExist) {
				return nil, enginebase.Refuse(clidoc.ReasonFolderNotEmpty, "%s was made by something else while this run was claiming it", root)
			}
			return nil, fmt.Errorf("making %s: %w", root, err)
		}
		made = true
		if fi, err = os.Lstat(root); err != nil {
			return nil, fmt.Errorf("reading %s: %w", root, err)
		}
	case err != nil:
		return nil, fmt.Errorf("reading %s: %w", root, err)
	default:
		if err := checkExistingMakeFolder(root, fi); err != nil {
			return nil, err
		}
	}
	niwaDir := filepath.Join(root, workspace.StateDir)
	if err := os.Mkdir(niwaDir, 0o755); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil, enginebase.Refuse(clidoc.ReasonFolderNotEmpty, "another make claimed %s first", root)
		}
		if made {
			_ = os.Remove(root)
		}
		return nil, fmt.Errorf("making %s: %w", niwaDir, err)
	}
	rb := &makeRollback{root: root, rootInfo: fi, madeRoot: made}
	rb.trees = append(rb.trees, niwaDir)
	return rb, nil
}
