package removalpass

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// DispatchBackstopTTL bounds how long a dispatch-named, unmapped instance may
// sit before the reaper backstop reclaims it. It is chosen far longer than the
// worst-case dispatch wall-clock (a clone plus a bounded capture poll is
// seconds to low tens of seconds), so a healthy in-flight dispatch is always
// younger than the TTL and is never reaped (DESIGN Decision 4, R38).
//
// This TTL governs ONLY the name+TTL backstop for UNMAPPED orphan instances
// (the SIGKILL-before-mapping case, SelectBackstopTargets). It is unrelated to
// session liveness: a MAPPED instance is reclaimed by the primary sweep on the
// entry-present rule (sessionLive, job_state.go), never on this TTL. The two
// concerns are deliberately separate -- this constant ages unmapped instances,
// not job-state.
const DispatchBackstopTTL = 30 * time.Minute

// reapNotice is what a reclaimed instance says about itself, empty when the
// reclamation needs no explanation.
//
// Most reclamations follow something the developer did: they deleted the
// session, and the instance going with it is the thing they asked for. A count
// is enough for that. Reclaiming on idleness follows nothing they did -- they
// walked away, and a directory disappeared -- so that one names the instance
// and the rule. Learning it from a resume into a missing directory instead is
// the failure this line exists to prevent.
type reapNotice struct {
	Name   string
	Reason string
}

// ReapTarget pairs an instance the reaper has selected for reclamation with the
// session mapping that justifies it. The session id is carried so the mapping
// entry can be deleted after the instance is destroyed.
type ReapTarget struct {
	SessionID    string
	InstancePath string

	// Agent is the mapping's recorded agent, carried so the verdict can be
	// re-asked immediately before the destroy without re-reading the mapping.
	Agent string

	// Notice explains the reclamation when it followed nothing the developer
	// did, and is zero otherwise. See reapNotice.
	Notice reapNotice

	// Mapping is the whole session mapping, which the on-reap command reads
	// the reap key from and which is kept when that command fails.
	Mapping workspace.SessionMapping
}

// maxSparedNamesListed bounds how many instance names one line carries before
// it stops naming them individually.
const maxSparedNamesListed = 3

// ReportSparedInstances says what the sweep left alone and why.
//
// It goes to stderr rather than to the command's own output because the sweep
// runs at the top of a dispatch, a create, and a watch -- underneath something
// the developer actually asked for -- so this is a note about the sweep rather
// than a result of that command.
//
// It is deliberately two lines rather than one per instance. The condition is
// permanent: an instance whose liveness cannot be read is spared on every sweep
// forever, and every sweep runs under a command somebody ran for another
// reason. A report that grew with the number of spared instances would be
// training to ignore it within a day, and a warning nobody reads crowds out
// the ones they would have read.
//
// The headline speaks for this sweep and leaves what happened to the reason.
// Three different things land here -- an instance whose agent offers no
// liveness signal at all, one whose turn finished and left work niwa could not
// attach to a session, and one whose liveness could not be read this time --
// so a headline that asserted any of them would print something false about
// the others every time they came up.
//
// The last of those is why the headline stopped claiming no sweep will ever
// reclaim these. That was true while every reason here was permanent. An
// unreadable probe is not: a stat that failed once may answer next time, and a
// sweep that says the instance is yours forever would be sending the developer
// to niwa destroy for a condition that may already have cleared.
func ReportSparedInstances(w io.Writer, spared []SparedInstance) {
	if len(spared) == 0 {
		return
	}
	// Names and reasons come from the instances and the records in them, so
	// each passes removal.ScrubEvidence: a reason before it is grouped, so
	// two that differ only in what scrubbing removes share a line, and
	// again, unchanged, where it is printed; a name where it is printed.
	type sparedKey struct{ answer, reason string }
	byReason := map[sparedKey][]string{}
	var order []sparedKey
	held, failed := false, false
	for _, s := range spared {
		key := sparedKey{answer: s.Answer, reason: removal.ScrubEvidence(s.Reason, 200)}
		if key.answer != clidoc.AnswerCouldNotCheck {
			key.answer = clidoc.AnswerHeld
			held = true
		} else {
			failed = true
		}
		if _, seen := byReason[key]; !seen {
			order = append(order, key)
		}
		byReason[key] = append(byReason[key], s.Name)
	}
	for _, key := range order {
		reason := key.reason
		names := byReason[key]
		listed := names
		suffix := ""
		if len(listed) > maxSparedNamesListed {
			listed = listed[:maxSparedNamesListed]
			suffix = fmt.Sprintf(" and %d more", len(names)-maxSparedNamesListed)
		}
		fmt.Fprintf(w, "niwa: kept %d instance(s) this sweep would not reclaim (%s%s): %s: %s\n",
			len(names), scrubJoined(listed, 80), suffix, KeptWord(key.answer), removal.ScrubEvidence(reason, 200))
	}
	// The name rather than the path, because that is what the command takes.
	// A kept instance holds something its session left; one niwa couldn't
	// check isn't known to be anyone's, so its hint is to look again.
	if held {
		fmt.Fprintf(w, "niwa: reclaim one with `niwa destroy <name>` when you are done with its session\n")
	}
	if failed {
		fmt.Fprintf(w, "niwa: a check couldn't run for some of them; the next reap asks again\n")
	}
}

// scrubJoined joins names with ", ", each through removal.ScrubEvidence cut
// to max characters.
func scrubJoined(names []string, max int) string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = removal.ScrubEvidence(n, max)
	}
	return strings.Join(out, ", ")
}

// SparedInstance is an instance the sweep left alone -- because it could not
// read whether the session was still there, or because the instance is marked
// to be kept -- with the reason in the words a user needs to understand why
// their disk is not getting emptier.
//
// Name rather than path, because `niwa destroy` takes a name and a report that
// prints one thing while telling you to type another is a report you have to
// translate before you can act on it.
type SparedInstance struct {
	Name   string
	Reason string
	// Answer is held for an instance kept for something found in it, and
	// could-not-check for one kept because a read couldn't finish. Empty reads
	// as held.
	Answer string
}

// RecordedSessionAnswer is the answer of an instance spared for a recorded
// session: a record of an agent that never removes one is something found,
// and a store niwa can't find or a record it can't read is a check that
// couldn't run.
func RecordedSessionAnswer(reason string) string {
	if strings.Contains(reason, "never removes a session's record") {
		return clidoc.AnswerHeld
	}
	return clidoc.AnswerCouldNotCheck
}

// SelectReapTargets joins the workspace's instances against their session
// mappings and returns the targets eligible for reclamation. An instance is
// eligible only when it is marked ephemeral AND its session is dead by
// sessionLive (DESIGN Decision 6, R11).
//
// The join is keyed on instance_path: EnumerateInstanceRecords supplies the set
// of instances actually on disk (and whether each is ephemeral), while the
// mapping supplies the session_id liveness key. An instance with no mapping is
// never a target (no session to declare dead, and no ephemeral provenance). A
// mapping whose instance is gone from disk is skipped here;
// SelectStoredMappingTargets walks those.
//
// This function performs NO destruction and touches no instance directory, so
// the selection logic is unit-testable against fixture mappings and a fixture
// jobs tree, independent of the real destroy path.
func SelectReapTargets(workspaceRoot, jobsDir string, now time.Time, grace *sessionlist.GraceWarning) ([]ReapTarget, []SparedInstance, error) {
	var unreadable []SparedInstance

	mappings, err := workspace.ListSessionMappings(workspaceRoot)
	if err != nil {
		return nil, nil, fmt.Errorf("listing session mappings: %w", err)
	}
	records, err := workspace.EnumerateInstanceRecordsWith(workspaceRoot, mappings)
	if err != nil {
		return nil, nil, fmt.Errorf("enumerating instances: %w", err)
	}
	byPath := MappingsByInstance(mappings)

	var targets []ReapTarget
	for _, rec := range records {
		// Never target a developer instance. The ephemeral marker is the
		// load-bearing guard: without it, no TTL or dead session can justify
		// reclamation.
		if !rec.Ephemeral {
			continue
		}

		// Double-check a mapping itself carries the ephemeral marker. The
		// record's Ephemeral flag is derived from the store, but reading it
		// straight off the mapping keeps the never-reap-non-ephemeral guarantee
		// local to this decision. Marked ephemeral by the store but with no
		// such mapping to read a session id from: skip rather than guess.
		// Without a session id the liveness rule cannot run, and reaping on
		// the marker alone would risk an instance whose session is still live.
		named := byPath[filepath.Clean(rec.Path)]
		mapping, ok := FirstEphemeral(named)
		if !ok {
			continue
		}
		if why := UnplacedMapping(mappings, rec.Path); why != "" {
			unreadable = append(unreadable, SparedInstance{Name: filepath.Base(rec.Path), Reason: why, Answer: clidoc.AnswerCouldNotCheck})
			continue
		}

		// Which liveness rule applies is the launching agent's own
		// declaration, and the mapping records which agent that was. An agent
		// niwa launches no worker for, one whose sessions leave no signal that
		// distinguishes a live session from a deleted one, or a mapping whose
		// recorded agent will not parse at all, each give this reaper no
		// evidence -- and with no evidence it must not act. Sparing an instance
		// nobody is using costs a directory; reclaiming one a resumable session
		// still lives in costs the work in it, which is the failure this whole
		// rule exists to prevent.
		//
		// It is reported rather than skipped in silence, for the reason
		// ReportSparedInstances gives: this is the runtime half of a gap the
		// capability table declares, and a declared gap nobody can observe
		// while it is happening is only half declared.
		verdict, reason := sessionlist.State(mapping.Agent, mapping.SessionID, jobsDir, rec.Path, now, grace)
		name := mapping.InstanceName
		if name == "" {
			name = filepath.Base(rec.Path)
		}
		switch verdict {
		case sessionlist.IsUnreadable:
			unreadable = append(unreadable, SparedInstance{Name: name, Reason: reason, Answer: clidoc.AnswerCouldNotCheck})
			continue
		case sessionlist.IsLive:
			// Still there -- running, between turns, or waiting to be come
			// back to. Only a session proven finished with is reclaimed.
			continue
		}
		// One instance can be named by more than one mapping: a stopped
		// worker continued in the same instance, say, beside the session it
		// continued. The instance goes only once every session mapped to it
		// is gone; judging one of them alone would take a stopped session's
		// instance while that session still exists (#534).
		if v, r := otherMappingsState(named, mapping, jobsDir, rec.Path, now, grace); v != sessionlist.IsGone {
			if v == sessionlist.IsUnreadable {
				unreadable = append(unreadable, SparedInstance{Name: name, Reason: r, Answer: clidoc.AnswerCouldNotCheck})
			}
			continue
		}
		var notice reapNotice
		if reason != "" {
			notice = reapNotice{Name: name, Reason: reason}
		}

		// Defense in depth against the data-loss class this reaper fixes: even
		// if the mapping-keyed liveness rule above reads the session as dead
		// (a stale or mis-keyed mapping), never destroy an instance a live
		// Claude Code session is currently rooted in. A dispatched worker
		// launches with cmd.Dir == its instance, so its job-state cwd points at
		// the instance directory; if any present job's cwd resolves inside this
		// instance, a session is still working there and it must be spared.
		//
		// The record check is the same guard read agent-neutrally, for a worker
		// whose harness keeps no job state niwa can see. An instance that
		// reaches this line had its mapped session read as gone above, so
		// nothing about it has been reported yet. A reason the guard gives --
		// another agent's store niwa can't find, or one it can't read -- is
		// reported, since otherwise the instance would be kept on every sweep
		// with nothing saying why (niwa#983). A plain rooted worker gives no
		// reason and needs none: the instance goes when the worker does.
		if InstanceHasLiveJob(jobsDir, rec.Path) {
			continue
		}
		if why, recorded := instanceHasRecordedSession(rec.Path, now, grace); recorded {
			if why != "" {
				unreadable = append(unreadable, SparedInstance{Name: name, Reason: why, Answer: RecordedSessionAnswer(why)})
			}
			continue
		}

		targets = append(targets, ReapTarget{
			SessionID:    mapping.SessionID,
			InstancePath: rec.Path,
			Agent:        mapping.Agent,
			Notice:       notice,
			Mapping:      mapping,
		})
	}

	return targets, unreadable, nil
}

// UnplacedMapping is why instancePath can't be called unmapped, or judged by
// the sessions mapped to it alone: a mapping whose recorded path can't be
// resolved might name it. It is "" when there is none.
func UnplacedMapping(mappings []workspace.SessionMapping, instancePath string) string {
	for _, m := range mappings {
		if m.MayName(filepath.Base(instancePath)) {
			return fmt.Sprintf("session mapping %s may name it, but the instance path it records can't be resolved (%s)", m.SessionID, m.PathUnread)
		}
	}
	return ""
}

// UnreadMayName is why instancePath can't be called unmapped while a session
// record in the workspace can't be read or parsed: which instance such a
// record names can't be told, so it may be this one. It is "" when every
// record was read, and when a readable one names the instance, which is then
// judged by the sessions it is known to have. mappings and unread are one
// ReadSessionStore reading, and instancePath is spelled under the root.
func UnreadMayName(mappings []workspace.SessionMapping, unread []error, instancePath string) string {
	if len(unread) == 0 {
		return ""
	}
	path := filepath.Clean(instancePath)
	for _, m := range mappings {
		if m.InstancePath != "" && filepath.Clean(m.InstancePath) == path {
			return ""
		}
	}
	return "a damaged record may name it; " + RepairRecordStep(unread)
}

// RepairRecordStep is what a person does about the session records in unread,
// then the first of them, why it can't be read and how many more there are.
// Removing the file is safe only once no session needs it, and a stopped one does
// while it's to be woken or resumed: without the record its instance reads as one
// no session owns, and the next command may remove it. Some callers cut the reason at 200 characters, so the
// step comes first and is short enough to leave the file's name whole
// (TestDamagedRecord_TheReapLineNamesTheFile).
func RepairRecordStep(unread []error) string {
	more := ""
	if n := len(unread) - 1; n > 0 {
		more = fmt.Sprintf("; %d more like it", n)
	}
	return "repair the file, or remove it from the root's .niwa/sessions once no live or stopped session needs it: " +
		unread[0].Error() + more
}

// UnownedWhy is why instancePath can't be called unmapped: a mapping that
// can't be placed (UnplacedMapping), or a record that can't be read
// (UnreadMayName). It is "" when neither may name it.
func UnownedWhy(mappings []workspace.SessionMapping, unread []error, instancePath string) string {
	if why := UnplacedMapping(mappings, instancePath); why != "" {
		return why
	}
	return UnreadMayName(mappings, unread, instancePath)
}

// MappingsByInstance groups mappings by the cleaned instance path each names,
// keeping every mapping in the store's order. A mapping that names no
// instance is left out.
func MappingsByInstance(mappings []workspace.SessionMapping) map[string][]workspace.SessionMapping {
	byPath := make(map[string][]workspace.SessionMapping, len(mappings))
	for _, m := range mappings {
		if m.InstancePath != "" {
			p := filepath.Clean(m.InstancePath)
			byPath[p] = append(byPath[p], m)
		}
	}
	return byPath
}

// FirstEphemeral is the first of mappings that carries the ephemeral marker.
func FirstEphemeral(mappings []workspace.SessionMapping) (workspace.SessionMapping, bool) {
	for _, m := range mappings {
		if m.Ephemeral {
			return m, true
		}
	}
	return workspace.SessionMapping{}, false
}

// otherMappingsState judges every mapping in named except judged, the one
// already read, and returns live when any of their sessions is live,
// unreadable with its reason when none is live and one can't be read, and
// gone when every one is gone (or there is none). A live session decides it
// before an unreadable one, since a live one is left alone without a word.
func otherMappingsState(named []workspace.SessionMapping, judged workspace.SessionMapping, jobsDir, instancePath string, now time.Time, grace *sessionlist.GraceWarning) (sessionlist.Verdict, string) {
	verdict, reason := sessionlist.IsGone, ""
	for _, m := range named {
		if m.SessionID == judged.SessionID {
			continue
		}
		switch v, r := sessionlist.State(m.Agent, m.SessionID, jobsDir, instancePath, now, grace); v {
		case sessionlist.IsLive:
			return sessionlist.IsLive, ""
		case sessionlist.IsUnreadable:
			if verdict != sessionlist.IsUnreadable {
				verdict, reason = sessionlist.IsUnreadable, r
			}
		}
	}
	return verdict, reason
}

// SelectStoredMappingTargets walks the stored session mappings for the ones
// whose instance is no longer on disk and whose session is gone, so the
// on-reap command runs for them. Three kinds of mapping land here: one kept
// because `niwa destroy` found its session still running, one kept by
// `niwa destroy --keep-session`, and one whose instance was deleted by hand.
// A mapping kept because an earlier on-reap run failed lands here too, which
// is how the command is run again.
//
// Nothing is destroyed for these, since there is no instance left. A mapping
// whose session is live or can't be read is left alone without a word: it
// names no instance a developer could act on, and the next reap asks again.
func SelectStoredMappingTargets(workspaceRoot, jobsDir string, now time.Time, grace *sessionlist.GraceWarning) ([]workspace.SessionMapping, error) {
	mappings, err := workspace.ListSessionMappings(workspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("listing session mappings: %w", err)
	}
	records, err := workspace.EnumerateInstanceRecordsWith(workspaceRoot, mappings)
	if err != nil {
		return nil, fmt.Errorf("enumerating instances: %w", err)
	}
	onDisk := make(map[string]bool, len(records))
	for _, rec := range records {
		onDisk[filepath.Clean(rec.Path)] = true
	}

	var out []workspace.SessionMapping
	for _, m := range mappings {
		// A niwa watch review's mapping is settled by niwa watch discard,
		// which runs the on-reap command and deletes it with the staged
		// record; the watch pass drops one whose record and instance are
		// both gone.
		if m.Origin == workspace.MappingOriginWatch {
			continue
		}
		if m.InstancePath != "" {
			path := filepath.Clean(m.InstancePath)
			if onDisk[path] {
				continue
			}
			// Gone from the instance list but still on disk: the directory
			// is there under a spelling the enumeration doesn't produce (a
			// symlinked path, say), or it isn't an instance any more. Either
			// way this walk can't say the instance is gone, and running the
			// command would close a session's state while its directory
			// may still be in use. Leaving the mapping costs one record.
			if _, statErr := os.Lstat(path); !os.IsNotExist(statErr) {
				continue
			}
		}
		if verdict, _ := sessionlist.State(m.Agent, m.SessionID, jobsDir, m.InstancePath, now, grace); verdict != sessionlist.IsGone {
			continue
		}
		out = append(out, m)
	}
	return out, nil
}

// SettleStoredMapping runs the on-reap command for one mapping
// SelectStoredMappingTargets chose and settles the mapping, under the lock of
// the instance the mapping names.
//
// The selection is stale by the time it is acted on: other mappings are
// settled first, and in that window a `niwa resume` can
// restore the instance, write a new mapping for the session and launch into
// it. Running the command then would close a live session's state, and a
// successful run would delete the mapping resume just wrote. So the lock is
// taken first, and only then is everything that justified the settlement read
// again: the instance is still absent, the session is still gone and the
// mapping on disk is still the one selection read. The lock is held through
// the run and the mapping's deletion or update.
//
// A held lock spares the mapping for this sweep with one "niwa: kept" line
// naming the holder; a mapping that changed is spared with a "niwa: kept"
// line saying so. An instance that came back or a session that is live again
// is left alone without a word, as selection leaves it. The next reap asks
// again in every case.
//
// A session a program holds or has open, or may, keeps its mapping too, with one
// "niwa: kept" line. open is the pass's read of Claude Code's records, for the
// first question. The one right before anything is removed takes a new read.
//
// The error is only ever a config directory that can't be read
// (config.ConfigDirUnread), which goes for every other mapping too.
func SettleStoredMapping(workspaceRoot, jobsDir string, m workspace.SessionMapping, onReap *OnReapStep, open *OpenRecords, out io.Writer, grace *sessionlist.GraceWarning) error {
	if m.InstancePath != "" {
		release, err := instancelock.Take(m.InstancePath, "reap")
		if err != nil {
			ReportInstanceLockKept(out, m.InstancePath, err)
			return nil
		}
		defer release()

		if _, err := os.Lstat(filepath.Clean(m.InstancePath)); !os.IsNotExist(err) {
			return nil
		}
	}
	if verdict, _ := sessionlist.State(m.Agent, m.SessionID, jobsDir, m.InstancePath, time.Now(), grace); verdict != sessionlist.IsGone {
		return nil
	}
	current, err := workspace.ReadSessionMapping(workspaceRoot, m.SessionID)
	if config.ConfigDirUnread(err) {
		return err
	}
	if err != nil {
		// Gone already (another command settled it) or unreadable: either
		// way there is nothing this sweep can settle safely.
		return nil
	}
	if !SameSessionMapping(current, m) {
		name := m.SessionID
		if m.InstancePath != "" {
			name = filepath.Base(m.InstancePath)
		}
		// Something found: the record differs from the one the reap read.
		fmt.Fprintf(out, "niwa: kept %s: %s: its session record changed while the reap ran; the next reap asks again\n",
			removal.ScrubEvidence(name, 80), KeptWord(clidoc.AnswerHeld))
		return nil
	}
	// The instance is gone, or on a disk that isn't there now. A program that
	// still holds the session, or has it open, needs its record.
	why := storedMappingHold(workspaceRoot, jobsDir, m, open)
	if why.Reason == "" {
		why = storedMappingHold(workspaceRoot, jobsDir, m, nil)
	}
	if why.Reason != "" {
		name := m.SessionID
		if m.InstancePath != "" {
			name = filepath.Base(m.InstancePath)
		}
		fmt.Fprintf(out, "niwa: kept the session record of %s: %s: %s\n",
			removal.ScrubEvidence(name, 80), KeptWord(why.Answer), removal.ScrubEvidence(why.Reason, 400))
		return nil
	}
	// The record is the last thing that leads to a job directory Claude Code
	// left behind, so the directory goes first.
	dirs := &storedJobDirs{root: workspaceRoot, jobsDir: jobsDir}
	defer dirs.close()
	if !dirs.remove(current, onReap.Deadline, out) {
		return nil
	}
	onReap.Settle(current)
	return nil
}

// storedMappingHold is why m's session is held by a program or open in one, or
// an empty reason. records is as in OpenQuestion. ProgramHold is asked first
// for another agent's session, which a program can hold as well: OpenHold finds
// that one only through a mapping that names an instance.
func storedMappingHold(workspaceRoot, jobsDir string, m workspace.SessionMapping, records *OpenRecords) KeepWhy {
	if why := ProgramHold(workspaceRoot, "", m.SessionID, time.Now()); why.Reason != "" {
		return why
	}
	q := OpenQuestion{Root: workspaceRoot, Instance: m.InstancePath, JobsDir: jobsDir, Now: time.Now(), Records: records}
	if ObservedAgentMapping(m.Agent) {
		q.Sessions = []OpenSession{{ID: m.SessionID, ShortID: m.Handle}}
	}
	return OpenHold(q)
}

// SameSessionMapping reports whether a and b record the same mapping, field
// for field as they would be written. Encoding both compares times by their
// written form, which a decoded time.Time's location pointer would not.
func SameSessionMapping(a, b workspace.SessionMapping) bool {
	ea, errA := json.Marshal(a)
	eb, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(ea, eb)
}

// backstopTarget is an instance the marker+TTL backstop has selected. Unlike a
// ReapTarget it carries no session id: a backstop target is by definition
// unmapped, so there is no mapping entry to delete after the destroy.
type backstopTarget struct {
	InstancePath string
}

// SelectBackstopTargets enumerates the on-disk instances under workspaceRoot and
// returns those eligible for the name+TTL backstop. An instance is eligible only
// when ALL of the following hold:
//
//   - its base directory name is a dispatch instance name (IsDispatchInstanceName
//     -- the purely structural "<config>+-<8hex>" or "<config>+<slug>-<8hex>", regex
//     "\+[a-z0-9_]*-[0-9a-f]{8}$", no "disp" literal). This NAME, not a marker file, is the
//     eligibility signal: provisionInstanceFunc creates the directory atomically,
//     so a dispatch instance is recognizable the instant it exists. That closes
//     the SIGKILL-before-marker window a marker-file-only gate left open (an
//     instance unmapped AND unmarked -> formerly an unreclaimable orphan).
//   - it has NO session mapping (joined by instance path against the mappings
//     ReadSessionStore could read; absent means unmapped, the SIGKILL-orphan
//     shape the backstop exists for). A MAPPED dispatch instance is a successful
//     dispatch owned by the primary sweep and is never touched here.
//   - no session record may name it whose path can't be placed
//     (UnplacedMapping) or that can't be read (UnreadMayName). The second is
//     asked last, of an instance every other condition lets go. Either way the
//     instance is reported, not taken.
//   - its age exceeds DispatchBackstopTTL. Age is read from the pending-marker's
//     embedded RFC3339 timestamp when the marker exists and parses (precise);
//     otherwise it FALLS BACK to the instance directory's mtime (the
//     SIGKILL-before-marker case, and the malformed-marker case). Either source
//     must show age > TTL; a present-but-malformed marker does NOT spare the
//     instance forever -- it falls back to mtime.
//   - NO worker is rooted in it, by either of the two readings niwa has. An
//     unmapped dispatch instance is NOT necessarily an orphan: a worker that
//     outlives the TTL, or one whose mapping is missing, is still alive. A
//     dispatched worker launches with cmd.Dir == its instance, so its job-state
//     cwd points at the instance directory; InstanceHasLiveJob spares any
//     instance a present job's cwd resolves inside. That reads one agent's
//     harness state, so instanceHasRecordedSession asks every launchable agent's
//     session store the same question and spares on a hit there too -- an
//     instance may hold a detached worker whose harness niwa cannot see at all.
//     Together these are the load-bearing guard that stops the backstop from
//     reaping a live instance -- including the caller's own -- on name+age alone
//     (the data-loss class this fix closes). The TTL alone was unsafe: a
//     dispatched session can live for hours, far past the 30-minute TTL.
//
// The second reading costs something, and the cost is returned rather than
// swallowed. For an agent that never removes a session's record, "a worker is
// rooted here" stays true forever, so such an instance is spared on every sweep
// until somebody destroys it by hand. Those instances come back in the spared
// list with the reason to print. See instanceHasRecordedSession for why the
// answer is not to weaken the guard.
//
// A developer instance ("<config>", "<config>-2"), a hook-created instance
// ("<config>-<sessionhex>", no "+" marker), and a create instance
// ("<config>+<slug>", no trailing "-<8hex>") never match the name predicate,
// so they are never touched regardless of age or mapping. This function performs
// no destruction, so it is unit-testable against fixture instances, a fixture
// jobs tree, and an injectable now.
func SelectBackstopTargets(workspaceRoot, jobsDir string, now time.Time, grace *sessionlist.GraceWarning) ([]backstopTarget, []SparedInstance, error) {
	var spared []SparedInstance

	mappings, unread, err := workspace.ReadSessionStore(workspaceRoot)
	if err != nil {
		return nil, nil, fmt.Errorf("listing session mappings: %w", err)
	}
	records, err := workspace.EnumerateInstanceRecordsWith(workspaceRoot, mappings)
	if err != nil {
		return nil, nil, fmt.Errorf("enumerating instances: %w", err)
	}
	mappedPaths := make(map[string]bool, len(mappings))
	for _, m := range mappings {
		if m.InstancePath != "" {
			mappedPaths[m.InstancePath] = true
		}
	}

	var targets []backstopTarget
	for _, rec := range records {
		// The dispatch instance NAME is the eligibility signal. A non-dispatch
		// name (developer or hook-created instance) is never a backstop target.
		if !IsDispatchInstanceName(filepath.Base(rec.Path)) {
			continue
		}

		// A mapped instance is owned by the primary sweep; the backstop never
		// touches it, regardless of age.
		if mappedPaths[rec.Path] {
			continue
		}
		// Nor one a mapping might name whose path can't be resolved: such an
		// instance isn't known to be unmapped.
		if why := UnplacedMapping(mappings, rec.Path); why != "" {
			spared = append(spared, SparedInstance{Name: filepath.Base(rec.Path), Reason: why, Answer: clidoc.AnswerCouldNotCheck})
			continue
		}

		// An instance marked to be kept (.niwa/dispatch-retain) is a
		// candidate like any other: the removal rule's hold check keeps it,
		// and the pass prints it as a kept line with the recorded reason.

		created, ok := DispatchInstanceAge(rec.Path)
		if !ok {
			// Neither the marker timestamp nor the directory mtime is readable:
			// fail safe and skip rather than reap on an age we cannot establish.
			continue
		}

		if now.Sub(created) < DispatchBackstopTTL {
			// A healthy in-flight dispatch: younger than the TTL. Spare it (R38).
			continue
		}

		// A worker may still be rooted in this instance even though it is
		// unmapped and past the TTL (a long-lived one, or one whose mapping is
		// absent). The backstop must never delete an instance out from under a
		// running worker -- doing so was the data-loss bug (it reaped the
		// caller's own live instance mid-dispatch).
		//
		// InstanceHasLiveJob reads one agent's harness state;
		// instanceHasRecordedSession asks every launchable agent's own declared
		// session store the same question, which is what keeps a worker in an
		// agent whose sessions live somewhere else entirely from having its
		// working directory destroyed underneath it.
		//
		// The two overlap for the agent whose declared store IS the jobs
		// directory. Both compare canonical paths, so a cwd recorded under
		// another spelling of the instance counts for either.
		if InstanceHasLiveJob(jobsDir, rec.Path) {
			continue
		}
		if reason, recorded := instanceHasRecordedSession(rec.Path, now, grace); recorded {
			// A permanent spare is reported; a temporary one is not, and an
			// agent answered by activity is temporary -- the sparing ends when
			// the session goes untouched for the grace period. See
			// instanceHasRecordedSession for what each kind means here.
			if reason != "" {
				spared = append(spared, SparedInstance{Name: filepath.Base(rec.Path), Reason: reason, Answer: RecordedSessionAnswer(reason)})
			}
			continue
		}

		// Nor one a record that can't be read may name. It is asked last, so
		// only an instance the backstop would take is reported: a damaged
		// record may name any instance.
		if why := UnreadMayName(mappings, unread, rec.Path); why != "" {
			spared = append(spared, SparedInstance{Name: filepath.Base(rec.Path), Reason: why, Answer: clidoc.AnswerCouldNotCheck})
			continue
		}

		targets = append(targets, backstopTarget{InstancePath: rec.Path})
	}

	return targets, spared, nil
}

// DispatchInstanceAge returns the creation time the backstop ages a dispatch
// instance against. It prefers the pending-marker's embedded RFC3339 timestamp
// (precise; written by dispatch at create time), read through the removal
// rule's shared reader: opened without following a link, owned by the user,
// a regular file under its cap. It FALLS BACK to the instance directory's
// own mtime, read with Lstat, when the marker is absent, refused by that
// reader or malformed -- the SIGKILL-before-marker case the name-keyed
// backstop exists to cover. An instance whose directory is itself a link,
// or can't be read, has no age (zero, false), and the caller fails safe and
// leaves it alone.
func DispatchInstanceAge(instancePath string) (time.Time, bool) {
	info, err := os.Lstat(instancePath)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return time.Time{}, false
	}
	if ts, ok := removal.ReadDispatchPending(instancePath); ok {
		return ts, true
	}
	return info.ModTime(), true
}
