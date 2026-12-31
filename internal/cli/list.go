package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/protect"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

func init() {
	rootCmd.AddCommand(listCmd)
	listCmd.Flags().BoolVar(&listJSON, "json", false,
		"emit a JSON array of {name, path, ephemeral, accepts_session_messages, protected[, keep_alive][, session_name][, authority][, unit][, state]} records, one per instance")
	listCmd.Flags().BoolVar(&listKept, "kept", false,
		"list the workspace's kept set: every entry by instance, moved time and due state, with each file's path and size")
	listCmd.Flags().BoolVar(&listProtected, "protected", false,
		"list the workspace's protected instances: every entry, who made it, when and why, and the instance it matches")
	listCmd.MarkFlagsMutuallyExclusive("kept", "protected")
}

var (
	listJSON      bool
	listKept      bool
	listProtected bool
)

// The markers the human output appends to an instance's name. Keep-alive
// comes first when both apply, so the "<name> (keep-alive)" prefix that
// existing readers match stays unchanged.
const (
	keepAliveMarker              = " (keep-alive)"
	acceptsSessionMessagesMarker = " (accepts session messages)"
	protectedMarker              = " (protected)"
)

// The labels the human output ends an instance's name with when its create
// didn't finish. They come last, after the markers above, so those
// keep their place. A ready instance has none.
const (
	halfMadeLabel    = " (half-made)"
	beingMadeLabel   = " (being made)"
	halfRemovedLabel = " (half-removed)"
)

var listCmd = &cobra.Command{
	Use:   "list",
	Short: "List workspace instances",
	Long: `List the instances under the current workspace root.

Run from inside a workspace (at the root or inside any instance); list
resolves the workspace root from the current directory and enumerates every
instance beneath it.

An instance whose dispatch forwarded a session name is followed by a
"  session name: <name>" line: the name the session answers to in Agent
View and to its peers, as recorded when it was dispatched.

An instance backed by a dispatched session is followed by the command that
steps back into that session, so the handle survives the terminal that
printed it.

With --json, emits a JSON array of {name, path, ephemeral,
accepts_session_messages, protected} records, where ephemeral marks instances backed by
an ephemeral session mapping.

accepts_session_messages is on every record. It is true when niwa launched
the instance's dispatched session set to accept messages from other sessions
without an approval prompt, and false otherwise. It is reported whether or
not that session is still running, for as long as the instance exists;
turning the machine setting off later does not change it. A true record
shows an "(accepts session messages)" marker in the human output.

protected is on every record too. It is true when the instance is on the
workspace's list of protected instances (niwa protect), false when it isn't,
and null when niwa can't tell: the list can't be read, one from before the
workspace's folder was moved is waiting to be taken over, or the instance's own
state can't be read while an entry matches no instance. null isn't "no": niwa
removes nothing it can't tell about. A true record shows a "(protected)" marker
and a "  protected by: ..." line in the human output, which also says whether
the workspace has a list, whether it's empty, and which entries match no
instance.

With --protected, lists every entry of that list with who made it, when and
why, and the instance it matches. With --protected --json, emits one
niwa.protected/v1 document.

An instance whose session was dispatched with keep-alive armed and is still
live additionally carries keep_alive:true (and a "(keep-alive)" marker in
the human output, placed before the "(accepts session messages)" marker when
both apply). An instance whose dispatch recorded a session name additionally
carries session_name, the same value the session name: line shows.

An instance niwa dispatched with an authority record carries authority, the
same document "niwa authority show --json" prints for it (level, ceilings,
roles, grant and parent links). An instance with no record has no authority
key; one whose record can't be used carries an authority object holding only
an error naming why, and the rest of the listing is unaffected.

An instance a removal pass has reached is followed by lines saying what the
pass found: a stopped unit's time stopped, size and over answer, what keeps a
retired or kept unit, and whether the last pass reached it. With --json the
same instance carries unit, an object read from the record the pass left
(state, kept_by and the rest; see docs/guides/program-results.md). A record
niwa didn't write is reported as unreadable, never as a state.

An instance whose create didn't finish is labeled "(half-made)" in the human
output and carries state "half-made" with --json: the create that began it was
stopped, and "niwa destroy <name>" removes it under the same keep rules as any
instance (a clone holding a commit nothing else holds keeps it). While that
create is still running the label is "(being made)" and the state "being-made".
An instance whose removal began and stopped is labeled "(half-removed)" and
carries state "half-removed": a directory whose marker says removing, or one
holding nothing but an empty .niwa/. Running "niwa destroy <name>" again
finishes it. An instance that is none of these carries no label and no state key.

The human output ends with "kept set: <n> entries, <m> due (niwa list
--kept)": the files reaped units' keep records named and the ones a person
discarded with niwa discard, moved into ~/.niwa/w-<key>/kept-files/ before
their instances went. An entry is due
while either of its parts (files/, discarded/) is past its due date; a pass
removes a due part a day after it first showed it due. When the kept set is
at or past its size limit ([session.removal] kept_set_max_gib, 5 GiB by
default) a warning line follows, naming its size and the limit.

With --kept, lists every kept-set entry by instance, moved time and due
state, with each file's path in the unit and its size, never its contents.
With --kept --json, emits the same as a JSON array of {instance, entry,
path, moved, state[, files][, discarded][, error]} records, each part
{due, state[, first_shown_due], files: [{path, bytes}]}.`,
	Args: cobra.NoArgs,
	RunE: runList,
}

func runList(cmd *cobra.Command, args []string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("getting working directory: %w", err)
	}

	class, err := workspace.ClassifyCwd(cwd)
	if err != nil {
		return fmt.Errorf("classifying working directory: %w", err)
	}
	if class.Class == workspace.CwdOutside {
		return fmt.Errorf("not inside a niwa workspace or instance")
	}

	if listKept {
		return runListKept(cmd.OutOrStdout(), class.WorkspaceRoot, listJSON, time.Now())
	}

	if listProtected {
		return runListProtected(cmd.OutOrStdout(), class.WorkspaceRoot, listJSON)
	}

	records, err := workspace.EnumerateInstanceRecords(class.WorkspaceRoot)
	if err != nil {
		return fmt.Errorf("enumerating instances: %w", err)
	}
	now := time.Now()
	resume := annotateFromSessionMappings(records, class.WorkspaceRoot, defaultJobsDir(), now)
	markBeingMade(records)
	protected := readProtectView(class.WorkspaceRoot)
	protectedEntries, protectedUnsure := map[string]*protect.Entry{}, map[string]string{}
	for i := range records {
		p := records[i].Path
		records[i].Protected, protectedEntries[p], protectedUnsure[p] = protected.protected(p)
	}
	// The unit records the removal pass leaves, each matched against the
	// instance's ledger on the machine, so a record niwa didn't write is
	// never read as a state.
	ledger := removal.NewLedgerStore(enginebase.HomeDir(), class.WorkspaceRoot)

	if listJSON {
		// Always emit a JSON array (never null) so consumers can iterate
		// unconditionally, even when no instances exist.
		if records == nil {
			records = []workspace.InstanceRecord{}
		}
		// Each record is read from the one copy in its instance, the same
		// file `niwa authority show` reads, so the two can't disagree.
		for i := range records {
			records[i].Authority = listAuthority(records[i].Path)
			records[i].Unit = listUnit(ledger, records[i].Path, now)
		}
		enc := json.NewEncoder(cmd.OutOrStdout())
		if err := enc.Encode(records); err != nil {
			return fmt.Errorf("encoding list JSON: %w", err)
		}
		return nil
	}

	if len(records) == 0 {
		fmt.Fprintln(cmd.OutOrStdout(), "No instances found.")
		protected.footer(cmd.OutOrStdout())
		keptListFooter(cmd.OutOrStdout(), class.WorkspaceRoot, now)
		return nil
	}
	for _, r := range records {
		line := r.Name
		if r.KeepAlive {
			line += keepAliveMarker
		}
		if r.AcceptsSessionMessages {
			line += acceptsSessionMessagesMarker
		}
		entry := protectedEntries[r.Path]
		if entry != nil {
			line += protectedMarker
		}
		line += listStateLabel(r.State)
		fmt.Fprintln(cmd.OutOrStdout(), line)
		if entry != nil {
			fmt.Fprintf(cmd.OutOrStdout(), "  protected by: %s\n", protectedBy(*entry))
		}
		if why := protectedUnsure[r.Path]; why != "" {
			fmt.Fprintf(cmd.OutOrStdout(), "  protected: niwa can't tell, so it keeps the instance: %s\n", why)
		}
		// What the last removal pass found, from the unit record it left.
		for _, l := range unitStateLines(removal.ReadUnit(ledger, r.Path), now) {
			fmt.Fprintf(cmd.OutOrStdout(), "  %s\n", l)
		}
		// The name the session answers to, as the dispatch recorded it. It
		// was validated against the forwarded-name shape when the join filled
		// it, so what prints here is never raw mapping content.
		if r.SessionName != "" {
			fmt.Fprintf(cmd.OutOrStdout(), "  session name: %s\n", r.SessionName)
		}
		if r.DispatchProfile != "" {
			fmt.Fprintf(cmd.OutOrStdout(), "  dispatch profile: %s\n", r.DispatchProfile)
		}
		// A dispatched session's handle is printed once, by the dispatch that
		// created it, and then lives in scrollback. For an agent that will not
		// hand over a session mid-turn the terminal never attached in the first
		// place, so resuming later is the only way the session is ever reached
		// -- and the developer has to still have the terminal that started it.
		// This is the second place to look, and it is the one they already run
		// to see what is here.
		if cmdline := resume[r.Path]; cmdline != "" {
			fmt.Fprintf(cmd.OutOrStdout(), "  resume: %s\n", cmdline)
		}
	}
	protected.footer(cmd.OutOrStdout())
	keptListFooter(cmd.OutOrStdout(), class.WorkspaceRoot, now)
	return nil
}

// listStateLabel is the label the human output puts after a name for a list
// state, "" for none.
func listStateLabel(state string) string {
	switch state {
	case workspace.ListStateHalfMade:
		return halfMadeLabel
	case workspace.ListStateBeingMade:
		return beingMadeLabel
	case workspace.ListStateHalfRemoved:
		return halfRemovedLabel
	}
	return ""
}

// markBeingMade turns each half-made record whose instance lock is held into
// a being-made one. A create holds the lock from its claim until the instance
// is ready, and the OS drops the lock when the create dies, so a lock that is
// free says the create stopped. The probe is one non-blocking try, released at
// once. A lock that can't be probed (no flock here, no home directory) leaves
// the record half-made. The claim file's pid is not used: it is removed before
// the clones start.
func markBeingMade(records []workspace.InstanceRecord) {
	for i := range records {
		if records[i].State != workspace.ListStateHalfMade {
			continue
		}
		release, err := instancelock.TryFunc(records[i].Path, instancelock.Holder("list"))
		if err == nil {
			if release != nil {
				release()
			}
			continue
		}
		if errors.Is(err, workspace.ErrLockHeld) {
			records[i].State = workspace.ListStateBeingMade
		}
	}
}

// annotateFromSessionMappings joins the instance records against the
// workspace's session mapping store, which is opened once and answers two
// questions at the same time.
//
// It fills each record's KeepAlive flag from the Claude Code job-entry liveness
// signal: an instance is reported kept-alive when some mapping points at it
// with KeepAlive recorded AND that mapping's session is still live (its job
// entry exists, the same rule the reaper uses). A kept-alive session that has
// since been deleted reports nothing -- its self-wake died with the session,
// so the report reflects sessions being kept alive NOW, not past opt-ins.
//
// It sets each record's AcceptsSessionMessages flag when any mapping pointing
// at the instance recorded the behavior, with NO liveness check. The grant was made
// when the session launched, so it is reported for as long as the instance
// exists, including after the session has finished or been deleted.
//
// It returns, keyed by instance path, the command that steps back into the
// session an instance is backed by, for the instances niwa can name one for.
// A store read failure degrades to no annotation and no commands, which leaves
// both flags false and the name empty; list must stay usable with a partially
// written store.
//
// It also fills each record's SessionName from the mapping with the latest
// Created time for that instance. The value is checked against
// authcheck.SessionNamePattern before it is used, because mapping files are
// writable by any same-user process and the name reaches a terminal; a value
// that fails the check counts as absent. There is no fallback to an older
// mapping's name: the newest mapping is the session currently backing the
// instance, and an older name belongs to a session it replaced. The resume
// command deliberately keeps its own, pre-existing selection (the last
// mapping, in session-id order, that yields a non-empty resume command), so an
// instance with several mappings can show a name and a resume command from
// different ones; changing resume is out of scope for the name.
func annotateFromSessionMappings(records []workspace.InstanceRecord, workspaceRoot, jobsDir string, now time.Time) map[string]string {
	mappings, err := workspace.ListSessionMappings(workspaceRoot)
	if err != nil || len(mappings) == 0 {
		return nil
	}
	keptAlive := make(map[string]bool)
	accepting := make(map[string]bool)
	resume := make(map[string]string)
	// newest is the latest-Created mapping per instance path. It is chosen
	// before its name is checked: a newer mapping whose name is empty or fails
	// the check hides an older one's rather than falling back to it. Ties keep
	// the first in session-id order.
	newest := make(map[string]workspace.SessionMapping)
	for _, m := range mappings {
		if m.KeepAlive && sessionLive(jobsDir, m.SessionID, now) {
			keptAlive[m.InstancePath] = true
		}
		if m.AcceptsSessionMessages {
			accepting[m.InstancePath] = true
		}
		if cmdline := sessionResumeCommand(m); cmdline != "" {
			resume[m.InstancePath] = cmdline + sessionResumeNote(m)
		}
		if cur, ok := newest[m.InstancePath]; !ok || m.Created.After(cur.Created) {
			newest[m.InstancePath] = m
		}
	}
	for i := range records {
		if keptAlive[records[i].Path] {
			records[i].KeepAlive = true
		}
		if accepting[records[i].Path] {
			records[i].AcceptsSessionMessages = true
		}
		if m, ok := newest[records[i].Path]; ok && authcheck.SessionNameRe.MatchString(m.SessionName) {
			records[i].SessionName = m.SessionName
		}
		// The dispatch identity and caller come from the same newest mapping,
		// each checked against the shape niwa writes, for the same reason the
		// name is: a mapping file is writable by any same-user process.
		if m, ok := newest[records[i].Path]; ok {
			if authority.ValidDispatchID(m.DispatchID) {
				records[i].DispatchID = m.DispatchID
			}
			if authority.ValidSessionID(m.ParentSessionID) {
				records[i].ParentSessionID = m.ParentSessionID
			}
			if config.ValidProfileName(m.DispatchProfile) {
				records[i].DispatchProfile = m.DispatchProfile
			}
			if lineage.ValidPurpose(m.Purpose) {
				records[i].Purpose = m.Purpose
			}
		}
	}
	return resume
}

// listPersonNote follows the resume command in niwa list for an agent whose
// workers niwa reaches with its own commands, as reentryPersonNote does in
// dispatch's hints: attaching is for a person at a terminal. The list prints
// no niwa lines after it, so the note names the commands.
const listPersonNote = "  # for a person at a terminal; a session uses niwa sessions and niwa stop"

// sessionResumeNote is listPersonNote when the agent m records declares that
// niwa reaches its workers, and "" otherwise.
func sessionResumeNote(m workspace.SessionMapping) string {
	ag, err := agent.ParseAgent(m.Agent)
	if err != nil {
		return ""
	}
	if spec, ok := enginebase.DispatchLaunchSpec(ag); ok && spec.NiwaReaches {
		return listPersonNote
	}
	return ""
}

// sessionResumeCommand returns the command that steps back into the session m
// records, or "" when niwa cannot name one it is sure works.
//
// Every part of it comes from the recorded agent's own launch declaration --
// the binary, the resume verb, and what counts as a handle -- so no agent name
// and no verb is written here. An agent niwa cannot launch, or one that
// declares no way back into a session, yields nothing rather than a guess.
func sessionResumeCommand(m workspace.SessionMapping) string {
	ag, err := agent.ParseAgent(m.Agent)
	if err != nil {
		return ""
	}
	spec, ok := enginebase.DispatchLaunchSpec(ag)
	if !ok {
		return ""
	}
	handle := m.Handle
	if handle == "" {
		// A mapping written before the handle was recorded. The session id
		// stands in only where the declaration says the two are the same
		// string; for an agent whose verbs take something else, niwa does not
		// have the handle and says nothing rather than printing a command that
		// fails at the binary.
		if spec.Records.Handle != agentplan.HandleSessionID {
			return ""
		}
		handle = m.SessionID
	}
	// The instance directory is what the grant names, and the mapping already
	// records it. A mapping written without one yields a command with no grant
	// rather than one naming nothing -- inherited from the constructor, not
	// re-checked here.
	return reentryCommand(spec, handle, m.InstancePath)
}
