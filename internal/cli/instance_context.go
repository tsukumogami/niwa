package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// instanceContextCmd is the SessionStart hook niwa writes into the instance
// root's settings, registered for the startup, resume, clear and compact
// sources so its facts come back after compaction. It prints the instance's
// layout -- what the directory is, its repos, how worktrees are named -- as
// SessionStart additionalContext. For a dispatched session resuming, cleared
// or compacted, the session's authority block follows the layout. Outside an
// instance it prints nothing.
var instanceContextCmd = &cobra.Command{
	Use:           "context",
	Short:         "Internal: print session-start context for an instance root (SessionStart hook)",
	Hidden:        true,
	Args:          cobra.NoArgs,
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(cmd *cobra.Command, _ []string) error {
		// The payload names the session, which the koto dispatcher
		// correction needs. Read it whole, so the harness never blocks
		// writing to a closed pipe; one that doesn't parse names nothing.
		raw, _ := io.ReadAll(io.LimitReader(cmd.InOrStdin(), guardStdinLimit))
		var payload instanceHookPayload
		_ = json.Unmarshal(raw, &payload)
		return writeInstanceContext(cmd.OutOrStdout(), workspace.HookAnchor(), payload)
	},
}

func init() {
	instanceCmd.AddCommand(instanceContextCmd)
}

// writeInstanceContext writes the SessionStart JSON for the instance at or
// above dir, or nothing when dir is in no instance.
//
// A dispatched worker starts at its instance root, so this is the niwa hook
// every one of its session starts runs. When payload names a session with a
// launch record in the instance's workspace, the koto dispatcher correction
// runs here (see correctKotoDispatcher), and what it reports is appended to
// the context. On a resume, clear or compact the session's authority block
// follows, once (see hookAuthorityBlock). Neither ever fails the hook.
func writeInstanceContext(w io.Writer, dir string, payload instanceHookPayload) error {
	if dir == "" {
		return nil
	}
	instanceRoot, err := workspace.DiscoverHookInstance(dir)
	if err != nil {
		return nil
	}
	text, err := workspace.BuildRootContext(instanceRoot)
	if err != nil {
		return fmt.Errorf("niwa: error: building session context: %w", err)
	}
	if workspaceRoot, ok := resolveHookWorkspaceRoot(instanceRoot); ok && payload.SessionID != "" {
		if payload.Cwd == "" {
			payload.Cwd = instanceRoot
		}
		if notice := hookKotoNotice(workspaceRoot, payload); notice != "" {
			text = strings.TrimRight(text, "\n") + "\n\n" + notice + "\n"
		}
		if block := hookAuthorityBlock(workspaceRoot, instanceRoot, payload); block != "" {
			text = strings.TrimRight(text, "\n") + "\n\n" + block
		}
	}
	var inj sessionStartInjection
	inj.HookSpecificOutput.HookEventName = hookEventSessionStart
	inj.HookSpecificOutput.AdditionalContext = text
	encoded, err := json.Marshal(inj)
	if err != nil {
		return fmt.Errorf("niwa: error: encoding session context: %w", err)
	}
	_, err = fmt.Fprintln(w, string(encoded))
	return err
}

// authorityRedeliverySources are the SessionStart sources after which a
// dispatched session's context no longer holds the authority block its
// launch prompt carried: a resumed session, a cleared one and a compacted
// one. A startup gets the block from the launch prompt itself, so the hook
// adds nothing then.
var authorityRedeliverySources = map[string]bool{"resume": true, "clear": true, "compact": true}

// unreadableAuthorityBlock is the block that says the grant couldn't be
// read and names niwa authority check: what a dispatched session gets when
// its answer can't be resolved. It is rendered once, so the recovery path
// renders nothing. The reason passed is only a placeholder: a record-unusable
// answer's block says the grant couldn't be read and prints no reason.
var unreadableAuthorityBlock = authority.RenderBlock(authority.CheckRecordUnusable("", authority.ReasonRecordMalformed, nil), "")

// resolveHookAuthority answers `niwa authority check` for sessionID in the
// instance at instanceRoot, through the lookup the command makes: the
// instance found as check finds it, then check's own bindFound with niwa's
// reader, resolved now, so the two can't drift apart. It is a seam so a test
// can make the lookup fail or panic.
var resolveHookAuthority = func(sessionID, instanceRoot string) (authority.CheckDoc, error) {
	found, ok, err := workspace.FindInstance(instanceRoot)
	if err != nil {
		return authority.CheckDoc{}, err
	}
	if !ok {
		return authority.CheckDoc{}, fmt.Errorf("%s is in no instance of a niwa workspace", instanceRoot)
	}
	return bindFound(sessionID, found, nil, newCLIBindReader())
}

// hookAuthorityBlock is the authority block the instance-root hook hands a
// dispatched session back on a resume, clear or compact, "" for none.
//
// Only a session with a launch record in the workspace (the evidence the
// koto correction acts on, launchRecordForSession) gets one, and only on
// those sources: a startup, an unknown source, a payload with no valid
// session id and a session with no launch record get nothing. The block is
// rendered from the answer the check gives the session now, with the
// permission mode that answer reads from the launch record, so it is the
// block the launch delivered with whatever has changed since. A
// not-dispatched answer gets no block. A record-unusable answer gets the
// block saying the grant couldn't be read, and so does a lookup that fails
// or panics once the session is known to be dispatched: a dispatched session
// is never left with nothing to go on. A panic in the launch-record read,
// before the session is known to be dispatched, gives no block. No panic
// fails the hook.
func hookAuthorityBlock(workspaceRoot, instanceRoot string, payload instanceHookPayload) (block string) {
	if !authorityRedeliverySources[payload.Source] || !workspace.ValidSessionID(payload.SessionID) {
		return ""
	}
	dispatched := false
	defer func() {
		if recover() != nil {
			block = ""
			if dispatched {
				block = unreadableAuthorityBlock
			}
		}
	}()
	if _, ok := launchRecordForSession(workspaceRoot, payload.SessionID); !ok {
		return ""
	}
	// From here on the session is a dispatched one, so the recovery above
	// hands back the can't-read block rather than nothing: set the flag
	// after the launch-record read and before the lookup, never earlier.
	dispatched = true
	doc, err := resolveHookAuthority(payload.SessionID, instanceRoot)
	if err != nil {
		return unreadableAuthorityBlock
	}
	if doc.State == authority.StateNotDispatched {
		return ""
	}
	return authority.RenderBlock(doc, doc.PermissionMode)
}
