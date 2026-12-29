package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/shellword"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	authorityChangeCommand = "authority change"

	authorityChangeSessionFlag   = "session"
	authorityChangeAddFlag       = "add"
	authorityChangeRemoveFlag    = "remove"
	authorityChangeAddPassOnFlag = "add-pass-on"
	authorityChangeRmPassOnFlag  = "remove-pass-on"
	authorityChangeLevelFlag     = "level"
	authorityChangeReasonFlag    = "reason"
	authorityChangeWorkspaceFlag = "workspace"
	authorityChangeJSONFlag      = "json"
)

// The notice states a niwa.authority.change/v1 document reports.
const (
	noticeStateDelivered = "delivered"
	noticeStatePending   = "pending"
	noticeStateNone      = "none"
)

func init() {
	authorityCmd.AddCommand(newAuthorityChangeCmd())
}

// newAuthorityChangeCmd builds `niwa authority change`. Each call returns a
// command with its own flag state, so a test can run it more than once.
func newAuthorityChangeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "change --session <target> [--add <authority,...>] [--remove <authority,...>] [--add-pass-on <authority,...>] [--remove-pass-on <authority,...>] [--level <level>] [--reason <text>] [--workspace <root-or-name>] [--json]",
		Short: "Change a running dispatched session's authority and tell it",
		Long: `Add or remove authorities, or move the level, of a dispatched session while
it runs, and tell the session in its own transcript.

--session names the session the way niwa stop's target does: its instance
name or path, session id, session name, short id or dispatch id, in the
workspace --workspace names or the working directory's. Only a session niwa
dispatch started has an authority record; any other is refused with
not-dispatched. --add and --remove each take an authority name, or a comma
list of them, and may be given more than once; --level takes autonomous,
supervised or strict. --add-pass-on and --remove-pass-on take authorities the
same way and give or take away the pass-on right: the right to grant an
authority to the sessions this session dispatches, without holding it. At
least one of the five is required, and naming one authority both to add and
to remove (or both to --add-pass-on and to --remove-pass-on) is a usage
error. --reason is one line of at most 200 characters, shown to the session
as the changer's words.

The pass-on right counts only as the workspace root's copy of the record
carries it, and it is read live: taking it away reaches every session this
one dispatched with the authority on that session's next read, with nothing
written to it.

A removal holds against every source: the --grant the session was dispatched
with, a role, the root share or an earlier change. A later config edit that
gives the authority to another role the session holds doesn't bring it back;
only a later --add does. A removal stops the session's next guarded call. It
doesn't cancel an action the session already started, such as an auto-merge
already enabled or a release workflow already dispatched.

A change is the person's unless niwa detects an agent session behind it, from
the caller's environment or the processes above it, so a scheduled job, an app
or a script with no terminal changes a grant as the person does. What niwa
can't tell counts as the person's, and the history entry then says when there
was no terminal, which program asked and which process couldn't be read. A
person may change any dispatched session. A dispatched session its caller key
identifies may change only the sessions it dispatched itself: changing itself
is refused with self-change, and any other session (a grandchild, a sibling's
child, a session a person started) with not-dispatcher, read from the target's
record at the workspace root. An agent session niwa can't match to one it
dispatched in this workspace is refused with caller-unplaced. Only a person
gives the pass-on right: a session running --add-pass-on is refused with
person-only, after self-change and not-dispatcher. --remove-pass-on keeps
the removal rule, so a session may take the right away from a session it
dispatched.

An addition, or a move to a wider level, is held to three bounds, checked in
this order: the workspace's grant and level ceilings (past-ceiling), what a
dispatcher making the change holds and its level (past-changer), and what the
target's dispatcher holds and its level, or the root share for a session no
other session dispatched (past-dispatcher). An authority the changer or the
target's dispatcher may pass on to the target without holding it counts as
one it may give: a carrier may add it to a session it dispatched, and a
person may add it to a carrier's child. Such an addition is recorded with a
pass-on source and held only while the dispatcher still passes it on, as if
the dispatcher had granted it at dispatch. A pass-on right given is held
to the grant ceiling (past-ceiling) and to what the target's dispatcher
holds itself, never what it only passes on, or the root share
(past-dispatcher). A removal, a right taken away and a move to a narrower
level are never bounded. A request that changes nothing is
answered "no change" before any bound is read. A refusal writes nothing and
wakes nothing.

The change is written to both copies of the session's authority record, the
workspace root's first and the instance's second, with one history entry
saying who made it and when; niwa authority show lists the history. A request
where every addition is already held, every removal already not held and the
level already the one asked for changes nothing, prints "no change", records
nothing and wakes nothing. The change applies at once: niwa authority check
reads it on its next call.

When the root copy is written and the instance's copy can't be, the change
still stands and the session is still told, and a line says the instance copy
wasn't written. niwa authority check and the gate read the instance copy, so
until it is written they answer from the old authority. Running the same
command again changes nothing in the root copy and writes the root copy over
the stale instance copy, printing "instance copy repaired".

The session is then told: niwa stops it if it is idle or waiting on a person,
and wakes it with a notice of the change, as niwa retask would, in the same
session. "notice delivered" means it was told. "notice pending: <word>" means
it couldn't be told now (busy, held for a person, another retask state word,
or stopped-on-purpose, release-unknown or stop-note-unreadable for a session
niwa stop stopped, or may have stopped, which the change leaves down);
the change stands, standard error says why the session wasn't told, and the
session's next niwa wake (niwa retask, a niwa watch or observer wake, or niwa
resume) carries one notice of every pending change, in order, ahead of its
prompt. The end of a busy session's turn doesn't tell it by itself; niwa
retask --interrupt tells it at once, when it has a process whose turn can be
stopped. Each change is told once.

--json prints one niwa.authority.change/v1 document, or a niwa.refusal/v1
document on a refusal.

Exit codes: 0 changed and told, or nothing to change; 9 changed, but the
notice is pending; 1 a refusal, nothing changed; 2 usage.`,
		Args: usageArgs(cobra.NoArgs),
		RunE: runAuthorityChange,
	}
	cmd.Flags().String(authorityChangeSessionFlag, "", "the session whose authority to change")
	cmd.Flags().StringArray(authorityChangeAddFlag, nil, "an authority to add, or a comma list of them; repeatable")
	cmd.Flags().StringArray(authorityChangeRemoveFlag, nil, "an authority to remove, or a comma list of them; repeatable")
	cmd.Flags().StringArray(authorityChangeAddPassOnFlag, nil, "an authority the session may grant to the sessions it dispatches without holding it, or a comma list of them; repeatable")
	cmd.Flags().StringArray(authorityChangeRmPassOnFlag, nil, "an authority whose pass-on right to take away, or a comma list of them; repeatable")
	cmd.Flags().String(authorityChangeLevelFlag, "", "the level to move the session to: autonomous, supervised or strict")
	cmd.Flags().String(authorityChangeReasonFlag, "", "why, in one line the session is shown")
	cmd.Flags().StringP(authorityChangeWorkspaceFlag, "w", "", "the workspace, by its root path or its registry name")
	cmd.Flags().Bool(authorityChangeJSONFlag, false, "print a niwa.authority.change/v1 document, or a niwa.refusal/v1 document on a refusal")
	cmd.SetFlagErrorFunc(usageFlagError(authorityChangeCommand, authorityChangeJSONFlag))
	return cmd
}

// authorityChangeDoc is the niwa.authority.change/v1 document.
type authorityChangeDoc struct {
	Schema     string         `json:"schema"`
	Session    clidoc.Session `json:"session"`
	DispatchID string         `json:"dispatch_id"`
	// Changed and Entry are null when the call changed nothing.
	Changed *authorityChangedDoc `json:"changed"`
	// Entry is the history entry the call appended, as the record holds it.
	Entry  json.RawMessage `json:"entry"`
	Notice noticeDoc       `json:"notice"`
	// InstanceCopy is left out when the instance's copy of the record was
	// written, or already matched the root copy.
	InstanceCopy *instanceCopyDoc `json:"instance_copy,omitempty"`
}

// instanceCopyDoc is what became of the instance's copy of the record when
// it didn't simply take the write: unwritten, with the problem, or repaired
// from the root copy by a call that changed nothing.
type instanceCopyDoc struct {
	State   string `json:"state"`
	Problem string `json:"problem,omitempty"`
}

const (
	instanceCopyUnwritten = "unwritten"
	instanceCopyRepaired  = "repaired"
)

// repairAuthorityInstanceCopyFunc is the repair a call that changed nothing
// runs, a variable so a test can fail it.
var repairAuthorityInstanceCopyFunc = workspace.RepairAuthorityInstanceCopy

// repairInstanceCopy puts the instance's copy of the record back in step
// with the root copy, for a call that changed nothing. Unwritten when the
// write fails or the record's lock is busy; nil when the two already
// matched or the root copy can't be used (the change path reports
// a record it can't use itself).
func repairInstanceCopy(root, instancePath, dispatchID string) *instanceCopyDoc {
	repaired, err := repairAuthorityInstanceCopyFunc(root, instancePath, dispatchID)
	var instanceErr *workspace.InstanceCopyError
	switch {
	case errors.As(err, &instanceErr):
		return &instanceCopyDoc{State: instanceCopyUnwritten, Problem: instanceErr.Err.Error()}
	case err == nil && repaired:
		return &instanceCopyDoc{State: instanceCopyRepaired}
	case errors.Is(err, workspace.ErrAuthorityRecordBusy):
		// Whether the copies differ is unknown, so the retry says the
		// repair didn't run rather than passing as a plain no change.
		return &instanceCopyDoc{State: instanceCopyUnwritten, Problem: "another niwa command held the record's lock past the wait, so the instance copy wasn't checked"}
	}
	return nil
}

// printInstanceCopy writes the text form's line for an instance copy that
// didn't simply take the write.
func printInstanceCopy(out io.Writer, d *instanceCopyDoc) {
	if d == nil {
		return
	}
	if d.State == instanceCopyRepaired {
		fmt.Fprintln(out, "instance copy repaired from the workspace root's copy")
		return
	}
	fmt.Fprintf(out, "instance copy not written (%s); the change stands in the workspace root's copy, but niwa authority check and the gate read the instance copy until it is written: run the command again to repair it\n", d.Problem)
}

type authorityChangedDoc struct {
	Added   []string `json:"added"`
	Removed []string `json:"removed"`
	// PassOnAdded and PassOnRemoved are left out when the change gave or
	// took away no pass-on right.
	PassOnAdded   []string `json:"pass_on_added,omitempty"`
	PassOnRemoved []string `json:"pass_on_removed,omitempty"`
	// LevelFrom and LevelTo are left out when the level didn't move.
	LevelFrom string `json:"level_from,omitempty"`
	LevelTo   string `json:"level_to,omitempty"`
}

// removalNote is the line a change that removes an authority prints: taking
// an authority away stops the session's next guarded call, nothing earlier.
const removalNote = "a removal stops the session's next guarded call; it doesn't cancel an action the session already started, such as an auto-merge already enabled or a release workflow already dispatched"

// noticeDoc is whether the session was told: delivered, pending with the
// word that kept it from being told, or none when nothing changed.
type noticeDoc struct {
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

// authorityChangeNow is the time a change is recorded at, a variable so a
// test can fix it.
var authorityChangeNow = time.Now

// authorityChangeWake tells the session of the change through the retask
// core and returns the view it woke, a variable so a test can replace the
// wake.
var authorityChangeWake = func(ctx context.Context, root, sessionID string) (workerView, error) {
	v, err := resolveRetaskTarget(root, sessionID)
	if err != nil {
		return v, err
	}
	_, err = retaskCore(ctx, v, retaskCaller{Kind: retaskCallerAuthorityChange, Target: sessionID})
	return v, err
}

func runAuthorityChange(cmd *cobra.Command, _ []string) error {
	jsonOut, _ := cmd.Flags().GetBool(authorityChangeJSONFlag)
	out := cmd.OutOrStdout()
	request := map[string]string{}
	target, _ := cmd.Flags().GetString(authorityChangeSessionFlag)
	if cmd.Flags().Changed(authorityChangeSessionFlag) {
		request[authorityChangeSessionFlag] = target
	}
	var flags authorityChangeFlags
	flags.adds, _ = cmd.Flags().GetStringArray(authorityChangeAddFlag)
	if len(flags.adds) > 0 {
		request[authorityChangeAddFlag] = fmt.Sprint(flags.adds)
	}
	flags.removes, _ = cmd.Flags().GetStringArray(authorityChangeRemoveFlag)
	if len(flags.removes) > 0 {
		request[authorityChangeRemoveFlag] = fmt.Sprint(flags.removes)
	}
	flags.addPassOn, _ = cmd.Flags().GetStringArray(authorityChangeAddPassOnFlag)
	if len(flags.addPassOn) > 0 {
		request[authorityChangeAddPassOnFlag] = fmt.Sprint(flags.addPassOn)
	}
	flags.removePassOn, _ = cmd.Flags().GetStringArray(authorityChangeRmPassOnFlag)
	if len(flags.removePassOn) > 0 {
		request[authorityChangeRmPassOnFlag] = fmt.Sprint(flags.removePassOn)
	}
	flags.level, _ = cmd.Flags().GetString(authorityChangeLevelFlag)
	flags.levelSet = cmd.Flags().Changed(authorityChangeLevelFlag)
	if flags.levelSet {
		request[authorityChangeLevelFlag] = flags.level
	}
	wsValue, _ := cmd.Flags().GetString(authorityChangeWorkspaceFlag)
	wsSet := cmd.Flags().Changed(authorityChangeWorkspaceFlag)
	if wsSet {
		request[authorityChangeWorkspaceFlag] = wsValue
	}
	flags.reason, _ = cmd.Flags().GetString(authorityChangeReasonFlag)
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	err := authorityChange(ctx, out, cmd.ErrOrStderr(), jsonOut, cmd.Flags().Changed(authorityChangeSessionFlag), target, flags, wsSet, wsValue)
	// A change whose notice is pending isn't a refusal: the result is
	// already printed, and the run exits 9.
	var pending *exitCodeError
	if errors.As(err, &pending) && pending.code == clidoc.ExitNoticePending {
		return err
	}
	return emitRefusalIfJSON(jsonOut, out, authorityChangeCommand, request, err)
}

// authorityChangeFlags is what the command line asks to change, as given.
type authorityChangeFlags struct {
	adds, removes           []string
	addPassOn, removePassOn []string
	level                   string
	levelSet                bool
	reason                  string
}

func authorityChange(ctx context.Context, out, stderr io.Writer, jsonOut, targetSet bool, target string, flags authorityChangeFlags, wsSet bool, wsValue string) error {
	req, err := parseAuthorityChangeFlags(targetSet, target, flags, wsSet, wsValue)
	if err != nil {
		return err
	}
	// A target that reads as a flag is refused before any workspace is
	// resolved, as niwa mode set does.
	if target[0] == '-' {
		_, err := resolveSessionTarget("", authorityChangeCommand, target)
		return err
	}
	root, err := sessionWorkspaceRoot(authorityChangeCommand, authorityChangeWorkspaceFlag, wsSet, wsValue)
	if err != nil {
		return err
	}
	c, err := resolveDispatchedSession(root, authorityChangeCommand, target)
	if err != nil {
		return err
	}
	if !authority.ValidDispatchID(c.DispatchID) || c.InstancePath == "" {
		return waitRefuse(authorityChangeCommand, clidoc.ReasonTargetUnusable,
			"the session's records name no dispatch id or instance niwa can use, so it has no authority record to change")
	}

	// The change is a person's unless an agent session was detected behind
	// it. A person may change any dispatched session, and a dispatched
	// session its caller key identifies may change its own direct children;
	// an agent niwa can't identify is refused before any write and any wake.
	var by authority.Actor
	var changer *authorityChanger
	found := authorityChangeCaller(root)
	a := callerplace.WhoseAct(found)
	switch {
	case a.IsPerson():
		by = personActor(found, a.Evidence)
	case a.Identified():
		changer = &authorityChanger{sessionID: a.Session}
		if m, merr := workspace.ReadSessionMapping(root, a.Session); merr == nil && m.Origin == workspace.MappingOriginDispatch && authority.ValidDispatchID(m.DispatchID) {
			changer.dispatchID = m.DispatchID
		}
		by = authority.Actor{Kind: authority.ActorSession, SessionID: changer.sessionID, DispatchID: changer.dispatchID, Via: authority.ViaCallerKey}
	default:
		return waitRefuse(authorityChangeCommand, clidoc.ReasonCallerUnplaced,
			"an agent session asked for this change, and niwa can't match that session to one it dispatched in this workspace, so nothing changed; a person can make the change from outside any agent session")
	}

	// The policy is read as it stands, so a removal of an authority a role
	// gained since dispatch withholds it rather than reading as no change,
	// and the bounds are the ceilings in force now. A policy that can't be
	// read leaves the no-op test to the recorded grant and refuses any
	// change a bound would have to hold.
	policy, _, perr := loadAuthorityPolicy(root)
	grants := authcheck.GrantResolver{Root: root, Policy: policy}
	var entry authority.HistoryEntry
	err = workspace.RewriteAuthorityRecord(root, c.InstancePath, c.DispatchID, func(rec *authority.Record) error {
		// The session was resolved before the lock was taken, and another one
		// can have been given the instance since.
		if err := checkRecordSession(root, c); err != nil {
			return err
		}
		// Every check that reads the target's record reads the copy at
		// the workspace root, under its lock: the copy in the target's
		// instance is one the target could edit.
		if err := changer.checkTarget(c.SessionID, *rec); err != nil {
			return err
		}
		// Only a person gives the pass-on right. A session asking is
		// refused after the caller checks above and before any bound, and
		// before the no-change test, so a request for a right the target
		// already carries is refused the same way.
		if changer != nil && len(req.AddPassOn) > 0 {
			return waitRefuse(authorityChangeCommand, clidoc.ReasonPersonOnly,
				"a session asked to give the pass-on right, which only a person gives, so nothing changed")
		}
		r := req
		if perr == nil {
			r.Held = authority.HeldAuthorities(grants.Grant(*rec))
		}
		added, removed, move := authority.Delta(*rec, r)
		passAdded, passRemoved := authority.PassOnDelta(*rec, r)
		if len(added) == 0 && len(removed) == 0 && move == nil && len(passAdded) == 0 && len(passRemoved) == 0 {
			return authority.ErrNoChange
		}
		if len(added) > 0 || (move != nil && move.To < move.From) || len(passAdded) > 0 {
			if perr != nil {
				return waitRefuse(authorityChangeCommand, clidoc.ReasonConfigUnreadable,
					"the workspace's authority policy can't be read (%v), so an addition, a pass-on right or a wider level can't be held to its ceiling; nothing changed", perr)
			}
			bounds := changeBounds(grants, changer, *rec)
			if err := authority.CheckBounds(added, move, passAdded, bounds); err != nil {
				return boundRefusal(err)
			}
			// An addition the target's dispatchers allow only through
			// the pass-on right is recorded with a pass-on source, so it
			// is held only while they still allow it, as at dispatch.
			r.AddSources = authority.AdditionSources(added, bounds.Dispatcher)
		}
		var aerr error
		entry, aerr = authority.Apply(rec, r, authorityChangeNow(), by)
		return aerr
	})
	var refused *waitRefusal
	if errors.As(err, &refused) {
		return err
	}
	doc := authorityChangeDoc{
		Schema:     clidoc.KindAuthorityChange,
		Session:    sessionlist.Identity(c),
		DispatchID: c.DispatchID,
		Entry:      json.RawMessage("null"),
	}
	// The root copy is written first, so a failed instance write leaves the
	// change standing where every later rewrite, wake and resume reads it.
	// Reporting it as no change would let a target that can break its own
	// instance copy turn a removal into a silent one, so it stands, the
	// session is woken, and the failure is named.
	var instanceErr *workspace.InstanceCopyError
	if errors.As(err, &instanceErr) {
		doc.InstanceCopy = &instanceCopyDoc{State: instanceCopyUnwritten, Problem: instanceErr.Err.Error()}
		err = nil
	}
	switch {
	case errors.Is(err, authority.ErrNoChange):
		// A request that changes nothing may follow a change whose
		// instance write failed: the root copy already holds it, and the
		// instance copy is put right here, so the retry isn't a silent
		// no-op over a stale copy.
		doc.InstanceCopy = repairInstanceCopy(root, c.InstancePath, c.DispatchID)
		doc.Notice = noticeDoc{State: noticeStateNone}
		if jsonOut {
			return clidoc.Encode(out, doc)
		}
		fmt.Fprintln(out, "no change")
		printInstanceCopy(out, doc.InstanceCopy)
		return nil
	case errors.Is(err, workspace.ErrAuthorityRecordBusy):
		return waitRefuse(authorityChangeCommand, retaskConcurrency,
			"another niwa command held the session's authority record past the wait, so nothing changed; try again")
	case err != nil:
		return waitRefuse(authorityChangeCommand, clidoc.ReasonTargetUnusable,
			"the session's authority record can't be changed (%s), so nothing changed", authorityRecordProblem(err))
	}

	added, removed := authorityNameList(entry.Added), authorityNameList(entry.Removed)
	doc.Changed = &authorityChangedDoc{Added: added, Removed: removed}
	if len(entry.PassOnAdded) > 0 {
		doc.Changed.PassOnAdded = authorityNameList(entry.PassOnAdded)
	}
	if len(entry.PassOnRemoved) > 0 {
		doc.Changed.PassOnRemoved = authorityNameList(entry.PassOnRemoved)
	}
	if entry.Level != nil {
		doc.Changed.LevelFrom, doc.Changed.LevelTo = entry.Level.From.String(), entry.Level.To.String()
	}
	if raw, merr := entry.MarshalJSON(); merr == nil {
		doc.Entry = raw
	}
	if !jsonOut {
		for _, x := range added {
			fmt.Fprintf(out, "added %s\n", x)
		}
		for _, x := range removed {
			fmt.Fprintf(out, "removed %s\n", x)
		}
		for _, x := range doc.Changed.PassOnAdded {
			fmt.Fprintf(out, "pass-on added %s\n", x)
		}
		for _, x := range doc.Changed.PassOnRemoved {
			fmt.Fprintf(out, "pass-on removed %s\n", x)
		}
		if entry.Level != nil {
			fmt.Fprintf(out, "level %s -> %s\n", entry.Level.From, entry.Level.To)
		}
		if len(removed) > 0 {
			fmt.Fprintln(out, removalNote)
		}
		printInstanceCopy(out, doc.InstanceCopy)
	}

	// The change stands from here on, whatever the wake does: a session not
	// told now is told by the next wake that carries the notice.
	v, werr := authorityChangeWake(ctx, root, c.SessionID)
	var wr *workerRefusal
	switch {
	case werr == nil:
		doc.Notice = noticeDoc{State: noticeStateDelivered}
		refreshActivityCheckpointAs(ctx, v.Root, v.SessionID, v.running(), authorityChangeCommand, stderr)
	case errors.As(werr, &wr) && wr.State == retaskNoticeDelivered:
		// Another wake told the session first; it has heard of this change.
		doc.Notice = noticeDoc{State: noticeStateDelivered}
	default:
		word, _ := pendingNoticeReason(werr)
		doc.Notice = noticeDoc{State: noticeStatePending, Reason: word}
	}
	if jsonOut {
		if err := clidoc.Encode(out, doc); err != nil {
			return err
		}
	} else if doc.Notice.State == noticeStateDelivered {
		fmt.Fprintln(out, "notice delivered")
	} else {
		fmt.Fprintf(out, "notice pending: %s\n", doc.Notice.Reason)
	}
	if doc.Notice.State == noticeStatePending {
		return noticePendingExit(c.SessionID, werr)
	}
	return nil
}

// pendingNoticeReason is why the wake couldn't tell the session: its refusal
// word and the text beside it. A standing niwa stop's word is kept as the core
// gave it. niwa retask never refuses with one, so it isn't among the refusal
// document's reason words, and refusalReasonAndDetail turns it into failed.
func pendingNoticeReason(werr error) (word, detail string) {
	word, detail = refusalReasonAndDetail(werr)
	var wr *workerRefusal
	if errors.As(werr, &wr) && standingStopWord(wr.State) {
		word = wr.State
	}
	return word, detail
}

// noticePendingExit is the clidoc.ExitNoticePending (9) error for a change
// whose session the wake couldn't tell, apart from 0 (changed and told, or
// nothing to change) and 1 (a refusal, nothing changed). Its one line for
// standard error says the change stands, why the session wasn't told, and
// what tells it. It names --interrupt only for a session with a process, since
// no other has a turn to stop.
func noticePendingExit(sessionID string, werr error) error {
	word, detail := pendingNoticeReason(werr)
	why := strings.TrimRight(strings.Join(strings.Fields(stripControlChars(detail)), " "), ".")
	tellNow := ""
	if word == retaskBusy && !refusedWithNoProcess(werr) {
		why = "it is in the middle of a turn"
		tellNow = fmt.Sprintf("; niwa retask --interrupt %s <prompt> tells it now", shellword.Token(sessionID))
	}
	return &exitCodeError{
		code: clidoc.ExitNoticePending,
		err: fmt.Errorf("niwa: the change stands, but the session wasn't told (%s): %s. Its next wake tells it: niwa retask, a niwa watch or observer wake, or niwa resume; the end of its current turn alone doesn't%s",
			word, why, tellNow),
	}
}

// authorityChanger is a dispatched session changing a session's authority,
// as its caller key identified it. dispatchID is the dispatch its
// dispatch-written mapping names, empty when the mapping names none.
type authorityChanger struct {
	sessionID, dispatchID string
}

// checkTarget runs the caller checks against the target's record, in order:
// a session may not change itself (self-change), and may change only a
// session whose recorded parent dispatch is its own (not-dispatcher). A nil
// changer is a person, who passes both.
func (ch *authorityChanger) checkTarget(targetSession string, rec authority.Record) error {
	if ch == nil {
		return nil
	}
	if ch.sessionID == targetSession || (ch.dispatchID != "" && ch.dispatchID == rec.DispatchID) {
		return waitRefuse(authorityChangeCommand, clidoc.ReasonSelfChange,
			"a session can't change its own authority; ask its dispatcher or a person, so nothing changed")
	}
	if ch.dispatchID == "" || rec.ParentDispatchID != ch.dispatchID {
		return waitRefuse(authorityChangeCommand, clidoc.ReasonNotDispatcher,
			"the session's record at the workspace root names another parent dispatch, and a session can change only the sessions it dispatched itself; ask that session's dispatcher or a person, so nothing changed")
	}
	return nil
}

// checkRecordSession refuses when the records say that the authority record of
// c's dispatch belongs to another session id than c's. One that no record gives
// to a session yet, as right after a dispatch, is c's.
func checkRecordSession(root string, c sessionlist.Candidate) error {
	owner, record, err := workspace.AuthorityRecordSession(root, c.DispatchID)
	var unread *workspace.AuthoritySessionError
	switch {
	case errors.As(err, &unread):
		return waitRefuse(authorityChangeCommand, clidoc.ReasonTargetUnusable,
			"niwa can't read %s, which says which session this authority record belongs to (%s), so nothing was changed", unread.Path, unread.Class)
	case err != nil:
		return err
	case owner != "" && owner != c.SessionID:
		// A resume cut short left the old id in the launch record, and niwa resume
		// finds the session by that one. Without a launch record it finds none.
		again := ""
		if record == workspace.SessionFromLaunchRecord {
			again = fmt.Sprintf("if a resume was cut short, run niwa resume %s again; ", shellword.Token(owner))
		}
		return waitRefuse(authorityChangeCommand, clidoc.ReasonTargetUnusable,
			"niwa's %s for this instance names session %s, not %s, so nothing was changed; %sto change %s's authority, name it with --session", record, owner, c.SessionID, again, owner)
	}
	return nil
}

// changeBounds are the limits a change to rec is held to: the ceilings in
// force now, the changer's own share when a session makes it, and the
// target's dispatcher's share, or the root share for a session no other
// session dispatched. A grant addition's two shares count what the changer
// and the target's dispatchers pass on to rec without holding, so a carrier
// may add what it passes on. A pass-on right given is held to what the
// target's dispatchers hold themselves (RightDispatcherShare), never what
// they only pass on, so the right stays one hop.
func changeBounds(grants authcheck.GrantResolver, changer *authorityChanger, rec authority.Record) authority.ChangeBounds {
	e := authority.EffectivePolicy(grants.Policy)
	b := authority.ChangeBounds{
		Ceiling:            e.GrantCeiling,
		CeilingSource:      e.GrantCeilingSource,
		LevelCeiling:       e.LevelCeiling,
		LevelCeilingSource: e.LevelCeilingSource,
		Dispatcher:         grants.DispatcherShare(rec),
		RightDispatcher:    grants.RightDispatcherShare(rec),
	}
	if changer != nil {
		share := grants.ChangerShare(changer.sessionID, changer.dispatchID, rec)
		b.Changer = &share
	}
	return b
}

// boundRefusal turns CheckBounds' refusal into the command's, with the word
// for the bound that failed.
func boundRefusal(err error) error {
	var be *authority.BoundError
	if !errors.As(err, &be) {
		return err
	}
	word := clidoc.ReasonPastDispatcher
	switch be.Bound {
	case authority.BoundCeiling:
		word = clidoc.ReasonPastCeiling
	case authority.BoundChanger:
		word = clidoc.ReasonPastChanger
	}
	return waitRefuse(authorityChangeCommand, word, "%s, so nothing changed", be.Detail)
}

// parseAuthorityChangeFlags checks the command line and returns the request.
// Every failure is a usage refusal, exit 2.
func parseAuthorityChangeFlags(targetSet bool, target string, flags authorityChangeFlags, wsSet bool, wsValue string) (authority.ChangeRequest, error) {
	var req authority.ChangeRequest
	usage := func(format string, args ...any) error {
		return &usageRefusal{err: usageError("niwa: error: %s: "+format, append([]any{authorityChangeCommand}, args...)...)}
	}
	if !targetSet || target == "" {
		return req, usage("--%s <target> is required", authorityChangeSessionFlag)
	}
	if wsSet && wsValue == "" {
		return req, usage("--%s needs a workspace root or name", authorityChangeWorkspaceFlag)
	}
	if len(flags.adds) == 0 && len(flags.removes) == 0 && len(flags.addPassOn) == 0 && len(flags.removePassOn) == 0 && !flags.levelSet {
		return req, usage("one of --%s, --%s, --%s, --%s or --%s is required", authorityChangeAddFlag, authorityChangeRemoveFlag, authorityChangeAddPassOnFlag, authorityChangeRmPassOnFlag, authorityChangeLevelFlag)
	}
	parse := func(flag string, raw []string) ([]authority.Authority, error) {
		if len(raw) == 0 {
			return nil, nil
		}
		names, err := authority.ParseNameList(raw)
		if err != nil {
			return nil, usage("--%s: %v", flag, err)
		}
		var out []authority.Authority
		for _, n := range names {
			a, err := authority.ParseAuthority(n)
			if err != nil {
				return nil, usage("--%s: %v", flag, err)
			}
			out = append(out, a)
		}
		return out, nil
	}
	var err error
	if req.Add, err = parse(authorityChangeAddFlag, flags.adds); err != nil {
		return req, err
	}
	if req.Remove, err = parse(authorityChangeRemoveFlag, flags.removes); err != nil {
		return req, err
	}
	if req.AddPassOn, err = parse(authorityChangeAddPassOnFlag, flags.addPassOn); err != nil {
		return req, err
	}
	if req.RemovePassOn, err = parse(authorityChangeRmPassOnFlag, flags.removePassOn); err != nil {
		return req, err
	}
	for _, a := range req.Add {
		for _, r := range req.Remove {
			if a == r {
				return req, usage("authority %s is named both to --%s and to --%s", a, authorityChangeAddFlag, authorityChangeRemoveFlag)
			}
		}
	}
	for _, a := range req.AddPassOn {
		for _, r := range req.RemovePassOn {
			if a == r {
				return req, usage("authority %s is named both to --%s and to --%s", a, authorityChangeAddPassOnFlag, authorityChangeRmPassOnFlag)
			}
		}
	}
	if flags.levelSet {
		l, err := authority.ParseLevel(flags.level)
		if err != nil {
			return req, usage("--%s: %v", authorityChangeLevelFlag, err)
		}
		if l == nil {
			return req, usage("--%s needs a level: %s", authorityChangeLevelFlag, strings.Join(authority.LevelNames(), ", "))
		}
		req.Level = l
	}
	if !authority.ValidReason(flags.reason) {
		return req, usage("--%s must be one line of at most %d characters with no control or format character", authorityChangeReasonFlag, authority.MaxReasonRunes)
	}
	req.Reason = flags.reason
	return req, nil
}

func authorityNameList(list []authority.Authority) []string {
	out := make([]string, 0, len(list))
	for _, a := range list {
		out = append(out, string(a))
	}
	return out
}

// authorityRecordProblem says why a record couldn't be changed, without
// quoting anything read from it.
func authorityRecordProblem(err error) string {
	var re *workspace.AuthorityRecordError
	switch {
	case errors.Is(err, workspace.ErrNewerVersionRecord):
		return "a later niwa wrote it"
	case errors.Is(err, workspace.ErrAuthorityRecordTooLarge):
		return "the change would make it larger than the limit"
	case errors.Is(err, authority.ErrChangeUnreadable):
		return "its change history can't be read"
	case errors.As(err, &re):
		return "the workspace root's copy " + re.Class
	}
	return "it couldn't be written"
}
