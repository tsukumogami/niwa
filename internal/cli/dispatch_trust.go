package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/claudetrust"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/shellword"
	"github.com/tsukumogami/niwa/internal/source"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// rootTrust is what Claude Code's user configuration says about a workspace
// root.
type rootTrust int

const (
	// rootTrustUnknown: the configuration is there but can't be read.
	rootTrustUnknown rootTrust = iota
	// rootTrustNoConfig: there is no configuration yet.
	rootTrustNoConfig
	// rootTrustElsewhere: neither the root nor a directory above it is trusted,
	// but the root is inside a linked git worktree, where trust on the clone it
	// belongs to may count.
	rootTrustElsewhere
	// rootTrusted: the root or a directory above it is trusted. That covers an
	// instance beneath it, except perhaps where the root is itself inside a git
	// repository and only a directory above the repository is trusted. Claude
	// Code may then still refuse the launch.
	rootTrusted
	// rootUntrusted: the configuration trusts none of them.
	rootUntrusted
)

// workspaceRootTrust reads what Claude Code's user configuration says about
// root. It is a variable so a test's dispatch never reads the developer's own.
var workspaceRootTrust = func(root string) rootTrust {
	env := claudetrust.EnvFor(enginebase.HomeDir())
	// Claude Code records the path the file system gives, which on macOS can
	// differ in letter case from the one that was typed.
	root = workspace.CanonicalPath(root)
	trusted, known := claudetrust.IsTrusted(env, root)
	switch {
	case !known:
		return rootTrustUnknown
	case trusted:
		return rootTrusted
	case claudetrust.ConfigMissing(env):
		return rootTrustNoConfig
	case insideLinkedWorktree(root):
		return rootTrustElsewhere
	}
	return rootUntrusted
}

// insideLinkedWorktree reports whether dir is in a git worktree added to a
// clone that is somewhere else.
func insideLinkedWorktree(dir string) bool {
	for {
		git := filepath.Join(dir, ".git")
		if _, err := os.Lstat(git); err == nil {
			data, err := launchplan.ReadRegularFile(git, 64<<10)
			return err == nil && strings.Contains(filepath.ToSlash(string(data)), "/worktrees/")
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

// checkWorkspaceTrust refuses a dispatch Claude Code would refuse at the
// launch: its user configuration trusts neither the workspace root nor a
// directory above it, and the workspace doesn't have niwa trust the instances
// it makes. It only reads the user configuration. Where that is missing or
// can't be read, or the root is in a linked git worktree, it lets the dispatch
// go on, since Claude Code then decides. It does so too when the refresh below
// returns an error, which provisioning then reports.
//
// cfg and overlay are the copies on disk. Provisioning refreshes both before
// it reads trust_instances, so before refusing this does the same: a setting
// that was just merged must not be missed.
func checkWorkspaceTrust(ctx context.Context, warn io.Writer, a agent.Agent, workspaceRoot string, cfg *config.ParseResult, overlay *config.WorkspaceOverlay, gc *config.GlobalConfig) error {
	if a != agent.AgentClaude || cfg == nil || trustsInstances(cfg.Config, overlay) {
		return nil
	}
	switch workspaceRootTrust(workspaceRoot) {
	case rootTrustUnknown:
		fmt.Fprintf(warn, "niwa dispatch: couldn't read Claude Code's user configuration to check that %s is trusted; Claude Code checks it at the launch\n", workspaceRoot)
		return nil
	case rootUntrusted:
	default:
		return nil
	}
	// As in provisioning, git can't stop at a prompt here, and a signal ends it
	// with its children.
	refreshCtx, release := interruptOnSignal(contextOrBackground(ctx))
	layers, err := refreshTrustLayers(workspace.WithDisposableGit(refreshCtx), warn, workspaceRoot, cfg, gc)
	release()
	if dispatchInterrupted(refreshCtx) {
		return interruptedDispatchError(refreshCtx, "while refreshing the workspace's configuration; no instance was created")
	}
	// Provisioning runs into the same failure and reports it in full.
	if err != nil || trustsInstances(layers.Config, layers.Overlay) {
		return nil
	}
	text := fmt.Sprintf("Claude Code doesn't trust %s, so it would refuse to start a worker there; no instance was created. %s, then dispatch again", workspaceRoot, trustRootRemedy(workspaceRoot))
	if !leavesUserConfig(layers.Config, layers.Overlay) {
		text += ". Or set trust_instances = true under [claude] in the workspace's configuration (in the repository it comes from, if it comes from one), and niwa trusts each instance it makes"
	}
	return &dispatchRefusal{err: fmt.Errorf("niwa: error: %s", text), reason: clidoc.ReasonWorkspaceUntrusted}
}

// refreshTrustLayers is the refresh before a refusal. It is a variable so a
// test can have a signal arrive in the middle of it.
var refreshTrustLayers = refreshedTrustLayers

// refreshedTrustLayers brings the workspace's configuration and overlay up to
// date the way provisioning is about to, and loads them.
func refreshedTrustLayers(ctx context.Context, warn io.Writer, workspaceRoot string, cfg *config.ParseResult, gc *config.GlobalConfig) (authcheck.PolicyLayers, error) {
	// No spinner: only a later log line would end one, and the next thing on
	// the terminal may be the prompt.
	reporter := workspace.NewReporterWithTTY(warn, false)
	fetcher, err := newSourceFetcher(source.Source{})
	if err != nil {
		return authcheck.PolicyLayers{}, err
	}
	configPath := filepath.Join(workspaceRoot, workspace.StateDir, workspace.WorkspaceConfigFile)
	fresh, err := workspace.ReconcileAndReloadConfig(ctx, configPath, fetcher, reporter, cfg)
	if err != nil {
		return authcheck.PolicyLayers{}, err
	}
	sourceURL, err := removalpass.RegisteredConfigSourceURL(workspaceRoot, fresh.Config, gc)
	if err != nil {
		return authcheck.PolicyLayers{}, err
	}
	if err := workspace.SyncOverlay(ctx, workspaceRoot, sourceURL, fetcher, reporter); err != nil {
		return authcheck.PolicyLayers{}, err
	}
	return authcheck.LoadPolicyLayers(workspaceRoot)
}

// trustsInstances reports whether [claude] trust_instances is on. The base
// wins when it sets the key, as the overlay merge has it.
func trustsInstances(base *config.WorkspaceConfig, overlay *config.WorkspaceOverlay) bool {
	on := trustInstancesKey(base, overlay)
	return on != nil && *on
}

// trustInstancesKey is the [claude] trust_instances that counts, nil when
// neither the workspace configuration nor its overlay sets it.
func trustInstancesKey(base *config.WorkspaceConfig, overlay *config.WorkspaceOverlay) *bool {
	if base != nil && base.Claude.TrustInstances != nil {
		return base.Claude.TrustInstances
	}
	if overlay != nil {
		return overlay.Claude.TrustInstances
	}
	return nil
}

// leavesUserConfig is trustsInstances for [claude] leave_user_config, which
// can't be on together with trust_instances.
func leavesUserConfig(base *config.WorkspaceConfig, overlay *config.WorkspaceOverlay) bool {
	if base != nil && base.Claude.LeaveUserConfig != nil {
		return *base.Claude.LeaveUserConfig
	}
	return overlay != nil && overlay.Claude.LeaveUserConfig != nil && *overlay.Claude.LeaveUserConfig
}

// untrustedClonesWarning is dispatch's line about the clones in a new instance
// that Claude Code doesn't trust, or "" when there is nothing to say. A clone is
// a git repository of its own, so trust on the instance or the workspace root
// doesn't cover it.
//
// It says nothing when trust_instances is set: on, provisioning has trusted the
// clones or said why it couldn't, and off is somebody's decision. Nor does it
// for a worker that can't call EnterWorktree, or when the configuration, the
// instance's state or Claude Code's user configuration can't be read.
func untrustedClonesWarning(a agent.Agent, workspaceRoot, instancePath string, profile launchplan.Profile) string {
	if a != agent.AgentClaude || profile.Denies("EnterWorktree") {
		return ""
	}
	// Provisioning has just refreshed both layers.
	layers, err := authcheck.LoadPolicyLayers(workspaceRoot)
	if err != nil || trustInstancesKey(layers.Config, layers.Overlay) != nil {
		return ""
	}
	cfg := layers.Config
	if layers.Overlay != nil {
		if cfg, err = workspace.MergeWorkspaceOverlay(cfg, layers.Overlay, layers.OverlayDir); err != nil {
			return ""
		}
	}
	state, err := workspace.LoadState(instancePath)
	if err != nil {
		return ""
	}
	// Claude Code records the path the file system gives, as in
	// workspaceRootTrust.
	instance := workspace.CanonicalPath(instancePath)
	var clones []string
	for repo, repoState := range state.Repos {
		if !repoState.Cloned || !workspace.AgentEnabled(cfg, repo, "claude") {
			continue
		}
		if group, err := workspace.FindRepoGroup(instance, repo); err == nil {
			clones = append(clones, filepath.Join(instance, group, repo))
		}
	}
	slices.Sort(clones)
	untrusted := claudetrust.UntrustedThemselves(claudetrust.EnvFor(enginebase.HomeDir()), clones...)
	if len(untrusted) == 0 {
		return ""
	}
	names := make([]string, len(untrusted))
	for i, clone := range untrusted {
		names[i] = filepath.ToSlash(strings.TrimPrefix(clone, instance+string(filepath.Separator)))
	}
	text := "niwa dispatch: warning: Claude Code doesn't trust these clones in the new instance: " + strings.Join(names, ", ") +
		". If the worker calls EnterWorktree with a name to work in one of them, the call may wait until a person opens the session. "
	if leavesUserConfig(layers.Config, layers.Overlay) {
		return text + "This workspace keeps niwa out of Claude Code's user configuration, so a person has to trust each clone: run claude in it, accept the trust prompt and leave Claude Code"
	}
	return text + "To have niwa trust the clones it makes, set trust_instances = true under [claude] in the workspace's configuration. That lets Claude Code use each repository's own settings, hooks and MCP servers without asking"
}

// trustRootRemedy is what a person does so Claude Code trusts root, and with
// it every instance beneath it.
func trustRootRemedy(root string) string {
	return "A person can trust the workspace root once: run `cd " + shellword.Token(root) + " && claude`, accept the trust prompt and leave Claude Code"
}

// withTrustRemedy adds to err, a failed launch, what to trust when Claude Code
// refused it for trust. Claude Code names the directory it was started in,
// which is an instance the rollback is about to remove, so trusting that one
// wouldn't help the next dispatch.
func withTrustRemedy(err error, workspaceRoot string) error {
	if !strings.Contains(childoutput.Text(err), claudeNotTrusted) || workspaceRootTrust(workspaceRoot) == rootTrusted {
		return err
	}
	return fmt.Errorf("%w\nEach dispatch gets a new instance, so what needs trust is the workspace root, %s. %s, then dispatch again", err, workspaceRoot, trustRootRemedy(workspaceRoot))
}

// initTrustNote is init's line for a workspace whose first dispatch Claude
// Code would refuse, or "" when it wouldn't or that can't be told.
func initTrustNote(workspaceRoot string) string {
	layers, err := authcheck.LoadPolicyLayers(workspaceRoot)
	if err != nil || trustsInstances(layers.Config, layers.Overlay) {
		return ""
	}
	configPath := filepath.Join(workspaceRoot, workspace.StateDir, workspace.WorkspaceConfigFile)
	if a, err := resolveSessionAgent("", layers.Config, configPath, layers.Global); err != nil || a != agent.AgentClaude {
		return ""
	}
	switch workspaceRootTrust(workspaceRoot) {
	case rootUntrusted, rootTrustNoConfig:
		return "niwa dispatch can't start a Claude Code worker here yet. " + trustRootRemedy(workspaceRoot)
	}
	return ""
}
