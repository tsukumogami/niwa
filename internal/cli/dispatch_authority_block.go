package cli

import (
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/authority"
)

// renderAuthorityBlock renders the authority block for the session dispatchID
// launched in instancePath, through the same reads `niwa authority check`
// makes, with permissionMode as the launch mode. It reads only local files.
// It is a seam so a test can render the block a record it broke gives, or
// none at all for the cost comparison.
var renderAuthorityBlock = func(root, instancePath, dispatchID, permissionMode string) string {
	inst := authority.Instance{WorkspaceRoot: root, Path: instancePath}
	return authority.RenderDispatchBlock(dispatchID, inst, permissionMode, newCLIBindReader())
}

// dispatchAuthorityPrompt is the block as it heads a prompt niwa sends: the
// block, the read-back line for an agent with no hook to hand the block back
// (spec.AuthorityInPrompt), and a blank line before whatever follows. "" for
// an empty block.
func dispatchAuthorityPrompt(spec agentplan.LaunchSpec, block string) string {
	if block == "" {
		return ""
	}
	if spec.AuthorityInPrompt {
		block += authority.CodexReadBackLine
	}
	return block + "\n"
}

// authorityWakePrompt is the prompt a resume or a retask sends: for an agent
// whose prompt carries the block (spec.AuthorityInPrompt) the block, rendered
// now, ahead of prompt; for any other agent, or no prompt, prompt unchanged.
// A Claude session's block comes back through its instance-root
// SessionStart hook (niwa instance context) on resume, clear and compact, so
// adding it here would deliver it twice; a wake that sends no prompt adds no
// turn, so it carries nothing.
func authorityWakePrompt(spec agentplan.LaunchSpec, root, instancePath, dispatchID, permissionMode, prompt string) string {
	if !spec.AuthorityInPrompt || prompt == "" {
		return prompt
	}
	return dispatchAuthorityPrompt(spec, renderAuthorityBlock(root, instancePath, dispatchID, permissionMode)) + prompt
}

// wakeDispatchID is the dispatch a woken worker was launched by, from its
// launch record or its session mapping; "" when the view carries neither,
// which renders the block that says the grant couldn't be read.
func wakeDispatchID(v workerView) string {
	switch {
	case v.Record != nil && v.Record.DispatchID != "":
		return v.Record.DispatchID
	case v.Mapping != nil:
		return v.Mapping.DispatchID
	}
	return ""
}

// wakePermissionMode is the mode to render a woken worker's block with: the
// launch record's mode, which the wake keeps, read from the store when the
// view holds no record. It goes through the same accepted-modes check
// `niwa authority check` applies, and renders as unknown wherever check's
// answer would, so the block a wake sends and check agree.
func wakePermissionMode(v workerView) string {
	var p authority.LaunchPermission
	switch {
	case v.Record != nil:
		p = recordLaunchPermission(*v.Record)
	case wakeDispatchID(v) != "":
		p = launchPermission(v.Root, wakeDispatchID(v))
	}
	return authority.LaunchPermissionMode(p)
}
