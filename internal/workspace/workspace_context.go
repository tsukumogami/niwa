package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/childproc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/shownurl"
)

// Marketplace track values. Track selects which version of a github
// marketplace to register against.
const (
	// trackRelease registers against the latest stable (non-prerelease)
	// release tag. It is the default for github sources.
	trackRelease = "release"
	// trackMain registers against the default branch (no pin).
	trackMain = "main"
)

// resolveLatestStableRelease is the release-resolution SEAM. Given a github
// "org/repo", it returns the highest non-prerelease semver tag and true, or
// ("", false) when the repo has no stable release (or cannot be reached).
//
// It is a package-level var so unit tests inject a fake and never hit the
// network. The default implementation shells out to git ls-remote.
//
// The resolved tag is emitted as "ref" on the github source. An earlier spike
// (Decision 6) concluded Claude Code ignored a source-level ref; that no longer
// holds. Measured with Claude Code 2.1.283: `claude plugin marketplace add
// <repo>#<ref>` registers and clones at the ref, and a session starting in a
// project re-points the marketplace clone to the ref that project declares.
// The pin is applied per instance by the plugin pre-install
// (PrewarmDeclaredPluginsWith in internal/provision), which registers at local scope; it
// does not apply on a machine whose user settings already declare the
// marketplace with another source.
var resolveLatestStableRelease = defaultResolveLatestStableRelease

// defaultResolveLatestStableRelease lists the repo's tags via git ls-remote
// and returns the highest non-prerelease semver tag. Under ctx's
// WithUnattendedGit mark the command runs unattended (see
// unattendedLsRemote); without it the command is the one niwa has always run.
func defaultResolveLatestStableRelease(ctx context.Context, repo string) (string, bool) {
	url := "https://github.com/" + repo
	cmd, ok := unattendedLsRemote(ctx, "--tags", "--refs", url)
	if !ok {
		cmd = childproc.Command(context.WithoutCancel(ctx), "git", "ls-remote", "--tags", "--refs", url)
	}
	out, err := lsRemoteOutput(cmd)
	if err != nil {
		return "", false
	}
	var best string
	var bestParsed [3]int
	found := false
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		tag := strings.TrimPrefix(fields[1], "refs/tags/")
		parsed, ok := parseStableSemver(tag)
		if !ok {
			continue
		}
		if !found || compareSemver(parsed, bestParsed) > 0 {
			best = tag
			bestParsed = parsed
			found = true
		}
	}
	if !found {
		return "", false
	}
	return best, true
}

// parseStableSemver parses a "vX.Y.Z" (or "X.Y.Z") tag into its numeric
// components. It rejects prerelease tags (those carrying a "-" suffix such
// as v1.2.3-rc.1 or v1.2.3-dev) and any tag that is not a clean three-part
// numeric version, so only stable releases are considered.
func parseStableSemver(tag string) ([3]int, bool) {
	var v [3]int
	s := strings.TrimPrefix(tag, "v")
	// Reject prerelease and build-metadata suffixes.
	if strings.ContainsAny(s, "-+") {
		return v, false
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return v, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

// compareSemver returns -1, 0, or 1 comparing two parsed semver triples.
func compareSemver(a, b [3]int) int {
	for i := 0; i < 3; i++ {
		switch {
		case a[i] < b[i]:
			return -1
		case a[i] > b[i]:
			return 1
		}
	}
	return 0
}

const workspaceContextFile = "workspace-context.md"
const workspaceContextImport = "@workspace-context.md"

const overlayClaudeFile = "CLAUDE.overlay.md"
const overlayClaudeImport = "@CLAUDE.overlay.md"

const globalClaudeFile = "CLAUDE.global.md"
const globalClaudeImport = "@CLAUDE.global.md"

const workspaceRulesFile = ".claude/rules/workspace-imports.md"

// writeWorkspaceRulesFile creates (or overwrites) the rules file with a single
// @import line pointing to absPath.
func writeWorkspaceRulesFile(rulesPath, absPath string) error {
	if err := os.MkdirAll(filepath.Dir(rulesPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(rulesPath, []byte("@"+absPath+"\n"), 0o644)
}

// appendToWorkspaceRulesFile appends an @import line to the rules file if not
// already present. Creates the file and its parent directory if needed.
func appendToWorkspaceRulesFile(rulesPath, absPath string) error {
	importLine := "@" + absPath
	existing, err := os.ReadFile(rulesPath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if strings.Contains(string(existing), importLine) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(rulesPath), 0o755); err != nil {
		return err
	}
	content := string(existing)
	if len(content) > 0 && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	content += importLine + "\n"
	return os.WriteFile(rulesPath, []byte(content), 0o644)
}

// removeLegacyImport removes an old relative @import from the instance-root
// context document earlier niwa versions wrote (migration support). No-op if
// not present or the document does not exist.
//
// Reading is this side's job and rewriting is the producer's: the file to clean
// is a fact about what niwa used to write rather than about the agent this
// session prepares for, so agentplan names it and the removal lands as a plan
// entry the executor applies.
func removeLegacyImport(instanceRoot, importLine string) error {
	path := agentplan.LegacyRootContextPath(instanceRoot)
	data, readErr := os.ReadFile(path)
	if readErr != nil && !os.IsNotExist(readErr) {
		return readErr
	}

	plan := agentplan.LegacyImportPlan(agentplan.LegacyImportInputs{
		Dir:      instanceRoot,
		Existing: data,
		Exists:   readErr == nil,
		Import:   importLine,
	})
	_, _, err := applyPlan(plan)
	return err
}

// InstallWorkspaceContext generates a workspace context file at the instance
// root and writes an @import to .claude/rules/workspace-imports.md using an
// absolute path. This gives workspace-level visibility without triggering the
// "Allow external CLAUDE.md file imports?" dialog when starting Claude from a
// sub-repo directory.
func InstallWorkspaceContext(cfg *config.WorkspaceConfig, classified []ClassifiedRepo, instanceRoot string) ([]string, error) {
	content := generateWorkspaceContext(cfg, classified)

	contextPath := filepath.Join(instanceRoot, workspaceContextFile)
	if err := os.WriteFile(contextPath, []byte(content), 0o644); err != nil {
		return nil, fmt.Errorf("writing workspace context: %w", err)
	}

	rulesPath := filepath.Join(instanceRoot, workspaceRulesFile)
	if err := writeWorkspaceRulesFile(rulesPath, contextPath); err != nil {
		return nil, fmt.Errorf("writing workspace rules file: %w", err)
	}

	// Migrate: remove the old relative import from the legacy root context
	// document if present.
	if err := removeLegacyImport(instanceRoot, workspaceContextImport); err != nil {
		return nil, fmt.Errorf("removing old workspace context import: %w", err)
	}

	return []string{contextPath, rulesPath}, nil
}

// readOverlayContextLayer reads the private overlay's addendum without writing
// anything, returning (nil, nil) when the overlay declares none. It is the
// single resolution of that source: the file beside the instance-root document
// is copied from it, and so is the layer folded into the document itself for an
// agent that cannot follow the reference between them.
func readOverlayContextLayer(overlayDir string) ([]byte, error) {
	if overlayDir == "" {
		return nil, nil
	}
	data, err := os.ReadFile(filepath.Join(overlayDir, overlayClaudeFile))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading %s: %w", overlayClaudeFile, err)
	}
	return data, nil
}

// readGlobalContextLayer is readOverlayContextLayer's counterpart for the
// global layer, resolved from the developer's global config directory.
func readGlobalContextLayer(globalConfigDir string) ([]byte, error) {
	if globalConfigDir == "" {
		return nil, nil
	}
	data, err := os.ReadFile(filepath.Join(globalConfigDir, globalClaudeFile))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading %s: %w", globalClaudeFile, err)
	}
	return data, nil
}

// InstanceRootImportedLayers renders, in the order the @import lines establish
// them, the documents an instance-root session reads only by following a
// reference out of the root context document: the generated workspace context,
// the private overlay's addendum, and the global layer.
//
// An agent with an import mechanism reads them where they are written and this
// slice is ignored for it. An agent without one has them folded into the root
// document, because a reference it cannot follow is content it does not have.
// Which it is, is the producer's answer, not this function's -- this side only
// resolves the sources, exactly as it does for every other layer.
//
// Every layer is resolved here rather than at the step that writes it, because
// the root document is written before the files beside it are: the ordering the
// import lines need is established by writing the workspace context first, and
// the composed document has to know all three regardless.
func InstanceRootImportedLayers(cfg *config.WorkspaceConfig, classified []ClassifiedRepo, overlayDir, globalConfigDir string) ([][]byte, error) {
	layers := [][]byte{[]byte(generateWorkspaceContext(cfg, classified))}

	overlay, err := readOverlayContextLayer(overlayDir)
	if err != nil {
		return nil, err
	}
	if overlay != nil {
		layers = append(layers, overlay)
	}

	global, err := readGlobalContextLayer(globalConfigDir)
	if err != nil {
		return nil, err
	}
	if global != nil {
		layers = append(layers, global)
	}

	return layers, nil
}

// InstallOverlayClaudeContent copies CLAUDE.overlay.md from the overlay clone
// into the instance root and appends an absolute @import to
// .claude/rules/workspace-imports.md. Returns the installed path when the file
// was present, or ("", nil) when it was absent.
func InstallOverlayClaudeContent(overlayDir, instanceRoot string) (string, error) {
	data, err := readOverlayContextLayer(overlayDir)
	if err != nil {
		return "", err
	}
	if data == nil {
		return "", nil
	}

	destPath := filepath.Join(instanceRoot, overlayClaudeFile)
	if err := os.WriteFile(destPath, data, 0o644); err != nil {
		return "", fmt.Errorf("writing %s: %w", overlayClaudeFile, err)
	}

	rulesPath := filepath.Join(instanceRoot, workspaceRulesFile)
	if err := appendToWorkspaceRulesFile(rulesPath, destPath); err != nil {
		return "", fmt.Errorf("adding overlay to workspace rules file: %w", err)
	}

	// Migrate: remove the old relative import from the legacy root context
	// document if present.
	if err := removeLegacyImport(instanceRoot, overlayClaudeImport); err != nil {
		return "", fmt.Errorf("removing old overlay import: %w", err)
	}

	return destPath, nil
}

// RootSettingsMaterializer generates .claude/settings.json at the instance
// root with hooks, permissions, env, plugins, and marketplaces. Uses
// settings.json (not .local) because the instance root is a non-git directory.
// Plugins and marketplaces are declared declaratively -- Claude Code's startup
// reconciler handles materialization, which is how root-installed skills reach
// an agent whose plugins arrive by registration rather than as delivered trees.
//
// It carries no fields, and that is the whole of what the conversion from a
// free function changed: every input it needs -- the config, the config
// directory, the instance root, the repo index -- is already a
// MaterializeContext field, so there was nothing left over to carry. What the
// type buys is the name: the declaration table says which agent receives
// root-installed skills, and the registry in delivery_binding.go says this is
// what serves that row. A free function delivers the same bytes with nothing
// tying it to the row it answers for.
type RootSettingsMaterializer struct{}

// Name is the delivery name the contract binds this materializer under.
func (m *RootSettingsMaterializer) Name() string { return string(agentplan.DeliveryRootSettings) }

// Materialize writes the instance root's settings document. ctx.RepoDir is the
// instance root; the field is named for the repositories most materializers
// write into, and what it means here is the directory being materialized.
func (m *RootSettingsMaterializer) Materialize(ctx *MaterializeContext) ([]string, error) {
	cfg, configDir, instanceRoot, repoIndex := ctx.Config, ctx.ConfigDir, ctx.RepoDir, ctx.RepoIndex

	effective := MergeInstanceOverrides(cfg)

	// Merge discovered hooks.
	discoveredHooks, _ := DiscoverHooks(configDir)
	if len(discoveredHooks) > 0 {
		if effective.Claude.Hooks == nil {
			effective.Claude.Hooks = config.HooksConfig{}
		}
		for event, entries := range discoveredHooks {
			if _, exists := effective.Claude.Hooks[event]; !exists {
				relEntries := make([]config.HookEntry, 0, len(entries))
				for _, e := range entries {
					relScripts := make([]string, 0, len(e.Scripts))
					for _, s := range e.Scripts {
						if rel, err := filepath.Rel(configDir, s); err == nil {
							relScripts = append(relScripts, rel)
						}
					}
					relEntries = append(relEntries, config.HookEntry{Matcher: e.Matcher, Scripts: relScripts})
				}
				effective.Claude.Hooks[event] = relEntries
			}
		}
	}

	// Copy hook scripts to .claude/hooks/ (no .local rename for instance root).
	installedHooks := make(map[string][]InstalledHookEntry)
	// installedHookPaths is the flat list of hook scripts this apply actually
	// installed. It — not a walk of the output directory — is what gets tracked
	// in ManagedFiles, so a hook script no longer declared by any config (for
	// example one synthesized by a since-removed feature) is left out of the
	// produced set and pruned by cleanRemovedFiles on the next apply.
	var installedHookPaths []string
	if len(effective.Claude.Hooks) > 0 {
		for event, entries := range effective.Claude.Hooks {
			for _, entry := range entries {
				var installedPaths []string
				for _, script := range entry.Scripts {
					var src string
					if filepath.IsAbs(script) {
						src = script
					} else {
						src = filepath.Join(configDir, script)
					}
					targetName := filepath.Base(script)
					// The instance's own project .claude, not Claude Code's
					// config directory, so CLAUDE_CONFIG_DIR doesn't apply.
					targetDir := filepath.Join(instanceRoot, ".claude", "hooks", event)
					target := filepath.Join(targetDir, targetName)

					data, err := os.ReadFile(src)
					if err != nil {
						continue
					}
					done := ctx.writes.begin(target)
					os.MkdirAll(targetDir, 0o755)
					os.WriteFile(target, data, 0o755)
					done()

					installedPaths = append(installedPaths, target)
					installedHookPaths = append(installedHookPaths, target)
				}
				installedHooks[event] = append(installedHooks[event], InstalledHookEntry{
					Matcher: entry.Matcher,
					Paths:   installedPaths,
				})
			}
		}
	}

	// Resolve env vars using the same pipeline as repo sessions so vault-resolved
	// secrets are revealed correctly (not redacted to "***" by .String()).
	wsEnvFile, _, _ := DiscoverEnvFiles(configDir)
	relWsEnv := wsEnvFile
	if relWsEnv != "" {
		if r, err := filepath.Rel(configDir, relWsEnv); err == nil {
			relWsEnv = r
		}
	}
	mctx := &MaterializeContext{
		Config:    cfg,
		Effective: effective,
		RepoDir:   instanceRoot,
		ConfigDir: configDir,
		DiscoveredEnv: &DiscoveredEnv{
			WorkspaceFile: relWsEnv,
		},
		Stderr:    ctx.Stderr,
		ReviewEnv: ctx.ReviewEnv,
		writes:    ctx.writes,
	}
	envResult, _, err := resolveClaudeEnvVars(mctx)
	if err != nil {
		return nil, fmt.Errorf("resolving env vars for workspace root: %w", err)
	}

	approvedMCP, err := instanceRootMCPApprovals(cfg, ctx.ReviewEnv)
	if err != nil {
		return nil, fmt.Errorf("deciding which MCP servers the instance root settings approve: %w", err)
	}

	includeGit := false
	var reports []string
	doc, err := buildSettingsDoc(BuildSettingsConfig{
		Settings:               effective.Claude.Settings,
		InstalledHooks:         installedHooks,
		ResolvedEnvVars:        envResult,
		NiwaBin:                ctx.niwaBin(),
		Plugins:                effective.Plugins,
		Marketplaces:           effective.Claude.Marketplaces,
		RepoIndex:              repoIndex,
		BaseDir:                instanceRoot,
		IncludeGitInstructions: &includeGit,
		UseAbsolutePaths:       true,
		Reports:                &reports,
		ApprovedMCPServers:     approvedMCP,
		LeaveUserConfig:        cfg.LeavesUserConfig(),
		// A session launched at the instance root reads only this document,
		// so it carries the same worktree integration each repo gets.
		WorktreeDelegation: ctx.WorktreeDelegation,
		WorktreeGuard:      true,
		Context:            ctx.Context,
		// The layout context goes to every instance root, opted out or not;
		// BuildRootContext leaves the worktree sentence out when it is.
		RootContextNiwaPath: ctx.niwaBin(),
		RootContextNamed:    ctx.HookNiwa != "",
	})
	if err != nil {
		return nil, fmt.Errorf("building workspace root settings: %w", err)
	}
	emitReports(ctx.Stderr, reports)
	ctx.PrewarmDeclared = prewarmDeclarations(doc, instanceRoot)

	// The document lands as a plan entry: the executor owns the directory, the
	// marshalled bytes, and the file mode, and this function owns what the
	// document says.
	plan, err := agentplan.SettingsPlan(agentplan.SettingsInputs{
		Scope: agentplan.SettingsAtInstanceRoot,
		Dir:   instanceRoot,
		Doc:   doc,
	})
	if err != nil {
		return nil, fmt.Errorf("declaring workspace root settings: %w", err)
	}

	done := ctx.writes.beginPlan(plan)
	written, _, err := applyPlan(plan)
	done()
	if err != nil {
		return nil, fmt.Errorf("writing workspace root settings: %w", err)
	}
	// Track only the hook scripts this apply installed, not every file present
	// in the output directory. Walking .claude/hooks/ here would re-adopt
	// orphaned scripts left by removed features, marking them as produced and
	// shielding them from cleanRemovedFiles forever.
	written = append(written, installedHookPaths...)

	// Distribute [instance.files] verbatim (no .local) to the instance root.
	// Reuse the MaterializeContext already built above (RepoDir=instanceRoot,
	// ConfigDir=configDir). Appending to written joins these files to the
	// instance's ManagedFiles set, so drift detection and cleanRemovedFiles
	// apply: dropping an [instance.files] entry deletes the file on next apply.
	instanceFiles, err := materializeVerbatimFiles(mctx, effective.InstanceFiles)
	if err != nil {
		return nil, fmt.Errorf("materializing instance-root files: %w", err)
	}
	written = append(written, instanceFiles...)

	// Distribute the overlay's [instance.files] the same way. The sources live
	// in the overlay clone, so the copy runs under a context whose ConfigDir
	// is that directory (containment included); everything else -- verbatim
	// naming, managed-file tracking, drift and cleanup -- is shared with the
	// base table above.
	if len(effective.OverlayInstanceFiles) > 0 && effective.OverlayFilesDir != "" {
		overlayCtx := *mctx
		overlayCtx.ConfigDir = effective.OverlayFilesDir
		overlayFiles, err := materializeVerbatimFiles(&overlayCtx, effective.OverlayInstanceFiles)
		if err != nil {
			return nil, fmt.Errorf("materializing overlay instance-root files: %w", err)
		}
		written = append(written, overlayFiles...)
	}

	return written, nil
}

// InstallGlobalClaudeContent copies CLAUDE.global.md from the global config
// directory into the instance root and appends an absolute @import to
// .claude/rules/workspace-imports.md.
// Returns nil, nil when CLAUDE.global.md does not exist in globalConfigDir.
func InstallGlobalClaudeContent(globalConfigDir, instanceRoot string) ([]string, error) {
	data, err := readGlobalContextLayer(globalConfigDir)
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, nil
	}

	destPath := filepath.Join(instanceRoot, globalClaudeFile)
	if err := os.WriteFile(destPath, data, 0o644); err != nil {
		return nil, fmt.Errorf("writing %s: %w", globalClaudeFile, err)
	}

	rulesPath := filepath.Join(instanceRoot, workspaceRulesFile)
	if err := appendToWorkspaceRulesFile(rulesPath, destPath); err != nil {
		return nil, fmt.Errorf("adding global to workspace rules file: %w", err)
	}

	// Migrate: remove the old relative import from the legacy root context
	// document if present.
	if err := removeLegacyImport(instanceRoot, globalClaudeImport); err != nil {
		return nil, fmt.Errorf("removing old global import: %w", err)
	}

	return []string{destPath}, nil
}

// readMarketplaceManifestName reads the declared marketplace name from
// dir/.claude-plugin/marketplace.json. It returns (name, true) when the
// manifest can be read, parsed, and carries a non-empty "name". It returns
// ("", false) on any failure (missing/unreadable/malformed manifest or empty
// name) so callers can fall back to ref-derived keying without crashing.
func readMarketplaceManifestName(dir string) (string, bool) {
	manifestPath := filepath.Join(dir, ".claude-plugin", "marketplace.json")
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return "", false
	}
	var manifest struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return "", false
	}
	if manifest.Name == "" {
		return "", false
	}
	return manifest.Name, true
}

// mapMarketplaceSourceWithIndex converts a niwa marketplace source string to the
// Claude Code extraKnownMarketplaces format. Returns the marketplace name,
// the entry object, an optional human-readable report (release-tracking
// notice, empty when there is nothing to report), and an error. It accepts a
// repoIndex for resolving repo: references to absolute directory paths,
// autoUpdate to emit the configured per-marketplace auto-update policy, and
// track to select the version a github source registers against.
//
// For local (repo:/directory) sources the registration key is read from the
// marketplace's declared name in .claude-plugin/marketplace.json, falling back
// to the repo-ref-derived name when the manifest cannot be read. A local
// source's track is not emitted here: it picks the commit of the workspace's
// managed copy, which repoIndex already resolves to (see
// managedMarketplaceIndex). For github sources the repo name is used as the key.
//
// Track interpretation for github sources:
//   - "" or "release": resolve the highest non-prerelease release tag and emit
//     it as "ref" on the source (see resolveLatestStableRelease for how the
//     pin is applied and when it can't be). When the repo has no
//     stable release, fall back to the default branch (no ref) and return a
//     report describing the fallback (R14, R16).
//   - "main": register against the default branch, no ref (R15).
//   - any other value: treated as an explicit ref and emitted verbatim (R17).
func mapMarketplaceSourceWithIndex(ctx context.Context, source string, repoIndex map[string]string, autoUpdate bool, track string) (string, map[string]any, string, error) {
	name, err := marketplaceRegistrationName(source, repoIndex)
	if err != nil {
		return "", nil, "", err
	}

	if strings.HasPrefix(source, repoRefPrefix) {
		// repo:tools/.claude-plugin/marketplace.json -> directory source.
		// track was applied when the managed copy was checked out.
		resolved, err := ResolveMarketplaceSource(source, repoIndex)
		if err != nil {
			return "", nil, "", err
		}
		// The directory source type points to the directory containing
		// .claude-plugin/marketplace.json. Strip the filename and the
		// .claude-plugin directory to get the root.
		dir := filepath.Dir(filepath.Dir(resolved))
		return name, map[string]any{
			"source": map[string]any{
				"source": "directory",
				"path":   dir,
			},
			"autoUpdate": autoUpdate,
		}, "", nil
	}

	// GitHub ref: "org/repo" -> {source: {source: "github", repo: "org/repo"}}
	parts := strings.SplitN(source, "/", 3)
	if len(parts) == 2 && parts[0] != "" && parts[1] != "" {
		src := map[string]any{
			"source": "github",
			"repo":   source,
		}
		report := applyGithubTrack(ctx, src, source, track)
		return name, map[string]any{
			"source":     src,
			"autoUpdate": autoUpdate,
		}, report, nil
	}

	return "", nil, "", nil
}

// marketplaceRegistrationName computes the registry key niwa uses for a
// marketplace source: the manifest-declared name for a local repo:/directory
// source (falling back to the repo-ref-derived name), or the repo name for a
// github source. It is the single source of truth for the name shared by
// mapMarketplaceSourceWithIndex (project-settings materialization) and the
// global known_marketplaces reconciliation. Returns "" for an unrecognized
// source.
func marketplaceRegistrationName(source string, repoIndex map[string]string) (string, error) {
	if strings.HasPrefix(source, repoRefPrefix) {
		resolved, err := ResolveMarketplaceSource(source, repoIndex)
		if err != nil {
			return "", err
		}
		dir := filepath.Dir(filepath.Dir(resolved))
		ref := strings.TrimPrefix(source, repoRefPrefix)
		name := ref[:strings.IndexByte(ref, '/')]
		if declared, ok := readMarketplaceManifestName(dir); ok {
			name = declared
		}
		return name, nil
	}

	parts := strings.SplitN(source, "/", 3)
	if len(parts) == 2 && parts[0] != "" && parts[1] != "" {
		return parts[1], nil
	}
	return "", nil
}

// applyGithubTrack mutates a github source map to register against the
// configured track and returns a report string (empty when nothing needs
// reporting). repo is the "org/repo" reference used for release resolution,
// which runs under ctx.
func applyGithubTrack(ctx context.Context, src map[string]any, repo, track string) string {
	switch track {
	case "", trackRelease:
		tag, ok := resolveLatestStableRelease(ctx, repo)
		if !ok {
			// No stable release: fall back to the default branch and report it.
			return fmt.Sprintf(
				"marketplace %q has no stable release; tracking the default branch",
				childoutput.ShownURL(ctx, shownurl.Marketplace(repo)),
			)
		}
		src["ref"] = tag
		return ""
	case trackMain:
		// Default branch: emit no ref.
		return ""
	default:
		// Explicit ref/tag/version: emit verbatim.
		src["ref"] = track
		return ""
	}
}

// generateWorkspaceContext produces the markdown content for the workspace
// context file, auto-generated from the classified repos.
func generateWorkspaceContext(cfg *config.WorkspaceConfig, classified []ClassifiedRepo) string {
	var b strings.Builder

	fmt.Fprintf(&b, "# Workspace: %s\n\n", cfg.Workspace.Name)
	b.WriteString("You are at the root of a multi-repo workspace managed by niwa. This is NOT\n")
	b.WriteString("a single git repository -- each subdirectory under the group folders is a\n")
	b.WriteString("separate git repo.\n\n")

	// Group repos by group name.
	groups := make(map[string][]string)
	var groupOrder []string
	for _, cr := range classified {
		if _, seen := groups[cr.Group]; !seen {
			groupOrder = append(groupOrder, cr.Group)
		}
		groups[cr.Group] = append(groups[cr.Group], cr.Repo.Name)
	}
	sort.Strings(groupOrder)

	b.WriteString("## Repos\n\n")
	for _, group := range groupOrder {
		repos := groups[group]
		sort.Strings(repos)
		fmt.Fprintf(&b, "### %s/\n\n", group)
		for _, repo := range repos {
			fmt.Fprintf(&b, "- `%s/%s/`\n", group, repo)
		}
		b.WriteString("\n")
	}

	// The bullets that told agents to move into a repo before running git or
	// making changes are gone: the worktree guard refuses the routes that
	// can't work from the root, and the session-start context (see
	// BuildRootContext) states how worktrees are named here.
	b.WriteString("## Working in this workspace\n\n")
	b.WriteString("- Each repo is a separate git repo at `{group}/{repo}/`\n")
	b.WriteString("- To search across repos, use tools from this directory\n")

	return b.String()
}
