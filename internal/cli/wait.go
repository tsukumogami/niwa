package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	// verbWait is the command group's name in its refusals.
	verbWait = "wait"

	waitReasonFlag    = "reason"
	waitSessionFlag   = "session"
	waitJSONFlag      = "json"
	waitWorkspaceFlag = "workspace"

	// The command names a refusal document carries.
	waitSetCommand   = "wait set"
	waitClearCommand = "wait clear"

	// waitSessionEnvDefault is the variable a Claude Code session's commands
	// find their session id in, used when the agent's launch declaration
	// names none.
	waitSessionEnvDefault = "CLAUDE_CODE_SESSION_ID"
)

// The refusal words niwa wait gives. They are reason words of niwa.refusal/v1
// and listed in docs/guides/program-results.md.
const (
	// waitUnboundSession: the session id variable is unset, malformed, or
	// names a session no dispatch mapping records.
	waitUnboundSession = clidoc.ReasonUnboundSession
	// waitHasDependants: wait set, from a session that other listed
	// sessions were dispatched by.
	waitHasDependants = clidoc.ReasonHasDependants
	// waitReasonInvalid: wait set with a reason that is empty, too long or
	// holds a character a reason can't.
	waitReasonInvalid = clidoc.ReasonReasonInvalid
)

func init() {
	rootCmd.AddCommand(newWaitCmd())
}

// newWaitCmd builds the niwa wait group. A function rather than a package
// variable so each test gets its own flags.
func newWaitCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "wait",
		Short: "Mark a session as waiting on a person, on purpose",
		Long: `Mark a dispatched session as waiting on a person, on purpose, so niwa retask
leaves it alone until the hold is lifted.

A session that can't move until a person answers runs "niwa wait set --reason
<text>". niwa retask then refuses it with held-for-person, quoting the reason
and saying how long ago the hold was set. The hold has no timer. A person
lifts it with "niwa wait clear --session <id>". The session's agent lifts its
own with "niwa wait clear", unless a person asked for the hold. Removing the
session removes the hold.

A session that other sessions were dispatched by, and that are still listed,
can't hold: it hands its question up instead.`,
		Args: cobra.NoArgs,
	}
	group.AddCommand(newWaitSetCmd(), newWaitClearCmd())
	return group
}

func newWaitSetCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "set --reason <text> [--workspace <root-or-name>] [--json]",
		Short: "Hold this session: it waits on a person, and retask leaves it alone",
		Long: `Record that this session can't move until a person answers.

Run it inside a dispatched session. The session is the one named by
CLAUDE_CODE_SESSION_ID, and it must have a session mapping written by niwa
dispatch. The hold records who set it, as niwa places the caller (never the
session the variable names), and whether the turn the call ran in was typed
by a person. The reason is at most 512 bytes of printable text, with no control
character, line break or format character. A session that other sessions were
dispatched by, and whose job entries are still listed, refuses with
has-dependants: it hands its question up instead. Setting a hold again
replaces the earlier one.

--json prints one niwa.wait/v1 document, or a niwa.refusal/v1 document on a
refusal.`,
		Args: usageArgs(cobra.NoArgs),
		RunE: runWaitSet,
	}
	cmd.Flags().String(waitReasonFlag, "", "why the session waits on a person")
	cmd.Flags().StringP(waitWorkspaceFlag, "w", "", "the workspace, by its root path or its registry name")
	cmd.Flags().Bool(waitJSONFlag, false, "print a niwa.wait/v1 document, or a niwa.refusal/v1 document on a refusal")
	cmd.SetFlagErrorFunc(usageFlagError(waitSetCommand, waitJSONFlag))
	return cmd
}

func newWaitClearCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "clear [--session <id>] [--workspace <root-or-name>] [--json]",
		Short: "Lift a hold: the session no longer waits on a person",
		Long: `Remove a session's hold.

niwa places its caller first, from its process tree, its caller key and its
controlling terminal; the session variable chooses nothing. A person at a
terminal lifts any session's hold with --session <id>. An agent session that
niwa dispatch started, identified by its caller key, lifts its own session's
hold with no flag, or with --session the hold of any session in its dispatch
subtree; naming any other session is refused with session-context. An agent
can't lift a hold a person asked for: one a person set, one set in a turn a
person typed, one that doesn't record who set it or whether a person's turn
did (every hold set before niwa kept that record), and one niwa can't read.
That is refused with person-set; ask a person to do it. An agent no caller
key identifies is refused with unbound-session, and a caller niwa can place
neither as a person nor as an agent with caller-unplaced.

Either form succeeds when there is no hold, and a person's removes one niwa
can't read.

--json prints one niwa.wait/v1 document, or a niwa.refusal/v1 document on a
refusal.`,
		Args: usageArgs(cobra.NoArgs),
		RunE: runWaitClear,
	}
	cmd.Flags().String(waitSessionFlag, "", "the id of the session whose hold to lift")
	cmd.Flags().StringP(waitWorkspaceFlag, "w", "", "the workspace, by its root path or its registry name")
	cmd.Flags().Bool(waitJSONFlag, false, "print a niwa.wait/v1 document, or a niwa.refusal/v1 document on a refusal")
	cmd.SetFlagErrorFunc(usageFlagError(waitClearCommand, waitJSONFlag))
	return cmd
}

// waitDoc is the niwa.wait/v1 document. Action is "set" or "clear". Reason and
// SetAt are the hold niwa wait set wrote. Cleared is whether niwa wait clear
// removed a hold, false when there was none.
type waitDoc struct {
	Schema    string `json:"schema"`
	Action    string `json:"action"`
	SessionID string `json:"session_id"`
	Reason    string `json:"reason,omitempty"`
	SetAt     string `json:"set_at,omitempty"`
	Cleared   *bool  `json:"cleared,omitempty"`
	// Attribution is who set the hold, for set, or who cleared it, for
	// clear, as niwa placed the caller; left out when the call recorded
	// none.
	Attribution *attribution.Attribution `json:"attribution,omitempty"`
}

// waitRefusal is a refusal by niwa wait. Word is one of the wait words, or
// empty for a refusal with none, which a document reports as failed.
type waitRefusal struct {
	command string
	word    string
	detail  string
}

func (e *waitRefusal) Error() string {
	if e.word == "" {
		return fmt.Sprintf("niwa: error: cannot %s: %s", e.command, e.detail)
	}
	return fmt.Sprintf("niwa: error: cannot %s: %s: %s", e.command, e.word, e.detail)
}

// RefusalReason is the word emitRefusalIfJSON puts in the document.
func (e *waitRefusal) RefusalReason() string { return e.word }

func waitRefuse(command, word, format string, args ...any) error {
	return &waitRefusal{command: command, word: word, detail: fmt.Sprintf(format, args...)}
}

// waitSessionEnv is the name of the variable that holds the calling session's
// id, as the Claude agent's launch declaration names it.
func waitSessionEnv() string {
	if spec, ok := enginebase.DispatchLaunchSpec(agent.AgentClaude); ok && spec.Lineage.ParentSessionEnv != "" {
		return spec.Lineage.ParentSessionEnv
	}
	return waitSessionEnvDefault
}

// waitBoundSession resolves the session niwa wait acts on from the
// environment: the session id the variable holds, which must be a session id
// niwa passes to a store path and must have a session mapping that niwa
// dispatch wrote under root. The refusal words it gives are unbound-session
// only; its text names the variable, never its value.
func waitBoundSession(command, root string) (string, error) {
	name := waitSessionEnv()
	id := os.Getenv(name)
	if id == "" {
		return "", waitRefuse(command, waitUnboundSession, "%s is unset, so niwa can't tell which session this is; run it inside a session niwa dispatched", name)
	}
	if !workspace.ValidSessionID(id) {
		return "", waitRefuse(command, waitUnboundSession, "%s doesn't hold a session id niwa can use", name)
	}
	m, err := workspace.ReadSessionMapping(root, id)
	if err != nil || m.SessionID != id || m.Origin != workspace.MappingOriginDispatch {
		return "", waitRefuse(command, waitUnboundSession, "no session mapping written by niwa dispatch records session %s in this workspace, so it isn't a dispatched session", id)
	}
	return id, nil
}

func runWaitSet(cmd *cobra.Command, _ []string) error {
	jsonOut, _ := cmd.Flags().GetBool(waitJSONFlag)
	wsValue, _ := cmd.Flags().GetString(waitWorkspaceFlag)
	wsSet := cmd.Flags().Changed(waitWorkspaceFlag)
	reason, _ := cmd.Flags().GetString(waitReasonFlag)
	out := cmd.OutOrStdout()

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	err := waitSet(ctx, out, jsonOut, wsSet, wsValue, reason)
	return emitRefusalIfJSON(jsonOut, out, waitSetCommand, map[string]string{}, err)
}

// waitSet holds the calling session for reason and prints the result.
func waitSet(ctx context.Context, out io.Writer, jsonOut, wsSet bool, wsValue, reason string) error {
	if wsSet && wsValue == "" {
		return &usageRefusal{err: usageError("niwa: error: --%s needs a workspace root or name", waitWorkspaceFlag)}
	}
	root, err := sessionWorkspaceRoot(waitSetCommand, waitWorkspaceFlag, wsSet, wsValue)
	if err != nil {
		return err
	}
	sessionID, err := waitBoundSession(waitSetCommand, root)
	if err != nil {
		return err
	}
	if err := workspace.ValidateHoldReason(reason); err != nil {
		return waitRefuse(waitSetCommand, waitReasonInvalid, "%v; give --%s a short line of plain text, at most %d bytes", err, waitReasonFlag, workspace.MaxHoldReasonBytes)
	}
	n, err := liveDependants(ctx, root, sessionID)
	if err != nil {
		return waitRefuse(waitSetCommand, "", "%v", err)
	}
	if n > 0 {
		return waitRefuse(waitSetCommand, waitHasDependants,
			"%d other session(s) that this session dispatched are still listed and depend on it. A session others depend on hands its question up to the session or person that dispatched it instead of holding",
			n)
	}
	// The session comes from the variable, since adding a hold is the safe
	// direction, but who set it comes from placing the caller, never from
	// the session the variable names.
	by := sessionCallerPlace(root)
	if by.Check(workspace.ValidSessionID) != nil {
		by = attribution.Attribution{Kind: attribution.Unknown, Evidence: evidenceUnrecordable}
	}
	// The write happens under the lock niwa wait clear holds from reading a
	// hold to removing it, so a clear never removes a hold it didn't read.
	release, err := workspace.LockHold(ctx, root, sessionID, waitSetCommand)
	if err != nil {
		if errors.Is(err, workspace.ErrSessionStateBusy) {
			return waitRefuse(waitSetCommand, retaskConcurrency, "another niwa command holds the session's state lock; try again")
		}
		return waitRefuse(waitSetCommand, "", "the hold couldn't be written: %v", err)
	}
	var hold workspace.Hold
	c, rerr := resolveSessionTarget(root, waitSetCommand, sessionID)
	if rerr == nil && by.Identified() && by.Session == sessionID {
		// The turn is read from the caller's own session, the one placement
		// found, so it is the turn this call ran in. Read without the state
		// ledger's lock order mattering: a ledger entry landing meanwhile can
		// only make a turn read as a person's here, which holds.
		hold, err = workspace.WriteHoldInTurn(root, sessionID, reason, &by, sessionPersonTyped(c, time.Now()))
	} else {
		// A caller that isn't the session the variable names didn't run in
		// that session's turn, and a session that doesn't resolve has no turn
		// to read; with no record of the turn, the hold reads as a person
		// asked for it.
		hold, err = workspace.WriteHoldBy(root, sessionID, reason, &by)
	}
	release()
	if err != nil {
		return waitRefuse(waitSetCommand, "", "the hold couldn't be written: %v", err)
	}
	refreshActivityCheckpointByID(ctx, root, sessionID, waitSetCommand, os.Stderr)
	if jsonOut {
		return clidoc.Encode(out, waitDoc{
			Schema:      clidoc.KindWait,
			Action:      "set",
			SessionID:   sessionID,
			Reason:      hold.Reason,
			SetAt:       hold.SetAt.Format(time.RFC3339),
			Attribution: hold.Attribution,
		})
	}
	fmt.Fprintf(out, "niwa: session %s is held for a person: %s\n", sessionID, strconv.Quote(hold.Reason))
	fmt.Fprintf(out, "  niwa retask refuses it until the hold is lifted; lift it with niwa wait clear\n")
	return nil
}

func runWaitClear(cmd *cobra.Command, _ []string) error {
	jsonOut, _ := cmd.Flags().GetBool(waitJSONFlag)
	wsValue, _ := cmd.Flags().GetString(waitWorkspaceFlag)
	wsSet := cmd.Flags().Changed(waitWorkspaceFlag)
	target, _ := cmd.Flags().GetString(waitSessionFlag)
	targetSet := cmd.Flags().Changed(waitSessionFlag)
	out := cmd.OutOrStdout()

	request := map[string]string{}
	if targetSet {
		request[waitSessionFlag] = target
	}
	err := waitClear(out, jsonOut, wsSet, wsValue, targetSet, target)
	return emitRefusalIfJSON(jsonOut, out, waitClearCommand, request, err)
}

// waitClear removes a session's hold and prints the result. It places the
// caller first; the session variable chooses nothing. A person lifts any
// session's hold with --session. An identified agent lifts its own session's
// hold, the one its caller key maps to, or with --session one in its dispatch
// subtree, and is refused with person-set for a hold a person asked for.
// Every other caller is refused.
func waitClear(out io.Writer, jsonOut, wsSet bool, wsValue string, targetSet bool, target string) error {
	if wsSet && wsValue == "" {
		return &usageRefusal{err: usageError("niwa: error: --%s needs a workspace root or name", waitWorkspaceFlag)}
	}
	if targetSet && !workspace.ValidSessionID(target) {
		return &usageRefusal{err: usageError("niwa: error: --%s needs a session id", waitSessionFlag)}
	}
	root, err := sessionWorkspaceRoot(waitClearCommand, waitWorkspaceFlag, wsSet, wsValue)
	if err != nil {
		return err
	}
	caller, err := placeSessionCaller(waitClearCommand, root)
	if err != nil {
		return err
	}
	sessionID := target
	if caller.IsPerson() {
		if !targetSet {
			return &usageRefusal{err: usageError("niwa: error: %s needs --%s <id> from a person", waitClearCommand, waitSessionFlag)}
		}
	} else {
		if !targetSet {
			sessionID = caller.Session
		}
		if err := inCallerSubtree(waitClearCommand, root, caller, sessionID, waitSessionFlag); err != nil {
			return err
		}
	}
	// The read, the check and the removal happen under the lock niwa wait
	// set holds while it writes, so a hold written after the check waits and
	// is kept rather than removed unread.
	release, err := workspace.LockHold(context.Background(), root, sessionID, waitClearCommand)
	if err != nil {
		if errors.Is(err, workspace.ErrSessionStateBusy) {
			return waitRefuse(waitClearCommand, retaskConcurrency, "another niwa command holds the session's state lock; try again")
		}
		return waitRefuse(waitClearCommand, "", "the hold of session %s couldn't be removed: %v", sessionID, err)
	}
	removed, err := clearHoldLocked(root, sessionID, caller)
	release()
	if err != nil {
		return err
	}
	// waitClear takes no context; the refresh's wait for the state lock is
	// bounded by its own timeout.
	refreshActivityCheckpointByID(context.Background(), root, sessionID, waitClearCommand, os.Stderr)
	if jsonOut {
		return clidoc.Encode(out, waitDoc{
			Schema:      clidoc.KindWait,
			Action:      "clear",
			SessionID:   sessionID,
			Cleared:     &removed,
			Attribution: &caller,
		})
	}
	if removed {
		fmt.Fprintf(out, "niwa: lifted the hold on session %s\n", sessionID)
	} else {
		fmt.Fprintf(out, "niwa: session %s held nothing; nothing to lift\n", sessionID)
	}
	return nil
}

// afterHoldCheck runs once clearHoldLocked has checked the hold and before it
// removes one, a seam for tests.
var afterHoldCheck = func() {}

// clearHoldLocked is wait clear's read, check and removal, run under the
// session's hold lock. A person removes any hold, an unreadable one included.
// An agent is refused with person-set for a hold niwa can't read or one a
// person asked for, and removes only the hold it read.
func clearHoldLocked(root, sessionID string, caller attribution.Attribution) (bool, error) {
	if !caller.IsPerson() {
		hold, err := workspace.ReadHold(root, sessionID)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return false, waitRefuse(waitClearCommand, clidoc.ReasonPersonSet,
				"session %s's hold can't be read, so niwa can't tell who asked for it and reads it as a person's; ask a person to lift it", sessionID)
		case hold.PersonAsked():
			return false, waitRefuse(waitClearCommand, clidoc.ReasonPersonSet,
				"a person asked for session %s's hold, or niwa has no record that one didn't, so only a person can lift it; ask a person to do it", sessionID)
		}
	}
	afterHoldCheck()
	removed, err := workspace.RemoveHold(root, sessionID)
	if err != nil {
		return false, waitRefuse(waitClearCommand, "", "the hold of session %s couldn't be removed: %v", sessionID, err)
	}
	return removed, nil
}

// liveDependants counts the sessions sessionID dispatched directly whose job
// entries Claude Code still lists. A child is any session
// callerplace.Links.NamedChildren finds: one whose mapping names sessionID as
// its parent_session_id, whatever its lineage link's source, and one whose
// lineage entry names sessionID's dispatch as parent_dispatch through a link
// callerplace.ReadLinks follows (keyed, observed, or handed when the session
// link is keyed). The second keeps a child counting after its parent is
// resumed under a new session id. This is wider than callerplace.Subtree on
// purpose: Subtree grants authority, so it follows verified links only,
// while this backs a refusal, and a child it missed would be stranded behind
// its parent's hold. A mapping whose job entry is gone no longer depends on
// anything. The listing is read only when there is a child, and one that
// can't be read is an error: niwa can't tell whether anything depends on the
// session.
func liveDependants(ctx context.Context, root, sessionID string) (int, error) {
	links, err := callerplace.ReadLinks(root)
	if err != nil {
		return 0, fmt.Errorf("the session mappings can't be read, so niwa can't tell whether other sessions depend on this one (%v)", err)
	}
	children := links.NamedChildren(sessionID)
	if len(children) == 0 {
		return 0, nil
	}
	cc := newClaudeCalls(root)
	defer cc.Close()
	rows, err := removalpass.ListClaudeSessionsFunc(removalpass.WithClaudeCalls(ctx, cc))
	if err != nil {
		return 0, fmt.Errorf("Claude Code's sessions couldn't be listed, so niwa can't tell whether the sessions this one dispatched are still there (%v)", err)
	}
	n := 0
	for _, id := range children {
		if _, ok := findSessionRow(rows, id); ok {
			n++
		}
	}
	return n, nil
}
