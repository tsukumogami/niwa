package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	authorityChangeCommand = "authority change"

	authorityChangeSessionFlag   = "session"
	authorityChangeAddFlag       = "add"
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
		Use:   "change --session <target> --add <authority,...> [--reason <text>] [--workspace <root-or-name>] [--json]",
		Short: "Add an authority to a running dispatched session and tell it",
		Long: `Add one or more authorities to a dispatched session while it runs, and tell
the session in its own transcript.

--session names the session the way niwa stop's target does: its instance
name or path, session id, session name, short id or dispatch id, in the
workspace --workspace names or the working directory's. Only a session niwa
dispatch started has an authority record; any other is refused with
not-dispatched. --add takes an authority name, or a comma list of them, and
may be given more than once. --reason is one line of at most 200 characters,
shown to the session as the changer's words.

Only a person at a terminal can change a session's authority. niwa places
its caller from its process tree, its caller key and its controlling
terminal; any caller it can't place as a person, an agent session included,
is refused with caller-unplaced and nothing changes.

The change is written to both copies of the session's authority record, the
workspace root's first and the instance's second, with one history entry
saying who made it and when. An authority the session already holds changes
nothing and prints "no change". The change applies at once: niwa authority
check reads it on its next call.

The session is then told: niwa stops it if it is idle or waiting on a person,
and wakes it with a notice of the change, as niwa retask would, in the same
session. "notice delivered" means it was told. "notice pending: <word>" means
it couldn't be told now (busy, held for a person, or a retask state word);
the change stands, and the next niwa retask carries the notice ahead of its
prompt. Each change is told once.

--json prints one niwa.authority.change/v1 document, or a niwa.refusal/v1
document on a refusal.

Exit codes: 0 changed, or nothing to change, whether or not the notice was
delivered; 1 a refusal; 2 usage.`,
		Args: usageArgs(cobra.NoArgs),
		RunE: runAuthorityChange,
	}
	cmd.Flags().String(authorityChangeSessionFlag, "", "the session whose authority to change")
	cmd.Flags().StringArray(authorityChangeAddFlag, nil, "an authority to add, or a comma list of them; repeatable")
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
}

type authorityChangedDoc struct {
	Added   []string `json:"added"`
	Removed []string `json:"removed"`
}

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
	adds, _ := cmd.Flags().GetStringArray(authorityChangeAddFlag)
	if len(adds) > 0 {
		request[authorityChangeAddFlag] = fmt.Sprint(adds)
	}
	wsValue, _ := cmd.Flags().GetString(authorityChangeWorkspaceFlag)
	wsSet := cmd.Flags().Changed(authorityChangeWorkspaceFlag)
	if wsSet {
		request[authorityChangeWorkspaceFlag] = wsValue
	}
	reason, _ := cmd.Flags().GetString(authorityChangeReasonFlag)
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	err := authorityChange(ctx, out, cmd.ErrOrStderr(), jsonOut, cmd.Flags().Changed(authorityChangeSessionFlag), target, adds, reason, wsSet, wsValue)
	return emitRefusalIfJSON(jsonOut, out, authorityChangeCommand, request, err)
}

func authorityChange(ctx context.Context, out, stderr io.Writer, jsonOut, targetSet bool, target string, adds []string, reason string, wsSet bool, wsValue string) error {
	req, err := parseAuthorityChangeFlags(targetSet, target, adds, reason, wsSet, wsValue)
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

	// Only a person changes authority for now. An agent, identified by its
	// caller key or not, is refused like a caller niwa can't place: the
	// dispatcher's own change, with its bounds, is a later step, and until it
	// lands no agent may widen what a session holds. This runs before any
	// write and any wake.
	a := sessionCallerPlace(root)
	if a.Kind != attribution.Person {
		return waitRefuse(authorityChangeCommand, clidoc.ReasonCallerUnplaced,
			"only a person at a terminal can change a session's authority, and niwa can't place this caller as one, so nothing changed; ask a person to do it")
	}
	by := authority.Actor{Kind: authority.ActorPerson, Via: authority.ViaTerminal}

	var entry authority.HistoryEntry
	err = workspace.RewriteAuthorityRecord(root, c.InstancePath, c.DispatchID, func(rec *authority.Record) error {
		var aerr error
		entry, aerr = authority.Apply(rec, req, authorityChangeNow(), by)
		return aerr
	})
	doc := authorityChangeDoc{
		Schema:     clidoc.KindAuthorityChange,
		Session:    sessionIdentity(c),
		DispatchID: c.DispatchID,
		Entry:      json.RawMessage("null"),
	}
	switch {
	case errors.Is(err, authority.ErrNoChange):
		doc.Notice = noticeDoc{State: noticeStateNone}
		if jsonOut {
			return clidoc.Encode(out, doc)
		}
		fmt.Fprintln(out, "no change")
		return nil
	case errors.Is(err, workspace.ErrAuthorityRecordBusy):
		return waitRefuse(authorityChangeCommand, retaskConcurrency,
			"another niwa command held the session's authority record past the wait, so nothing changed; try again")
	case err != nil:
		return waitRefuse(authorityChangeCommand, clidoc.ReasonTargetUnusable,
			"the session's authority record can't be changed (%s), so nothing changed", authorityRecordProblem(err))
	}

	added := make([]string, 0, len(entry.Added))
	for _, x := range entry.Added {
		added = append(added, string(x))
	}
	doc.Changed = &authorityChangedDoc{Added: added, Removed: []string{}}
	if raw, merr := entry.MarshalJSON(); merr == nil {
		doc.Entry = raw
	}
	if !jsonOut {
		for _, x := range added {
			fmt.Fprintf(out, "added %s\n", x)
		}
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
		word, _ := refusalReasonAndDetail(werr)
		doc.Notice = noticeDoc{State: noticeStatePending, Reason: word}
		fmt.Fprintf(stderr, "%v\n", werr)
	}
	if jsonOut {
		return clidoc.Encode(out, doc)
	}
	if doc.Notice.State == noticeStateDelivered {
		fmt.Fprintln(out, "notice delivered")
	} else {
		fmt.Fprintf(out, "notice pending: %s\n", doc.Notice.Reason)
	}
	return nil
}

// parseAuthorityChangeFlags checks the command line and returns the request.
// Every failure is a usage refusal, exit 2.
func parseAuthorityChangeFlags(targetSet bool, target string, adds []string, reason string, wsSet bool, wsValue string) (authority.ChangeRequest, error) {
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
	if len(adds) == 0 {
		return req, usage("--%s <authority> is required", authorityChangeAddFlag)
	}
	names, err := authority.ParseNameList(adds)
	if err != nil {
		return req, usage("--%s: %v", authorityChangeAddFlag, err)
	}
	for _, n := range names {
		a, err := authority.ParseAuthority(n)
		if err != nil {
			return req, usage("--%s: %v", authorityChangeAddFlag, err)
		}
		req.Add = append(req.Add, a)
	}
	if !authority.ValidReason(reason) {
		return req, usage("--%s must be one line of at most %d characters with no control or format character", authorityChangeReasonFlag, authority.MaxReasonRunes)
	}
	req.Reason = reason
	return req, nil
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
