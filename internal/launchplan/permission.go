package launchplan

import (
	"slices"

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

// StricterPermissionMode returns the mode to launch with, and whether it is
// current rather than recorded. order is strictest first. An empty mode is
// the agent's default, which ranks as "default" when the order holds it.
// Both modes must be in order or empty: the caller checks the recorded mode
// and the host's, and DerivePermissionMode adds only "bypassPermissions" from
// the posture. A mode outside order would rank as the most permissive.
//
// A downgrade to an empty current mode launches with "default" spelled out
// rather than with no flag: with no flag the agent falls back to whatever
// default mode its own settings name, which could be the permissive mode the
// downgrade exists to take away.
func StricterPermissionMode(order []string, recorded, current string) (string, bool) {
	rank := func(m string) int {
		if m == "" {
			m = "default"
		}
		if i := slices.Index(order, m); i >= 0 {
			return i
		}
		return len(order)
	}
	if rank(current) < rank(recorded) {
		if current == "" && slices.Contains(order, "default") {
			return "default", true
		}
		return current, true
	}
	return recorded, false
}
