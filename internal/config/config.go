// Package config handles parsing and validation of workspace.toml configuration.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/tsukumogami/niwa/internal/shownurl"
	"github.com/tsukumogami/niwa/internal/tomlread"
)

// NamePattern matches names that contain only alphanumerics, dots,
// hyphens, and underscores. Used to validate the [workspace] name,
// group names, and repo override names parsed from workspace.toml.
// Exported so adjacent packages (workspace, cli) can apply the same
// rule to user-supplied names at other entry points (e.g.,
// `niwa init <name>`) without copy-pasting the pattern.
var NamePattern = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

// ClaudeConfig is the workspace-level Claude configuration under [claude].
// It carries every Claude-related field: the common subset used at override
// positions (Enabled, Plugins, Hooks, Settings, Env) plus workspace-scoped
// fields (Marketplaces, Content) that don't flow through override merges.
// For override positions (RepoOverride.Claude, InstanceConfig.Claude,
// GlobalOverride.Claude), use ClaudeOverride instead.
type ClaudeConfig struct {
	Enabled *bool     `toml:"enabled,omitempty"`
	Plugins *[]string `toml:"plugins,omitempty"`
	// Marketplaces is workspace-wide. Not merged from per-repo overrides.
	// MarketplaceConfigs decodes both the legacy bare-string list and the
	// new array-of-tables form via a custom UnmarshalTOML.
	Marketplaces MarketplaceConfigs `toml:"marketplaces,omitempty"`
	Hooks        HooksConfig        `toml:"hooks,omitempty"`
	Settings     SettingsConfig     `toml:"settings,omitempty"`
	Env          ClaudeEnvConfig    `toml:"env,omitempty"`
	// WorkSummaryHooks is the off switch for niwa's default-on injection of
	// the three session-work-summary hooks (PostToolUse capture, UserPromptSubmit
	// absence, SessionStart compact). niwa injects those hooks by default into any
	// instance that installs the shirabe plugin; setting this key to false in the
	// workspace [claude] block suppresses all three for the workspace. nil (the
	// key absent) means the default is on. Workspace-scoped, like Marketplaces:
	// not merged from per-repo overrides.
	WorkSummaryHooks *bool `toml:"work_summary_hooks,omitempty"`
	// PrBodyHook is the off switch for niwa's default-on injection of the
	// shirabe pr-body PreToolUse hook (a Bash-matched hook that runs
	// `shirabe pr-body-hook` to gate a malformed `gh pr create` / `gh pr edit`
	// before it runs). niwa injects it by default into any instance that
	// installs the shirabe plugin; setting this key to false in the workspace
	// [claude] block suppresses it. nil (the key absent) means the default is
	// on. Workspace-scoped, like WorkSummaryHooks: not merged from per-repo
	// overrides.
	PrBodyHook *bool `toml:"pr_body_hook,omitempty"`
	// TrustInstances, when true, has every create and apply mark the instance
	// root, and each repository directory cloned into it, as trusted
	// projects in the developer's Claude Code user config, and approve the
	// instance root's generated MCP servers in each repository's settings.
	// Trust is what makes Claude Code apply a directory's project
	// permissions, hooks and MCP servers without asking. Off by default: nil
	// (the key absent) and false both leave the user config alone, and an
	// apply with it off withdraws the trust an earlier apply wrote. The
	// workspace overlay may set it too; a value here wins over the
	// overlay's, so a config that wants to refuse the overlay's choice says
	// false. Workspace-scoped: not merged from per-repo overrides.
	TrustInstances *bool `toml:"trust_instances,omitempty"`
	// LeaveUserConfig, when true, has niwa leave the developer's Claude Code
	// configuration alone: no marketplace registration or registry update, no
	// plugin install, record repair or prune, no install of niwa's own plugin
	// for Claude Code, no trust entry added or withdrawn, and no plugin or
	// marketplace keys in the settings niwa writes. It doesn't undo what
	// earlier runs wrote. Off by default: nil (the key absent) and false
	// leave every write as it is. The workspace overlay may set it too; a
	// value here wins over the overlay's. It can't be on together with
	// TrustInstances, which writes the same user config file.
	// Workspace-scoped: not merged from per-repo overrides.
	LeaveUserConfig *bool `toml:"leave_user_config,omitempty"`
	// WorktreeDelegation is the off switch for the worktree integration niwa
	// writes into the workspace root's settings, so a session launched there
	// (an ephemeral session, before it moves into its instance) creates niwa
	// worktrees instead of native ones. nil (the key absent) means on.
	// Per-instance opt-out stays with `niwa init --no-worktree-delegation`.
	// Workspace-scoped: not merged from per-repo overrides.
	WorktreeDelegation *bool `toml:"worktree_delegation,omitempty"`
	// Content is the deprecated [claude.content] spelling of the content
	// hierarchy. The canonical table is the top-level [content]
	// (WorkspaceConfig.Content): the same declared content now feeds every
	// agent's plan producer, which routes it to that agent's filenames, so
	// the table is agent-neutral again and its name says so. v0.7 moved
	// [content] here on the premise that content was Claude-only; that
	// premise no longer holds. Parse migrates this into
	// WorkspaceConfig.Content with a deprecation warning, and the alias is
	// removed at v1.0. Nothing outside Parse reads this field.
	Content ContentConfig `toml:"content,omitempty"`
}

// WorktreeDelegationEnabled reports whether the workspace root gets niwa's
// worktree integration: true unless worktree_delegation is set to false.
func (c ClaudeConfig) WorktreeDelegationEnabled() bool {
	return c.WorktreeDelegation == nil || *c.WorktreeDelegation
}

// LeavesUserConfig reports whether [claude] leave_user_config is on, so niwa
// writes nothing to the developer's Claude Code configuration. A nil config
// answers false.
func (c *WorkspaceConfig) LeavesUserConfig() bool {
	return c != nil && c.Claude.LeaveUserConfig != nil && *c.Claude.LeaveUserConfig
}

// UserConfigConflictError is the refusal of a config that turns on both
// [claude] leave_user_config and [claude] trust_instances: trust is a write
// to the user config file the first setting promises to leave alone.
type UserConfigConflictError struct{}

func (e *UserConfigConflictError) Error() string {
	return "[claude] leave_user_config and [claude] trust_instances are both on; " +
		"trust_instances writes to the Claude Code user config that leave_user_config leaves alone, so turn one of them off"
}

// RefusalReason is the reason word a niwa.refusal/v1 document carries for
// the conflict. It is the literal config-invalid because this package
// doesn't import clidoc; a test in internal/cli checks the two agree.
func (e *UserConfigConflictError) RefusalReason() string { return "config-invalid" }

// CheckUserConfigConflict returns a *UserConfigConflictError when cfg turns
// on both leave_user_config and trust_instances, and nil otherwise. Parse
// runs it on the workspace config alone, and the overlay merge runs it again
// on the merged config.
func CheckUserConfigConflict(cfg *WorkspaceConfig) error {
	if cfg.LeavesUserConfig() && cfg.Claude.TrustInstances != nil && *cfg.Claude.TrustInstances {
		return &UserConfigConflictError{}
	}
	return nil
}

// CodexConfig is the workspace-level Codex configuration under [codex].
//
// It carries one key today, and deliberately so: Codex-side delivery is
// declared through agent-neutral tables ([content], [mcp], [session]) that
// each producer routes into its own format, so the only thing a
// Codex-named block has to say is whether that routing happens at all.
type CodexConfig struct {
	// Enabled gates Codex plan production. nil (the key absent) means
	// enabled, matching [claude] enabled's default. It gates Codex and
	// nothing else -- see AgentEnabled in internal/workspace.
	Enabled *bool `toml:"enabled,omitempty"`
}

// CodexOverride is the per-repo override position for the Codex block
// ([repos.<name>.codex]), mirroring ClaudeOverride's role for [claude]. It
// is a separate type from CodexConfig for the same reason ClaudeOverride is
// separate from ClaudeConfig: a workspace-scoped key set at an override
// position should surface as an unknown-field warning rather than be
// silently accepted. Today the two carry the same single field, and that is
// the point -- the shape is ready for a Codex-scoped key that is not
// meaningful per repository.
type CodexOverride struct {
	Enabled *bool `toml:"enabled,omitempty"`
}

// ClaudeOverride is the narrower Claude configuration used at override
// positions where workspace-scoped fields (Content, Marketplaces) are
// not meaningful. Keeping Content and Marketplaces off this type makes
// [repos.<name>.claude.content] (and marketplaces) surface as a TOML
// "unknown field" warning automatically -- no runtime validation
// needed.
type ClaudeOverride struct {
	Enabled  *bool           `toml:"enabled,omitempty"`
	Plugins  *[]string       `toml:"plugins,omitempty"`
	Hooks    HooksConfig     `toml:"hooks,omitempty"`
	Settings SettingsConfig  `toml:"settings,omitempty"`
	Env      ClaudeEnvConfig `toml:"env,omitempty"`
}

// MarketplaceConfig declares a single Claude plugin marketplace and its
// per-marketplace policy. Source is the marketplace reference (a github
// "org/repo", a "repo:<repo>/<path>" local source, etc.). AutoUpdate
// controls whether Claude Code auto-updates this marketplace (default
// false). Track selects which version to install; empty defers to the
// source-type default. For a github source it is "release" (the latest
// stable tag, the default), "main" (the default branch) or an explicit ref.
// For a repo: source it picks the commit of niwa's managed copy: empty is
// the remote's default branch, anything else a branch, tag or commit, and
// "release" is refused by validate.
type MarketplaceConfig struct {
	Source     string `toml:"source"`
	AutoUpdate bool   `toml:"auto_update,omitempty"`
	Track      string `toml:"track,omitempty"`
}

// MarketplaceConfigs is the [claude.marketplaces] list. It carries a
// custom UnmarshalTOML so two authoring forms decode into the same typed
// slice (see UnmarshalTOML).
type MarketplaceConfigs []MarketplaceConfig

// UnmarshalTOML implements toml.Unmarshaler for MarketplaceConfigs,
// accepting both the legacy bare-string list and the new array-of-tables
// form so existing configs keep working unchanged.
//
// Legacy:
//
//	marketplaces = ["org/repo", "repo:tools/.claude-plugin/marketplace.json"]
//
// New:
//
//	[[claude.marketplaces]]
//	source = "org/repo"
//	auto_update = true
//	track = "main"
//
// A bare string maps to {Source: s, AutoUpdate: false, Track: ""}. A
// table reads source (required), auto_update (optional, default false),
// and track (optional). The two forms cannot be mixed in one list.
func (m *MarketplaceConfigs) UnmarshalTOML(data any) error {
	*m = nil

	// The TOML library decodes an array-of-tables as []map[string]any and a
	// bare-string list as []any; handle both. (It may also hand back a typed
	// []string for a homogeneous string array.)
	var items []any
	switch v := data.(type) {
	case []any:
		items = v
	case []map[string]any:
		items = make([]any, len(v))
		for i := range v {
			items[i] = v[i]
		}
	case []string:
		items = make([]any, len(v))
		for i := range v {
			items[i] = v[i]
		}
	default:
		return tomlread.Errorf("claude.marketplaces must be a TOML array, got %T", data)
	}

	out := make(MarketplaceConfigs, 0, len(items))
	for i, item := range items {
		switch v := item.(type) {
		case string:
			out = append(out, MarketplaceConfig{Source: v})
		case map[string]any:
			mc, err := marketplaceConfigFromTable(i, v)
			if err != nil {
				return err
			}
			out = append(out, mc)
		default:
			return tomlread.Errorf(
				"claude.marketplaces[%d] must be a string or a table, got %T",
				i, item,
			)
		}
	}
	*m = out
	return nil
}

// marketplaceConfigFromTable decodes a single [[claude.marketplaces]]
// table into a MarketplaceConfig, validating field types and requiring a
// non-empty source.
func marketplaceConfigFromTable(idx int, tbl map[string]any) (MarketplaceConfig, error) {
	var mc MarketplaceConfig

	rawSource, ok := tbl["source"]
	if !ok {
		return mc, tomlread.Errorf("claude.marketplaces[%d]: missing required field \"source\"", idx)
	}
	src, ok := rawSource.(string)
	if !ok {
		return mc, tomlread.Errorf("claude.marketplaces[%d].source must be a string, got %T", idx, rawSource)
	}
	if src == "" {
		return mc, tomlread.Errorf("claude.marketplaces[%d].source must not be empty", idx)
	}
	mc.Source = src

	if raw, ok := tbl["auto_update"]; ok {
		b, ok := raw.(bool)
		if !ok {
			return mc, tomlread.Errorf("claude.marketplaces[%d].auto_update must be a bool, got %T", idx, raw)
		}
		mc.AutoUpdate = b
	}

	if raw, ok := tbl["track"]; ok {
		t, ok := raw.(string)
		if !ok {
			return mc, tomlread.Errorf("claude.marketplaces[%d].track must be a string, got %T", idx, raw)
		}
		mc.Track = t
	}

	return mc, nil
}

// EnvVarsTable holds a map of env key→value paired with the three
// requirement-description sub-tables (required / recommended / optional)
// that classify the key's importance when it's missing at resolve time
// (PRD R33/R34).
//
// The table's top-level string entries populate Values; the reserved
// nested tables required/recommended/optional populate Required,
// Recommended, and Optional.
//
// TOML authors write:
//
//	[env.vars]
//	LOG_LEVEL = "debug"
//	[env.vars.required]
//	GH_TOKEN = "GitHub token used by niwa apply"
//
// and the decoder routes each sub-key to the right field via a custom
// UnmarshalTOML hook (see env_tables.go).
type EnvVarsTable struct {
	Values      map[string]MaybeSecret `toml:"-"`
	Required    map[string]string      `toml:"required,omitempty"`
	Recommended map[string]string      `toml:"recommended,omitempty"`
	Optional    map[string]string      `toml:"optional,omitempty"`
}

// ClaudeEnvConfig declares env vars for the Claude Code settings.local.json env
// block. Promote lists keys to pull from the resolved [env] pipeline. Vars and
// Secrets are sensitivity-coded siblings (PRD R33): both are inline key→value
// maps usable for settings-only vars, but values under [claude.env.secrets]
// are wrapped by the resolver into secret.Value regardless of whether the
// configured value is a vault:// reference. When a key appears in both the
// [env] pipeline (via Promote) and Vars/Secrets, the inline entry wins.
//
// Vars and Secrets carry the same three-level requirement sub-tables as
// EnvConfig (required / recommended / optional).
type ClaudeEnvConfig struct {
	Promote []string     `toml:"promote,omitempty"`
	Vars    EnvVarsTable `toml:"vars,omitempty"`
	Secrets EnvVarsTable `toml:"secrets,omitempty"`
}

// WorkspaceConfig is the top-level configuration parsed from workspace.toml.
type WorkspaceConfig struct {
	Workspace WorkspaceMeta           `toml:"workspace"`
	Sources   []SourceConfig          `toml:"sources"`
	Groups    map[string]GroupConfig  `toml:"groups"`
	Repos     map[string]RepoOverride `toml:"repos"`
	// Content is the canonical content hierarchy, agent-neutral because
	// every agent's producer reads the same declared sources and routes
	// them to its own filenames. [claude.content] is accepted as a
	// deprecated alias until v1.0; Parse folds it in here, so this is the
	// only field the rest of niwa reads.
	Content ContentConfig `toml:"content"`
	Claude  ClaudeConfig  `toml:"claude"`
	// Codex is the workspace-level [codex] block. Its enabled key gates
	// Codex plan production the way [claude] enabled gates Claude's, and
	// neither reaches across to the other.
	Codex CodexConfig `toml:"codex,omitempty"`
	// MCP is the agent-neutral MCP server declaration under [mcp]. It is
	// workspace-scoped, like [claude.marketplaces]: no override position
	// merges it.
	MCP MCPConfig `toml:"mcp,omitempty"`
	// Session is the agent-neutral session declaration under [session]. Like
	// [mcp] it is workspace-scoped, and for the same reason: what a session
	// runs with belongs to the prepared workspace rather than to one
	// repository in it.
	Session SessionConfig `toml:"session,omitempty"`
	// Watch is the workspace-level [watch] table: the opt-in switches for
	// what `niwa watch` stages in this workspace beyond review requests.
	Watch WatchConfig `toml:"watch,omitempty"`
	// Authority is the [authority] table: the workspace's authority level,
	// grant ceiling and roles. MergeWorkspaceOverlay never touches it; the
	// overlay's own [authority] is resolved beside it (AuthorityPolicy).
	Authority AuthorityConfig   `toml:"authority,omitempty"`
	Env       EnvConfig         `toml:"env"`
	Files     map[string]string `toml:"files,omitempty"`
	Instance  InstanceConfig    `toml:"instance,omitempty"`
	Root      RootConfig        `toml:"root,omitempty"`

	// Gate is the [gate] table: the gate's operation mappings, command
	// rules and recogniser data. It is decoded untyped, whole, so a wrong
	// type reaches gate.ValidateConfig (through GatePolicy) as an invalid
	// value instead of failing Parse, which would stop niwa apply from
	// pulling the fix. MergeWorkspaceOverlay never touches it; the overlay's
	// own [gate] is resolved beside it.
	Gate any `toml:"gate,omitempty"`

	// OverlayInstanceFiles is not parsed from TOML (toml:"-"). It is set
	// exclusively by MergeWorkspaceOverlay from the overlay's
	// [instance.files] table. It is kept separate from Instance.Files
	// because its sources resolve relative to OverlayFilesDir (the overlay
	// clone), not the base config directory; destinations land at each
	// instance root verbatim, exactly as [instance.files] destinations do.
	OverlayInstanceFiles map[string]string `toml:"-"`
	// OverlayFilesDir is the overlay clone directory that
	// OverlayInstanceFiles sources resolve against. Set together with it by
	// MergeWorkspaceOverlay; empty when the merge added no entries.
	OverlayFilesDir string `toml:"-"`
	// TrustInstancesFromOverlay is not parsed from TOML (toml:"-"). It means
	// instance trust was turned on by the overlay: MergeWorkspaceOverlay sets
	// it true only when the base config left [claude] trust_instances out and
	// the overlay set it to true. An overlay false, or any base value, leaves
	// it false. The apply uses it to say the overlay is what turned trust on.
	TrustInstancesFromOverlay bool `toml:"-"`
	// HostEnv is not parsed from TOML (toml:"-"). It is the host-local env
	// layer from the machine config, carried on the effective config so every
	// materializer applies it last; nil when the machine config declares none.
	// Set by ResolveAndMergeEffectiveConfig on the apply path and by the
	// worktree apply on its own.
	HostEnv *HostEnvLayer `toml:"-"`
	// Vault carries the optional [vault] block (anonymous [vault.provider]
	// or named [vault.providers.<name>] shape, plus [vault].team_only).
	// nil when the config declares no vault providers.
	Vault *VaultRegistry `toml:"vault,omitempty"`
}

// InstanceConfig holds overrides for the workspace instance root.
// Uses the same fields and merge semantics as RepoOverride but applies
// to the instance root directory (above all repos).
type InstanceConfig struct {
	Claude *ClaudeOverride   `toml:"claude,omitempty"`
	Env    EnvConfig         `toml:"env,omitempty"`
	Files  map[string]string `toml:"files,omitempty"`
}

// RootConfig holds configuration for the workspace root -- the non-git parent
// directory that holds the instance subdirectories. Today only [root.files] is
// defined: a source-to-destination file-distribution table materialized
// verbatim (no .local infix) at the workspace root, mirroring [instance.files]
// for the instance root. The workspace root is not a git repository, so the
// .local rewrite the per-repo [files] table applies has no purpose here.
type RootConfig struct {
	Files map[string]string `toml:"files,omitempty"`
}

// WorkspaceMeta holds top-level workspace metadata.
type WorkspaceMeta struct {
	Name          string `toml:"name"`
	Version       string `toml:"version,omitempty"`
	DefaultBranch string `toml:"default_branch,omitempty"`
	ContentDir    string `toml:"content_dir,omitempty"`
	SetupDir      string `toml:"setup_dir,omitempty"`
	// DefaultAgent names the coding agent a niwa-launched session runs as
	// (e.g. "claude" or "codex"). It does not affect what apply prepares:
	// every apply prepares the workspace for every agent niwa supports, so
	// changing this value needs no re-apply. It is a session-global
	// discriminator, not a per-repo mergeable value, so it lives here on the
	// workspace metadata rather than in the [claude] override cascade. It is
	// stored as a raw string (validated at resolution time by
	// internal/agent.ParseAgent) so internal/config does not import
	// internal/agent. Empty means the default agent (claude).
	DefaultAgent string `toml:"default_agent,omitempty"`
	// VaultScope (PRD D-11) selects which [workspaces.<scope>] entry in
	// the personal overlay applies to this workspace. When unset, the
	// personal overlay falls back to matching on workspace source-org
	// name (see internal/workspace/scope.go).
	VaultScope string `toml:"vault_scope,omitempty"`
	// ReadEnvExample controls whether the .env.example pre-pass runs for
	// all repos in the workspace. nil means enabled (opt-out default).
	// Per-repo overrides in RepoOverride.ReadEnvExample take precedence.
	ReadEnvExample *bool `toml:"read_env_example,omitempty"`
	// WorktreeSetup opts the workspace's repos into running their own
	// scripts/setup/ against each worktree, not just against the clone.
	// nil means OFF -- the opposite default from ReadEnvExample above, and
	// deliberately so: every setup script that exists was written before
	// worktrees ever ran one, and at least one first-party example computes
	// its target by walking up two directories, which lands somewhere valid
	// and wrong from a worktree and exits 0. A repo opts in after its author
	// has read what a script may assume. Per-repo overrides in
	// RepoOverride.WorktreeSetup take precedence.
	WorktreeSetup *bool `toml:"worktree_setup,omitempty"`
	// DefaultWorktreeRepo names the repo a bare worktree name (no `/`) lands
	// in when the WorktreeCreate hook resolves it at a multi-repo instance
	// root, such as the name Claude Code's Agent tool picks for an isolated
	// subagent. The hook loads no workspace config, so apply records the
	// value in each instance's state file, where the hook reads it.
	// NIWA_WORKTREE_REPO in the session's environment still overrides it.
	// Empty means the hook's own fallback: the first repo by group, then
	// name. It is a raw repo name, not checked at parse time, because org
	// discovery decides the repo set after the config is parsed: apply warns
	// when it names no repo the apply classified, and the hook refuses a bare
	// name while it names no cloned repo. It lives on [workspace], which the
	// overlay merge never assigns, so only the base config sets it.
	DefaultWorktreeRepo string `toml:"default_worktree_repo,omitempty"`
	// EnvExamplePolicy is the workspace-level .env.example failure policy.
	// nil means inherit (from the global override, then the warn default).
	// This is a project-scope position: its Vars sub-table is honored.
	EnvExamplePolicy *EnvExamplePolicy `toml:"env_example_policy,omitempty"`
	// EnvOutput is the workspace-level secret-output target declaration.
	// Empty means inherit (from the global override, then the .local.env
	// dotenv default). Per-repo EnvOutput overrides this.
	EnvOutput OutputTargets `toml:"env_output,omitempty"`
	// StrictSecrets opts the workspace into failing when a declared key
	// could not be supplied, instead of materializing without it. It is
	// tri-state on purpose: nil ("the workspace did not speak") has to be
	// distinguishable from an explicit false, because the flag's precedence
	// rule keys on whether a layer spoke, not on the value it carries.
	//
	// It lives on [workspace] for a security reason, not a taxonomic one.
	// A visibility overlay carries no workspace stanza and the overlay merge
	// never assigns this table, so an overlay cannot reach this field —
	// which is what keeps a contributor's first run un-alterable by a
	// configuration layer they cannot read. Moving it to [env] or [vault]
	// would put it inside a table overlays do merge into, and the guarantee
	// would then rest on a check someone could later forget.
	StrictSecrets *bool `toml:"strict_secrets,omitempty"`
	// SharePluginReleases controls whether the workspace's new instances link
	// their github marketplaces to releases held once per workspace root.
	// nil means on. With it set to false, a marketplace an instance does not
	// hold yet is fetched into the instance at its ref, as niwa did before the
	// shared store. It governs placement and linking of new marketplaces
	// only: an instance that already links into the store keeps its link and
	// keeps being repaired, and the sweep of unlinked releases still runs. It
	// lives on [workspace], which the overlay merge never assigns, so only the
	// workspace's own config sets it.
	SharePluginReleases *bool `toml:"share_plugin_releases,omitempty"`
	// ShareGitHistory controls whether the workspace's new clones borrow
	// objects from the host's per-repo mirror instead of copying the whole
	// history. nil means on. A repo's own RepoOverride.ShareGitHistory wins
	// over this value in both directions; ShareGitHistoryEnabled is the
	// cascade. The cascade knows nothing of the layout: in one with no
	// workspace root it still answers on, and internal/workspace's
	// planMirrors makes the clones full there.
	ShareGitHistory *bool `toml:"share_git_history,omitempty"`
}

// SharePluginReleasesEnabled reports whether new instances link their github
// marketplaces into the shared store: true unless share_plugin_releases is
// set to false.
func (w WorkspaceMeta) SharePluginReleasesEnabled() bool {
	return w.SharePluginReleases == nil || *w.SharePluginReleases
}

// ShareGitHistoryEnabled reports whether the named repo's new clones should
// borrow objects from the host mirror: the repo's share_git_history when it
// is set, else the workspace's, else true. A nil config has neither set and
// answers true. Callers in internal/workspace go through borrowEnabled.
func (c *WorkspaceConfig) ShareGitHistoryEnabled(repo string) bool {
	if c == nil {
		return true
	}
	if override, ok := c.Repos[repo]; ok && override.ShareGitHistory != nil {
		return *override.ShareGitHistory
	}
	if c.Workspace.ShareGitHistory != nil {
		return *c.Workspace.ShareGitHistory
	}
	return true
}

// ResolveStrictSecrets decides whether a run fails on a shortfall, from the
// two layers allowed to speak.
//
// The arbiter for the flag is flagChanged, not flagValue: a bool flag's zero
// value is indistinguishable from an explicit --strict-secrets=false, and
// reading the value alone would make the de-escalating form a no-op against a
// workspace that sets the setting. Cobra's Flags().Changed is the caller's
// source for flagChanged.
//
// setting is the [workspace] strict_secrets value, nil when unset. Tolerant is
// what neither layer speaking means, which is the default this work exists to
// establish.
func ResolveStrictSecrets(setting *bool, flagChanged, flagValue bool) bool {
	if flagChanged {
		return flagValue
	}
	if setting != nil {
		return *setting
	}
	return false
}

// ParseResult holds the parsed config and any non-fatal warnings.
type ParseResult struct {
	Config   *WorkspaceConfig
	Warnings []string
}

// SourceConfig defines a GitHub org source for repo discovery.
type SourceConfig struct {
	Org      string   `toml:"org"`
	Repos    []string `toml:"repos,omitempty"`
	MaxRepos int      `toml:"max_repos,omitempty"`
}

// GroupConfig defines a classification group for repos.
type GroupConfig struct {
	Visibility string   `toml:"visibility,omitempty"`
	Repos      []string `toml:"repos,omitempty"`
}

// HooksConfig maps hook event names (e.g., "pre_tool_use", "stop") to lists
// of hook entries. Each entry has an optional matcher (tool name filter) and
// a list of script paths.
type HooksConfig map[string][]HookEntry

// HookEntry defines a hook with an optional matcher and script paths.
// The matcher filters which tools trigger the hook (e.g., "Bash", "Edit|Write").
// Empty matcher means match all tools.
type HookEntry struct {
	Matcher string   `toml:"matcher,omitempty"`
	Scripts []string `toml:"scripts"`
}

// SettingsConfig maps setting keys to their values. The primary key today is
// "permissions" (values: "bypass", "ask"). Values are MaybeSecret so a vault
// reference can back a setting value per PRD R3; the plaintext path still
// accepts raw strings through MaybeSecret's TextUnmarshaler.
type SettingsConfig map[string]MaybeSecret

// RemoteControlAtStartupKey is the Claude Code settings key that enables the
// Remote Control bridge at session startup. It is the single source of truth for
// the spelling shared by the three sites that must agree: the materializer that
// emits it into a dispatched instance's settings.json, the dispatch argv that
// injects it via `claude --settings`, and the reader that detects a downstream
// override. The struct tag on the reader cannot reference a const (Go limitation),
// so a test pins that tag to this value.
const RemoteControlAtStartupKey = "remoteControlAtStartup"

// CrossSessionInboundKey is the Claude Code settings key that governs the holds
// Claude Code puts on inbound messages from other Claude Code sessions. By
// default Claude Code holds some of them for a person's approval, such as a
// message from a session in a different permission-mode class; set to "accept",
// the key lifts those holds and the session acts on the messages without asking.
// Leaving it unset keeps Claude Code's default, which does not isolate a
// session: a bypass-mode sender that attests its mode already reaches a
// bypass-mode receiver without a hold. The senders are any session able to
// address this one by name across the developer's Claude Code account,
// including sessions on other machines and in the cloud. It is the single
// source of truth for the key's spelling; the dispatch argv that injects it via
// `claude --settings` must use this constant rather than a literal. Unlike
// RemoteControlAtStartupKey, it must not be emitted into a materialized
// settings.json: Claude Code honors "accept" only from managed settings, user
// settings, or `--settings`, and silently ignores it in project or local
// settings.
const CrossSessionInboundKey = "crossSessionInbound"

// EnabledMcpjsonServersKey is the Claude Code settings key that lists the
// servers from a project .mcp.json a session may start without asking a person
// to approve each one. It is the single source of truth for the key's spelling.
//
// niwa writes it, and only it, into the instance root's settings.json: the
// value is the sorted names of the servers niwa generated into that tree's
// .mcp.json from [mcp.servers], and nothing else. It never writes the
// enableAllProjectMcpServers form, which would also approve servers niwa did
// not generate, such as a .mcp.json distributed verbatim through the file
// tables. Claude Code honors the key from a project settings.json only once
// the directory carries workspace trust; until then the list is ignored and
// the per-server prompt still appears. The value must be a JSON array of
// strings: anything else makes Claude Code reject the whole settings file.
const EnabledMcpjsonServersKey = "enabledMcpjsonServers"

// DisabledMcpjsonServersKey is the Claude Code settings key that lists the
// servers from a project .mcp.json a session must not start, even where
// another settings file approves them. niwa writes it only into a dispatch's
// launch settings document, naming the instance's servers the dispatch's
// share leaves out, so a child never starts a server its dispatcher lacks.
const DisabledMcpjsonServersKey = "disabledMcpjsonServers"

// KeepAliveOnDispatchKey is the settings key a downstream [claude.settings]
// uses to decide dispatch keep-alive for its own instances. Unlike
// RemoteControlAtStartupKey it is a niwa-defined key, not a Claude Code one --
// Claude Code ignores it in settings.json; the materializer emits it there so
// the dispatch keep-alive resolver can read the downstream decision back,
// exactly the same read-back seam the remote-control resolver rides. It is the
// single source of truth for the spelling shared by the materializer and the
// reader (the reader's struct tag cannot reference a const, so a test pins it).
const KeepAliveOnDispatchKey = "keepAliveOnDispatch"

// AttributionKey is the Claude Code settings key that controls the attribution
// Claude Code asks sessions to add to commits and pull requests (a co-author or
// session trailer on commits, a session link in PR descriptions). Under
// [claude.settings] it accepts only "true" (Claude Code's default, emitted as
// nothing) or "false", which the materializer writes as the object form with
// every field emptied. Claude Code also accepts a bare `false` here, but
// versions older than that form reject it and skip the whole settings file, so
// the object form is the one that is safe across versions.
const AttributionKey = "attribution"

// EnvConfig defines environment configuration under [env]. It carries a list
// of env files, a non-sensitive var map ([env.vars]) and a sensitive var map
// ([env.secrets]), plus the three requirement-description sub-tables under
// each (required / recommended / optional).
type EnvConfig struct {
	Files   []string     `toml:"files,omitempty"`
	Vars    EnvVarsTable `toml:"vars,omitempty"`
	Secrets EnvVarsTable `toml:"secrets,omitempty"`
}

// RepoOverride holds per-repo configuration overrides.
type RepoOverride struct {
	URL    string          `toml:"url,omitempty"`
	Group  string          `toml:"group,omitempty"`
	Branch string          `toml:"branch,omitempty"`
	Scope  string          `toml:"scope,omitempty"`
	Claude *ClaudeOverride `toml:"claude,omitempty"`
	// Codex is the per-repo [repos.<name>.codex] block. Only enabled is
	// meaningful here, and it gates this repo's Codex delivery alone.
	Codex    *CodexOverride    `toml:"codex,omitempty"`
	Env      EnvConfig         `toml:"env,omitempty"`
	Files    map[string]string `toml:"files,omitempty"`
	SetupDir *string           `toml:"setup_dir,omitempty"`
	// ReadEnvExample overrides the workspace-level read_env_example setting
	// for this repo. nil means inherit from WorkspaceMeta.ReadEnvExample.
	ReadEnvExample *bool `toml:"read_env_example,omitempty"`
	// WorktreeSetup overrides the workspace-level worktree_setup setting for
	// this repo. nil means inherit from WorkspaceMeta.WorktreeSetup, which
	// itself defaults to off. This is the operator-facing half of the opt-in;
	// the script-facing half is the NIWA_WORKTREE_* environment a script reads
	// to gate itself, which is what lets one scripts/setup/ directory hold both
	// a per-tree dependency install and a shared-state git-hooks installer.
	WorktreeSetup *bool `toml:"worktree_setup,omitempty"`
	// ShareGitHistory overrides the workspace-level share_git_history
	// setting for this repo, in both directions. nil means inherit from
	// WorkspaceMeta.ShareGitHistory. A repo set to false gets a full clone
	// and no mirror is seeded for it.
	ShareGitHistory *bool `toml:"share_git_history,omitempty"`
	// EnvExamplePolicy is the per-repo .env.example failure policy. nil means
	// inherit from the workspace policy. This is a project-scope position: its
	// Vars sub-table is honored.
	EnvExamplePolicy *EnvExamplePolicy `toml:"env_example_policy,omitempty"`
	// EnvOutput overrides the workspace-level secret-output target
	// declaration for this repo. Empty means inherit from
	// WorkspaceMeta.EnvOutput.
	EnvOutput OutputTargets `toml:"env_output,omitempty"`
	// BuildTrees lists directories in this repository that hold build output,
	// as exact paths relative to the repository root, each ending in "/", with
	// no wildcards. The removal rule counts them as build trees.
	BuildTrees []string `toml:"build_trees,omitempty"`
}

// validateBuildTrees reports why an entry of a repo's build_trees is refused,
// naming it as <field>[<i>], or nil when every entry is an exact relative
// directory path.
func validateBuildTrees(field string, trees []string) error {
	for i, t := range trees {
		if reason := buildTreeProblem(t); reason != "" {
			return fmt.Errorf("%s[%d]: %s", field, i, reason)
		}
	}
	return nil
}

// buildTreeProblem returns why t is not a usable build_trees entry, or "".
func buildTreeProblem(t string) string {
	switch {
	case t == "":
		return "must not be empty"
	case t == "/":
		return `must name a directory, not just "/"`
	case strings.HasPrefix(t, "/") || filepath.IsAbs(t):
		return fmt.Sprintf("%q must be relative to the repository root", t)
	case !strings.HasSuffix(t, "/"):
		return fmt.Sprintf("%q must end in \"/\"", t)
	case strings.ContainsAny(t, `*?[]{}\`):
		return fmt.Sprintf("%q must be an exact path, without wildcards or backslashes", t)
	}
	for _, r := range t {
		if r < 0x20 || r == 0x7f {
			return fmt.Sprintf("%q contains a control character", t)
		}
	}
	for _, seg := range strings.Split(strings.TrimSuffix(t, "/"), "/") {
		switch seg {
		case "":
			return fmt.Sprintf("%q has an empty segment", t)
		case ".", "..":
			return fmt.Sprintf("%q has a %q segment", t, seg)
		}
	}
	return ""
}

// ContentConfig declares the CLAUDE.md content hierarchy.
type ContentConfig struct {
	Workspace ContentEntry                `toml:"workspace"`
	Groups    map[string]ContentEntry     `toml:"groups"`
	Repos     map[string]RepoContentEntry `toml:"repos"`
	// Worktree is the optional per-worktree content layer. When its Source is
	// set, ApplyToWorktree renders that template (expanded with the worktree
	// variables {purpose}/{branch}/{repo_name}/{worktree_path} alongside the
	// existing {workspace}/{workspace_name}) as the worktree-specific layer.
	// When unset, ApplyToWorktree falls back to the generated default
	// purpose/branch section. Additive: an absent entry leaves worktree
	// behavior unchanged.
	Worktree ContentEntry `toml:"worktree"`
}

// ContentEntry is a single content source reference.
type ContentEntry struct {
	Source string `toml:"source"`
	// OverlayDir is not parsed from TOML (toml:"-"). It is set exclusively
	// by MergeWorkspaceOverlay when the entry originates from the overlay,
	// pointing to the overlay clone directory. When non-empty, the source
	// path is resolved relative to OverlayDir directly (not relative to
	// the workspace content_dir). Empty means the entry comes from the base config.
	OverlayDir string `toml:"-"`
}

// RepoContentEntry is a content entry for a repo, with optional subdirectory mappings.
type RepoContentEntry struct {
	Source  string            `toml:"source,omitempty"`
	Subdirs map[string]string `toml:"subdirs,omitempty"`
	// OverlaySource is not parsed from TOML (toml:"-"). It is set exclusively
	// by MergeWorkspaceOverlay to record the overlay file path that should be
	// appended after Source content in InstallRepoContent.
	OverlaySource string `toml:"-"`
}

// Load parses a workspace.toml file at the given path and returns the config
// along with any non-fatal warnings (e.g., unknown fields).
//
// A file that's missing may only be missing for a moment: a config refresh
// renames the directory holding it out of the way before it renames the new
// snapshot in. When the directory has a snapshot lock beside it, so a refresh
// has run there, Load waits for the lock and reads once more. It never creates
// a lock file, and a second miss is reported as the plain not-exist error.
func Load(path string) (*ParseResult, error) {
	return load(path, false)
}

// LoadForPolicy is Load for a reader that takes only the gate and authority
// policies from the config: the gate, niwa authority check and niwa
// authority policy. It refuses what Load refuses with one difference: an
// unknown key in a table whose unknown keys Load refuses only to protect
// another command ([session.answers] and the document source's layout under
// [watch]) is a warning. A key a newer niwa added there can't change a
// verdict this one decides, so a workspace config written for a newer niwa
// doesn't fail the gate of an instance still pinned to this one. An unknown
// key under [gate] or [authority] still fails, since it may narrow.
func LoadForPolicy(path string) (*ParseResult, error) {
	return load(path, true)
}

func load(path string, policyOnly bool) (*ParseResult, error) {
	data, err := tomlread.ReadFile(path)
	if err != nil && errors.Is(err, fs.ErrNotExist) {
		data, err = readAfterSnapshotSwap(path, err)
	}
	if err != nil {
		return nil, fmt.Errorf("reading config: %w", err)
	}

	res, err := parse(path, data, policyOnly)
	var admissionErr *AdmissionSettingsError
	if errors.As(err, &admissionErr) {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return res, err
}

// readAfterSnapshotSwap waits for any refresh holding the snapshot lock of
// path's directory and reads path again. Without a lock file beside the
// directory no refresh has ever run there, so it returns missErr unchanged.
func readAfterSnapshotSwap(path string, missErr error) ([]byte, error) {
	dir := filepath.Dir(path)
	if _, err := os.Lstat(SnapshotLockPath(dir)); err != nil {
		return nil, missErr
	}
	release, err := AcquireSnapshotLock(dir)
	if err != nil {
		return nil, err
	}
	release()
	return tomlread.ReadFile(path)
}

// Parse decodes TOML bytes into a WorkspaceConfig and validates it.
// Returns warnings for unknown fields (forward-compatibility) and for the
// deprecated [content] path. For content read from a file, use ParseFrom, so
// that an error can name the file.
func Parse(data []byte) (*ParseResult, error) {
	return ParseFrom("the workspace config", data)
}

// ParseFrom is Parse for the content of the file at source, which an error
// for content past a size or nesting limit names.
func ParseFrom(source string, data []byte) (*ParseResult, error) {
	return parse(source, data, false)
}

// parse is ParseFrom; policyOnly turns the unknown keys Load refuses outside
// [gate] and [authority] into warnings (see LoadForPolicy).
func parse(source string, data []byte, policyOnly bool) (*ParseResult, error) {
	var cfg WorkspaceConfig
	md, err := tomlread.Decode(source, data, &cfg)
	if err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}

	// Reserved-keyword scan: a scalar value at env.vars.required et al.
	// is almost always a mistake -- reject with a clear path hint before
	// any other validation runs, so the user sees this over a downstream
	// "type mismatch" error.
	if err := validateReservedEnvKeys(md); err != nil {
		return nil, err
	}

	// Reject NIWA_WORKER_SPAWN_COMMAND as a configured value anywhere in
	// the TOML. The cross-session-communication design intentionally
	// restricts this override to the process environment only: embedding
	// it in workspace.toml would commit a literal spawn binary path into
	// version control where it is easy to mishandle across machines and
	// easy to hide a hostile override behind. Env-only keeps the override
	// ephemeral and operator-visible.
	if err := rejectWorkerSpawnCommandKey(md); err != nil {
		return nil, err
	}

	var warnings []string

	// Handle the deprecated [claude.content] alias. The canonical location
	// is the top-level [content]; [claude.content] is accepted through the
	// deprecation window (until v1.0) with a warning. Both forms together
	// is a configuration error -- we don't want silent precedence rules.
	//
	// This reverses the direction v0.7 shipped, and the messages below say
	// so rather than presenting [content] as though it had always been
	// canonical. v0.7 moved [content] under [claude] because every consumer
	// wrote a CLAUDE.md-shaped destination; a second agent reading the same
	// declared content is exactly what falsified that. A workspace still on
	// [content] does nothing and simply stops being warned at.
	deprecatedHasContent := !isContentConfigZero(cfg.Claude.Content)
	canonicalHasContent := !isContentConfigZero(cfg.Content)
	switch {
	case deprecatedHasContent && canonicalHasContent:
		return nil, fmt.Errorf("config uses both [content] and [claude.content]; " +
			"pick one -- [content] is canonical again and [claude.content] is deprecated, " +
			"reversing the v0.7 move now that more than one agent reads the same declared content")
	case deprecatedHasContent:
		cfg.Content = cfg.Claude.Content
		cfg.Claude.Content = ContentConfig{}
		warnings = append(warnings,
			"[claude.content] is deprecated; move it back to the top-level [content] (removed at v1.0). "+
				"This reverses the v0.7 consolidation: content is no longer Claude-only, so its table is agent-neutral again")
	}

	// The workspace permissions posture is deprecated as the source of a
	// dispatched worker's permission mode: how much a worker may do unattended
	// is the machine owner's call, so it now lives in the machine config. The
	// posture keeps every effect it has today -- `bypass` still derives
	// bypassPermissions for dispatch when nothing outranks it, and `ask` still
	// writes permissions.defaultMode into the generated settings files -- so
	// this is a notice, not a behavior change. One warning per parse, whichever
	// levels declare the key, so apply, create and reset each print it once.
	if table := permissionsPostureTable(&cfg); table != "" {
		warnings = append(warnings, table+" permissions is deprecated for dispatch; "+
			"set [global] dispatch_permission_mode in ~/.config/niwa/config.toml instead "+
			"(niwa config set dispatch-permission-mode <mode>). The workspace value still applies until it is removed")
	}

	if err := validate(&cfg); err != nil {
		return nil, err
	}

	// Validate [vault] shape (anon-vs-named, kind requirement).
	if err := cfg.Vault.Validate("workspace config"); err != nil {
		return nil, err
	}

	// Post-parse vault:// ref validation (R3 deny list + same-file
	// provider-name resolution).
	if err := validateNoVaultRefs(&cfg); err != nil {
		return nil, err
	}

	// Unknown keys under [authority] are reported once, as invalid values by
	// authority.ValidateConfig, so they're taken out of the generic warning.
	unknownAuthority, undecoded := splitAuthorityKeys(md.Undecoded(), "authority", "root")
	cfg.Authority.UnknownKeys = unknownAuthority
	// [gate] is decoded untyped and checked by gate.ValidateConfig, which
	// reports its unknown keys itself.
	undecoded = dropTableKeys(undecoded, "gate")
	// An unknown key under [session.answers] is refused rather than warned
	// about: a misspelt question or key would otherwise leave a command the
	// owner meant to run silently unconfigured.
	for _, key := range undecoded {
		if policyOnly {
			break
		}
		if k := key.String(); strings.HasPrefix(k, "session.answers.") || k == "session.answers" {
			return nil, fmt.Errorf("unknown key %s: [session.answers] takes the tables mode, leave_standing, reason_gone, question_owner and needs, each with command, timeout, path, env and secrets (mode also takes final_say)", k)
		}
		// The same for the document source's layout: a misspelt watched
		// or directories would quietly leave a kind unwatched or unread.
		if k := key.String(); strings.HasPrefix(k, "watch.document_session.") {
			return nil, fmt.Errorf("unknown key %s: [watch.document_session] takes plugin and command", k)
		}
		if k := key.String(); strings.HasPrefix(k, "watch.document_kinds.") {
			return nil, fmt.Errorf("unknown key %s: [[watch.document_kinds]] takes prefix, directories and watched", k)
		}
	}
	// The document source's layout reaches a prompt, the forge's listing
	// and a launch's plugin directory, so every value is checked against
	// its fixed form here, before anything reads it.
	if err := ValidateDocumentWatch(cfg.Watch); err != nil {
		return nil, err
	}
	for _, key := range undecoded {
		warnings = append(warnings, fmt.Sprintf("unknown config field: %s", key))
	}

	return &ParseResult{Config: &cfg, Warnings: warnings}, nil
}

// permissionsPostureTable names the table that declares a workspace
// permissions posture -- "[claude.settings]" or "[instance.claude.settings]",
// the workspace level first when both do -- or returns "" when neither does.
func permissionsPostureTable(cfg *WorkspaceConfig) string {
	if _, ok := cfg.Claude.Settings["permissions"]; ok {
		return "[claude.settings]"
	}
	if cfg.Instance.Claude != nil {
		if _, ok := cfg.Instance.Claude.Settings["permissions"]; ok {
			return "[instance.claude.settings]"
		}
	}
	return ""
}

// isContentConfigZero reports whether a ContentConfig carries any data.
// A zero ContentConfig has an empty Workspace source, an empty Worktree
// source, and nil/empty Groups and Repos maps.
func isContentConfigZero(c ContentConfig) bool {
	if c.Workspace.Source != "" {
		return false
	}
	if c.Worktree.Source != "" {
		return false
	}
	if len(c.Groups) > 0 {
		return false
	}
	if len(c.Repos) > 0 {
		return false
	}
	return true
}

func validate(cfg *WorkspaceConfig) error {
	if cfg.Workspace.Name == "" {
		return fmt.Errorf("workspace.name is required")
	}

	if !NamePattern.MatchString(cfg.Workspace.Name) {
		return fmt.Errorf("workspace.name %q: must match [a-zA-Z0-9._-]+", cfg.Workspace.Name)
	}

	if err := CheckUserConfigConflict(cfg); err != nil {
		return err
	}

	for _, s := range cfg.Sources {
		if s.Org == "" {
			return fmt.Errorf("source org is required")
		}
	}

	for name := range cfg.Groups {
		if !NamePattern.MatchString(name) {
			return fmt.Errorf("group name %q: must match [a-zA-Z0-9._-]+", name)
		}
	}

	for name, override := range cfg.Repos {
		if !NamePattern.MatchString(name) {
			return fmt.Errorf("repo override name %q: must match [a-zA-Z0-9._-]+", name)
		}
		// Explicit repos: group requires url (url without group is a valid
		// clone URL override for discovered repos).
		if override.Group != "" && override.URL == "" {
			return fmt.Errorf("repo %q has group but no url: explicit repos require both url and group", name)
		}
		if err := validateBuildTrees(fmt.Sprintf("repos.%s.build_trees", name), override.BuildTrees); err != nil {
			return &RemovalSettingsError{Err: err}
		}
	}

	// A repo: marketplace is registered from niwa's own clone of the repo,
	// checked out at its track: the default branch when unset, otherwise the
	// named branch, tag or commit. There is no release list to pick from for a
	// local repo, so "release" would quietly mean something else; refuse it.
	for i, mc := range cfg.Claude.Marketplaces {
		if strings.HasPrefix(mc.Source, "repo:") && mc.Track == "release" {
			return fmt.Errorf("claude.marketplaces[%d] (%s): track = \"release\" is not supported for a repo: source; leave track unset for the repo's default branch, or name a branch, tag or commit", i, shownurl.Marketplace(mc.Source))
		}
	}

	if err := validateSessionDeclaration(cfg.Session); err != nil {
		return err
	}
	if err := ValidateHookSecrets(cfg); err != nil {
		return err
	}
	if err := validateAutoCompactWindowNames(cfg); err != nil {
		return err
	}

	// Validate content source paths don't escape the content directory.
	// Reads from cfg.Content because Parse() migrates the deprecated
	// [claude.content] into the canonical [content] before validate() runs.
	if err := validateContentSource("content.workspace.source", cfg.Content.Workspace.Source); err != nil {
		return err
	}
	if err := validateContentSource("content.worktree.source", cfg.Content.Worktree.Source); err != nil {
		return err
	}
	for name, entry := range cfg.Content.Groups {
		if err := validateContentSource(fmt.Sprintf("content.groups.%s.source", name), entry.Source); err != nil {
			return err
		}
	}
	for name, entry := range cfg.Content.Repos {
		if err := validateContentSource(fmt.Sprintf("content.repos.%s.source", name), entry.Source); err != nil {
			return err
		}
		for subdir, src := range entry.Subdirs {
			if err := validateContentSource(fmt.Sprintf("content.repos.%s.subdirs.%s", name, subdir), src); err != nil {
				return err
			}
			if err := validateSubdirKey(name, subdir); err != nil {
				return err
			}
		}
	}

	return nil
}

// validateContentSource rejects source paths that contain ".." components or
// are absolute, which could escape the content directory.
func validateContentSource(field, source string) error {
	if source == "" {
		return nil
	}
	if filepath.IsAbs(source) {
		return fmt.Errorf("%s %q: absolute paths are not allowed", field, source)
	}
	for _, part := range strings.Split(filepath.ToSlash(source), "/") {
		if part == ".." {
			return fmt.Errorf("%s %q: path traversal (..) is not allowed", field, source)
		}
	}
	return nil
}

// GlobalOverride defines the global config layer that applies on top of
// workspace config before per-repo overrides. Fields mirror RepoOverride
// but omit repo-specific fields (URL, Branch, Group, Scope, SetupDir)
// and Claude.Enabled.
//
// Vault is the personal-overlay counterpart to WorkspaceConfig.Vault and
// accepts the same anonymous-or-named shapes. A personal overlay may
// declare its own providers for a workspace; the resolver (Issue 4)
// stacks team and personal bundles per-source-org. When the personal
// overlay declares an anonymous [global.vault.provider], that provider
// also serves as the machine-identity credential-sync source — no
// additional opt-in block is required (machine-identity-vault-sync).
type GlobalOverride struct {
	Claude *ClaudeOverride   `toml:"claude,omitempty"`
	Env    EnvConfig         `toml:"env,omitempty"`
	Files  map[string]string `toml:"files,omitempty"`
	Vault  *VaultRegistry    `toml:"vault,omitempty"`
	// EnvExamplePolicy is the personal/global .env.example failure policy.
	// This is the net-new user rung: it carries per-category keys only. The
	// Vars sub-table is project-scope only and is ignored here.
	EnvExamplePolicy *EnvExamplePolicy `toml:"env_example_policy,omitempty"`
	// EnvOutput is the personal/global secret-output target declaration, the
	// broadest rung consulted by EffectiveEnvOutput. Empty means no global
	// rung is set.
	EnvOutput OutputTargets `toml:"env_output,omitempty"`
}

// GlobalConfigOverride is the top-level structure parsed from the global
// config repo's niwa.toml (or equivalent). It defines a [global] section
// applied to all workspaces and per-workspace overrides under [workspaces].
type GlobalConfigOverride struct {
	Global     GlobalOverride            `toml:"global"`
	Workspaces map[string]GlobalOverride `toml:"workspaces"`
	// Warnings names each key the personal config may not set and that
	// was ignored: authority, gate and instance_roles, under [global] and
	// each [workspaces.<name>]. A personal config can't add a role, a
	// role_liftable entry or a machine role assignment.
	Warnings []string `toml:"-"`
}

// personalPolicyKeys are the keys a personal config may not set, under
// [global] or [workspaces.<name>]: policy belongs to the workspace config
// and the machine config.
var personalPolicyKeys = []string{"authority", "gate", "instance_roles"}

// personalPolicyWarnings names each personal policy key the file sets, once
// per table, in file order.
func personalPolicyWarnings(md toml.MetaData) []string {
	var out []string
	seen := map[string]bool{}
	for _, key := range md.Keys() {
		var table []string
		switch {
		case len(key) >= 2 && key[0] == "global":
			table = key[:2]
		case len(key) >= 3 && key[0] == "workspaces":
			table = key[:3]
		default:
			continue
		}
		if !slices.Contains(personalPolicyKeys, table[len(table)-1]) {
			continue
		}
		name := strings.Join(table, ".")
		if seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, "personal config key "+name+" is ignored: roles, role_liftable, gate rules and machine role assignments come from the workspace and machine configs only")
	}
	return out
}

// ParseGlobalConfigOverride parses TOML bytes into a GlobalConfigOverride and
// validates path safety: Files destination values and Env.Files source paths
// must not contain ".." traversal or be absolute paths. For content read from
// a file, use ParseGlobalConfigOverrideFrom, so that an error can name the file.
func ParseGlobalConfigOverride(data []byte) (*GlobalConfigOverride, error) {
	return ParseGlobalConfigOverrideFrom("the personal config", data)
}

// ParseGlobalConfigOverrideFrom is ParseGlobalConfigOverride for the content
// of the file at source, which an error for content past a size or nesting
// limit names.
func ParseGlobalConfigOverrideFrom(source string, data []byte) (*GlobalConfigOverride, error) {
	var cfg GlobalConfigOverride
	md, err := tomlread.Decode(source, data, &cfg)
	if err != nil {
		return nil, fmt.Errorf("parsing global config override: %w", err)
	}
	cfg.Warnings = personalPolicyWarnings(md)
	if err := validateGlobalOverridePaths("global", cfg.Global); err != nil {
		return nil, err
	}
	if err := cfg.Global.Vault.Validate("global overlay"); err != nil {
		return nil, err
	}
	for name, ws := range cfg.Workspaces {
		if err := validateGlobalOverridePaths(fmt.Sprintf("workspaces.%s", name), ws); err != nil {
			return nil, err
		}
		if err := ws.Vault.Validate(fmt.Sprintf("workspaces.%s overlay", name)); err != nil {
			return nil, err
		}
	}
	return &cfg, nil
}

// validateGlobalOverridePaths checks that Files destination values and
// Env.Files source paths in a GlobalOverride are safe (no ".." or absolute).
func validateGlobalOverridePaths(prefix string, g GlobalOverride) error {
	for src, dest := range g.Files {
		if dest == "" {
			continue // empty value suppresses a workspace mapping, no destination to validate
		}
		if err := validateContentSource(fmt.Sprintf("%s.files[%q]", prefix, src), dest); err != nil {
			return err
		}
	}
	for _, src := range g.Env.Files {
		if err := validateContentSource(fmt.Sprintf("%s.env.files", prefix), src); err != nil {
			return err
		}
	}
	return nil
}

// rejectWorkerSpawnCommandKey fails parsing when NIWA_WORKER_SPAWN_COMMAND
// appears as a TOML key at any nesting depth. The env-only design for
// this override is documented in the cross-session-communication PRD
// (R51) and Decision 6 of the design doc.
func rejectWorkerSpawnCommandKey(md toml.MetaData) error {
	const forbidden = "NIWA_WORKER_SPAWN_COMMAND"
	for _, key := range md.Keys() {
		for _, segment := range key {
			if segment == forbidden {
				path := strings.Join(key, ".")
				return fmt.Errorf(
					"config key %q is not allowed at %s: set it as an "+
						"environment variable on the process that invokes niwa",
					forbidden, path,
				)
			}
		}
	}
	return nil
}

// validateSubdirKey ensures a subdirectory key resolves within its repo
// directory and doesn't escape via ".." or absolute path components.
func validateSubdirKey(repoName, subdir string) error {
	if filepath.IsAbs(subdir) {
		return fmt.Errorf("content.repos.%s.subdirs key %q: absolute paths are not allowed", repoName, subdir)
	}
	// Clean the path and verify it doesn't escape.
	cleaned := filepath.Clean(subdir)
	if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return fmt.Errorf("content.repos.%s.subdirs key %q: must resolve within the repo directory", repoName, subdir)
	}
	return nil
}
