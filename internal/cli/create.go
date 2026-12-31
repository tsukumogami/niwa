package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/githubclient"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/reviewhead"
	"github.com/tsukumogami/niwa/internal/workspace"
)

func init() {
	rootCmd.AddCommand(createCmd)
	createCmd.Flags().StringVar(&createName, "name", "", "custom instance name suffix, sanitized into a lowercase slug of letters, digits, and underscores and joined to the config name with '+' (e.g., --name \"My Feature\" produces <config>+my_feature)")
	createCmd.Flags().StringVarP(&createRepo, "repo", "r", "", "land in this repo after creation")
	createCmd.Flags().BoolVar(&createNoInstallPlugins, "no-install-plugins", false, "skip auto-installing the embedded niwa Claude Code plugin (otherwise installed once when a rank-2 source is detected)")
	createCmd.Flags().BoolVar(&createAllowPlaintextSecrets, "allow-plaintext-secrets", false,
		"bypass the public-repo plaintext-secrets guardrail and downgrade all .env.example failure-policy failures to warnings. Strictly one-shot -- no state persistence.")
	createCmd.Flags().BoolVar(&createJSON, "json", false,
		"emit a single JSON object {name, number, path} for the created instance and nothing else on stdout")
	createCmd.Flags().IntVar(&createParallel, "parallel", 0,
		"maximum repos to clone concurrently (>=1). Lower this on slow or flaky networks; 1 clones serially. Overrides the [global] clone_workers config. 0 (the default) uses clone_workers, else niwa's built-in default.")
	createCmd.Flags().BoolVar(&createSkipAdmission, "skip-admission", false, "create even when free disk is under this machine's launch floor; the check still reads and one line says the floor was bypassed")
	registerStrictSecretsFlag(createCmd, &strictSecretsCreate)
	// Last: it declares a mutual-exclusion group against --strict-secrets.
	registerAllowMissingSecretsFlag(createCmd)
	createCmd.ValidArgsFunction = completeWorkspaceNames
}

var (
	createName                  string
	createRepo                  string
	createNoInstallPlugins      bool
	createAllowPlaintextSecrets bool
	createJSON                  bool
	createParallel              int
	createSkipAdmission         bool
)

// createResult is the machine-readable shape emitted by `niwa create --json`.
type createResult struct {
	Name   string `json:"name"`
	Number int    `json:"number"`
	Path   string `json:"path"`
}

var createCmd = &cobra.Command{
	Use:         "create [workspace-name]",
	Annotations: map[string]string{applyPipelineAnnotation: "true"},
	Short:       "Create a new workspace instance",
	Long: `Create a new workspace instance from a workspace configuration.

Without arguments, discovers .niwa/workspace.toml by walking up from the
current directory. With a workspace name argument, looks it up in the global
registry (~/.config/niwa/config.toml).

Use -r/--repo to land in a specific repo directory after creation, instead
of the instance root.

Instance naming:
  - First instance uses the config name (e.g., "tsuku")
  - Subsequent instances are numbered: tsuku-2, tsuku-3, ...
  - With --name, the suffix is sanitized into a lowercase slug (letters,
    digits, underscores) and joined to the config name with '+', e.g.
    --name "My Feature" produces: tsuku+my_feature. The '+' marks the
    config|slug boundary unambiguously (config names may contain '.', '-',
    and '_', so none of those can serve as the separator).`,
	Args: cobra.MaximumNArgs(1),
	RunE: runCreate,
}

// computeInstanceName determines the instance directory name based on the
// config name, existing instances, and an optional custom name suffix. When a
// custom name is supplied it is joined to the config name with sep: callers
// pass "+" for a user-supplied slug (so the config|slug boundary is
// unambiguous -- "+" is excluded from NamePattern and the slug charset, so it
// appears exactly once) and "-" for the legacy/internal hook suffix. The
// numbered-scan branch (customName == "") never uses sep and always joins with
// "-".
func computeInstanceName(configName, customName, sep, workspaceRoot string) (string, error) {
	// A protected entry can stand for an instance whose folder was renamed. A new
	// instance under the entry's name would be taken for the protected one, and
	// making it clears what niwa still keeps under that name.
	list := workspace.ReadProtected(workspaceRoot)
	if list.Err != nil {
		return "", fmt.Errorf("niwa can't read the list of protected instances at %s, so it can't tell which names are on it: %w. "+
			"No instance is made until that file can be read. %s", list.Path, list.Err, list.Repair())
	}
	if customName != "" {
		name := configName + sep + customName
		if _, err := os.Stat(filepath.Join(workspaceRoot, name)); os.IsNotExist(err) && list.Names(name) {
			return "", fmt.Errorf("the name %s is on the workspace's list of protected instances (niwa list --protected), so no new instance gets it; choose another name", name)
		}
		return name, nil
	}

	// First instance: use the config name directly.
	firstDir := filepath.Join(workspaceRoot, configName)
	if _, err := os.Stat(firstDir); os.IsNotExist(err) && !list.Names(configName) {
		return configName, nil
	}

	// Subsequent instances: scan from 2 upward for the first directory name
	// that does not exist on disk. Valid instances are silently skipped (their
	// slot is taken). Non-valid directories are warned about and skipped.
	for n := 2; ; n++ {
		candidate := fmt.Sprintf("%s-%d", configName, n)
		candidateDir := filepath.Join(workspaceRoot, candidate)
		if _, err := os.Stat(candidateDir); os.IsNotExist(err) {
			if list.Names(candidate) {
				continue
			}
			return candidate, nil
		}
		if _, err := workspace.LoadState(candidateDir); err != nil {
			fmt.Fprintf(os.Stderr, "warning: skipping %s: directory exists but is not a valid niwa instance\n", candidateDir)
		}
	}
}

// maxInstanceNameClaims bounds claimInstanceName's retries, so a root where
// every mkdir keeps losing (or keeps failing with ErrExist for some other
// reason) ends with an error instead of spinning.
const maxInstanceNameClaims = 100

// claimInstanceName is computeInstanceName for a caller about to create the
// instance. A numbered name (customName == "") is only a guess until its
// directory exists: two creates that scan the root at the same moment both see
// the same free slot, and Applier.CreateWith accepts a directory that is
// already there, so both would build one instance together (issue
// #1030). claimInstanceName creates the numbered directory with os.Mkdir,
// which only one process can win, and scans again when another process got
// there first; the next scan sees that directory and moves past it. The
// returned name's directory exists, empty, and CreateWith populates it (and
// removes it on failure). A custom name is returned unclaimed, as
// computeInstanceName returns it: each caller already decides what an
// existing directory under that name means.
//
// Before it scans, a numbered claim removes the directories killed creates
// left (reclaimDeadClaims), and the directory it claims gets a marker naming
// this process (writeClaimMarker); create_claim.go says why removing one is
// safe only on that marker's proof (issue #1094).
//
// claimed reports whether this call created the directory.
func claimInstanceName(configName, customName, sep, workspaceRoot string) (name string, claimed bool, err error) {
	if customName != "" {
		name, err := computeInstanceName(configName, customName, sep, workspaceRoot)
		return name, false, err
	}
	reclaimDeadClaims(configName, workspaceRoot)
	for i := 0; i < maxInstanceNameClaims; i++ {
		name, err := computeInstanceName(configName, customName, sep, workspaceRoot)
		if err != nil {
			return "", false, err
		}
		dir := filepath.Join(workspaceRoot, name)
		err = os.Mkdir(dir, 0o755)
		if err == nil {
			writeClaimMarker(dir)
			return name, true, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", false, fmt.Errorf("creating instance directory: %w", err)
		}
	}
	return "", false, fmt.Errorf("could not claim an instance name under %s after %d tries: another process took each one first", workspaceRoot, maxInstanceNameClaims)
}

func runCreate(cmd *cobra.Command, args []string) error {
	// When --name is provided, sanitize it into a lowercase slug up front
	// (the same normalization `niwa dispatch` applies) so an unusable value
	// fails before any side effects. An unset flag (createName == "") keeps
	// the default numbered naming and is never sanitized or rejected.
	customName := createName
	if createName != "" {
		customName = provision.Slug(createName)
		if customName == "" {
			return fmt.Errorf("niwa: error: --name %q does not contain any usable characters for an instance name", createName)
		}
	}

	var configPath, configDir string

	if len(args) == 1 {
		workspaceName := args[0]
		globalCfg, err := config.LoadGlobalConfig()
		if err != nil {
			return fmt.Errorf("loading global config: %w", err)
		}
		entry := globalCfg.LookupWorkspace(workspaceName)
		if entry == nil {
			names := globalCfg.RegisteredNames()
			if len(names) == 0 {
				return fmt.Errorf("workspace %q not found in registry (no workspaces registered)", workspaceName)
			}
			return fmt.Errorf("workspace %q not found in registry. Registered workspaces: %s", workspaceName, strings.Join(names, ", "))
		}
		configPath = entry.Source
		configDir = filepath.Dir(configPath)
	} else {
		cwd, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("getting working directory: %w", err)
		}
		var discoverErr error
		configPath, configDir, discoverErr = config.Discover(cwd)
		if errors.Is(discoverErr, config.ErrConfigAside) {
			return discoverErr
		}
		if discoverErr != nil {
			return fmt.Errorf("not inside a workspace. Pass a workspace name or run from within a workspace directory")
		}
	}

	result, err := loadConfigExplainingAside(configPath)
	if err != nil {
		return err
	}

	gh, err := githubclient.New(provision.GitHubToken)
	if err != nil {
		return err
	}

	// Built here rather than with the rest of the applier wiring below because
	// the reconcile needs a fetcher and a reporter; everything else it needs
	// comes from the config that reconcile returns.
	applier := newInteractiveApplier(gh)
	provision.ConfigureDeveloperHome(applier)
	// Rendered on every exit from here on, including the failure path where
	// Create has already removed the instance directory it made.
	defer wireKeyReport(applier, cmd.ErrOrStderr())()

	// Reconcile before the config drives materialization (issue #227). Placed
	// above the name and agent resolution below so those read it too; there is
	// no second run to recover a create, because the instance is created once.
	result, err = workspace.ReconcileAndReloadConfig(cmd.Context(), configPath, gh, applier.Reporter, result)
	if err != nil {
		return err
	}
	// Surface config-load warnings once, against the effective config.
	for _, w := range result.Warnings {
		fmt.Fprintf(os.Stderr, "warning: %s\n", w)
	}
	cfg := result.Config

	workspaceRoot := filepath.Dir(configDir)

	// Opportunistically reclaim orphaned ephemeral instances before creating a
	// new one, so session fan-out self-bounds. Best-effort: a reap failure must
	// never block create.
	reapOpportunistically(workspaceRoot, createSkipAdmission)

	// Refuse a launch under the free-disk floor before the instance name is
	// taken or anything is written. Every admission line goes to stderr, so
	// --json prints nothing on stdout on a refusal.
	if err := admitCreate(cmd.ErrOrStderr(), configPath, workspaceRoot, createSkipAdmission); err != nil {
		return err
	}

	// Resolve the override-aware workspace name (falls back to
	// cfg.Workspace.Name when no `niwa init <name>` override is set).
	configName, err := removalpass.ResolveEffectiveWorkspaceName(workspaceRoot, cfg)
	if err != nil {
		return err
	}

	// A user-supplied --name is joined with "+" so the config|slug boundary is
	// unambiguous; the default numbered path joins with "-" (sep is unused there).
	sep := "-"
	if customName != "" {
		sep = "+"
	}
	instanceName, claimed, err := claimInstanceName(configName, customName, sep, workspaceRoot)
	if err != nil {
		return err
	}

	// The create holds the instance's lock from the claim until the instance
	// is ready, so nothing else acts on the directory while it is built, and
	// `niwa list` can tell a create that is running from one that was killed.
	// A removal of an earlier instance of this name may still hold the lock,
	// so the take waits a short while before it refuses.
	instanceDir := filepath.Join(workspaceRoot, instanceName)
	releaseInstance, lockErr := provision.TakeLock(instanceDir, "create")
	if lockErr != nil {
		return provision.BusyError(instanceDir, lockErr)
	}
	defer releaseInstance()

	// A --name instance is not claimed: refuse one whose directory already
	// exists. A claimed numbered directory exists because this create just
	// made it.
	if !claimed {
		if _, err := os.Stat(instanceDir); err == nil {
			return fmt.Errorf("instance directory already exists: %s", instanceDir)
		}
	}
	// A release file left by an earlier instance of the same name is bound
	// to that instance's creation time, so it never applies to this one;
	// it is removed so the new instance starts with none. A file that can't
	// be removed is only warned about.
	if err := release.Remove(enginebase.HomeDir(), workspaceRoot, instanceName); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: the release file a removed instance %s left couldn't be removed: %v\n", instanceName, err)
	}
	if err := reviewhead.Remove(enginebase.HomeDir(), workspaceRoot, instanceName); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: the review-head record a removed instance %s left couldn't be removed: %v\n", instanceName, err)
	}
	if err := hostdir.RemoveWatchSettings(enginebase.HomeDir(), workspaceRoot, instanceName); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: the session settings file a removed instance %s left couldn't be removed: %v\n", instanceName, err)
	}

	// Wire the plugin auto-installer so the rank-2 overlay notice
	// fired inside runPipeline can trigger `/niwa:migrate-config`
	// install. Without this seam the install is a silent no-op even
	// when the rank-2 notice surfaces.
	provision.ConfigurePluginInstall(applier, createNoInstallPlugins)
	applier.AllowPlaintextSecrets = createAllowPlaintextSecrets
	// --parallel wins when > 0; otherwise the [global] clone_workers config
	// (resolved below when it loads) applies; otherwise the Applier default.
	applier.CloneWorkers = createParallel

	// No agent is resolved here. A created instance is prepared for every agent
	// niwa enumerates, so there is nothing to select.

	// Read from the reconciled config, so a workspace that turned strict mode
	// on upstream is honored on the first create that sees the change.
	applier.StrictSecrets = strictSecretsFor(cmd, strictSecretsCreate, cfg)

	// Wire up the global config overlay so vault resolution and personal-wins
	// merging work during create. ConfigSourceURL is a fallback for overlay
	// discovery when no init-time state exists (e.g., bare .niwa/ dir).
	// The registry lookup uses configName (not instanceName) so -2, -3, ...
	// instances find the same entry as the first instance.
	if globalCfg, gErr := config.LoadGlobalConfig(); gErr == nil {
		if gDir, gErr := config.GlobalConfigDir(); gErr == nil {
			applier.GlobalConfigDir = gDir
		}
		if createParallel <= 0 {
			applier.CloneWorkers = globalCfg.CloneWorkers()
		}
		if entry := globalCfg.LookupWorkspace(configName); entry != nil {
			applier.ConfigSourceURL = entry.SourceURL
		}
	}

	applier.ClaimedInstance = claimed
	instancePath, err := applier.Create(cmd.Context(), cfg, configDir, workspaceRoot, instanceName)
	if err != nil {
		return err
	}

	landingPath := instancePath
	if createRepo != "" {
		repoDir, err := findRepoDir(instancePath, createRepo)
		if err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "instance created at: %s\n", instancePath)
			return fmt.Errorf("repo %q not found in instance: %w", createRepo, err)
		}
		landingPath = repoDir
	}

	if err := validateLandingPath(landingPath); err != nil {
		return err
	}

	if err := writeLandingPath(landingPath); err != nil {
		return err
	}

	if createJSON {
		// Emit exactly one JSON object to stdout and nothing else. The
		// instance number is sourced from the freshly written instance
		// state so it matches the on-disk record rather than re-deriving
		// it from the name.
		number := instanceNumberFromState(instancePath)
		out := createResult{Name: instanceName, Number: number, Path: instancePath}
		enc := json.NewEncoder(cmd.OutOrStdout())
		if err := enc.Encode(out); err != nil {
			return fmt.Errorf("encoding create JSON: %w", err)
		}
		return nil
	}

	hintShellInit(cmd)

	return nil
}

// instanceNumberFromState reads the instance number recorded in the instance's
// state file. A read failure yields 0 rather than aborting the command, since
// the path is the load-bearing field for callers and the number is advisory.
func instanceNumberFromState(instancePath string) int {
	state, err := workspace.LoadState(instancePath)
	if err != nil {
		return 0
	}
	return state.InstanceNumber
}
