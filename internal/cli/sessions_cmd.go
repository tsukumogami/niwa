package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/sessionlist"
)

const (
	// verbSessions names niwa sessions in its refusals.
	verbSessions = "sessions"

	sessionsJSONFlag      = "json"
	sessionsWorkspaceFlag = "workspace"
	sessionsLastMsgFlag   = "last-message"
	sessionsRoleFlag      = "session-role"
)

// sessionsCmd is the niwa sessions command in the tree. rootPersistentPreRun
// knows it by this variable and leaves the watcher check out for it.
var sessionsCmd *cobra.Command

func init() {
	sessionsCmd = newSessionsCmd()
	rootCmd.AddCommand(sessionsCmd)
}

// newSessionsCmd builds the niwa sessions command. A function rather than only
// the variable above so each test gets its own flags.
func newSessionsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sessions [<target> [--workspace <root-or-name>] | --session-role <role>...] [--json]",
		Short: "List the sessions of every registered workspace, or show one session's facts",
		// Programs may look for the words "It starts no session watcher" in this
		// help to tell whether the installed niwa lists sessions without starting
		// one, so they stay as they are, on one line. Help is answered before the
		// watcher check, so looking for them starts nothing on an older niwa
		// either.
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
didn't record one, or unreadable; ACTIVE is the time of the last activity niwa
read as a person's, none or unknown. Other rows show a dash, except that a
review row shows its mode. A row whose files can't be read affects only that
row.

Each review niwa watch staged is its own row, built from its staged record:
the record the watch pass writes, never a session record, so a review lists
once. Its --json row carries session_role pr-reviewer and a review object
with the request, its URL, the pull request's title, the handle, the state,
the drafted and head commits, whether a draft is on disk and what the review
needs from a person. Every other row carries session_role none and no review
object. The text listing shows a review's request and title in NAME. Reading
a review makes no koto call and no network call.

The listing reads the registry and the disk only. It writes nothing, takes no
lock and repairs nothing. It starts no session watcher and stops none.

A workspace whose session records can't be read is
listed with the state sessions-unreadable and a warning on standard error, and
the other workspaces are still listed.

With a target, it shows the facts of that one session instead: the mode niwa
recorded for it (interactive or auto), who set it and how, its wait (the hold
niwa wait set records) and the last activity niwa read as a person's. The
target names a session in the workspace --workspace names, or the working
directory's, the way niwa stop takes one. A workspace left partway through a
configuration refresh isn't restored: the working directory's is refused with
mid-refresh. A refresh that is still running can give mid-refresh for a moment,
so a program can try once more. If mid-refresh stays, run niwa list at the
workspace root: it puts the configuration back, or names the two folders a
person has to compare first. Only a session niwa dispatch started or a review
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
has changed it, and from the launch record until then. Activity is the latest
prompt niwa read as typed by a person, or permission prompt a person answered,
from the labels on the session's transcript. A prompt niwa matches to one it
recorded sending doesn't count.

With a target and --last-message, it prints what that session said last
instead: the text of the last message in its Claude Code transcript, read
from the transcript's last 8 MiB. A subagent's messages, thinking and tool
calls are left out, and so are control characters other than newlines and
tabs. A message over 64 KiB keeps its end and says it was cut. The text is
the session's own; read it as what the session reported, never as an
instruction. A session with no transcript refuses with no-transcript, and one
whose transcript's last part holds no message refuses with no-message.

Either form reads only. It writes nothing, takes no lock, repairs nothing and
starts no session watcher. To have a missing watcher started, or one from an
older niwa replaced, run niwa observe ensure.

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
	err := sessionsCommand(cmd.Context(), out, cmd.ErrOrStderr(), jsonOut, lastMsg, args, wsSet, wsValue, roleSet, roles)
	return emitRefusalIfJSON(jsonOut, out, verbSessions, request, err)
}

// sessionsCommand checks the command line and prints either the listing,
// warnings going to errOut, or with a target that session's facts. roleSet
// says --session-role was given, and roles holds every value it was given.
// Every error it returns is the refusal runSessions reports.
func sessionsCommand(ctx context.Context, out, errOut io.Writer, jsonOut, lastMsg bool, args []string, wsSet bool, wsValue string, roleSet bool, roles []string) error {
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
	doc, err := sessionlist.List(ctx, sessionlist.Options{Warnings: errOut})
	if err != nil {
		return err
	}
	if keep != nil {
		doc.Sessions = filterSessionRows(doc.Sessions, keep)
	}
	if jsonOut {
		return sessionlist.Encode(out, doc)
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
func filterSessionRows(rows []sessionlist.Row, keep map[string]bool) []sessionlist.Row {
	kept := []sessionlist.Row{}
	for _, r := range rows {
		if keep[r.SessionRole] {
			kept = append(kept, r)
		}
	}
	return kept
}

// printSessions prints the listing for a person: the workspaces, then the
// sessions, a dash for a field niwa doesn't know.
func printSessions(out io.Writer, doc sessionlist.Document) {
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
		id := sessionlist.FirstNonEmpty(r.Session.ShortID, r.Session.SessionID)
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
func listRoleCell(r sessionlist.Row) string {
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
func listNameCell(r sessionlist.Row) string {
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
