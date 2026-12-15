package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/attribution"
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
		Use:   "set <interactive|auto> [--session <target>] [--workspace <root-or-name>] [--json]",
		Short: "Switch a dispatched session's recorded mode",
		Long: `Switch the recorded mode of a dispatched session.

Outside any session, --session is required. It names the session the way niwa
stop's target does: its instance name or path, session id, session name, short
id or dispatch id, in the workspace --workspace names or the working
directory's. Only a session niwa dispatch started has a mode; any other is
refused with not-dispatched. The switch is recorded as set by a person,
arriving from outside. That records how the call arrived, not who made it.

Inside a session (CLAUDE_CODE_SESSION_ID set) the command acts on that
session, which niwa dispatch must have started, or it is refused with
unbound-session. --session may name the same session; naming another is
refused with session-context. A switch to auto goes through in any turn and is
recorded as set by the agent. A switch to interactive goes through only when
the turn the call runs in was typed by a person: the latest prompt in the
session's transcript is labelled a person's, isn't the dispatch prompt, and
isn't one niwa or an observer delivered (a retask, a watch continuation, a
resume or an observe entry in the session's state ledger claims it). It is
then recorded as set by a person, arriving in a turn they typed. When niwa
can't be sure, because the transcript is missing, can't be read, is longer
than the 8 MiB read or isn't a Claude transcript, the latest prompt is a
self-wake, a message from another session or a task notification, a ledger
window holds more than one turn, or the state record can't be read, the switch
is refused with person-turn-required. The check reads only origin labels and
times, never message text.

A switch to the mode already in force changes nothing and reports changed
false, keeping who set it and when. The mode is kept in the session's state
record in the launch store, 0600 in a 0700 directory; a record niwa can't read
is set aside as <id>.json.unreadable and replaced. The read and the write
happen under the record's lock, and a lock not taken within five seconds is
refused with concurrency. The session isn't woken and nothing is added to its
transcript.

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
	// Attribution is who set the mode in force, as niwa placed them; left
	// out when the record holds none. Unverified marks a person's change
	// recorded without one.
	Attribution *attribution.Attribution `json:"attribution,omitempty"`
	Unverified  bool                     `json:"unverified,omitempty"`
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
// the result. Inside a session (the session variable set) it acts on the
// calling session instead; see modeSetInSession.
func modeSet(ctx context.Context, out io.Writer, jsonOut, wsSet bool, wsValue string, targetSet bool, target, value string) error {
	if value != config.DispatchModeInteractive && value != config.DispatchModeAuto {
		return &usageRefusal{err: usageError("niwa: error: %s takes interactive or auto", modeSetCommand)}
	}
	if wsSet && wsValue == "" {
		return &usageRefusal{err: usageError("niwa: error: --%s needs a workspace root or name", modeWorkspaceFlag)}
	}
	if os.Getenv(waitSessionEnv()) != "" {
		return modeSetInSession(ctx, out, jsonOut, wsSet, wsValue, targetSet, target, value)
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
	// A switch from outside is a person's, from a terminal.
	return recordMode(ctx, out, jsonOut, root, c, target, value, workspace.ModeSetByPerson, workspace.ModeViaOutside, nil)
}

// errPersonTurnRequired is what the in-session check returns, under the state
// lock, when niwa can't tell that the turn the call runs in was typed by a
// person.
var errPersonTurnRequired = errors.New("the turn this call runs in isn't known to be a person's")

// modeSetInSession switches the calling session's mode: the session the
// session variable names, which niwa dispatch must have mapped. --session may
// name it again, by any form niwa stop accepts; naming another session is
// refused with session-context, since a session changes only its own mode.
//
// The agent can switch its session to auto in any turn, recorded as the
// agent's. A switch to interactive goes through only in a turn a person typed
// (sessionPersonTyped, with the state ledger read under the lock the write
// takes) and is then recorded as the person's, arriving in that turn.
// Anything less certain is refused with person-turn-required, a switch to the
// mode already in force included.
func modeSetInSession(ctx context.Context, out io.Writer, jsonOut, wsSet bool, wsValue string, targetSet bool, target, value string) error {
	if targetSet && target == "" {
		return &usageRefusal{err: usageError("niwa: error: --%s needs a session", modeSessionFlag)}
	}
	if targetSet && target[0] == '-' {
		_, err := resolveSessionTarget("", modeSetCommand, target)
		return err
	}
	root, err := sessionWorkspaceRoot(modeSetCommand, modeWorkspaceFlag, wsSet, wsValue)
	if err != nil {
		return err
	}
	id, err := waitBoundSession(modeSetCommand, root)
	if err != nil {
		return err
	}
	if targetSet {
		named, err := resolveSessionTarget(root, modeSetCommand, target)
		if err != nil {
			return err
		}
		if named.SessionID != id {
			return waitRefuse(modeSetCommand, clidoc.ReasonSessionContext,
				"--%s names another session, and a session switches only its own mode; a person switches another session's mode from outside any session", modeSessionFlag)
		}
	}
	c, err := resolveDispatchedSession(root, modeSetCommand, id)
	if err != nil {
		return err
	}
	if !targetSet {
		target = id
	}
	if value == config.DispatchModeAuto {
		return recordMode(ctx, out, jsonOut, root, c, target, value, workspace.ModeSetByAgent, "", nil)
	}
	check := func() error {
		if !sessionPersonTyped(c, time.Now()) {
			return errPersonTurnRequired
		}
		return nil
	}
	return recordMode(ctx, out, jsonOut, root, c, target, value, workspace.ModeSetByPerson, workspace.ModeViaInSessionTurn, check)
}

// recordMode records value as c's mode, set by setBy arriving via, and prints
// the result. check, when given, runs under the state lock before anything
// is compared or written, and its error leaves the state file as it was. A
// switch to the mode already in force writes nothing and keeps the earlier
// setter.
func recordMode(ctx context.Context, out io.Writer, jsonOut bool, root string, c sessionCandidate, target, value, setBy, via string, check func() error) error {
	// fallback is the launch record's mode, kept for the one case the
	// returned state can't describe: a no-change switch on a session with no
	// recorded mode, where UpdateSessionState writes nothing and returns a
	// state whose Mode is nil.
	changed := false
	var fallback clidoc.ModeFact
	st, err := workspace.UpdateSessionState(ctx, root, c.SessionID, "niwa mode set", func(st *workspace.SessionState) error {
		if check != nil {
			if err := check(); err != nil {
				return err
			}
		}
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
			SetBy: setBy,
			Via:   via,
			SetAt: time.Now().UTC().Truncate(time.Second),
		}
		changed = true
		return nil
	})
	if err != nil {
		if errors.Is(err, errPersonTurnRequired) {
			return workerRefuse(modeSetCommand, target, clidoc.ReasonPersonTurnRequired,
				"a session switches itself to interactive only in a turn a person typed, and niwa can't tell that this turn is one; a person can switch it from outside any session with --%s", modeSessionFlag)
		}
		if errors.Is(err, workspace.ErrSessionStateBusy) {
			return workerRefuse(modeSetCommand, target, retaskConcurrency, "another niwa command holds the session's state lock; try again")
		}
		return workerRefuse(modeSetCommand, target, "", "the session's mode couldn't be recorded: %v", err)
	}
	fact := fallback
	if st.Mode != nil {
		fact = stateModeFact(st.Mode)
	}
	refreshActivityCheckpoint(ctx, c, os.Stderr)

	session := sessionIdentity(c)
	if jsonOut {
		return clidoc.Encode(out, modeDoc{
			Schema:      clidoc.KindMode,
			Session:     session,
			Mode:        fact.Value,
			SetBy:       fact.SetBy,
			Via:         fact.Via,
			SetAt:       fact.SetAt,
			Changed:     changed,
			Attribution: fact.Attribution,
			Unverified:  fact.Unverified,
		})
	}
	if changed {
		fmt.Fprintf(out, "niwa: session %s is now %s (%s, at %s)\n", c.SessionID, fact.Value, modeSetter(setBy, via), fact.SetAt)
	} else {
		fmt.Fprintf(out, "niwa: session %s is already %s; nothing changed (%s)\n", c.SessionID, fact.Value, modeLine(c, fact))
	}
	return nil
}

// modeSetter says who made a switch and how it arrived, for the text form.
func modeSetter(setBy, via string) string {
	switch {
	case setBy == workspace.ModeSetByAgent:
		return "set by the agent"
	case via == workspace.ModeViaInSessionTurn:
		return "set by a person, in a turn they typed"
	}
	return "set by a person, outside"
}
