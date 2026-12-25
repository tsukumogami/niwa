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
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/sessionlist"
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

niwa places its caller first, from its process tree, its caller key and its
controlling terminal; the session variable chooses nothing.

A person at a terminal names the session with --session, the way niwa stop's
target does: its instance name or path, session id, session name, short id or
dispatch id, in the workspace --workspace names or the working directory's.
Only a session niwa dispatch started has a mode; any other is refused with
not-dispatched. The switch is recorded as set by a person, via outside.

An agent session that niwa dispatch started, identified by its caller key,
switches its own session, or with --session any session in its dispatch
subtree: the sessions it dispatched, the ones they dispatched, and so on.
Naming any other session is refused with session-context. The switch is
recorded as set by the agent, under its own session, and via in-session-turn
when the agent switches its own session in a turn a person typed that no
retask, watch continuation, resume or observe entry in the session's state
ledger claims. An agent can't switch a session to auto off an interactive
mode a person asked for: one a person set, one an agent set in a person's
turn, or a dispatch mode whose dispatcher isn't recorded as an identified
agent. That is refused with person-set; ask a person to do it. An agent no
caller key identifies is refused with unbound-session, and a caller niwa can
place neither as a person nor as an agent with caller-unplaced.

A switch to the mode already in force changes nothing and reports changed
false, keeping who set it and when. The mode is kept in the session's state
record in the launch store, 0600 in a 0700 directory; a record niwa can't read
is set aside as <id>.json.unreadable and replaced. The read and the write
happen under the record's lock, and a lock not taken within five seconds is
refused with concurrency. The session isn't woken and nothing is added to its
transcript.

A workspace with a mode command, [session.answers.mode], has it asked once
after the record is read or written, so the store behind it learns of the
switch now and not at niwa's next question. That includes a switch that
changed nothing, so running the same one again retries. A command that can't
answer is one warning on standard error; the switch stands and the exit code
is the same. An agent's switch leaves out a command whose table lists env or
secrets, since the command would run with values the agent may not hold.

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

// sessionCallerPlace places the caller of niwa mode set and niwa wait for the
// workspace at root. A variable so tests can fix the placement.
var sessionCallerPlace = func(root string) attribution.Attribution { return callerplace.Place(root) }

// The refusals every caller that isn't a person or an identified agent gets
// from niwa mode set and niwa wait clear. Addressed to an agent, they tell it
// to ask a person, and never describe how a caller is placed as one.
const (
	callerUnplacedDetail = "niwa can't tell who is calling, so it changes nothing for this caller; ask a person to do it"
	unboundSessionDetail = "this call runs in an agent session niwa can't identify (no caller key matches a session niwa dispatch started in this workspace), so it acts on no session; dispatch the session again so it carries a key, or ask a person to do it"
	outsideSubtreeDetail = "--%s names a session outside the ones this session dispatched, directly or through the sessions it dispatched, so it can't act on it; ask a person to do it"
	evidenceUnrecordable = "placement could not be recorded"
)

// placeSessionCaller places the caller and refuses every placement that acts
// on nothing: unknown with caller-unplaced, and an agent no caller key
// identified with unbound-session. What it returns is a person or an
// identified agent, and can stand in a record.
func placeSessionCaller(command, root string) (attribution.Attribution, error) {
	a := sessionCallerPlace(root)
	switch {
	case a.Kind == attribution.Person:
	case a.Identified():
	case a.Kind == attribution.Agent:
		return a, waitRefuse(command, clidoc.ReasonUnboundSession, unboundSessionDetail)
	default:
		return a, waitRefuse(command, clidoc.ReasonCallerUnplaced, callerUnplacedDetail)
	}
	if a.Check(workspace.ValidSessionID) != nil {
		if a.Kind == attribution.Person {
			// A person whose evidence can't stand in a record is still a
			// person; the record says niwa couldn't keep the phrase.
			a.Evidence = evidenceUnrecordable
		} else {
			return a, waitRefuse(command, clidoc.ReasonUnboundSession, unboundSessionDetail)
		}
	}
	return a, nil
}

// callerSubtree is the subtree read inCallerSubtree makes, a seam for tests.
var callerSubtree = callerplace.Subtree

// inCallerSubtree refuses with session-context a target outside the dispatch
// subtree of the identified agent caller: its own session and every session
// it dispatched through a verified link, and theirs.
func inCallerSubtree(command, root string, caller attribution.Attribution, target, flag string) error {
	if target == caller.Session {
		return nil
	}
	sub, err := callerSubtree(root, caller.Session)
	if err != nil {
		// The lineage can't be read, so niwa can't tell whether the target is
		// in the caller's subtree.
		return waitRefuse(command, retaskStateUnknown, "niwa can't tell whether session %s is in this session's dispatch subtree: %v", target, err)
	}
	if !sub[target] {
		return waitRefuse(command, clidoc.ReasonSessionContext, outsideSubtreeDetail, flag)
	}
	return nil
}

// modeSet switches the mode of a dispatched session to value and prints the
// result. It places the caller first. A person names any dispatched session
// with --session, and the change is recorded as theirs, via outside. An
// identified agent acts on its own session, or with --session on any in its
// dispatch subtree, recorded as the agent's. Every other caller is refused.
// The session variable chooses nothing.
func modeSet(ctx context.Context, out io.Writer, jsonOut, wsSet bool, wsValue string, targetSet bool, target, value string) error {
	if value != config.DispatchModeInteractive && value != config.DispatchModeAuto {
		return &usageRefusal{err: usageError("niwa: error: %s takes interactive or auto", modeSetCommand)}
	}
	if wsSet && wsValue == "" {
		return &usageRefusal{err: usageError("niwa: error: --%s needs a workspace root or name", modeWorkspaceFlag)}
	}
	if targetSet && target == "" {
		return &usageRefusal{err: usageError("niwa: error: --%s needs a session", modeSessionFlag)}
	}
	// A target that reads as a flag is refused before any workspace is
	// resolved. resolveSessionTarget makes that refusal from the name alone,
	// so it needs no root here.
	if targetSet && target[0] == '-' {
		_, err := resolveSessionTarget("", modeSetCommand, target)
		return err
	}
	root, err := sessionWorkspaceRoot(modeSetCommand, modeWorkspaceFlag, wsSet, wsValue)
	if err != nil {
		return err
	}
	caller, err := placeSessionCaller(modeSetCommand, root)
	if err != nil {
		return err
	}
	if caller.IsPerson() {
		if !targetSet {
			return &usageRefusal{err: usageError("niwa: error: %s needs --%s <target> from a person", modeSetCommand, modeSessionFlag)}
		}
		c, err := resolveDispatchedSession(root, modeSetCommand, target)
		if err != nil {
			return err
		}
		return recordMode(ctx, out, jsonOut, root, c, target, value, caller, false)
	}
	if !targetSet {
		target = caller.Session
	}
	c, err := resolveDispatchedSession(root, modeSetCommand, target)
	if err != nil {
		return err
	}
	if err := inCallerSubtree(modeSetCommand, root, caller, c.SessionID, modeSessionFlag); err != nil {
		return err
	}
	return recordMode(ctx, out, jsonOut, root, c, target, value, caller, c.SessionID == caller.Session)
}

// errPersonSet is what recordMode's update returns, under the state lock, when
// an agent tries to switch a session off an interactive mode a person asked
// for.
var errPersonSet = errors.New("a person asked for the mode in force")

// modePersonAsked reports whether the mode in force, the state record's fact
// m or, with none, the launch record's dispatch mode, reads as one a person
// asked for, which only a person may switch to auto. Only a mode an
// identified agent set outside a person's turn, or a dispatch mode whose
// dispatcher the launch record names as an identified agent, reads
// otherwise. A person's fact, verified or not, an in-session-turn change, and
// a dispatch mode with no dispatcher, an unknown one or an agent no key
// identified, all read as a person's: each may predate the record or have
// lost it, and reading it as a person's holds.
func modePersonAsked(m *workspace.ModeFact, launch *workspace.LaunchRecord) bool {
	if m != nil {
		return m.SetBy != workspace.ModeSetByAgent || m.Via == workspace.ModeViaInSessionTurn ||
			m.Attribution == nil || !m.Attribution.Identified()
	}
	if launch == nil || launch.Attribution == nil {
		return true
	}
	return !launch.Attribution.Identified()
}

// recordMode records value as c's mode, set by the placed caller by, and
// prints the result. Under the state lock it reads the mode in force: a
// switch to it writes nothing and keeps the earlier setter, and an agent's
// switch to auto off a mode a person asked for is refused with person-set,
// leaving the state file as it was. A person's change arrives via outside. An
// agent's change to its own session (own) arrives via in-session-turn when
// the turn the call runs in is a person's and no ledger entry claims it.
func recordMode(ctx context.Context, out io.Writer, jsonOut bool, root string, c sessionlist.Candidate, target, value string, by attribution.Attribution, own bool) error {
	// fallback is the launch record's mode, kept for the one case the
	// returned state can't describe: a no-change switch on a session with no
	// recorded mode, where UpdateSessionState writes nothing and returns a
	// state whose Mode is nil.
	changed := false
	var fallback clidoc.ModeFact
	setBy, via := workspace.ModeSetByPerson, workspace.ModeViaOutside
	if !by.IsPerson() {
		setBy, via = workspace.ModeSetByAgent, ""
	}
	st, err := workspace.UpdateSessionState(ctx, root, c.SessionID, "niwa mode set", func(st *workspace.SessionState) error {
		current := sessionlist.LaunchModeFact(c.Launch).Value
		if st.Mode != nil {
			current = st.Mode.Value
		}
		if current == value {
			if st.Mode == nil {
				fallback = sessionlist.LaunchModeFact(c.Launch)
			}
			return workspace.ErrSessionStateNoChange
		}
		if !by.IsPerson() {
			if value == config.DispatchModeAuto && modePersonAsked(st.Mode, c.Launch) {
				return errPersonSet
			}
			if own && sessionPersonTyped(c, time.Now()) {
				via = workspace.ModeViaInSessionTurn
			}
		}
		recorded := by
		st.Mode = &workspace.ModeFact{
			Value:       value,
			SetBy:       setBy,
			Via:         via,
			SetAt:       time.Now().UTC().Truncate(time.Second),
			Attribution: &recorded,
		}
		changed = true
		return nil
	})
	if err != nil {
		if errors.Is(err, errPersonSet) {
			return workerRefuse(modeSetCommand, target, clidoc.ReasonPersonSet,
				"a person asked for this session's interactive mode, so only a person can switch it to auto; ask a person to do it")
		}
		if errors.Is(err, workspace.ErrSessionStateBusy) {
			return workerRefuse(modeSetCommand, target, retaskConcurrency, "another niwa command holds the session's state lock; try again")
		}
		return workerRefuse(modeSetCommand, target, "", "the session's mode couldn't be recorded: %v", err)
	}
	fact := fallback
	if st.Mode != nil {
		fact = sessionlist.StateModeFact(st.Mode)
	}
	refreshActivityCheckpoint(ctx, c, os.Stderr)

	// Asked last, so a slow command holds up neither the record nor its output.
	defer tellModeCommand(c, by, os.Stderr)

	session := sessionlist.Identity(c)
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
		fmt.Fprintf(out, "niwa: session %s is now %s (%s, at %s)\n", c.SessionID, fact.Value, modeSetter(setBy, via, by), fact.SetAt)
	} else {
		fmt.Fprintf(out, "niwa: session %s is already %s; nothing changed (%s)\n", c.SessionID, fact.Value, modeLine(c, fact))
	}
	return nil
}

// modeSetter says who made a switch and how it arrived, for the text form.
func modeSetter(setBy, via string, by attribution.Attribution) string {
	if setBy == workspace.ModeSetByAgent {
		line := "set by agent " + by.Session
		if via == workspace.ModeViaInSessionTurn {
			line += ", in a turn a person typed"
		}
		return line
	}
	return "set by a person, outside"
}
