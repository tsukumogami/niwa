package authcheck

import (
	"slices"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// TakesClaudeModes reports whether flags' permission flag is Claude Code's
// own, so its values are the modes dispatch's mode cap compares.
func TakesClaudeModes(flags agentplan.LaunchFlags) bool {
	return flags.PermissionMode == "--permission-mode"
}

// TakesPermissionMode reports whether mode is one the agent spec describes
// can have been launched with. The spec's own list holds the modes that
// compare with each other, which leaves out auto and dontAsk; dispatch launches
// Claude Code in those too, and a record of one is as good as any other.
func TakesPermissionMode(spec agentplan.LaunchSpec, mode string) bool {
	return slices.Contains(spec.PermissionModes, mode) ||
		TakesClaudeModes(spec.Flags) && slices.Contains(config.DispatchPermissionModes, mode)
}

// LaunchPermission reads the permission mode dispatchID's worker was last
// launched with from its launch record, the record resume relaunches from.
// The store and the file are read the way resume reads them, so a record
// planted through a symlink or by another user gives no mode. A record that
// is missing, fails those checks, names another dispatch, or holds a mode
// its agent doesn't take reads as not found: the mode is then reported
// unrecorded, never as the agent's default.
func LaunchPermission(root, dispatchID string) authority.LaunchPermission {
	return launchPermission(root, dispatchID, workspace.ReadLaunchRecordChecked)
}

// launchRecordReader reads the launch record of dispatchID in the workspace at
// root.
type launchRecordReader func(root, dispatchID string) (workspace.LaunchRecord, error)

// launchPermission is LaunchPermission with the record read by read.
func launchPermission(root, dispatchID string, read launchRecordReader) authority.LaunchPermission {
	if err := workspace.CheckLaunchStore(root); err != nil {
		return authority.LaunchPermission{}
	}
	rec, err := read(root, dispatchID)
	if err != nil {
		return authority.LaunchPermission{}
	}
	perm := RecordLaunchPermission(rec)
	// The record's written_at is the dispatch time: resume rewrites the
	// record but keeps it. It dates a since-when answer whatever the mode
	// reads as.
	perm.DispatchedAt = rec.WrittenAt
	return perm
}

// RecordLaunchPermission is the permission mode check reports for a launch
// record already read: none when it holds no mode, the mode when the record's
// agent takes it, and no record found (unknown) otherwise, so a mode the
// agent doesn't take never reads as the one it runs with.
func RecordLaunchPermission(rec workspace.LaunchRecord) authority.LaunchPermission {
	if rec.PermissionMode == "" {
		return authority.LaunchPermission{Found: true}
	}
	ag, err := agent.ParseAgent(rec.Agent)
	if err != nil {
		return authority.LaunchPermission{}
	}
	spec, ok := enginebase.DispatchLaunchSpec(ag)
	if !ok || !TakesPermissionMode(spec, rec.PermissionMode) {
		return authority.LaunchPermission{}
	}
	return authority.LaunchPermission{Found: true, Mode: rec.PermissionMode}
}
