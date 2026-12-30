package launchplan

import (
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/modecap"
)

// PermissionSource says which rung of DerivePermissionMode chose the mode a
// worker launches with, once modeCap.narrow has held it to the dispatcher's.
// The caller prints its stderr line from it, so the line can never name a
// source the mode didn't come from.
type PermissionSource int

const (
	// PermissionSourceNone: no source line to print. Either no mode is
	// forwarded, or narrow chose the one that is. Read the mode, never this,
	// to tell whether one is forwarded.
	PermissionSourceNone PermissionSource = iota
	// PermissionSourceFlag: the operator's explicit --permission-mode.
	PermissionSourceFlag
	// PermissionSourceHost: the machine's [global] dispatch_permission_mode.
	PermissionSourceHost
	// PermissionSourceWorkspace: the instance's recorded `bypass` posture.
	PermissionSourceWorkspace
)

// DerivePermissionMode decides the permission mode the flag and the settings
// give a dispatched worker, and which source it came from. dispatch then holds
// it to the dispatcher's own mode (modeCap.narrow). explicit is the operator's
// --permission-mode value, host is the machine's validated [global]
// dispatch_permission_mode ("" when unset), recorded is the instance's
// recorded posture (InstanceState.ClaudePermissions), and flags is the
// launched agent's flag spelling.
//
// An explicit value always wins, for every agent, and is returned unchanged
// with PermissionSourceFlag. The other two rungs apply only when the agent's
// permission flag is Claude's own --permission-mode: the host value, returned
// with PermissionSourceHost, and then "bypassPermissions" with
// PermissionSourceWorkspace when the recorded posture is "bypass". The guard
// is the same string match for both rungs, so an agent with a different
// permission flag (Codex's --sandbox) never receives a Claude mode from either.
// Every other case -- "ask", an empty or unrecognized posture, or a non-Claude
// agent with no explicit flag -- yields ("", PermissionSourceNone): no source
// gives a mode.
func DerivePermissionMode(explicit, host, recorded string, flags agentplan.LaunchFlags) (mode string, source PermissionSource) {
	if explicit != "" {
		return explicit, PermissionSourceFlag
	}
	if flags.PermissionMode != "--permission-mode" {
		return "", PermissionSourceNone
	}
	if host != "" {
		return host, PermissionSourceHost
	}
	if recorded == "bypass" {
		return "bypassPermissions", PermissionSourceWorkspace
	}
	return "", PermissionSourceNone
}

// ModeAtWake decides how a worker launched in recorded comes back when current
// policy gives a new dispatch current. kept says that it may go on in
// the recorded mode, which is all a retask can give it. mode is what a resume
// launches it with: the recorded mode when it is kept, else current policy's
// where that is no looser than the recorded one, else "default", which is no
// looser than either. "" is a launch that passed no mode, and counts as
// "default". Both modes must be ones Claude Code has, or "".
//
// Looser is about which steps run without a person's answer. Broad allow rules
// in Claude Code's settings are the exception: auto ignores them, and they
// count again in the default or dontAsk that stands in for it.
//
// mode is "" only for a worker recorded with none that is kept under a policy
// other than auto. Everywhere else the mode is spelled out, "default"
// included: with no flag the agent takes the default mode its own settings
// name, which could be the looser one this exists to keep away.
func ModeAtWake(recorded, current string) (mode string, kept bool) {
	if noLooser(recorded, current) {
		if recorded == "" && current == autoMode {
			return modecap.Default, true
		}
		return recorded, true
	}
	if current != "" && noLooser(current, recorded) {
		return current, false
	}
	return modecap.Default, false
}

const (
	autoMode = "auto"
	neverAsk = "dontAsk"
	planMode = "plan"
)

// noLooser reports whether a worker launched in limit may come back in mode.
// It is the rule a dispatcher's worker is held to (modecap.Permits), and two
// more pairs which that rule, about what one session may start, leaves out:
//   - default under auto. It asks a person where auto decides for itself.
//   - dontAsk under everything but plan. It denies whatever default would ask
//     about, so it runs only what default runs without asking.
//
// default isn't taken under dontAsk in return: a worker in default stops at a
// prompt, and on a machine set never to ask nobody may be there to answer it.
func noLooser(mode, limit string) bool {
	if modecap.Permits([]modecap.Dispatcher{{Mode: limit}}, mode) {
		return true
	}
	if mode == neverAsk {
		return limit != planMode
	}
	return limit == autoMode && (mode == "" || mode == modecap.Default)
}
