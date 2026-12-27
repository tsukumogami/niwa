package cli

import (
	"fmt"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/launchplan"
)

// A dispatch profile shapes one launch: `niwa dispatch --profile <name>`, or
// a dispatch that names none in a workspace with [session]
// default_dispatch_profile, looks the name up in [session.dispatch_profiles],
// asks agentplan how the launched agent spells its drops and its compaction
// window, and adds the result to that launch's settings document and
// environment. A dispatch that resolves to no profile launches the argv and
// settings document it did before profiles existed; the one change to it is
// that an inherited CLAUDE_CODE_AUTO_COMPACT_WINDOW is removed from its
// process environment.

// dispatchProfile is the --profile flag's value, "" when it wasn't given.
var dispatchProfile string

// dispatchNoProfile is the --no-profile flag's value: launch with no profile,
// the workspace's default_dispatch_profile included.
var dispatchNoProfile bool

const dispatchProfileFlagUsage = "a [session.dispatch_profiles] name to launch the worker with, in place of [session] default_dispatch_profile: the tools it names are denied, bundled skills and the account's connectors are left out when it says so, and its auto_compact_window sets the worker's Claude Code compaction window. It applies to this launch only and refuses, before anything is provisioned, for an unknown name, an agent with no profile support, or a profile that drops a tool the dispatch path needs. To launch with no profile under a default, pass --no-profile instead"

const dispatchNoProfileFlagUsage = "launch the worker with no dispatch profile, skipping [session] default_dispatch_profile: the launch is the one a workspace with no default makes. It can't be combined with a non-empty --profile"

// resolveDispatchLaunchProfile resolves the profile a `niwa dispatch` of ag
// launches with: the --profile name when one was given, otherwise the
// workspace's default_dispatch_profile. noProfile (--no-profile) resolves to
// no profile at all, default included, and refuses beside a non-empty
// --profile; the caller says when it skipped a default. An explicit name that
// ag can't take refuses, as launchplan.ResolveProfile does. A default that ag
// can't take is skipped instead: the dispatch launches with no profile and
// skipped holds the default's name, for the caller's one notice.
func resolveDispatchLaunchProfile(flag string, noProfile bool, cfg *config.WorkspaceConfig, ag agent.Agent) (profile launchplan.Profile, skipped string, err error) {
	if noProfile {
		if flag != "" {
			return launchplan.Profile{}, "", fmt.Errorf("--no-profile and --profile %q can't be used together: --no-profile launches with no profile and --profile names one", flag)
		}
		return launchplan.Profile{}, "", nil
	}
	name := flag
	if name == "" && cfg != nil && cfg.Session.DefaultDispatchProfile != "" {
		decl, err := agentplan.Lookup(agentplan.DispatchProfile, ag)
		if err != nil {
			return launchplan.Profile{}, "", err
		}
		if decl.State != agentplan.StateImplemented {
			return launchplan.Profile{}, cfg.Session.DefaultDispatchProfile, nil
		}
		name = cfg.Session.DefaultDispatchProfile
	}
	profile, err = launchplan.ResolveProfile(name, cfg, ag)
	return profile, "", err
}

// skippedDefaultProfileLine is the one line a dispatch prints when it skipped
// the workspace's default profile for an agent with no profile support.
func skippedDefaultProfileLine(name string, ag agent.Agent) string {
	return fmt.Sprintf("niwa dispatch: skipped the default dispatch profile %q: the %q agent has no dispatch profile support, so the worker launches with no profile", name, ag)
}

// noProfileSkippedDefaultLine is the one line a dispatch prints when
// --no-profile skipped the workspace's default profile, so the audit shows why
// a dispatch in a defaulted workspace launched with none.
func noProfileSkippedDefaultLine(name string) string {
	return fmt.Sprintf("niwa dispatch: --no-profile: skipped the default dispatch profile %q; the worker launches with no profile", name)
}
