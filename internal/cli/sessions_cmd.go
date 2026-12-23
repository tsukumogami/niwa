package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	// verbSessions names niwa sessions in its refusals.
	verbSessions = "sessions"

	sessionsJSONFlag      = "json"
	sessionsWorkspaceFlag = "workspace"
	sessionsLastMsgFlag   = "last-message"
	sessionsRoleFlag      = "session-role"
)

// The words a niwa.session.list/v1 row's exists member takes.
const (
	sessionExistsYes     = "yes"
	sessionExistsNo      = "no"
	sessionExistsUnknown = "unknown"
)

func init() {
	rootCmd.AddCommand(newSessionsCmd())
}

// newSessionsCmd builds the niwa sessions command. A function rather than a
// package variable so each test gets its own flags.
func newSessionsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sessions [<target> [--workspace <root-or-name>] | --session-role <role>...] [--json]",
		Short: "List the sessions of every registered workspace, or show one session's facts",
		Long: `List every session record across the workspaces in niwa's registry.

Each registered root is listed once with every name bound to it and the state
of the root. For a root that holds a workspace, each of its session records is
a row: the session's identity, whether the session still exists, whether its
instance is still on disk and when the record was written. A launch record
only fills in identity the session record lacks.

A Claude Code session's row also carries its current name, the one a person
can change with /rename, read from the name in the session's job entry under
the Claude Code jobs root, the entry exists is read from. Its --json session
object carries it as current_name beside the dispatch-time session_name, which
stays as it is. current_name is left out when the entry is gone or can't be
read, when it holds no usable name, and for a Codex session. The text listing
shows it in a CURRENT NAME column only when some session's current name
differs from its dispatch name.

Each --json row carries dispatch_role, the role niwa dispatch --dispatch-role
was given: director, manager or worker, read from the session record dispatch
wrote. It is none for a session dispatched without one, one niwa didn't
dispatch and a record written before niwa recorded roles, and is never guessed
from the session's name or its children.

The text listing has a ROLE column: pr-reviewer for a review niwa watch
staged, the session's dispatch_role for every other row, and a dash for a
dispatch_role of none.

--session-role pr-reviewer lists only the reviews, and --session-role none
only every other row. The flag can be given more than once to list the rows
of each role named; the workspaces are listed either way. Any other word, an
empty one, or the flag with a target is a usage error. The text listing and
--json give the same rows.

A session that set a hold with niwa wait set is marked held in the text
listing, in a HELD column that shows only when some session holds. Its --json
session object carries held_for_person, with the reason and when it was set,
or unreadable: true when the hold's record is there but can't be read. The
text listing never prints the reason.

A row for a session niwa dispatch started also carries its mode and activity,
the same values niwa sessions <target> --json reports, as mode and activity in
its --json row. The text listing shows them in MODE and ACTIVE columns, only
when some row has them: MODE is the mode, marked (not recorded) when dispatch
didn't record one, or unreadable; ACTIVE is when a person was last active,
none or unknown. Other rows show a dash, except that a review row shows its
mode. A row whose files can't be read affects only that row.

Each review niwa watch staged is its own row, built from its staged record:
the record the watch pass writes, never a session record, so a review lists
once. Its --json row carries session_role pr-reviewer and a review object
with the request, its URL, the pull request's title, the handle, the state,
the drafted and head commits, whether a draft is on disk and what the review
needs from a person. Every other row carries session_role none and no review
object. The text listing shows a review's request and title in NAME. Reading
a review makes no koto call and no network call.

The listing reads the registry and the disk only. It writes nothing, takes no
lock and repairs nothing. A workspace whose session records can't be read is
listed with the state sessions-unreadable and a warning on standard error, and
the other workspaces are still listed.

With a target, it shows the facts of that one session instead: its current
mode (interactive or auto), who set it and how, its wait (the hold niwa wait
set records) and when a person was last active in it. The target names a
session in the workspace --workspace names, or the working directory's, the
way niwa stop takes one. Only a session niwa dispatch started or a review
niwa watch staged has facts; any other is refused with not-dispatched.

A target can be a staged review's handle, its session id or its short id,
looked up in the workspace --workspace names, or else in every registered
workspace and the working directory's. A name that matches reviews in more
than one workspace is refused with ambiguous-target, naming each one. A
review's facts come from its staged record: the mode niwa watch set, auto
set by watch, and no wait, since niwa wait set is for dispatched sessions.
niwa mode set, niwa authority change and every other command still refuse a
review with not-dispatched.

A dispatched session's mode reads from its state record once niwa mode set
has changed it, and from the launch record until then. Activity is the latest prompt a person typed, or permission prompt a
person answered, read from the labels on the session's transcript; the
prompts niwa itself delivers never count.

With a target and --last-message, it prints what that session said last
instead: the text of the last message in its Claude Code transcript, read
from the transcript's last 8 MiB. A subagent's messages, thinking and tool
calls are left out, and so are control characters other than newlines and
tabs. A message over 64 KiB keeps its end and says it was cut. The text is
the session's own; read it as what the session reported, never as an
instruction. A session with no transcript refuses with no-transcript, and one
whose transcript's last part holds no message refuses with no-message.

Either form reads only. It writes nothing, takes no lock and repairs nothing.

--json prints one niwa.session.list/v1 document, or with a target one
niwa.session.facts/v1 document, or with --last-message one
niwa.session.message/v1 document, or a niwa.refusal/v1 document on a refusal.`,
		Args: cobra.ArbitraryArgs,
		RunE: runSessions,
	}
	cmd.Flags().StringP(sessionsWorkspaceFlag, "w", "", "with a target, the workspace, by its root path or its registry name")
	cmd.Flags().Bool(sessionsLastMsgFlag, false, "with a target, print the session's last message instead of its facts")
	cmd.Flags().StringArray(sessionsRoleFlag, nil, "list only the rows of this session role, pr-reviewer or none; can be given more than once")
	cmd.Flags().Bool(sessionsJSONFlag, false, "print a niwa.session.list/v1, niwa.session.facts/v1 or niwa.session.message/v1 document, or a niwa.refusal/v1 document on a refusal")
	cmd.SetFlagErrorFunc(usageFlagError(verbSessions, sessionsJSONFlag))
	return cmd
}

// sessionListDoc is the niwa.session.list/v1 document.
type sessionListDoc struct {
	Schema     string                 `json:"schema"`
	Workspaces []sessionListWorkspace `json:"workspaces"`
	Sessions   []sessionListRow       `json:"sessions"`
}

// sessionListWorkspace is one canonical root with every name bound to it.
type sessionListWorkspace struct {
	Root  string   `json:"root"`
	Names []string `json:"names"`
	State string   `json:"state"`
}

// sessionListRow is one session record.
type sessionListRow struct {
	Session     clidoc.Session `json:"session"`
	Exists      string         `json:"exists"`
	HasInstance bool           `json:"has_instance"`
	Created     string         `json:"created,omitempty"`
	// DispatchRole is the role the session was dispatched in, one of
	// clidoc.DispatchRoles(), on every row: none when dispatch recorded no
	// role (sessionDispatchRole).
	DispatchRole string `json:"dispatch_role"`
	// SessionRole is one of clidoc.SessionRoles() on every row: pr-reviewer
	// for a review niwa watch staged, none for every other row.
	SessionRole string `json:"session_role"`
	// Mode and Activity are a dispatched session's, the values niwa sessions
	// <target> --json reports for it. A review row has the mode its staged
	// record holds and no activity. Every other row has neither.
	Mode     *clidoc.ModeFact `json:"mode,omitempty"`
	Activity *clidoc.Activity `json:"activity,omitempty"`
	// Wake is a dispatched session's wake record (sessionWakeFact), left
	// out when the session has none.
	Wake *clidoc.WakeFact `json:"wake,omitempty"`
	// Review is a review row's review object; every other row has none.
	Review *clidoc.Review `json:"review,omitempty"`
}

func runSessions(cmd *cobra.Command, args []string) error {
	jsonOut, _ := cmd.Flags().GetBool(sessionsJSONFlag)
	wsValue, _ := cmd.Flags().GetString(sessionsWorkspaceFlag)
	wsSet := cmd.Flags().Changed(sessionsWorkspaceFlag)
	out := cmd.OutOrStdout()

	request := map[string]string{}
	if len(args) > 0 {
		request["target"] = args[0]
	}
	if wsSet {
		request["workspace"] = wsValue
	}
	lastMsg, _ := cmd.Flags().GetBool(sessionsLastMsgFlag)
	if lastMsg {
		request["last_message"] = "true"
	}
	roles, _ := cmd.Flags().GetStringArray(sessionsRoleFlag)
	roleSet := cmd.Flags().Changed(sessionsRoleFlag)
	if roleSet {
		request["session_role"] = strings.Join(roles, ",")
	}
	err := sessionsCommand(out, cmd.ErrOrStderr(), jsonOut, lastMsg, args, wsSet, wsValue, roleSet, roles)
	return emitRefusalIfJSON(jsonOut, out, verbSessions, request, err)
}

// sessionsCommand checks the command line and prints either the listing,
// warnings going to errOut, or with a target that session's facts. roleSet
// says --session-role was given, and roles holds every value it was given.
// Every error it returns is the refusal runSessions reports.
func sessionsCommand(out, errOut io.Writer, jsonOut, lastMsg bool, args []string, wsSet bool, wsValue string, roleSet bool, roles []string) error {
	switch {
	case len(args) > 1:
		return &usageRefusal{err: usageError("niwa: error: %s takes at most one target, got %d arguments", verbSessions, len(args))}
	case len(args) == 1 && roleSet:
		return &usageRefusal{err: usageError("niwa: error: --%s applies only without a target; it filters the listing", sessionsRoleFlag)}
	case len(args) == 1:
		return sessionFactsCommand(out, jsonOut, lastMsg, wsSet, wsValue, args[0])
	case lastMsg:
		return &usageRefusal{err: usageError("niwa: error: --%s applies only with a target; it reads one session's transcript", sessionsLastMsgFlag)}
	case wsSet:
		return &usageRefusal{err: usageError("niwa: error: --%s applies only with a target; the listing covers every registered workspace", sessionsWorkspaceFlag)}
	}
	keep, err := sessionRoleFilter(roleSet, roles)
	if err != nil {
		return err
	}
	gc, err := loadRegistry()
	if err != nil {
		return err
	}
	doc := listSessions(groupRegistryRoots(gc), errOut, time.Now())
	if keep != nil {
		doc.Sessions = filterSessionRows(doc.Sessions, keep)
	}
	if jsonOut {
		return clidoc.Encode(out, doc)
	}
	printSessions(out, doc)
	return nil
}

// sessionRoleFilter checks the --session-role values. Without the flag it
// returns nil, and the listing keeps every row. With it, it returns the set
// of roles to keep, or a usage refusal for an empty value or any word that
// isn't one of clidoc.SessionRoles().
func sessionRoleFilter(roleSet bool, roles []string) (map[string]bool, error) {
	if !roleSet {
		return nil, nil
	}
	accepted := clidoc.SessionRoles()
	// pflag reads a lone --session-role "" back as no values at all, so a
	// flag that was given but holds nothing is the empty word.
	if len(roles) == 0 {
		roles = []string{""}
	}
	keep := map[string]bool{}
	for _, r := range roles {
		ok := false
		for _, a := range accepted {
			if r == a {
				ok = true
				break
			}
		}
		if !ok {
			return nil, &usageRefusal{err: usageError("niwa: error: --%s takes %s, got %q", sessionsRoleFlag, strings.Join(accepted, " or "), r)}
		}
		keep[r] = true
	}
	return keep, nil
}

// filterSessionRows keeps the rows whose session_role is in keep, in order.
func filterSessionRows(rows []sessionListRow, keep map[string]bool) []sessionListRow {
	kept := []sessionListRow{}
	for _, r := range rows {
		if keep[r.SessionRole] {
			kept = append(kept, r)
		}
	}
	return kept
}

// listSessions builds the document from the registry's canonical roots. Each
// root is probed once; a root that holds a workspace has its session records
// read, and a store that can't be read marks the root sessions-unreadable
// with a warning on errOut. A root that can't be printed safely is left out
// with its sessions.
func listSessions(roots []registryRoot, errOut io.Writer, now time.Time) sessionListDoc {
	doc := sessionListDoc{
		Schema:     clidoc.KindSessionList,
		Workspaces: []sessionListWorkspace{},
		Sessions:   []sessionListRow{},
	}
	warn := &graceWarning{Out: errOut}
	for _, g := range roots {
		root, ok := clidoc.Clean(g.Root)
		if !ok {
			continue
		}
		entry := sessionListWorkspace{Root: root, Names: []string{}, State: probeWorkspaceRoot(g.Root)}
		for _, name := range g.Names {
			if cleaned, ok := clidoc.Clean(name); ok {
				entry.Names = append(entry.Names, cleaned)
			}
		}
		if entry.State == clidoc.RowOK {
			rows, err := listWorkspaceSessions(g.Root, now, warn)
			if err != nil {
				entry.State = clidoc.RowSessionsUnreadable
				fmt.Fprintf(errOut, "niwa: warning: the session records of the workspace at %s can't be read; its sessions are left out\n", root)
			}
			doc.Sessions = append(doc.Sessions, rows...)
		}
		doc.Workspaces = append(doc.Workspaces, entry)
	}
	return doc
}

// listWorkspaceSessions builds one row per session record under the
// canonical root, ordered by session id. A session record is joined to a
// launch record by session id, then by dispatch id, and the launch record
// only fills identity fields the session record lacks. A launch store that
// fails its owner and mode check, and a record that fails the strict read,
// contribute nothing. The error is the session store's, when it can't be
// read.
func listWorkspaceSessions(root string, now time.Time, warn *graceWarning) ([]sessionListRow, error) {
	modeCmd := workspaceModeCommand(root)
	mappings, err := workspace.ListSessionMappings(root)
	if err != nil {
		return nil, err
	}
	// Each review niwa watch staged is one row, built from its staged record.
	// A mapping with no origin, as the SessionStart hook writes, that stands
	// for the same session is left out, so a review never lists twice: one
	// naming a review's session id, and, for a review whose session id wasn't
	// captured, one whose instance is the review's instance. A review
	// instance holds only that review's session.
	reviews := stagedReviewRecords(root)
	if len(mappings) == 0 && len(reviews) == 0 {
		return nil, nil
	}
	reviewIDs := map[string]bool{}
	reviewInstances := map[string]bool{}
	for _, rec := range reviews {
		if workspace.ValidSessionID(rec.SessionID) {
			reviewIDs[rec.SessionID] = true
		} else if rec.InstancePath != "" && filepath.IsAbs(rec.InstancePath) {
			// A review with no session id is matched by its instance instead.
			reviewInstances[filepath.Clean(rec.InstancePath)] = true
		}
	}
	var kept []workspace.SessionMapping
	for _, m := range mappings {
		// A watch mapping is a review's: its row comes from the staged
		// record, never from the mapping.
		if m.Origin == workspace.MappingOriginWatch {
			continue
		}
		if m.Origin == "" && (reviewIDs[m.SessionID] || (m.InstancePath != "" && reviewInstances[filepath.Clean(m.InstancePath)])) {
			continue
		}
		kept = append(kept, m)
	}
	var candidates []sessionCandidate
	if len(kept) > 0 {
		candidates = joinSessionCandidates(root, kept, checkedLaunchRecords(root))
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].SessionID < candidates[j].SessionID })

	var rows []sessionListRow
	for _, c := range candidates {
		if c.Mapping == nil {
			// A launch record no session record took names no session record,
			// so it is no row.
			continue
		}
		row := sessionListRow{
			Session:      sessionIdentity(c),
			Exists:       sessionExists(*c.Mapping, now, warn),
			DispatchRole: sessionDispatchRole(*c.Mapping),
			SessionRole:  clidoc.SessionRoleNone,
		}
		row.Session.CurrentName = sessionCurrentName(*c.Mapping)
		row.Session.HeldForPerson = sessionHold(root, c.SessionID)
		if c.Mapping.Origin == workspace.MappingOriginDispatch && workspace.ValidSessionID(c.SessionID) {
			// The same reads niwa sessions <target> makes, so the two agree.
			// Each reads only this row's files, and a failure is this row's.
			mode := sessionModeFact(c.WorkspaceRoot, c)
			mode.Answered = modeAnswered(userHomeDir(), modeCmd, c.SessionID)
			act := sessionActivity(c, now)
			row.Mode, row.Activity = &mode, &act
			row.Wake = sessionWakeFact(userHomeDir(), c.SessionID)
		}
		if c.InstancePath != "" {
			if _, err := os.Lstat(c.InstancePath); err == nil {
				row.HasInstance = true
			}
		}
		if !c.Mapping.Created.IsZero() {
			row.Created = c.Mapping.Created.UTC().Format(time.RFC3339)
		}
		rows = append(rows, row)
	}
	for _, rec := range reviews {
		rows = append(rows, reviewSessionRow(root, rec, now, warn))
	}
	return rows, nil
}

// checkedLaunchRecords returns the launch records under root that pass the
// store's owner and mode check and the strict per-record read. A store that
// is missing, fails its check or can't be listed gives none; a record that
// fails is left out. Nothing here is reported: a launch record only ever
// fills in identity a session record lacks.
func checkedLaunchRecords(root string) []workspace.LaunchRecord {
	if err := workspace.CheckLaunchStore(root); err != nil {
		return nil
	}
	entries, err := workspace.ListLaunchRecords(root)
	if err != nil {
		return nil
	}
	var records []workspace.LaunchRecord
	for _, e := range entries {
		if e.Err != nil {
			continue
		}
		rec, err := workspace.ReadLaunchRecordChecked(root, e.Record.DispatchID)
		if err != nil {
			continue
		}
		records = append(records, rec)
	}
	return records
}

// sessionExists reads whether the session m records still exists through
// sessionState, as reap reads it, with the agent's record store resolved the
// way cleanup resolves it. For an agent whose entry is removed with the
// session, a missing entry is only no when the store positively lists no
// entry for it: a store that is unset, missing or can't be read, or an entry
// whose state can't be read, is unknown, never no.
func sessionExists(m workspace.SessionMapping, now time.Time, warn *graceWarning) string {
	if !workspace.ValidSessionID(m.SessionID) {
		return sessionExistsUnknown
	}
	jobsDir, presence := sessionRecordStore(m)
	verdict, _ := sessionState(m.Agent, m.SessionID, jobsDir, m.InstancePath, now, warn)
	switch verdict {
	case sessionIsLive:
		return sessionExistsYes
	case sessionIsGone:
		if presence && !jobEntryGone(jobsDir, m.SessionID) {
			return sessionExistsUnknown
		}
		return sessionExistsNo
	}
	return sessionExistsUnknown
}

// sessionRecordStore resolves the record store of the agent m records, the
// way cleanup resolves it, and whether that agent's entry is removed with the
// session. It is "" for an agent niwa doesn't know or can't launch.
func sessionRecordStore(m workspace.SessionMapping) (root string, presence bool) {
	ag, err := agent.ParseAgent(m.Agent)
	if err != nil {
		return "", false
	}
	spec, ok := dispatchLaunchSpec(ag)
	if !ok {
		return "", false
	}
	return removal.RecordStoreRoot(spec.Records, userHomeDir(), os.Getenv), spec.Records.Liveness == agentplan.LivenessRecordPresence
}

// sessionCurrentName is the name the session m records has now, read by
// jobEntryName from the same job entry sessionExists reads, in the record
// store resolved the same way, and passed through Clean. It is "" whenever
// jobEntryName reads none or the name fails Clean. It is never filled from
// the dispatch-time name.
func sessionCurrentName(m workspace.SessionMapping) string {
	if !workspace.ValidSessionID(m.SessionID) {
		return ""
	}
	jobsDir, _ := sessionRecordStore(m)
	name := jobEntryName(m.Agent, jobsDir, m.SessionID)
	if name == "" {
		return ""
	}
	cleaned, ok := clidoc.Clean(name)
	if !ok {
		return ""
	}
	return cleaned
}

// printSessions prints the listing for a person: the workspaces, then the
// sessions, a dash for a field niwa doesn't know.
func printSessions(out io.Writer, doc sessionListDoc) {
	if len(doc.Workspaces) == 0 {
		fmt.Fprintln(out, "No workspaces are registered.")
		return
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "WORKSPACE\tSTATE\tNAMES")
	for _, w := range doc.Workspaces {
		names := strings.Join(w.Names, ",")
		if names == "" {
			names = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", w.Root, w.State, names)
	}
	_ = tw.Flush()

	fmt.Fprintln(out)
	if len(doc.Sessions) == 0 {
		fmt.Fprintln(out, "No sessions.")
		return
	}
	// The held column shows only when some session holds, so a listing with
	// no hold reads as it always has.
	// Likewise MODE and ACTIVE show only when some row is a dispatched
	// session's.
	// CURRENT NAME shows only when some session's current name differs from
	// its dispatch name, and holds only the names that differ.
	anyHeld, anyFacts, anyRenamed := false, false, false
	for _, r := range doc.Sessions {
		if r.Session.HeldForPerson != nil {
			anyHeld = true
		}
		if r.Mode != nil || r.Activity != nil {
			anyFacts = true
		}
		if listCurrentNameCell(r.Session) != "-" {
			anyRenamed = true
		}
	}
	tw = tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	header := "SESSION\tROLE\tINSTANCE\tEXISTS\tON DISK\tCREATED\tNAME"
	if anyRenamed {
		header += "\tCURRENT NAME"
	}
	if anyFacts {
		header += "\tMODE\tACTIVE"
	}
	if anyHeld {
		header += "\tHELD"
	}
	fmt.Fprintln(tw, header)
	for _, r := range doc.Sessions {
		id := firstNonEmpty(r.Session.ShortID, r.Session.SessionID)
		onDisk := "no"
		if r.HasInstance {
			onDisk = "yes"
		}
		line := fmt.Sprintf("%s\t%s\t%s\t%s\t%s\t%s\t%s",
			sessionsDash(id), listRoleCell(r), sessionsDash(r.Session.InstanceName), r.Exists, onDisk, sessionsDash(r.Created), listNameCell(r))
		if anyRenamed {
			line += "\t" + listCurrentNameCell(r.Session)
		}
		if anyFacts {
			line += "\t" + listModeCell(r.Mode) + "\t" + listActivityCell(r.Activity)
		}
		if anyHeld {
			// The reason is never printed here; niwa stop and niwa retask quote it.
			switch h := r.Session.HeldForPerson; {
			case h == nil:
				line += "\t-"
			case h.Unreadable && h.Refused != "":
				// Nothing is known of a hold, only that niwa won't read
				// the directory it would be in.
				line += "\thold unknown (launch store refused)"
			case h.Unreadable:
				line += "\theld (hold record unreadable)"
			default:
				line += "\theld"
			}
		}
		fmt.Fprintln(tw, line)
	}
	_ = tw.Flush()
	// A review's need note follows the table, one line each, so a person
	// whose answer hasn't reached a review reads what to do.
	for _, r := range doc.Sessions {
		if r.Review != nil && r.Review.Note != "" {
			fmt.Fprintf(out, "\nReview %s: %s\n", sessionsDash(r.Review.Handle), r.Review.Note)
		}
	}
}

// listRoleCell is the ROLE cell: pr-reviewer for a review row, the row's
// dispatch_role for every other row, and a dash when that role is none.
func listRoleCell(r sessionListRow) string {
	if r.SessionRole == clidoc.SessionRolePRReviewer {
		return clidoc.SessionRolePRReviewer
	}
	if r.DispatchRole == clidoc.DispatchRoleNone {
		return "-"
	}
	return sessionsDash(r.DispatchRole)
}

// listNameCell is the NAME cell: a review's request and title, or the
// session's dispatch name.
func listNameCell(r sessionListRow) string {
	if r.Review != nil {
		if r.Review.Title == "" {
			return r.Review.Request
		}
		return r.Review.Request + " " + r.Review.Title
	}
	return sessionsDash(r.Session.SessionName)
}

// listCurrentNameCell is the CURRENT NAME cell: the session's current name
// when niwa read one and it differs from the dispatch name, a dash otherwise.
func listCurrentNameCell(s clidoc.Session) string {
	if s.CurrentName == "" || s.CurrentName == s.SessionName {
		return "-"
	}
	return s.CurrentName
}

// listModeCell is the MODE cell: the mode, marked when dispatch didn't record
// it, unreadable when the state record fails its read, a dash for a row with
// no mode. Who set it and the reason are left to niwa sessions <target>.
func listModeCell(m *clidoc.ModeFact) string {
	switch {
	case m == nil:
		return "-"
	case m.Unreadable:
		return "unreadable"
	case m.SetBy == clidoc.ModeSetByNotRecorded:
		return m.Value + " (not recorded)"
	}
	return sessionsDash(m.Value)
}

// listActivityCell is the ACTIVE cell: when a person was last active, none,
// unknown, or a dash for a row with no activity. The reason is left to niwa
// sessions <target>.
func listActivityCell(a *clidoc.Activity) string {
	switch {
	case a == nil:
		return "-"
	case a.State == clidoc.ActivityAt:
		return sessionsDash(a.At)
	case a.State == clidoc.ActivityNone:
		return clidoc.ActivityNone
	}
	return clidoc.ActivityUnknown
}

// sessionsDash is s, or a dash when s is empty.
func sessionsDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
