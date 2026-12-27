package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/githubclient"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/tomlread"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	// verbWorkspaceRetry names the command in its refusals.
	verbWorkspaceRetry = "workspace retry"

	workspaceRetryWorkspaceFlag = "workspace"
)

func newWorkspaceRetryCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:         "retry [--json] [--workspace <root|name>] <instance> <repo>",
		Annotations: map[string]string{applyPipelineAnnotation: "true"},
		Short:       "Clone a repository an instance recorded as not cloned",
		Long: `Clone one repository into an existing instance that records it as not
cloned, as niwa workspace make leaves a repository whose clone failed, and
leave every other repository as it is.

<instance> is the instance's name and <repo> a repository the workspace
configuration lists. The workspace is the one --workspace names, by its root
path or its registry name, or without it the one the working directory is in.
The retry takes the instance's lock, so it refuses while another command or
program holds the instance. It refuses a configuration entry niwa workspace
make would never have written (a name or group that breaks the name grammar, or
a URL make refuses), a repository that is already cloned, one whose group
directory or directory is a symlink, and one whose directory holds anything: it
clones only into a missing or empty directory, and when that clone fails it
removes what the attempt left there. When a step after the clone fails, the
retry takes back what niwa's own steps wrote outside the repository
directories, removes the clone when it made the directory, and leaves the
repository recorded as not cloned. Whatever else changed outside the repository
directories during the run stays as it is, and standard error names it: the
first twenty paths and a count of the rest. Two failures take nothing back when
no other step fails: delivering niwa's own plugin or its launch plugin list,
and saving the instance's state. Add no files to the repository's directory
until the retry has finished: they can be removed with its own.

The retry writes no Claude Code trust and approves no MCP server, for the
retried repository or any other, and runs no git command in another
repository's directory. A clone that fails again leaves the repository
recorded as not cloned; the result lists it failed with a reason, and the run
exits 7. The run also exits 7 when another repository still isn't cloned. A
Ctrl-C or a SIGTERM stops the clone and leaves the repository recorded as not
cloned, so the same retry can run again.

--json prints niwa.create.progress/v1 lines as the run goes, then one
niwa.workspace.retry/v1 document, or a niwa.refusal/v1 document on a refusal.
Without it the progress goes to standard error and standard output stays
empty. A usage error prints nothing on standard output and exits 2.`,
		Args: cobra.ArbitraryArgs,
		RunE: runWorkspaceRetry,
	}
	cmd.Flags().Bool(workspaceJSONFlag, false, "print the progress stream and a niwa.workspace.retry/v1 document, or a niwa.refusal/v1 document on a refusal")
	cmd.Flags().StringP(workspaceRetryWorkspaceFlag, "w", "", "the workspace, by its root path or its registry name")
	// A usage error prints no document: standard output stays empty.
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return &usageRefusal{err: usageError("niwa: error: %s: %v", verbWorkspaceRetry, err)}
	})
	return cmd
}

func runWorkspaceRetry(cmd *cobra.Command, args []string) error {
	jsonOut, _ := cmd.Flags().GetBool(workspaceJSONFlag)
	wsValue, _ := cmd.Flags().GetString(workspaceRetryWorkspaceFlag)
	wsSet := cmd.Flags().Changed(workspaceRetryWorkspaceFlag)
	if err := checkWorkspaceRetryArgs(args, wsSet, wsValue); err != nil {
		return err
	}
	instanceName, repo := args[0], args[1]
	request := map[string]string{"instance": instanceName, "repo": repo}

	out := cmd.OutOrStdout()
	var sink progressSink
	if jsonOut {
		js := newJSONLinesSink(out, nil)
		sink = js
		out = js
	} else {
		sink = newTextSink(cmd.ErrOrStderr())
	}

	err := retryRepository(cmd, sink, out, jsonOut, wsSet, wsValue, instanceName, repo)
	if err == nil {
		return nil
	}
	// A retry that ran with a repository still not cloned isn't a refusal:
	// the result is already printed, and the run exits 7.
	var incomplete *retryIncomplete
	if errors.As(err, &incomplete) {
		return &exitCodeError{code: clidoc.ExitIncomplete, err: incomplete}
	}
	if open := sink.OpenStep(); open != "" {
		sink.StepFinished(open, false)
	}
	err = emitRefusalIfJSON(jsonOut, out, verbWorkspaceRetry, request, err)
	reason, _ := refusalReasonAndDetail(err)
	return &reasonLine{err: err, reason: reason}
}

// checkWorkspaceRetryArgs refuses a wrong command line. Every refusal here is
// a usage error, which prints no document.
func checkWorkspaceRetryArgs(args []string, wsSet bool, wsValue string) error {
	switch {
	case len(args) < 2:
		return &usageRefusal{err: usageError("niwa: error: %s needs an instance and a repository", verbWorkspaceRetry)}
	case len(args) > 2:
		return &usageRefusal{err: usageError("niwa: error: %s takes an instance and a repository, got %d arguments", verbWorkspaceRetry, len(args))}
	}
	for _, a := range args {
		if a == "" {
			return &usageRefusal{err: usageError("niwa: error: %s needs an instance and a repository", verbWorkspaceRetry)}
		}
		if strings.HasPrefix(a, "-") {
			return &usageRefusal{err: usageError("niwa: error: %s: an argument can't start with '-': %q", verbWorkspaceRetry, a)}
		}
	}
	if wsSet && wsValue == "" {
		return &usageRefusal{err: usageError("niwa: error: %s: --%s needs a workspace root or name", verbWorkspaceRetry, workspaceRetryWorkspaceFlag)}
	}
	return nil
}

// retryFailure is an error a retry met after it found the instance and the
// repository. Its reason is failed whatever the error inside it says.
type retryFailure struct{ err error }

func (e *retryFailure) Error() string { return e.err.Error() }

func (e *retryFailure) Unwrap() error { return e.err }

// RefusalReason is always failed.
func (e *retryFailure) RefusalReason() string { return clidoc.ReasonFailed }

// retryFailureDetail is the refusal detail of every retry failure. The error
// can carry what git or another child printed, which must not reach a field
// a program parses; standard error still has the whole message.
const retryFailureDetail = "the retry stopped; the last step-finished line names the step, and standard error says why"

// RefusalDetail is the fixed retryFailureDetail, never the error's text.
func (e *retryFailure) RefusalDetail() string { return retryFailureDetail }

// retryIncomplete ends a retry that ran with at least one repository still
// not cloned. The result is printed by then; its message is the line
// standard error gets, naming each such repository and its outcome or
// reason.
type retryIncomplete struct {
	instance string
	total    int
	// missing is each repository not cloned, with its clone reason when the
	// retry tried it or not-tried when it didn't.
	missing []string
}

func (e *retryIncomplete) Error() string {
	return fmt.Sprintf("niwa: error: %s: instance %s: %d of %d repositories aren't cloned: %s",
		verbWorkspaceRetry, e.instance, len(e.missing), e.total, strings.Join(e.missing, ", "))
}

// retryEntry is one repository the workspace configuration lists, with the
// group it clones into and the URL it clones from.
type retryEntry struct {
	name, group, url string
}

// retryRepository runs the retry: the workspace, instance and repository
// checks under the instance's lock, then the clone, content and state steps,
// then the result. A retryIncomplete it returns comes after the result; every
// other error is the refusal runWorkspaceRetry reports. A SIGINT or SIGTERM
// before the retry starts to record its clone is such an error, and niwa then
// ends by that signal (see Execute).
func retryRepository(cmd *cobra.Command, sink progressSink, out io.Writer, jsonOut, wsSet bool, wsValue, instanceName, repo string) error {
	root, err := sessionWorkspaceRoot(verbWorkspaceRetry, workspaceRetryWorkspaceFlag, wsSet, wsValue)
	if err != nil {
		return err
	}
	instancePath, err := findRetryInstance(root, instanceName)
	if err != nil {
		return err
	}
	// The one take of the instance's lock for the whole retry: nothing below
	// takes it again, since the lock isn't reentrant. It waits a short while
	// for a removal or an apply to end before it refuses.
	release, err := provision.TakeLock(instancePath, verbWorkspaceRetry)
	if err != nil {
		return enginebase.Refuse(clidoc.ReasonInstanceLocked, "%s", provision.BusyError(instancePath, err).Error())
	}
	defer release()

	// The state is read again under the lock: another command may have
	// changed it since the search.
	state, err := workspace.LoadState(instancePath)
	if err != nil {
		return enginebase.Refuse(clidoc.ReasonInstanceUnknown, "the state of instance %q can't be read", instanceName)
	}
	// A retry clones into the instance and writes its state, so it refuses a
	// marker that isn't ready: it must never write a ready marker over a
	// removing one.
	if !state.IsReady() {
		return enginebase.Refuse(clidoc.ReasonInstanceLocked, "%s", notReadyInstanceError(instancePath, state).Error())
	}
	if workspace.IsReviewInstance(instancePath) {
		return enginebase.Refuse(clidoc.ReasonInstanceLocked, "%s", stagedInstanceError(instancePath).Error())
	}
	niwaDir := filepath.Join(root, workspace.StateDir)
	configPath := filepath.Join(niwaDir, workspace.WorkspaceConfigFile)
	loaded, err := config.Load(configPath)
	if err != nil {
		return &retryFailure{err: fmt.Errorf("reading the workspace configuration: %w", err)}
	}
	entries := retryEntries(configPath, loaded.Config)
	var target *retryEntry
	for i := range entries {
		if entries[i].name == repo {
			target = &entries[i]
		}
	}
	if target == nil {
		return enginebase.Refuse(clidoc.ReasonRepoUnknown, "the workspace configuration lists no repository %q", repo)
	}
	if err := checkRetryEntry(*target); err != nil {
		return err
	}
	if err := checkRetryRepoDir(state, instancePath, *target); err != nil {
		return err
	}

	gh, err := githubclient.New(provision.GitHubToken)
	if err != nil {
		return enginebase.Refuse(clidoc.ReasonGitHubAPIURLInvalid, "%v", err)
	}
	failed, err := runRetryClone(cmd, sink, gh, loaded, niwaDir, instancePath, repo)
	if err != nil {
		return &retryFailure{err: err}
	}

	// The retry ran. The state it saved says which repositories are cloned;
	// the retried repository's entry comes from the outcome, since a clone
	// that failed is recorded cloned: false either way.
	after, err := workspace.LoadState(instancePath)
	if err != nil {
		after = state
	}
	failures := make(map[string]workspace.RepoFailure, len(failed))
	for _, f := range failed {
		failures[f.Name] = f
	}
	doc := clidoc.WorkspaceRetry{
		Schema:        clidoc.KindWorkspaceRetry,
		WorkspaceRoot: root,
		InstanceName:  state.InstanceName,
		InstancePath:  instancePath,
		Repo:          repo,
		Repos:         make([]clidoc.RepoResult, 0, len(entries)),
	}
	var missing []string
	for _, e := range entries {
		result := clidoc.RepoResult{Name: e.name, Group: e.group, Outcome: clidoc.OutcomeCloned}
		switch f, ok := failures[e.name]; {
		case ok:
			result.Outcome = clidoc.OutcomeFailed
			result.Reason = f.Reason
			if cleaned, ok := clidoc.Clean(f.Detail); ok {
				result.Detail = cleaned
			}
			missing = append(missing, fmt.Sprintf("%s (%s)", e.name, f.Reason))
		case e.name == repo:
		case !after.Repos[e.name].Cloned:
			result.Outcome = clidoc.OutcomeNotTried
			missing = append(missing, fmt.Sprintf("%s (%s)", e.name, clidoc.OutcomeNotTried))
		}
		doc.Repos = append(doc.Repos, result)
	}
	var incomplete error
	if len(missing) > 0 {
		incomplete = &retryIncomplete{instance: state.InstanceName, total: len(entries), missing: missing}
	}
	if jsonOut {
		if err := clidoc.Encode(out, doc); err != nil {
			return err
		}
		return incomplete
	}
	if _, ok := failures[repo]; !ok {
		fmt.Fprintf(cmd.ErrOrStderr(), "retried %s in instance %s at %s\n", repo, state.InstanceName, instancePath)
	}
	return incomplete
}

// findRetryInstance returns the directory of the instance of the workspace at
// root whose state names it instanceName. An instance whose state can't be
// read is passed over, so it is never the one found.
func findRetryInstance(root, instanceName string) (string, error) {
	instances, err := workspace.EnumerateInstances(root)
	if err != nil {
		return "", enginebase.Refuse(clidoc.ReasonInstanceUnknown, "the instances of the workspace at %s can't be listed", root)
	}
	for _, dir := range instances {
		state, err := workspace.LoadState(dir)
		if err != nil {
			continue
		}
		if state.InstanceName == instanceName {
			return dir, nil
		}
	}
	return "", enginebase.Refuse(clidoc.ReasonInstanceUnknown, "the workspace at %s has no instance named %q; pass the instance name, not a path", root, instanceName)
}

// checkRetryEntry refuses a configuration entry niwa workspace make would
// never have written, with make's reason word: a URL make refuses, checked
// first so no refusal quotes it, then a name or a group that breaks the name
// grammar. A hand-edited group such as .. would otherwise put the clone
// outside the instance.
func checkRetryEntry(e retryEntry) error {
	switch repoURLReason(e.url) {
	case clidoc.ReasonURLInvalid:
		return enginebase.Refuse(clidoc.ReasonURLInvalid, "the URL of repository %q in the workspace configuration has a shape that could make git run a command", e.name)
	case clidoc.ReasonURLCredentials:
		return enginebase.Refuse(clidoc.ReasonURLCredentials, "the URL of repository %q in the workspace configuration carries a password, user information or a query string; remove them and let git's credential helper supply what the host needs", e.name)
	}
	if !workspace.ValidListName(e.name) {
		return enginebase.Refuse(clidoc.ReasonRepoNameInvalid, "repository name %q in the workspace configuration breaks the name grammar", e.name)
	}
	if !workspace.ValidListName(e.group) {
		return enginebase.Refuse(clidoc.ReasonGroupNameInvalid, "group %q of repository %q in the workspace configuration breaks the name grammar", e.group, e.name)
	}
	return nil
}

// checkRetryRepoDir refuses a repository whose group directory or directory
// is a symlink, whether or not the link's target exists, a repository the
// instance has cloned, and one whose directory holds anything: something
// that isn't a directory, or a directory with any entry. A missing directory
// and an empty one pass; the clone goes into either.
func checkRetryRepoDir(state *workspace.InstanceState, instancePath string, e retryEntry) error {
	groupDir := filepath.Join(instancePath, e.group)
	dir := filepath.Join(groupDir, e.name)
	for _, p := range []string{groupDir, dir} {
		fi, err := os.Lstat(p)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return enginebase.Refuse(clidoc.ReasonRepoPathOccupied, "%s, on the path of repository %s, can't be read", p, e.name)
		case fi.Mode()&fs.ModeSymlink != 0:
			return enginebase.Refuse(clidoc.ReasonRepoPathOccupied, "%s, on the path of repository %s, is a symlink; a retry clones only into a directory inside the instance", p, e.name)
		case p == groupDir && !fi.IsDir():
			return enginebase.Refuse(clidoc.ReasonRepoPathOccupied, "%s, the group directory of repository %s, isn't a directory", p, e.name)
		}
	}
	if state.Repos[e.name].Cloned {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return enginebase.Refuse(clidoc.ReasonRepoCloned, "repository %s is already cloned at %s", e.name, dir)
		}
	}
	fi, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return enginebase.Refuse(clidoc.ReasonRepoPathOccupied, "the directory of repository %s, %s, can't be read", e.name, dir)
	case !fi.IsDir():
		return enginebase.Refuse(clidoc.ReasonRepoPathOccupied, "%s, the directory of repository %s, isn't a directory", dir, e.name)
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return enginebase.Refuse(clidoc.ReasonRepoPathOccupied, "the directory of repository %s, %s, can't be read", e.name, dir)
	}
	if len(ents) > 0 {
		return enginebase.Refuse(clidoc.ReasonRepoPathOccupied, "%s, the directory of repository %s, isn't empty", dir, e.name)
	}
	return nil
}

// retryEntries returns the repositories the configuration lists with a URL
// and a group, in the order the file lists them. A file whose order can't be
// read lists them by name.
func retryEntries(configPath string, cfg *config.WorkspaceConfig) []retryEntry {
	listed := func(name string) bool {
		r, ok := cfg.Repos[name]
		return ok && r.URL != "" && r.Group != ""
	}
	var names []string
	seen := map[string]bool{}
	var raw map[string]any
	if md, err := tomlread.DecodeFile(configPath, &raw); err == nil {
		for _, key := range md.Keys() {
			if len(key) != 2 || key[0] != "repos" {
				continue
			}
			if name := key[1]; listed(name) && !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
	}
	var rest []string
	for name := range cfg.Repos {
		if listed(name) && !seen[name] {
			rest = append(rest, name)
		}
	}
	sort.Strings(rest)
	names = append(names, rest...)

	entries := make([]retryEntry, 0, len(names))
	for _, name := range names {
		entries = append(entries, retryEntry{name: name, group: cfg.Repos[name].Group, url: cfg.Repos[name].URL})
	}
	return entries
}

// runRetryClone runs the clone, content and state steps for repo in the
// instance at instancePath, and returns the repositories that didn't clone.
// RetryRepo reports every step to sink. A signal that comes before RetryRepo
// starts to save the clone fails the retry, which leaves the repository
// recorded as not cloned; one that comes later is too late to stop anything,
// and the retry reports its result. When that save itself fails after such a
// signal, the error is the signal's, with the save's in it, and the clone
// stays on disk, as RetryRepo says. Once this function returns, a signal ends
// niwa at once: one that falls between here and the result leaves a finished
// retry whose result wasn't printed.
func runRetryClone(cmd *cobra.Command, sink progressSink, gh *github.APIClient, loaded *config.ParseResult, niwaDir, instancePath, repo string) ([]workspace.RepoFailure, error) {
	// A program may have started this run and nobody may be there to answer:
	// every git process it starts runs with the unattended settings, each
	// clone has a deadline, and each git process stops with its whole
	// process group.
	signalled, releaseInterrupt := interruptOnSignal(contextOrBackground(cmd.Context()))
	defer releaseInterrupt()
	ctx := workspace.WithUnattendedGit(workspace.WithDisposableGit(signalled))
	globalCfg, err := config.LoadGlobalConfig()
	if err != nil {
		return nil, fmt.Errorf("reading niwa's global config: %w", err)
	}
	applier := workspace.NewApplier(gh)
	applier.Reporter = workspace.NewReporterWithTTY(os.Stderr, false)
	provision.ConfigureDeveloperHome(applier)
	defer wireKeyReport(applier, cmd.ErrOrStderr())()
	provision.ConfigurePluginInstall(applier, false)
	applier.CloneWorkers = globalCfg.CloneWorkers()
	if gDir, gErr := config.GlobalConfigDir(); gErr == nil {
		applier.GlobalConfigDir = gDir
	}
	for _, w := range loaded.Warnings {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", w)
	}
	// The command has no --strict-secrets flag, so the workspace setting
	// decides, as it does for every other provisioning surface.
	applier.StrictSecrets = strictSecretsFor(cmd, false, loaded.Config)

	outcome, err := applier.RetryRepo(ctx, loaded.Config, niwaDir, instancePath, repo, workspace.CreateOptions{Progress: sink, WithholdTrust: true})
	if err != nil {
		// An outcome that names the instance comes with a failure reported
		// after the clone was recorded, which no signal caused.
		if dispatchInterrupted(ctx) && outcome.InstanceRoot == "" {
			return nil, fmt.Errorf("niwa: error: %s %w; %s is still recorded as not cloned (%v)", verbWorkspaceRetry, context.Cause(ctx), repo, err)
		}
		return nil, err
	}
	return outcome.Failed, nil
}
