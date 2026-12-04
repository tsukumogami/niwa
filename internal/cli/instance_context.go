package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// instanceContextCmd is the SessionStart hook niwa writes into the instance
// root's settings, registered for the startup, resume, clear and compact
// sources so its facts come back after compaction. It prints the instance's
// layout -- what the directory is, its repos, how worktrees are named -- as
// SessionStart additionalContext. Outside an instance it prints nothing.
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
// the context. It never fails the hook.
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
