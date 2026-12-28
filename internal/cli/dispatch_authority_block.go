package cli

import (
	"context"
	"time"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// renderAuthorityBlock renders the authority block for the session dispatchID
// launched in instancePath, through the same reads `niwa authority check`
// makes, with permissionMode as the launch mode. It reads only local files.
// session looks up the session records a dispatch has read already; nil, for a
// resume or a retask, reads them now.
// It is a seam so a test can render the block a record it broke gives, or
// none at all for the cost comparison.
var renderAuthorityBlock = func(root, instancePath, dispatchID, permissionMode string, session func(string) (workspace.SessionMapping, error)) string {
	inst := authority.Instance{WorkspaceRoot: root, Path: instancePath}
	reads := authcheck.NewBindReader()
	reads.Session = session
	reads.Find = config.Discover
	return authority.RenderDispatchBlock(dispatchID, inst, permissionMode, reads)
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
// turn, so it carries nothing. Two Claude wakes are exceptions, since no
// hook hands them the block: a retask wake, on which Claude Code fires no
// SessionStart hook (see claudeWakePrompt), and a resume that starts the
// session in a worktree, whose settings don't have that hook (resume adds
// the block itself).
func authorityWakePrompt(spec agentplan.LaunchSpec, root, instancePath, dispatchID, permissionMode, prompt string) string {
	if !spec.AuthorityInPrompt || prompt == "" {
		return prompt
	}
	return dispatchAuthorityPrompt(spec, renderAuthorityBlock(root, instancePath, dispatchID, permissionMode, nil)) + prompt
}

// claudeWakePrompt is the prompt a retask wake sends a worker whose block
// otherwise comes back through the instance-root hook (Claude Code): the
// block the hook would hand the session on a resume, rendered now from the
// check's answer for the id the session runs under, ahead of prompt and set
// off by a blank line, as the launch prompt carries it. Claude Code fires no
// SessionStart hook on a retask wake (observed on 2.1.351), so without this
// the woken session gets no block.
//
// Before it returns a block it leaves the session's wake marker
// (workspace.MarkWakeAuthority), so a build that does fire the hook on the
// wake adds no second copy: the resume hook takes the marker and prints no
// block (hookAuthorityBlock). A marker that can't be written doesn't hold
// the block back: twice is better than none. A session that isn't
// dispatched gets prompt unchanged and no marker; one whose record can't be
// read gets the block that says so.
//
// The block goes only where it fits: retask takes a prompt that, behind the
// decline block, fills the one argument the wake travels in, and a wake that
// failed on its size would fail after the worker was stopped. A task with no
// room for the block goes alone, and leaves no marker, so the session's next
// resume, clear or compact gets the block from the hook.
//
// The block goes only when it changed since the session last saw it. When
// the session's transcript (the file at transcript, "" when it isn't known)
// already holds this exact block in the session's context, after its last
// compaction, the task goes alone: the session has the block, and sending it
// again on every wake buries the task under text that says nothing new. The
// wake still leaves the marker, so a build that fires the hook on the wake
// doesn't hand the session the block either. A block that differs in any
// line, a compaction since the session saw it, a transcript that can't be
// read, and one that doesn't hold the block all send it.
func claudeWakePrompt(ctx context.Context, root, instancePath, sessionID, transcript, prompt string) string {
	if prompt == "" {
		return prompt
	}
	block := sessionAuthorityBlock(root, instancePath, sessionID)
	if block == "" || len(block)+len("\n")+len(prompt) > maxArgStringBytes {
		return prompt
	}
	_ = workspace.MarkWakeAuthority(ctx, root, sessionID, time.Now())
	if transcript != "" {
		if held, err := sources.ReadContextHolds(transcript, block); err == nil && held {
			return prompt
		}
	}
	return block + "\n" + prompt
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
		p = authcheck.RecordLaunchPermission(*v.Record)
	case wakeDispatchID(v) != "":
		p = authcheck.LaunchPermission(v.Root, wakeDispatchID(v))
	}
	return authority.LaunchPermissionMode(p)
}
