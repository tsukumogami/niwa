package resolve

import (
	"maps"
	"slices"

	"github.com/tsukumogami/niwa/internal/config"
)

// Deep-copy helpers for resolver output. The resolver's contract is
// "returns a NEW *WorkspaceConfig -- never mutate the input", which
// means every map and slice carrying MaybeSecret must be cloned so
// the walker can mutate the copy in place.
//
// Fields with no MaybeSecret values (Workspace metadata, Sources,
// Groups, ContentConfig) are shared by value; they carry only
// immutable strings and read-only slices.
//
// Keep these helpers in sync with internal/workspace/override.go's
// copy* functions: they are separate so resolve doesn't import
// workspace, but the merge semantics share the same copy strategy.

func deepCopyWorkspaceConfig(in *config.WorkspaceConfig) *config.WorkspaceConfig {
	if in == nil {
		return nil
	}
	out := *in
	out.Claude = deepCopyClaudeConfig(in.Claude)
	out.Env = deepCopyEnv(in.Env)
	out.Files = cloneStringMap(in.Files)
	out.Repos = deepCopyRepos(in.Repos)
	out.Instance = deepCopyInstance(in.Instance)
	// The MCP declaration is cloned down to the two maps that carry
	// MaybeSecret values, so the walker can resolve them in place.
	out.MCP = in.MCP.Clone()
	out.Session = deepCopySession(in.Session)
	// Vault is not mutated by the resolver: it is the source of
	// truth for provider selection. Share by pointer.
	return &out
}

func deepCopyClaudeConfig(in config.ClaudeConfig) config.ClaudeConfig {
	out := in
	out.Settings = cloneSettings(in.Settings)
	out.Env = deepCopyClaudeEnv(in.Env)
	if in.Plugins != nil {
		p := slices.Clone(*in.Plugins)
		out.Plugins = &p
	}
	out.Hooks = cloneHooks(in.Hooks)
	return out
}

func deepCopyClaudeOverride(in *config.ClaudeOverride) *config.ClaudeOverride {
	if in == nil {
		return nil
	}
	out := *in
	out.Settings = cloneSettings(in.Settings)
	out.Env = deepCopyClaudeEnv(in.Env)
	if in.Plugins != nil {
		p := slices.Clone(*in.Plugins)
		out.Plugins = &p
	}
	out.Hooks = cloneHooks(in.Hooks)
	return &out
}

// deepCopyCodexOverride copies a repo's [repos.<name>.codex] block.
//
// This was missing from deepCopyRepos entirely until niwa#289: the literal
// there rebuilds RepoOverride field by field and listed eleven of its twelve
// fields, with Codex absent while its immediate neighbour Claude was copied two
// lines above. The consequence was silent and fail-open -- AgentEnabled falls
// back to the workspace gate when the repo override is nil, and to true when
// that is unset, so a repo that explicitly set `enabled = false` had that
// opt-out dropped on the vault-resolved path and Codex content delivered into a
// repo whose owner had said not to.
//
// The field is a *bool inside a pointer struct, so the copy has to allocate a
// new struct rather than share the pointer, or a later mutation through one
// config would be visible through the other.
func deepCopyCodexOverride(in *config.CodexOverride) *config.CodexOverride {
	if in == nil {
		return nil
	}
	out := *in
	if in.Enabled != nil {
		v := *in.Enabled
		out.Enabled = &v
	}
	return &out
}

func deepCopyEnv(in config.EnvConfig) config.EnvConfig {
	return config.EnvConfig{
		Files:   slices.Clone(in.Files),
		Vars:    cloneEnvVarsTable(in.Vars),
		Secrets: cloneEnvVarsTable(in.Secrets),
	}
}

func deepCopyClaudeEnv(in config.ClaudeEnvConfig) config.ClaudeEnvConfig {
	return config.ClaudeEnvConfig{
		Promote: slices.Clone(in.Promote),
		Vars:    cloneEnvVarsTable(in.Vars),
		Secrets: cloneEnvVarsTable(in.Secrets),
	}
}

func deepCopyRepos(in map[string]config.RepoOverride) map[string]config.RepoOverride {
	if in == nil {
		return nil
	}
	out := make(map[string]config.RepoOverride, len(in))
	for name, ov := range in {
		out[name] = config.RepoOverride{
			URL:              ov.URL,
			Group:            ov.Group,
			Branch:           ov.Branch,
			Scope:            ov.Scope,
			Claude:           deepCopyClaudeOverride(ov.Claude),
			Codex:            deepCopyCodexOverride(ov.Codex),
			Env:              deepCopyEnv(ov.Env),
			Files:            cloneStringMap(ov.Files),
			SetupDir:         ov.SetupDir,
			ReadEnvExample:   ov.ReadEnvExample,
			WorktreeSetup:    ov.WorktreeSetup,
			ShareGitHistory:  cloneBoolPtr(ov.ShareGitHistory),
			EnvExamplePolicy: deepCopyEnvExamplePolicy(ov.EnvExamplePolicy),
			EnvOutput:        deepCopyEnvOutput(ov.EnvOutput),
			BuildTrees:       slices.Clone(ov.BuildTrees),
		}
	}
	return out
}

func deepCopyInstance(in config.InstanceConfig) config.InstanceConfig {
	return config.InstanceConfig{
		Claude: deepCopyClaudeOverride(in.Claude),
		Env:    deepCopyEnv(in.Env),
		Files:  cloneStringMap(in.Files),
	}
}

// deepCopyAnswerCommand clones one [session.answers] table.
func deepCopyAnswerCommand(in config.SessionAnswerCommand) config.SessionAnswerCommand {
	return config.SessionAnswerCommand{Command: in.Command, Timeout: in.Timeout, Path: in.Path, Env: slices.Clone(in.Env), Secrets: slices.Clone(in.Secrets), FinalSay: in.FinalSay}
}

// deepCopySession clones the agent-neutral session declaration down to the
// value map the walker resolves in place, for the same reason the MCP
// declaration is cloned: the resolver returns a new config and never mutates
// the caller's.
func deepCopySession(in config.SessionConfig) config.SessionConfig {
	return config.SessionConfig{
		Env: config.SessionEnvConfig{
			Promote: slices.Clone(in.Env.Promote),
			Vars:    cloneEnvVarsTable(in.Env.Vars),
		},
		DispatchEnv: config.SessionDispatchEnvConfig{
			Passthrough: slices.Clone(in.DispatchEnv.Passthrough),
			Unset:       slices.Clone(in.DispatchEnv.Unset),
		},
		OnReap: config.SessionOnReapConfig{
			Command:         in.OnReap.Command,
			Timeout:         in.OnReap.Timeout,
			Env:             slices.Clone(in.OnReap.Env),
			Secrets:         slices.Clone(in.OnReap.Secrets),
			OptionalSecrets: slices.Clone(in.OnReap.OptionalSecrets),
		},
		BeforeRemove: config.SessionBeforeRemoveConfig{
			Command:         in.BeforeRemove.Command,
			Timeout:         in.BeforeRemove.Timeout,
			Env:             slices.Clone(in.BeforeRemove.Env),
			Secrets:         slices.Clone(in.BeforeRemove.Secrets),
			OptionalSecrets: slices.Clone(in.BeforeRemove.OptionalSecrets),
		},
		Over: config.SessionOverConfig{
			Command: in.Over.Command,
			Timeout: in.Over.Timeout,
			Env:     slices.Clone(in.Over.Env),
		},
		Answers: config.SessionAnswersConfig{
			Mode:          deepCopyAnswerCommand(in.Answers.Mode),
			LeaveStanding: deepCopyAnswerCommand(in.Answers.LeaveStanding),
			ReasonGone:    deepCopyAnswerCommand(in.Answers.ReasonGone),
			QuestionOwner: deepCopyAnswerCommand(in.Answers.QuestionOwner),
			Needs:         deepCopyAnswerCommand(in.Answers.Needs),
			Waits:         deepCopyAnswerCommand(in.Answers.Waits),
		},
		// DisposablePattern holds only strings, so cloning the slice is a
		// full copy.
		Removal: config.SessionRemovalConfig{
			IgnoredFiles:  in.Removal.IgnoredFiles,
			JobScratch:    in.Removal.JobScratch,
			Disposable:    slices.Clone(in.Removal.Disposable),
			Unique:        slices.Clone(in.Removal.Unique),
			ProofRemotes:  slices.Clone(in.Removal.ProofRemotes),
			Trim:          cloneBoolPtr(in.Removal.Trim),
			TrimAfter:     in.Removal.TrimAfter,
			WaitKeep:      in.Removal.WaitKeep,
			KeptSetMaxGiB: in.Removal.KeptSetMaxGiB,

			ConfirmSession: cloneStringPtr(in.Removal.ConfirmSession),
		},
		// Posture and Admission hold only strings and ints, so a value copy is
		// a full copy. Leaving either out made the resolved config read as
		// undeclared on `niwa apply` (niwa#426);
		// TestDeepCopySessionCopiesEveryField catches the next field left out.
		Posture:                in.Posture,
		Admission:              in.Admission,
		DispatchProfiles:       deepCopyDispatchProfiles(in.DispatchProfiles),
		DefaultDispatchProfile: in.DefaultDispatchProfile,
	}
}

// deepCopyDispatchProfiles clones [session.dispatch_profiles] down to each
// profile's drop_tools slice, so a change to the copy never reaches the
// caller's config.
func deepCopyDispatchProfiles(in map[string]config.SessionDispatchProfile) map[string]config.SessionDispatchProfile {
	if in == nil {
		return nil
	}
	out := make(map[string]config.SessionDispatchProfile, len(in))
	for name, p := range in {
		out[name] = config.SessionDispatchProfile{
			DropTools:             slices.Clone(p.DropTools),
			DropBundledSkills:     p.DropBundledSkills,
			DropAccountConnectors: p.DropAccountConnectors,
			// A value type holding one scalar after load, so the copy is
			// independent of the original.
			AutoCompactWindow: p.AutoCompactWindow,
		}
	}
	return out
}

func deepCopyGlobalConfigOverride(in *config.GlobalConfigOverride) *config.GlobalConfigOverride {
	if in == nil {
		return nil
	}
	out := &config.GlobalConfigOverride{
		Global: deepCopyGlobalOverride(in.Global),
	}
	if in.Workspaces != nil {
		out.Workspaces = make(map[string]config.GlobalOverride, len(in.Workspaces))
		for name, ov := range in.Workspaces {
			out.Workspaces[name] = deepCopyGlobalOverride(ov)
		}
	}
	return out
}

func deepCopyGlobalOverride(in config.GlobalOverride) config.GlobalOverride {
	return config.GlobalOverride{
		Claude:           deepCopyClaudeOverride(in.Claude),
		Env:              deepCopyEnv(in.Env),
		Files:            cloneStringMap(in.Files),
		Vault:            in.Vault, // shared; resolver does not mutate
		EnvExamplePolicy: deepCopyEnvExamplePolicy(in.EnvExamplePolicy),
		EnvOutput:        deepCopyEnvOutput(in.EnvOutput),
	}
}

// deepCopyEnvOutput clones an OutputTargets slice so the resolver never shares
// the backing array with its input. OutputTarget fields are immutable strings,
// so a shallow element copy is sufficient.
func deepCopyEnvOutput(in config.OutputTargets) config.OutputTargets {
	if in == nil {
		return nil
	}
	out := make(config.OutputTargets, len(in))
	copy(out, in)
	return out
}

// deepCopyEnvExamplePolicy clones an *EnvExamplePolicy, including its Vars map
// and the Action pointers, so the resolver never shares mutable state with its
// input. Action values are immutable strings; the pointers are reallocated so
// the copy is independent.
func deepCopyEnvExamplePolicy(in *config.EnvExamplePolicy) *config.EnvExamplePolicy {
	if in == nil {
		return nil
	}
	out := &config.EnvExamplePolicy{}
	if in.VendorToken != nil {
		v := *in.VendorToken
		out.VendorToken = &v
	}
	if in.Entropy != nil {
		v := *in.Entropy
		out.Entropy = &v
	}
	if in.Vars != nil {
		out.Vars = make(map[string]config.Action, len(in.Vars))
		maps.Copy(out.Vars, in.Vars)
	}
	return out
}

func cloneEnvVarsTable(in config.EnvVarsTable) config.EnvVarsTable {
	out := config.EnvVarsTable{}
	if in.Values != nil {
		out.Values = make(map[string]config.MaybeSecret, len(in.Values))
		maps.Copy(out.Values, in.Values)
	}
	if in.Required != nil {
		out.Required = make(map[string]string, len(in.Required))
		maps.Copy(out.Required, in.Required)
	}
	if in.Recommended != nil {
		out.Recommended = make(map[string]string, len(in.Recommended))
		maps.Copy(out.Recommended, in.Recommended)
	}
	if in.Optional != nil {
		out.Optional = make(map[string]string, len(in.Optional))
		maps.Copy(out.Optional, in.Optional)
	}
	return out
}

func cloneSettings(in config.SettingsConfig) config.SettingsConfig {
	if in == nil {
		return nil
	}
	out := make(config.SettingsConfig, len(in))
	maps.Copy(out, in)
	return out
}

func cloneStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	maps.Copy(out, in)
	return out
}

func cloneHooks(in config.HooksConfig) config.HooksConfig {
	if in == nil {
		return nil
	}
	out := make(config.HooksConfig, len(in))
	for event, entries := range in {
		cp := make([]config.HookEntry, len(entries))
		for i, e := range entries {
			cp[i] = config.HookEntry{
				Matcher: e.Matcher,
				Scripts: slices.Clone(e.Scripts),
			}
		}
		out[event] = cp
	}
	return out
}

// cloneBoolPtr returns a new pointer holding *in, or nil. share_git_history
// is copied through it rather than by pointer so a change to the copy's value
// can't reach the caller's config, which the resolver never mutates.
func cloneBoolPtr(in *bool) *bool {
	if in == nil {
		return nil
	}
	v := *in
	return &v
}

// cloneStringPtr is cloneBoolPtr for a string.
func cloneStringPtr(in *string) *string {
	if in == nil {
		return nil
	}
	v := *in
	return &v
}
