package launchplan

import (
	"github.com/tsukumogami/niwa/internal/agentplan"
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
