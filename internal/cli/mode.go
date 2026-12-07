package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	// modeSetCommand names niwa mode set in its refusals and documents.
	modeSetCommand = "mode set"

	modeSessionFlag   = "session"
	modeWorkspaceFlag = "workspace"
	modeJSONFlag      = "json"
)

func init() {
	rootCmd.AddCommand(newModeCmd())
}

// newModeCmd builds the niwa mode group. A function rather than a package
// variable so each test gets its own flags.
func newModeCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "mode",
		Short: "Record whether a person is expected in a dispatched session",
		Long: `Record a dispatched session's current mode: interactive, when a person is
expected in it, or auto, when it runs without one.

A session starts in the mode niwa dispatch gave it, the value of
NIWA_DISPATCH_MODE. niwa mode set changes the recorded mode afterwards without
touching the launch record, the settings Claude Code saved with the session or
that variable, so niwa retask and niwa resume treat the session as before.
niwa sessions <target> shows the mode now in force. Nothing in niwa acts on the
mode: it is a recorded fact for people and the programs that read it.`,
		Args: cobra.NoArgs,
	}
	group.AddCommand(newModeSetCmd())
	return group
}

func newModeSetCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "set <interactive|auto> --session <target> [--workspace <root-or-name>] [--json]",
		Short: "Switch a dispatched session's recorded mode",
		Long: `Switch the recorded mode of a dispatched session, from outside any session.

--session names the session the way niwa stop's target does: its instance
name or path, session id, session name, short id or dispatch id, in the
workspace --workspace names or the working directory's. Only a session niwa
dispatch started has a mode; any other is refused with not-dispatched. Run
inside a session (CLAUDE_CODE_SESSION_ID set) it is refused with
session-context.

The switch is recorded as set by a person, arriving from outside. That records
how the call arrived, not who made it. A switch to the mode already in force
changes nothing and reports changed false, keeping who set it and when. The
mode is kept in the session's state record in the launch store, 0600 in a 0700
directory; a record niwa can't read is set aside as <id>.json.unreadable and
replaced. The session isn't woken and nothing is added to its transcript.

--json prints one niwa.mode/v1 document, or a niwa.refusal/v1 document on a
refusal.`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: runModeSet,
	}
	cmd.Flags().String(modeSessionFlag, "", "the session whose mode to switch")
	cmd.Flags().StringP(modeWorkspaceFlag, "w", "", "the workspace, by its root path or its registry name")
	cmd.Flags().Bool(modeJSONFlag, false, "print a niwa.mode/v1 document, or a niwa.refusal/v1 document on a refusal")
	cmd.SetFlagErrorFunc(usageFlagError(modeSetCommand, modeJSONFlag))
	return cmd
}

// modeDoc is the niwa.mode/v1 document. Mode, SetBy, Via and SetAt are the
// mode in force after the call; Changed is whether the call changed it.
type modeDoc struct {
	Schema  string         `json:"schema"`
	Session clidoc.Session `json:"session"`
	Mode    string         `json:"mode"`
	SetBy   string         `json:"set_by"`
	Via     string         `json:"via,omitempty"`
	SetAt   string         `json:"set_at,omitempty"`
	Changed bool           `json:"changed"`
}

func runModeSet(cmd *cobra.Command, args []string) error {
	jsonOut, _ := cmd.Flags().GetBool(modeJSONFlag)
	wsValue, _ := cmd.Flags().GetString(modeWorkspaceFlag)
	wsSet := cmd.Flags().Changed(modeWorkspaceFlag)
	target, _ := cmd.Flags().GetString(modeSessionFlag)
	targetSet := cmd.Flags().Changed(modeSessionFlag)
	out := cmd.OutOrStdout()

	request := map[string]string{}
	value := ""
	if len(args) > 0 {
		value = args[0]
		request["mode"] = value
	}
	if targetSet {
		request[modeSessionFlag] = target
	}
	if wsSet {
		request[modeWorkspaceFlag] = wsValue
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	err := modeSet(ctx, out, jsonOut, wsSet, wsValue, targetSet, target, value)
	return emitRefusalIfJSON(jsonOut, out, modeSetCommand, request, err)
}

// modeSet switches the mode of the session target names to value and prints
// the result.
func modeSet(ctx context.Context, out io.Writer, jsonOut, wsSet bool, wsValue string, targetSet bool, target, value string) error {
	if value != config.DispatchModeInteractive && value != config.DispatchModeAuto {
		return &usageRefusal{err: usageError("niwa: error: %s takes interactive or auto", modeSetCommand)}
	}
	if wsSet && wsValue == "" {
		return &usageRefusal{err: usageError("niwa: error: --%s needs a workspace root or name", modeWorkspaceFlag)}
	}
	// A switch is a person's, from a terminal. Inside a session the call would
	// be recorded as a person's from outside when it is the agent's, so it is
	// refused until the in-session rule (a person's turn) is in place.
	if os.Getenv(waitSessionEnv()) != "" {
		return waitRefuse(modeSetCommand, clidoc.ReasonSessionContext,
			"it is for a person outside any session, and %s is set here", waitSessionEnv())
	}
	if !targetSet || target == "" {
		return &usageRefusal{err: usageError("niwa: error: %s needs --%s <target> outside a session", modeSetCommand, modeSessionFlag)}
	}
	// A target that reads as a flag is refused before any workspace is
	// resolved. resolveSessionTarget makes that refusal from the name alone,
	// so it needs no root here.
	if target[0] == '-' {
		_, err := resolveSessionTarget("", modeSetCommand, target)
		return err
	}
	root, err := sessionWorkspaceRoot(modeSetCommand, modeWorkspaceFlag, wsSet, wsValue)
	if err != nil {
		return err
	}
	c, err := resolveDispatchedSession(root, modeSetCommand, target)
	if err != nil {
		return err
	}

	// fallback is the launch record's mode, kept for the one case the
	// returned state can't describe: a no-change switch on a session with no
	// recorded mode, where UpdateSessionState writes nothing and returns a
	// state whose Mode is nil.
	changed := false
	var fallback clidoc.ModeFact
	st, err := workspace.UpdateSessionState(ctx, root, c.SessionID, "niwa mode set", func(st *workspace.SessionState) error {
		current := launchModeFact(c.Launch).Value
		if st.Mode != nil {
			current = st.Mode.Value
		}
		if current == value {
			if st.Mode == nil {
				fallback = launchModeFact(c.Launch)
			}
			return workspace.ErrSessionStateNoChange
		}
		st.Mode = &workspace.ModeFact{
			Value: value,
			SetBy: workspace.ModeSetByPerson,
			Via:   workspace.ModeViaOutside,
			SetAt: time.Now().UTC().Truncate(time.Second),
		}
		changed = true
		return nil
	})
	if err != nil {
		if errors.Is(err, workspace.ErrSessionStateBusy) {
			return workerRefuse(modeSetCommand, target, retaskConcurrency, "another niwa command holds the session's state lock; try again")
		}
		return workerRefuse(modeSetCommand, target, "", "the session's mode couldn't be recorded: %v", err)
	}
	fact := fallback
	if st.Mode != nil {
		fact = stateModeFact(st.Mode)
	}

	session := sessionIdentity(c)
	if jsonOut {
		return clidoc.Encode(out, modeDoc{
			Schema:  clidoc.KindMode,
			Session: session,
			Mode:    fact.Value,
			SetBy:   fact.SetBy,
			Via:     fact.Via,
			SetAt:   fact.SetAt,
			Changed: changed,
		})
	}
	if changed {
		fmt.Fprintf(out, "niwa: session %s is now %s (set by a person, outside, at %s)\n", c.SessionID, fact.Value, fact.SetAt)
	} else {
		fmt.Fprintf(out, "niwa: session %s is already %s; nothing changed (%s)\n", c.SessionID, fact.Value, modeLine(c, fact))
	}
	return nil
}
