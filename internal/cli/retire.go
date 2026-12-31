package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/buildinfo"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/shellword"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	// verbRetire names niwa retire in its refusals and its lock holder line.
	verbRetire = "retire"

	retireJSONFlag      = "json"
	retireWorkspaceFlag = "workspace"
	retireOverrideFlag  = "override-not-over"
)

func init() {
	rootCmd.AddCommand(newRetireCmd())
}

// newRetireCmd builds the niwa retire command. A function rather than a
// package variable so each test gets its own flags.
func newRetireCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "retire [--workspace <root-or-name>] [--override-not-over] [--json] <target>",
		Short: "Mark one stopped dispatched instance over and remove it",
		Long: `Mark the instance of one stopped dispatched session over, and have it
removed the way niwa reap removes a marked unit.

The target names the session the way niwa stop takes it: by its instance
name, its full instance path, its session id, its session name, its short id
or its dispatch id. The workspace is the one the working directory is in, or
the one --workspace names by its root path or its registry name.

niwa places its caller first. A person at a terminal may retire any
dispatched session's instance. A dispatched session that niwa identifies by
its caller key may retire the sessions in its own dispatch subtree, and the
mark records it as that session. Any other agent, and a caller niwa can't
place, is refused, and the refusal names niwa retire and who may run it.

retire refuses when its working directory, or the working directory of a
process it runs under, is inside the instance it would remove, and when niwa
can't tell because the instances or the process listing can't be read, or a
process it runs under can't be accounted for. It
refuses from a reap's on-reap command. It refuses a session that is still
working; stop it first with niwa stop.

It retires one session. When another session uses the same instance, running or
stopped, retire refuses, and names it when niwa can tell which one it is. Once
neither is needed, a person runs niwa destroy <name>, which removes the instance
and the sessions Claude Code still lists for it.

Under the instance's lock, retire writes the unit's mark and takes the unit
through the same steps a reap pass takes a marked unit: the removal rule, the
launch-record check, the before-removal gate (asked with step retire), the
session vet and the removal itself. It passes no force flag and stops no
process. A unit something keeps keeps its mark, and the next reap pass carries
on from it; retire prints what kept it. Its session is over all the same, so
when the workspace declares [session.on_reap], retire runs that command for
each stopped session of a kept unit, keeping the session's record for the reap
that later removes the instance, and prints a warning naming the reason when a
run doesn't succeed.

When the workspace's over command last answered not over for the unit, retire
refuses unless --override-not-over is given. Only a person may override:
retire then asks the person at the controlling terminal to type a code before
it goes on. With no terminal it refuses.

--json prints one niwa.retire/v1 document on success, kept units included,
and one niwa.refusal/v1 document on a refusal.`,
		Args: cobra.ArbitraryArgs,
		RunE: runRetire,
	}
	cmd.Flags().StringP(retireWorkspaceFlag, "w", "", "the workspace, by its root path or its registry name")
	cmd.Flags().Bool(retireOverrideFlag, false, "retire the instance although its over command answered not over, after a code typed at the terminal")
	cmd.Flags().Bool(retireJSONFlag, false, "print a niwa.retire/v1 document, or a niwa.refusal/v1 document on a refusal")
	cmd.SetFlagErrorFunc(usageFlagError(verbRetire, retireJSONFlag))
	return cmd
}

// retireDoc is the niwa.retire/v1 document.
type retireDoc struct {
	Schema       string                   `json:"schema"`
	Session      clidoc.Session           `json:"session"`
	Removed      bool                     `json:"removed"`
	KeptBy       []clidoc.UnitKeep        `json:"kept_by"`
	KeptReason   string                   `json:"kept_reason,omitempty"`
	Disagreement *clidoc.UnitDisagreement `json:"disagreement,omitempty"`
	// Attribution is who marked the unit over, from the mark; left out when
	// the mark records none.
	Attribution *attribution.Attribution `json:"attribution,omitempty"`
	// Released is every item a release let go when the instance was
	// removed; left out when there was none.
	Released []clidoc.Released `json:"released,omitempty"`
	// OnReap is the on-reap run retire made for each session of a kept
	// unit; left out when the unit was removed or no command is declared.
	OnReap []retireOnReapDoc `json:"on_reap,omitempty"`
}

// retireOnReapDoc is one on-reap run in a niwa.retire/v1 document.
type retireOnReapDoc struct {
	SessionID string `json:"session_id"`
	Succeeded bool   `json:"succeeded"`
	Reason    string `json:"reason,omitempty"`
}

// retireRefusal is a refusal of retire's own, whose line is the whole text a
// person reads. Its document's detail is the line without the leading
// "niwa: ".
type retireRefusal struct {
	reason string
	text   string
}

func (e *retireRefusal) Error() string         { return e.text }
func (e *retireRefusal) RefusalReason() string { return e.reason }
func (e *retireRefusal) RefusalDetail() string { return strings.TrimPrefix(e.text, "niwa: ") }

// retireRefuse is a retire refusal with reason, its line formatted.
func retireRefuse(reason, format string, args ...any) error {
	return &retireRefusal{reason: reason, text: "niwa: " + fmt.Sprintf(format, args...)}
}

func runRetire(cmd *cobra.Command, args []string) error {
	jsonOut, _ := cmd.Flags().GetBool(retireJSONFlag)
	wsValue, _ := cmd.Flags().GetString(retireWorkspaceFlag)
	wsSet := cmd.Flags().Changed(retireWorkspaceFlag)
	override, _ := cmd.Flags().GetBool(retireOverrideFlag)
	out := cmd.OutOrStdout()

	request := map[string]string{}
	if len(args) > 0 {
		request["target"] = args[0]
	}
	if wsSet {
		request["workspace"] = wsValue
	}
	if override {
		request["override_not_over"] = "true"
	}

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	err := retireCommand(ctx, out, jsonOut, args, wsSet, wsValue, override)
	return emitRefusalIfJSON(jsonOut, out, verbRetire, request, err)
}

// retireCommand checks the command line, finds the workspace root and the
// session the target names, retires its instance and prints the result.
// Every error it returns is the refusal runRetire reports.
func retireCommand(ctx context.Context, out io.Writer, jsonOut bool, args []string, wsSet bool, wsValue string, override bool) error {
	switch {
	case len(args) == 0:
		return &usageRefusal{err: usageError("niwa: error: %s needs a target", verbRetire)}
	case len(args) > 1:
		return &usageRefusal{err: usageError("niwa: error: %s takes one target, got %d arguments", verbRetire, len(args))}
	}
	target := args[0]
	if target == "" || strings.HasPrefix(target, "-") {
		_, err := resolveSessionTarget("", verbRetire, target)
		return err
	}
	if wsSet && wsValue == "" {
		return &usageRefusal{err: usageError("niwa: error: --%s needs a workspace root or name", retireWorkspaceFlag)}
	}

	root, err := sessionWorkspaceRoot(verbRetire, retireWorkspaceFlag, wsSet, wsValue)
	if err != nil {
		return err
	}
	if why := reapKeyRefusal(); why != "" {
		return retireRefuse(clidoc.ReasonInsideInstance, "cannot retire from a reap's on-reap command (%s)", why)
	}
	c, err := resolveSessionTarget(root, verbRetire, target)
	if err != nil {
		return err
	}
	res, err := retireSession(ctx, c, target, wsSet, override, retirePlace(root))
	if err != nil {
		return err
	}

	name := c.InstanceName
	if jsonOut {
		return clidoc.Encode(out, retireDocument(sessionlist.Identity(c), res, time.Now()))
	}
	for _, l := range retireLines(name, res) {
		fmt.Fprintln(out, l)
	}
	// While a program holds the instance too, --force wouldn't go past it.
	if !res.Removed {
		if items := removalpass.OwedWakeItems(root, c.InstancePath); len(items) > 0 && programHoldFunc(root, c.InstancePath, "").Reason == "" {
			way := owedWakeWay(root, []string{c.InstancePath}, items)
			if keptForWork(res.Outcome) {
				way = "push or copy out the work named above first, because removing the instance anyway deletes it too; " + strings.TrimSuffix(way, unpushedToo)
			}
			fmt.Fprintf(out, "niwa: %s\n", way)
		}
	}
	for _, l := range retireEndLines(res.Ended) {
		fmt.Fprintln(out, l)
	}
	return nil
}

// keptForWork reports whether a check that finds work, or couldn't look for it,
// kept the unit.
func keptForWork(o removalpass.UnitOutcome) bool {
	return slices.ContainsFunc(o.Checks, func(c removal.Check) bool {
		return c.Name == removal.CheckRepository || c.Name == removal.CheckOutside || c.Name == removal.CheckNamedFiles
	})
}

// retirePlace places the caller of niwa retire against the workspace at
// root. A variable so a test can place its caller.
var retirePlace = func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }

// retireCallerRefusal is the refusal for a caller, placed as place, that may
// not retire the instance name with these mapped sessions, or nil when it
// may. A person may retire any dispatched session's instance. An identified
// agent may retire an instance whose every mapped session is in its dispatch
// subtree. An unidentified agent and an unknown caller retire nothing. The
// texts name niwa retire and who may run it, as niwa stop's and niwa
// cleanup's do, and don't describe how a caller would read as a person.
func retireCallerRefusal(root, name string, place attribution.Attribution, sessions []workspace.SessionMapping) error {
	switch {
	case place.IsPerson():
		return nil
	case place.Kind == attribution.Unknown:
		return retireRefuse(clidoc.ReasonCallerUnplaced, "cannot retire %s: niwa can't place this caller as a person at a terminal or as a dispatched session (%s); %s; no mark was written", name, place.Evidence, personRuns("retire "+name))
	case !place.Identified():
		return retireRefuse(clidoc.ReasonUnboundSession, "cannot retire %s: this runs in an agent session niwa can't place (%s): it carries no caller key, and niwa can't match its Claude Code session to a record niwa dispatch wrote (%s); %s, so %s; no mark was written", name, place.Evidence, unplacedAgentRoute, unplacedAgentRefusedEverywhere, personRuns("retire "+name))
	}
	links, err := callerplace.ReadLinks(root)
	if err != nil {
		return retireRefuse(retaskStateUnknown, "cannot retire %s: the session mappings or lineage entries can't be read, so niwa can't tell which sessions %s dispatched (%v); no mark was written", name, place.Session, err)
	}
	subtree := links.Subtree(place.Session)
	for _, m := range sessions {
		if !subtree[m.SessionID] {
			return retireRefuse(clidoc.ReasonSessionContext, "cannot retire %s: its session isn't in the dispatch subtree of session %s, which runs this; %s; no mark was written", name, place.Session, outsideSubtreeRoute(links, m.SessionID, "retire "+name))
		}
	}
	return nil
}

// mayList reports whether rows, Claude Code's list, may have the session of the job
// entry, which records the id session or none: a row shares an id with it, full or
// short, or works in the instance of c and isn't c's own.
func mayList(rows []removalpass.ClaudeSessionRow, c sessionlist.Candidate, entry, session string) bool {
	return len(removalpass.SessionsRootedAtInstance(rows, c.InstancePath, c.SessionID)) > 0 ||
		slices.ContainsFunc(rows, func(r removalpass.ClaudeSessionRow) bool {
			for _, listed := range []string{r.ID, r.SessionID} {
				for _, id := range []string{entry, session} {
					if listed != "" && id != "" && (strings.HasPrefix(listed, id) || strings.HasPrefix(id, listed)) {
						return true
					}
				}
			}
			return false
		})
}

// shownEntry is the path of a job entry, in quotes when its name has a character
// that can't be shown.
func shownEntry(jobsDir, entry string) string {
	path := filepath.Join(jobsDir, entry)
	if strconv.Quote(path) != `"`+path+`"` {
		return strconv.Quote(path)
	}
	return path
}

// retireLiveRefusal refuses to retire the instance of c because a session is
// live in it, for reason. It names c's own only when that one works. Another whose
// job is in the instance, though no session record of the instance names it, comes
// first, and is named only when list, Claude Code's own, gives its full id: a
// person ends the session they are told of. One that list lacks may not be in
// Claude Code's agent view either, so the refusal names its job entry and
// says when that may go. While the watcher owes a session of the instance a wake, or
// niwa can't tell, nothing of the other session is to go, and the refusal says so.
// Which command takes the session that is owed one depends on more than is read
// here, so the refusal points to the guide and names none.
func retireLiveRefusal(root, name, reason, stopPrefix, jobsDir string, onInstance []workspace.SessionMapping, c sessionlist.Candidate, list func() ([]removalpass.ClaudeSessionRow, error)) error {
	works := slices.ContainsFunc(onInstance, func(m workspace.SessionMapping) bool {
		return m.SessionID == c.SessionID && removalpass.SessionWorks(m, jobsDir, time.Now(), idleGraceWarning)
	})
	stop := stopPrefix + " " + c.SessionID
	if entry, other, found := removal.InstanceJobBesides(jobsDir, c.InstancePath, []string{c.SessionID}); found {
		holds, keep := "another session also uses this instance, and niwa can't tell for certain which one (its folder is in the instance)", "leave that session as it is"
		way := "once its work is over and niwa owes it no wake, a person stops and removes it in Claude Code's agent view (leave it when unsure, see niwa's guide held-sessions.md)"
		rows, err := list()
		if err == nil && workspace.ValidSessionID(other) && slices.ContainsFunc(rows, func(r removalpass.ClaudeSessionRow) bool { return r.SessionID == other }) {
			holds = otherSession(other) + " also uses this instance, and no session record of it says so"
		} else if err == nil && !mayList(rows, c, entry, other) {
			holds = "a session that Claude Code doesn't list also uses this instance (its folder is in the instance)"
			keep = "leave its job entry as it is (" + shownEntry(jobsDir, entry) + ")"
			way = "clear its job entry " + shownEntry(jobsDir, entry) + " only once nobody uses it, its work is over and niwa owes it no wake, and leave it when unsure (see niwa's guide held-sessions.md)"
		}
		own := ""
		if works {
			own = "; its own session is working too, stop that one with " + stop
		}
		// Asked last, so that no older answer decides what the person is told.
		if owed := removalpass.OwedWakeItems(root, c.InstancePath); len(owed) > 0 {
			next := "its work has to go on first; niwa's guide held-sessions.md says how; no mark was written; run niwa retire again after that"
			if repairable(owed) {
				next = repairFirst + own + "; no mark was written"
			}
			return retireRefuse(cleanupInstanceShared, "%v", owedWakeError("cannot retire "+name+": "+holds+"; "+keep, owed, next))
		}
		way += own + "; no mark was written; run niwa retire again after that"
		return retireRefuse(cleanupInstanceShared, "cannot retire %s: %s; %s", name, holds, way)
	}
	if works {
		return retireRefuse(cleanupSessionRunning, "cannot retire %s: its session is working; stop it first with %s", name, stop)
	}
	return retireRefuse(cleanupSessionRunning, "cannot retire %s: %s; no mark was written; run niwa retire again once that is over", name, removal.ScrubEvidence(removalpass.NamedReason(reason), removalpass.UnitEvidenceMax))
}

// retireSession retires the instance of c, which target named, for the
// caller niwa placed as place. The record checks, the caller's placement,
// the not-under-target check and the look at the instance on disk run
// first. Under the instance's lock it then reads the unit's liveness and its
// last over answer, asks a person for a confirmation when an override needs
// one, writes the mark with the caller's attribution and takes the unit
// through the pass's acting path for one unit.
func retireSession(ctx context.Context, c sessionlist.Candidate, target string, wsSet, override bool, place attribution.Attribution) (retireResult, error) {
	refuse := func(state, format string, args ...any) (retireResult, error) {
		return retireResult{}, workerRefuse(verbRetire, target, state, format, args...)
	}
	if !workspace.ValidSessionID(c.SessionID) {
		return refuse(retaskInvalidRecord, "the session's session id isn't one niwa passes to a command")
	}
	if c.InstancePath == "" || !filepath.IsAbs(c.InstancePath) {
		return refuse(retaskInvalidRecord, "the session's instance name isn't a single path element, so niwa derives no instance path from it")
	}
	name := c.InstanceName
	root := c.WorkspaceRoot

	mappings, unread, err := workspace.ReadSessionStore(root)
	if err != nil {
		return refuse(retaskStateUnknown, "the workspace's session records can't be read: %v", err)
	}
	// A staged review is removed only by niwa watch discard, which also
	// settles its record and its session. Retire names what keeps it, and
	// keeps it too when niwa can't tell whether a staged record names it.
	if keep, kept := removalpass.ReadReviewKeeps(root, mappings).Keeps(c.InstancePath); kept {
		reason := clidoc.ReasonNotDispatched
		if keep.StoreUnread {
			reason = retaskStateUnknown
		}
		return refuse(reason, "cannot retire %s: %s; no mark was written", name, removal.ScrubEvidence(keep.Reason, removalpass.UnitEvidenceMax))
	}
	onInstance := removalpass.MappingsByInstance(mappings)[filepath.Clean(c.InstancePath)]
	if why := removalpass.UnreadMayName(mappings, unread, c.InstancePath); why != "" {
		return refuse(retaskStateUnknown, "cannot retire %s: %s; no mark was written; run niwa retire again", name, removal.ScrubEvidence(why, removalpass.UnitEvidenceMax))
	}
	m, ok := removalpass.FirstEphemeral(onInstance)
	if !ok {
		return refuse(clidoc.ReasonNotDispatched, "no dispatched session is mapped to instance %s; retire removes only an instance niwa made for a session", name)
	}
	if err := retireCallerRefusal(root, name, place, onInstance); err != nil {
		return retireResult{}, err
	}
	onDisk, why, _ := cleanupInstanceOnDisk(c.InstancePath)
	if why != "" {
		return refuse(retaskStateUnknown, "%s", why)
	}
	if !onDisk {
		return refuse(retaskInstanceGone, "instance %s is gone", name)
	}

	release, err := instancelock.Take(c.InstancePath, verbRetire)
	if err != nil {
		return refuse(retaskConcurrency, "%s; try again once it is done; no mark was written", instancelock.Reason(err))
	}
	defer release()
	if err := protectWorkerRefusal(verbRetire, target, root, c.InstancePath, "; no mark was written"); err != nil {
		return retireResult{}, err
	}
	// Before the checks below: they and the removal take the instance's state file
	// as read, so a damaged one is named here, with the way on, and not by
	// whichever of them trips over it.
	if err := markerUnreadableError(c.InstancePath); err != nil {
		return refuse(retaskStateUnknown, "%v; no mark was written", err)
	}
	if err := refuseWorkerHold(verbRetire, target, root, c.InstancePath, c.SessionID, "; no mark was written"); err != nil {
		return retireResult{}, err
	}

	// The not-under-target check runs with the instance lock held, so no
	// other niwa command acts on the instance between the check and the mark.
	// The lock doesn't stop a process changing directory into the instance
	// after the check: the removal rule's tree reading (removal.readTree,
	// under this same lock in reapOneUnit) keeps the unit while any live
	// process has its working directory there.
	switch verdict, why := underTarget(ctx, root, c.InstancePath); verdict {
	case guardUnder:
		return retireResult{}, retireRefuse(clidoc.ReasonInsideInstance, "cannot retire %s from inside it; run it from a shell outside that instance (%s)", name, why)
	case guardUnknown:
		return refuse(retaskStateUnknown, "niwa can't tell whether this runs from inside instance %s: %s; no mark was written", name, why)
	}

	jobsDir, err := oneUnitJobsRoot()
	if err != nil {
		return refuse(retaskStateUnknown, "the jobs root can't be resolved: %v; no mark was written", err)
	}
	stopPrefix := "niwa stop"
	if wsSet {
		stopPrefix += " --" + stopWorkspaceFlag + " " + shellword.Token(root)
	}
	list := sync.OnceValues(func() ([]removalpass.ClaudeSessionRow, error) { return removalpass.ListClaudeSessionsFunc(ctx) })
	// Asked before the records and the listing below are read, since nothing reads
	// them again to the same end: its own listing can take a while.
	unrecorded := removalpass.UnrecordedSessionWhy(ctx, root, c.InstancePath, c.SessionID)
	// One session is retired at a time: another that uses the instance is named,
	// stopped or not, and only once it is gone does this one's state decide. One
	// Claude Code still lists isn't gone, whatever its job entry says. The records
	// are read for this alone.
	recorded, _, err := workspace.ReadSessionStore(root)
	if err != nil {
		return refuse(retaskStateUnknown, "the workspace's session records can't be read: %v", err)
	}
	for _, om := range removalpass.MappingsByInstance(recorded)[filepath.Clean(c.InstancePath)] {
		if om.SessionID == c.SessionID || !workspace.ValidSessionID(om.SessionID) {
			continue
		}
		switch verdict, _ := sessionlist.State(om.Agent, om.SessionID, jobsDir, c.InstancePath, time.Now(), idleGraceWarning); verdict {
		case sessionlist.IsUnreadable: // StoppedLiveness says why
			continue
		case sessionlist.IsGone:
			rows, err := list()
			if err != nil {
				return refuse(retaskStateUnknown, "Claude Code's session listing couldn't be read, so niwa can't tell whether another session uses instance %s: %s; no mark was written; run niwa retire again", name, removal.ScrubEvidence(err.Error(), removalpass.UnitEvidenceMax))
			}
			if !slices.ContainsFunc(rows, func(r removalpass.ClaudeSessionRow) bool { return r.SessionID == om.SessionID }) {
				continue
			}
		}
		return retireResult{}, retireRefuse(cleanupInstanceShared, "cannot retire %s: %s also uses this instance; %s; no mark was written", name, otherSession(om.SessionID), sharedWayOut(stopPrefix, name, om))
	}
	if unrecorded != "" {
		return refuse(retaskStateUnknown, "cannot retire %s: %s; no mark was written; run niwa retire again", name, removal.ScrubEvidence(unrecorded, removalpass.UnitEvidenceMax))
	}
	t := removalpass.ReapTarget{SessionID: m.SessionID, InstancePath: c.InstancePath, Agent: m.Agent, Mapping: m}
	switch live, reason := removalpass.StoppedLiveness(root, t, jobsDir, time.Now(), idleGraceWarning); live {
	case removal.LivenessLive:
		return retireResult{}, retireLiveRefusal(root, name, reason, stopPrefix, jobsDir, onInstance, c, list)
	case removal.LivenessUnreadable:
		return refuse(retaskStateUnknown, "niwa can't tell whether instance %s's session is stopped: %s; no mark was written", name, removal.ScrubEvidence(reason, removalpass.UnitEvidenceMax))
	}

	home := enginebase.HomeDir()
	ledger := removal.NewLedgerStore(home, root)
	if u := removal.ReadUnit(ledger, c.InstancePath); u.Kind == removal.UnitValid && u.Record.Answer == removal.UnitAnswerNotOver {
		said := ""
		if r := removal.ScrubEvidence(u.Record.Reason, removalpass.UnitReasonMax); r != "" {
			said = " (" + r + ")"
		}
		if !override {
			return retireResult{}, retireRefuse(clidoc.ReasonNotOver, "cannot retire %s: its over command answered not over%s; pass --%s to retire it anyway", name, said, retireOverrideFlag)
		}
		// Overriding the over command's answer is a person's decision. The
		// placement is checked before the code is asked for: an agent can give
		// itself a terminal inside its own tree, so a terminal alone isn't
		// enough.
		switch {
		case place.Kind == attribution.Agent:
			return retireResult{}, retireRefuse(clidoc.ReasonSessionContext, "cannot override for %s: overriding the over command's answer is a person's decision, and this runs in an agent session (%s); ask a person; no mark was written", name, place.Evidence)
		case !place.IsPerson():
			return retireResult{}, retireRefuse(clidoc.ReasonCallerUnplaced, "cannot override for %s: overriding the over command's answer is a person's decision, and niwa can't place this caller as a person at a terminal (%s); no mark was written", name, place.Evidence)
		}
		show := fmt.Sprintf("niwa: the over command answered not over for %s%s", name, said)
		switch err := confirmOnTerminal(show, "retire "+name+" although its over command answered not over"); {
		case errors.Is(err, errNoTerminal):
			return retireResult{}, retireRefuse(clidoc.ReasonNoTerminal, "cannot override for %s: no controlling terminal", name)
		case errors.Is(err, errNotConfirmed):
			return retireResult{}, retireRefuse(clidoc.ReasonNotConfirmed, "cannot retire %s: the code typed didn't match; nothing was written", name)
		case err != nil:
			return refuse(clidoc.ReasonFailed, "%v", err)
		}
	}

	env := removalpass.NewRemovalEnv(root, home, os.Getenv("PATH"))
	branches, err := env.ReadBranches(ctx, c.InstancePath)
	var variant *removal.GitVariantError
	if errors.As(err, &variant) {
		// Said here in full, not in the shared reason: a reap pass prints
		// that one too, and its reader has no retire to run again.
		return refuse(clidoc.ReasonFailed, "it holds a git entry not spelled .git: %s; no mark was written. Rename it to .git, or remove it if it isn't a repository, then run niwa retire again: renaming alone doesn't retire the instance, and once renamed the clone is checked like any other", removal.ScrubEvidence(variant.Path, removalpass.UnitEvidenceMax))
	}
	if err != nil {
		return refuse(clidoc.ReasonFailed, "the instance's branches can't be read, so no mark was written: %v", err)
	}
	ids := make([]string, 0, len(onInstance))
	for _, om := range onInstance {
		ids = append(ids, om.SessionID)
	}
	mark, err := removal.NewMark(c.InstancePath, removal.WriterRetire, buildinfo.Version(), removalpass.ValidSessionIDs(ids), branches, time.Now())
	if err != nil {
		return refuse(clidoc.ReasonFailed, "the mark can't be built: %v", err)
	}
	by := place
	mark.Attribution = &by
	if err := removal.WriteMark(ledger, c.InstancePath, mark); err != nil {
		return refuse(clidoc.ReasonFailed, "the mark can't be written: %v", err)
	}

	res, err := reapOneUnit(ctx, root, c.InstancePath, removeStepRetire, true)
	if err != nil {
		return refuse(clidoc.ReasonFailed, "instance %s is marked, but its removal couldn't run: %v; the next reap pass carries on from the mark", name, err)
	}
	res.MarkedBy = mark.Attribution
	if !res.Removed {
		res.Ended = endRetiredSessions(root, t, jobsDir)
	}
	return res, nil
}

// retireEnd is how the on-reap run retire made for one session of a kept
// unit went.
type retireEnd struct {
	SessionID string
	// Ran is set when the command ran and succeeded.
	Ran bool
	// Reason is why it didn't succeed, or why it wasn't run; empty when Ran.
	Reason string
}

// endRetiredSessions runs the workspace's on-reap command for each session
// mapped to the instance of t, which retire marked over and something keeps.
//
// The on-reap command closes what other tools keep per session, a koto anchor
// say, and a reap runs it only once it removes the instance. A unit retire
// marked over and a check keeps (a file outside the repositories, an
// unpushed branch) can stay for days, and its session would read as running
// all that time though it's stopped and its work is over. The command
// describes the session, not the instance's files, so retire runs it now.
//
// The mapping is left as it is: the instance and its session are still
// there, and the reap that later removes them settles the mapping, running
// the command a second time. Liveness is read again first, under the lock
// retire holds and over the same mappings the runs are made for, so a
// session that started working again during the removal steps, or a mapping
// written since, gets no unchecked run. Nothing is run, and nothing returned, when the workspace
// declares no command.
func endRetiredSessions(root string, t removalpass.ReapTarget, jobsDir string) []retireEnd {
	step := removalpass.NewOnReapStep(root, reapStderr)
	if !step.Declared() {
		return nil
	}
	mappings, err := workspace.ListSessionMappings(root)
	if err != nil {
		return []retireEnd{{SessionID: t.SessionID, Reason: "not run: the session records can't be read again: " + removal.ScrubEvidence(err.Error(), removalpass.UnitEvidenceMax)}}
	}
	onInstance := removalpass.MappingsByInstance(mappings)[filepath.Clean(t.InstancePath)]
	if len(onInstance) == 0 {
		return nil
	}
	notRun := func(reason string) []retireEnd {
		ends := make([]retireEnd, 0, len(onInstance))
		for _, m := range onInstance {
			ends = append(ends, retireEnd{SessionID: m.SessionID, Reason: "not run: " + removal.ScrubEvidence(reason, removalpass.UnitEvidenceMax)})
		}
		return ends
	}
	switch live, reason := removalpass.StoppedLivenessOf(root, t, mappings, jobsDir, time.Now(), idleGraceWarning); live {
	case removal.LivenessLive:
		return notRun(reason)
	case removal.LivenessUnreadable:
		return notRun("niwa can't tell whether its session is stopped: " + reason)
	}
	ends := make([]retireEnd, 0, len(onInstance))
	for _, m := range onInstance {
		step.LastWarning = ""
		outcome := step.Run(removalpass.RemovedSession{SessionID: m.SessionID, ReapKey: removalpass.ReapKeyFor(m), InstancePath: m.InstancePath})
		e := retireEnd{SessionID: m.SessionID, Ran: outcome == removalpass.OnReapSucceeded}
		if !e.Ran {
			e.Reason = step.LastWarning
			if e.Reason == "" {
				e.Reason = "the command didn't succeed"
			}
		}
		ends = append(ends, e)
	}
	return ends
}

// retireEndLines is what retire prints for each on-reap run it made for a
// kept unit: a line saying the command ran, or a warning saying it didn't
// and why, and that what it closes for the session is still open.
func retireEndLines(ends []retireEnd) []string {
	var lines []string
	for _, e := range ends {
		id := removalpass.ScrubOnReapText(e.SessionID, 80)
		if e.Ran {
			lines = append(lines, fmt.Sprintf("niwa: ran the on-reap command for session %s: its session is over, though its instance is kept", id))
			continue
		}
		lines = append(lines, fmt.Sprintf("niwa: warning: the on-reap command didn't succeed for session %s (%s), so what it closes for the session is still open and the session reads as running; a later niwa reap runs it again once it removes the instance", id, e.Reason))
	}
	return lines
}

// retireKeeps is every check that kept the unit, in rule order, capped and
// scrubbed the way the unit record stores them.
func retireKeeps(o removalpass.UnitOutcome) []removal.UnitKeep {
	keeps := []removal.UnitKeep{}
	for i, c := range o.Checks {
		if i == removalpass.UnitKeepsMax {
			break
		}
		k := removal.UnitKeepOf(c)
		k.Evidence = removal.ScrubEvidence(k.Evidence, removalpass.UnitEvidenceMax)
		if len(k.Paths) > removalpass.UnitKeepPathsMax {
			k.Paths = k.Paths[:removalpass.UnitKeepPathsMax]
		}
		for j, p := range k.Paths {
			k.Paths[j] = removal.ScrubEvidence(p, removalpass.UnitEvidenceMax)
		}
		keeps = append(keeps, k)
	}
	return keeps
}

// retireKeptReason is the acting step's refusal that kept a unit the rule
// let go, or why the pass didn't finish with it; empty when a check or a
// disagreement kept it.
func retireKeptReason(o removalpass.UnitOutcome) string {
	if o.Disagreement != nil || len(o.Checks) > 0 {
		return ""
	}
	if o.Reason != "" {
		return removal.ScrubEvidence(o.Reason, removalpass.GateReasonMax)
	}
	return "the removal didn't reach the unit; the next reap pass carries on from the mark"
}

// retireDocument is the niwa.retire/v1 document for res, with each keep's
// due worked out at now.
func retireDocument(s clidoc.Session, res retireResult, now time.Time) retireDoc {
	doc := retireDoc{Schema: clidoc.KindRetire, Session: s, Removed: res.Removed, KeptBy: []clidoc.UnitKeep{}, Attribution: res.MarkedBy}
	if res.Removed {
		doc.Released = removalpass.ReleasedDocs(res.Outcome.Released)
		return doc
	}
	o := res.Outcome
	for _, k := range retireKeeps(o) {
		doc.KeptBy = append(doc.KeptBy, clidoc.UnitKeep{
			Check:    string(k.Check),
			Paths:    k.Paths,
			Evidence: k.Evidence,
			Review:   docTime(k.Review),
			Due:      k.Due(now),
		})
	}
	if g := removalpass.ScrubDisagreement(o.Disagreement); g != nil {
		doc.Disagreement = &clidoc.UnitDisagreement{Step: g.Step, Message: g.Message}
		if !g.At.IsZero() {
			doc.Disagreement.At = g.At.UTC().Format(time.RFC3339)
		}
	}
	doc.KeptReason = retireKeptReason(o)
	for _, e := range res.Ended {
		doc.OnReap = append(doc.OnReap, retireOnReapDoc{SessionID: e.SessionID, Succeeded: e.Ran, Reason: e.Reason})
	}
	return doc
}

// retireLines is what retire prints for res: one line when it removed the
// instance, and for a kept one the line naming what kept it, then one line
// for each further check that kept it.
func retireLines(name string, res retireResult) []string {
	if res.Removed {
		return []string{fmt.Sprintf("niwa: retired %s and removed it", name)}
	}
	o := res.Outcome
	retired := "niwa: retired " + name + markedByPhrase(res.MarkedBy)
	if g := removalpass.ScrubDisagreement(o.Disagreement); g != nil {
		return []string{fmt.Sprintf("%s; kept by a disagreement: %s refused: %s", retired, g.Step, g.Message)}
	}
	if keeps := retireKeeps(o); len(keeps) > 0 {
		// A keep names its paths, or its evidence when it has none. A
		// repository check's evidence comes first: it names the branches
		// and how they stand (not pushed, or pushed but not matched by
		// content), which its paths alone don't say. So does the evidence
		// of a keep in a job directory: it names the session and the
		// directory.
		detail := func(k removal.UnitKeep) string {
			if (k.Check == removal.CheckRepository || removalpass.JobPaths(k.Paths)) && k.Evidence != "" {
				return k.Evidence
			}
			if len(k.Paths) > 0 {
				return strings.Join(k.Paths, ", ")
			}
			return k.Evidence
		}
		lines := []string{fmt.Sprintf("%s; kept by %s: %s", retired, removal.ScrubEvidence(string(keeps[0].Check), 40), detail(keeps[0]))}
		for _, k := range keeps[1:] {
			lines = append(lines, fmt.Sprintf("niwa: also kept by %s: %s", removal.ScrubEvidence(string(k.Check), 40), detail(k)))
		}
		return lines
	}
	reason := retireKeptReason(o)
	if o.ReasonClass == clidoc.AnswerCouldNotCheck {
		reason = removalpass.KeptWord(o.ReasonClass) + ": " + reason
	}
	return []string{fmt.Sprintf("%s; kept: %s", retired, reason)}
}

// markedByPhrase names who marked a kept unit over, for its line: " (marked
// by a person)" or " (marked by agent <session>)". Empty for a mark that
// records no attribution.
func markedByPhrase(a *attribution.Attribution) string {
	switch {
	case a == nil:
		return ""
	case a.IsPerson():
		return " (marked by a person)"
	case a.Identified():
		return " (marked by agent " + a.Session + ")"
	case a.Kind == attribution.Agent:
		return " (marked by an unidentified agent)"
	}
	return " (marked by an unplaced caller)"
}
