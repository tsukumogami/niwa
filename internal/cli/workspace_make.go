package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/github"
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
	cmd := &cobra.Command{
		Use:   "make [--json] --repo <spec> [--repo <spec> ...] <name> <folder>",
		Short: "Make a workspace from a list of repositories",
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

--json prints niwa.create.progress/v1 lines as the run goes, then one
niwa.workspace.make/v1 document, or a niwa.refusal/v1 document on a refusal.
Without it the progress goes to standard error and standard output stays
empty. A usage error prints nothing on standard output and exits 2.`,
		Args: cobra.ArbitraryArgs,
		RunE: runWorkspaceMake,
	}
	cmd.Flags().Bool(workspaceJSONFlag, false, "print the progress stream and a niwa.workspace.make/v1 document, or a niwa.refusal/v1 document on a refusal")
	cmd.Flags().StringArray(workspaceMakeRepoFlag, nil, "a repository to clone: a URL, or name=<n>,group=<g>,url=<url> (repeat for each repository)")
	// A usage error prints no document: standard output stays empty.
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return &usageRefusal{err: usageError("niwa: error: %s: %v", verbWorkspaceMake, err)}
	})
	return cmd
}

func runWorkspaceMake(cmd *cobra.Command, args []string) error {
	jsonOut, _ := cmd.Flags().GetBool(workspaceJSONFlag)
	specs, _ := cmd.Flags().GetStringArray(workspaceMakeRepoFlag)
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
	if err != nil {
		if open := sink.OpenStep(); open != "" {
			sink.StepFinished(open, false)
		}
	}
	return emitRefusalIfJSON(jsonOut, out, verbWorkspaceMake, request, err)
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

// makeWorkspace runs the make: the list's checks, then the config, register,
// clone and content steps, then the result. Every error it returns is the
// refusal runWorkspaceMake reports.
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

	globalCfg, err := loadRegistry()
	if err != nil {
		return err
	}
	root, err := resolveMakeFolder(folder)
	if err != nil {
		return err
	}
	if entry := globalCfg.LookupWorkspace(name); entry != nil && filepath.Clean(entry.Root) != root {
		return workspaceRefuse(clidoc.ReasonNameRegistered, "workspace name %q is registered at %s", name, entry.Root)
	}
	if err := claimMakeFolder(root); err != nil {
		return err
	}

	ctx := contextOrBackground(cmd.Context())
	niwaDir := filepath.Join(root, workspace.StateDir)
	configPath := filepath.Join(niwaDir, workspace.WorkspaceConfigFile)

	// config: the workspace configuration and the root's state, as a named
	// niwa init writes them.
	sink.StepStarted(clidoc.StepConfig)
	if err := workspace.ScaffoldFromList(root, name, repos); err != nil {
		return err
	}
	state := &workspace.InstanceState{
		SchemaVersion:        workspace.SchemaVersion,
		EphemeralSessionMode: true,
		ConfigNameOverride:   name,
	}
	if err := workspace.SaveState(root, state); err != nil {
		return fmt.Errorf("writing the workspace root's state: %w", err)
	}
	result, err := config.Load(configPath)
	if err != nil {
		return fmt.Errorf("reading the written configuration: %w", err)
	}
	materializeMakeRoot(cmd, result.Config, root)
	sink.StepFinished(clidoc.StepConfig, true)

	// register: the registry entry, as niwa init writes it.
	sink.StepStarted(clidoc.StepRegister)
	globalCfg.SetRegistryEntry(name, config.RegistryEntry{Root: root, Source: configPath})
	if err := config.SaveGlobalConfig(globalCfg); err != nil {
		return fmt.Errorf("writing the registry entry: %w", err)
	}
	sink.StepFinished(clidoc.StepRegister, true)

	// clone and content: CreateWith reports clone's start and finish and
	// content's start; content finishes here, once the instance is saved.
	gh := github.NewAPIClient(resolveGitHubToken())
	applier := workspace.NewApplier(gh)
	applier.Reporter = workspace.NewReporterWithTTY(os.Stderr, false)
	configureDeveloperHome(applier)
	defer wireKeyReport(applier, cmd.ErrOrStderr())()
	configurePluginAutoInstall(applier, false)
	applier.CloneWorkers = globalCfg.CloneWorkers()
	if gDir, gErr := config.GlobalConfigDir(); gErr == nil {
		applier.GlobalConfigDir = gDir
	}

	result, err = workspace.ReconcileAndReloadConfig(ctx, configPath, gh, applier.Reporter, result)
	if err != nil {
		return err
	}
	for _, w := range result.Warnings {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", w)
	}
	// The command has no --strict-secrets flag, so the workspace setting
	// decides, as it does for every other provisioning surface.
	applier.StrictSecrets = strictSecretsFor(cmd, false, result.Config)

	outcome, err := applier.CreateWith(ctx, result.Config, niwaDir, root, name, workspace.CreateOptions{Progress: sink})
	if err != nil {
		return err
	}
	sink.StepFinished(clidoc.StepContent, true)

	doc := clidoc.WorkspaceMake{
		Schema:        clidoc.KindWorkspaceMake,
		Workspace:     name,
		WorkspaceRoot: root,
		InstanceName:  name,
		InstancePath:  outcome.InstanceRoot,
		Repos:         make([]clidoc.RepoResult, 0, len(repos)),
	}
	for _, r := range repos {
		doc.Repos = append(doc.Repos, clidoc.RepoResult{Name: r.Name, Group: r.Group, Outcome: clidoc.OutcomeCloned})
	}
	if jsonOut {
		return clidoc.Encode(out, doc)
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "made workspace %s at %s\n", name, root)
	return nil
}

// materializeMakeRoot installs the workspace root's session configuration,
// as a named niwa init does. A failure is a warning, as it is for init: the
// workspace works without it and niwa apply at the root puts it back.
func materializeMakeRoot(cmd *cobra.Command, cfg *config.WorkspaceConfig, root string) {
	errOut := cmd.ErrOrStderr()
	delegation, err := rootWorktreeDelegation(cfg, workspace.ProbeHarness(contextOrBackground(cmd.Context())))
	if err != nil {
		fmt.Fprintf(errOut, "warning: could not resolve niwa binary path for worktree hooks (%v); installing deny fallback\n", err)
	}
	if _, err := workspace.MaterializeWorkspaceRoot(cfg, root, workspace.RootMaterializeOptions{
		EphemeralSessionMode: true,
		ConfigDir:            filepath.Join(root, workspace.StateDir),
		WorktreeDelegation:   delegation,
	}); err != nil {
		fmt.Fprintf(errOut, "warning: could not install workspace-root session config: %v\n", err)
		return
	}
	if delegation != nil {
		if home, err := os.UserHomeDir(); err == nil {
			if w := workspace.RootTrustWarning(home, root); w != "" {
				fmt.Fprintf(errOut, "warning: %s\n", w)
			}
		}
	}
}

// listedRepos turns the --repo specs into the repositories to clone, in the
// order given, refusing an empty list, an empty URL, a name or group outside
// the name grammar and two repositories with one name.
func listedRepos(name string, specs []string) ([]workspace.ListedRepo, error) {
	if !workspace.ValidListName(name) {
		return nil, workspaceRefuse(clidoc.ReasonNameInvalid, "workspace name %q breaks the name grammar (letters, digits, '.', '_' and '-', starting with a letter or digit, never .git or .niwa)", name)
	}
	if len(specs) == 0 {
		return nil, workspaceRefuse(clidoc.ReasonReposEmpty, "no --repo was given")
	}
	repos := make([]workspace.ListedRepo, 0, len(specs))
	derived := map[string]bool{}
	byName := map[string]int{}
	for _, spec := range specs {
		s := parseRepoSpec(spec)
		if s.url == "" {
			return nil, workspaceRefuse(clidoc.ReasonURLEmpty, "--repo %q has an empty URL", spec)
		}
		if s.hasName {
			if !workspace.ValidListName(s.name) {
				return nil, workspaceRefuse(clidoc.ReasonRepoNameInvalid, "repository name %q breaks the name grammar", s.name)
			}
		} else {
			s.name = deriveRepoName(s.url)
			if !workspace.ValidListName(s.name) {
				return nil, workspaceRefuse(clidoc.ReasonDerivedNameInvalid, "the name %q derived from %q breaks the name grammar; give one with name=", s.name, s.url)
			}
		}
		if s.group == "" && !s.hasGroup {
			s.group = defaultListGroup
		}
		if !workspace.ValidListName(s.group) {
			return nil, workspaceRefuse(clidoc.ReasonGroupNameInvalid, "group %q breaks the name grammar", s.group)
		}
		if i, ok := byName[s.name]; ok {
			if derived[s.name] || !s.hasName {
				return nil, workspaceRefuse(clidoc.ReasonDerivedNameDuplicate, "repositories %d and %d are both named %q; give one a name with name=", i+1, len(repos)+1, s.name)
			}
			return nil, workspaceRefuse(clidoc.ReasonRepoNameDuplicate, "repositories %d and %d are both named %q", i+1, len(repos)+1, s.name)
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

// claimMakeFolder makes root when it is missing, or checks it is an empty
// directory, then makes root/.niwa. Making .niwa is the claim: a second make
// into the same folder finds it there and refuses.
func claimMakeFolder(root string) error {
	fi, err := os.Lstat(root)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := os.Mkdir(root, 0o755); err != nil {
			if errors.Is(err, fs.ErrExist) {
				return workspaceRefuse(clidoc.ReasonFolderNotEmpty, "%s was made by something else while this run was claiming it", root)
			}
			return fmt.Errorf("making %s: %w", root, err)
		}
	case err != nil:
		return fmt.Errorf("reading %s: %w", root, err)
	case fi.Mode()&fs.ModeSymlink != 0:
		return workspaceRefuse(clidoc.ReasonFolderInvalid, "%s is a symlink", root)
	case !fi.IsDir():
		return workspaceRefuse(clidoc.ReasonFolderInvalid, "%s isn't a directory", root)
	default:
		entries, err := os.ReadDir(root)
		if err != nil {
			return fmt.Errorf("reading %s: %w", root, err)
		}
		if len(entries) > 0 {
			return workspaceRefuse(clidoc.ReasonFolderNotEmpty, "%s isn't empty", root)
		}
	}
	if err := os.Mkdir(filepath.Join(root, workspace.StateDir), 0o755); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return workspaceRefuse(clidoc.ReasonFolderNotEmpty, "another make claimed %s first", root)
		}
		return fmt.Errorf("making %s: %w", filepath.Join(root, workspace.StateDir), err)
	}
	return nil
}
