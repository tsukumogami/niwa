package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

func init() {
	authorityCmd.AddCommand(newAuthorityCheckCmd())
}

// newAuthorityCheckCmd builds `niwa authority check`. Each call returns a
// command with its own flag state, so a test can run it more than once.
func newAuthorityCheckCmd() *cobra.Command {
	var sessionID, dir string
	var points []string
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "check",
		Short: "Say whether a session is its instance's dispatched session, and what it holds",
		Long: `Say whether a session is the session its instance's dispatch launched, and
what that session holds: its grant, its level and, for each --point, who
settles that decision point. This is the one lookup a gate, a coordinator
and the session itself all make, so they read the same answer.

-C names a directory in the instance: its root, a repo inside it, or a niwa
worktree of it. The session is bound when the instance's authority record
names the dispatch that one of these ties the session to, checked in this
order ("binding" in the answer says which):

  mapping   the session mapping dispatch wrote for it, naming this instance
  lineage   before the mapping exists, the dispatch's lineage entry naming
            this instance and session
  records   before dispatch has recorded the session id, and only while its
            capture is under way, the agent's own session records, with this
            session the only one claiming the instance
  resumed   a session the agent resumed under a new id: the one session
            record under the user's home naming this id as its resume id
            was started in the instance, and its own id has a session
            mapping dispatch wrote naming this instance

A worker's binding moves from records to lineage to mapping as dispatch
goes on, and to resumed if the agent resumes it under a new id,
so a gate decides on the state and the grant, never on which
binding it reads. The answer's state is one of:

  bound            the dispatch's own session; the grant and points apply
  record-unusable  the dispatch's own session, but its record is missing,
                   malformed or names another dispatch
  not-dispatched   any other session, including one started by hand in the
                   instance

A bound session's grant is resolved when this runs, not read from the list
dispatch recorded: each role the record names grants what the workspace
declares for it now, each --grant authority stays, and all of them are kept
only inside the current grant ceiling and what the session's dispatcher holds
now, resolved the same way up the lineage.

--point is answered in every state, never wider than the state allows: a
bound session's points come from its record's level; a not-dispatched
session's from the level "niwa authority decide" uses with no record,
narrowed by the instance's own record (strict when it can't be read), with
dispatcher read as person; a record-unusable session's are person with
author exclusion on. Each point says its source. Points outside bound are
routing facts: they grant nothing.

A bound answer's parent describes the dispatcher seat above the session as
the session's lineage entry links the original occupant: its dispatch id
when a dispatch is linked, its session id when one is, each with the source
its link recorded (observed, handed, mapped, keyed or unverified), and the name it
answers to only when its own dispatch-written session mapping matches both
ids. With no readable lineage entry the ids are the record's, with no
source. Only observed means niwa saw the link: read an absent or unknown
source as not observed. These are delivery facts: they say where a step can
go, never who may settle or review it, and they are local to this host.

--json prints one ` + authority.CheckSchemaV1 + ` document. Treat an authority as
held only when this exits 0 and prints a document with that schema, "state":
"bound" and the authority in its grant.

Exit codes: 0 printed an answer (any state), 1 a -C that is empty, relative,
missing or in no instance, a session id that isn't a lowercase UUID, a
session mapping that can't be read, an authority policy that can't be loaded
for a bound session or for a not-dispatched one asked a --point, or the
watchdog, each with nothing on stdout, 2 usage or
a point name not matching ` + authority.NamePatternText + `.`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !cmd.Flags().Changed("session") {
				return usageError("--session is required")
			}
			if !cmd.Flags().Changed("dir") {
				return usageError("-C is required")
			}
			for _, p := range points {
				if !authority.ValidPoint(p) {
					return usageError("invalid --point %s; a point name matches %s", strconv.Quote(p), authority.NamePatternText)
				}
			}
			return runUnderWatchdog(cmd, func(stdout, _ io.Writer) error {
				doc, err := checkSession(sessionID, dir, points)
				if err != nil {
					return err
				}
				if !jsonOut {
					fmt.Fprint(stdout, doc.Text())
					return nil
				}
				b, err := doc.MarshalJSON()
				if err != nil {
					return readError("encoding the answer: %v", err)
				}
				fmt.Fprintf(stdout, "%s\n", b)
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&sessionID, "session", "", "the session id to check (a lowercase UUID)")
	cmd.Flags().StringVarP(&dir, "dir", "C", "", "an absolute directory in the instance to check the session against")
	cmd.Flags().StringArrayVar(&points, "point", nil, "a decision point to answer, in any state (repeatable)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print the answer as one "+authority.CheckSchemaV1+" JSON document")
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return &exitCodeError{code: 2, err: err}
	})
	return cmd
}

// checkSession binds sessionID to the instance holding dir. It reads the
// session's own mapping and the instance's record; with no mapping, the
// lineage entries, the capture-pending file and the agent's session records
// bindBeforeMapping names; and, for a bound session with a parent, the
// parent's lineage entry and the one session mapping keyed by the parent
// session id; for a bound session, the authority policy and the
// lineage and records its grant is resolved through. It writes nothing. The
// session id is checked before any path is built from it.
func checkSession(sessionID, dir string, points []string) (authority.CheckDoc, error) {
	if !workspace.ValidSessionID(sessionID) {
		return authority.CheckDoc{}, readError("invalid --session %s: a session id is a lowercase UUID", strconv.Quote(sessionID))
	}
	if err := checkAnchorDir(dir); err != nil {
		return authority.CheckDoc{}, err
	}
	found, ok, err := workspace.FindInstance(dir)
	if err != nil {
		return authority.CheckDoc{}, readError("finding the instance containing %s: %v", strconv.Quote(dir), err)
	}
	if !ok {
		return authority.CheckDoc{}, readError("-C %s is in no instance of a niwa workspace", strconv.Quote(dir))
	}
	doc, err := bindSession(sessionID, found, points)
	if err != nil {
		return authority.CheckDoc{}, err
	}
	doc.Session = &authority.CheckSession{SessionID: sessionID, Instance: filepath.Base(found.Instance)}
	return doc, nil
}

// bindSession answers for sessionID in the instance found: through its own
// mapping when it has one, else through the evidence bindBeforeMapping reads.
func bindSession(sessionID string, found workspace.FoundInstance, points []string) (authority.CheckDoc, error) {
	m, err := authorityReadSessionMapping(found.WorkspaceRoot, sessionID)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return bindBeforeMapping(sessionID, found, points)
		}
		// A mapping that exists but can't be read might be a dispatch's, so
		// no state is claimed for it: the exit 1 a gate reads as a failed
		// lookup, the same answer show gives for it.
		return authority.CheckDoc{}, readError("the session mapping for --session %s can't be read", sessionID)
	}
	// Origin first: a mapping dispatch didn't write is no binding wherever it
	// points, so its reason is hook-mapping even when it names another
	// instance too.
	if m.Origin != workspace.MappingOriginDispatch {
		return notDispatched(authority.ReasonHookMapping, found, points)
	}
	if !mappingNamesInstance(m, found.Instance) {
		return notDispatched(authority.ReasonOtherInstance, found, points)
	}
	return bindToRecord(authority.BindingMapping, m.DispatchID, found, points)
}

// bindBeforeMapping answers for a session with no mapping. Dispatch writes
// the mapping only after it has captured the worker's session id, and a
// worker's first command can come before that, so two earlier pieces of
// evidence bind it. They are checked newest first, the reverse of the order
// dispatch produces them, so the firmest evidence that exists decides:
//
//   - the lineage entry, once dispatch has recorded the session id in it: an
//     entry naming this instance and this session id. Its lookup can scan the
//     whole lineage store, whether or not a capture is pending;
//   - otherwise the agent's own session records, which exist from the
//     worker's start, but only while the capture-pending file says a capture
//     is under way: exactly one record claiming the instance, and it is this
//     session's. That is the match capture itself is about to make.
//
// Either one ties the session to a dispatch, so the record decides the rest
// as it does for a mapping: a missing or malformed record, or one naming
// another dispatch, is record-unusable. Anything else is not-dispatched.
func bindBeforeMapping(sessionID string, found workspace.FoundInstance, points []string) (authority.CheckDoc, error) {
	rec, present, recErr := authorityReadRecord(found.Instance)
	recordUsable := recErr == nil && present
	pending, pendingFound, pendingErr := workspace.ReadCapturePending(found.Instance)
	capturePending := pendingFound && pendingErr == nil

	// The lineage store is keyed by dispatch id, so the entries read first
	// are the ones the record and the pending file name, which is where a
	// worker's entry is. Only when neither names this session is the store
	// scanned: that finds an entry for another dispatch than the record's,
	// which reads record-other-dispatch, and keeps a dispatched session whose
	// record and mapping are both gone at record-unusable rather than
	// not-dispatched.
	var candidates []string
	if recordUsable {
		candidates = append(candidates, rec.DispatchID)
	}
	if capturePending && (!recordUsable || pending.DispatchID != rec.DispatchID) {
		candidates = append(candidates, pending.DispatchID)
	}
	instanceName := filepath.Base(found.Instance)
	names := func(e lineage.Entry) bool {
		return e.Instance == instanceName && e.SessionID == sessionID
	}
	for _, id := range candidates {
		if e, ok := readLineage(found.WorkspaceRoot, id); ok && names(e) {
			return bindToRecord(authority.BindingLineage, id, found, points)
		}
	}
	if id, ok := scanLineageFor(found.WorkspaceRoot, names); ok {
		return bindToRecord(authority.BindingLineage, id, found, points)
	}

	if capturePending && boundByRecords(sessionID, found, pending) {
		return bindToRecord(authority.BindingRecords, pending.DispatchID, found, points)
	}
	if dispatchID, ok := resumedDispatch(sessionID, found); ok {
		return bindToRecord(authority.BindingResumed, dispatchID, found, points)
	}
	return notDispatched(authority.ReasonNoMapping, found, points)
}

// resumedDispatch is the dispatch of the session sessionID resumes, when
// the agent's own record ties the two. An agent that resumes a session under
// a new id keeps the id it started under in its record and names the new one
// beside it (SessionRecords.ResumeIDPath), so the dispatched session's
// mapping, keyed by the first id, is out of reach of a lookup by the new one.
//
// The tie holds only when all of these do:
//
//   - exactly one record in the agent's record root, under the home the user
//     database names (callerRecordsRoot: never $HOME or the agent's
//     relocation variable), names sessionID as its resume id. A record is
//     read only as readSessionRecordDoc allows: a real directory, a regular
//     file opened without following a symlink, owned by the current user,
//     no larger than maxCallerRecordBytes. Two records naming it identify
//     nobody;
//   - that record's own id is a different, valid session id, and its working
//     directory is at or under the instance;
//   - that id's dispatch-written session mapping names the instance.
//
// The dispatch is the mapping's, and bindToRecord still requires the
// instance's record to name it. A bare session id with no record behind it
// ties to nothing. Any read that fails ties to nothing.
func resumedDispatch(sessionID string, found workspace.FoundInstance) (string, bool) {
	original := ""
	for _, ag := range agent.All() {
		spec, ok := dispatchLaunchSpec(ag)
		if !ok {
			continue
		}
		r := spec.Records
		if len(r.ResumeIDPath) == 0 || r.FileName == "" {
			continue
		}
		root := callerRecordsRoot(r)
		if root == "" {
			continue
		}
		dirs, err := descend(root, r.Depth)
		if err != nil {
			return "", false
		}
		for _, dir := range dirs {
			doc, ok := readSessionRecordDoc(dir, r)
			if !ok || stringAt(doc, r.ResumeIDPath) != sessionID {
				continue
			}
			if original != "" {
				return "", false
			}
			id := stringAt(doc, r.IDPath)
			cwd := stringAt(doc, r.CwdPath)
			if id == sessionID || !workspace.ValidSessionID(id) || cwd == "" || !filepath.IsAbs(cwd) ||
				!removal.PathWithin(normalizePath(cwd), found.Instance) {
				return "", false
			}
			original = id
		}
	}
	if original == "" {
		return "", false
	}
	m, err := authorityReadSessionMapping(found.WorkspaceRoot, original)
	if err != nil || m.Origin != workspace.MappingOriginDispatch || !mappingNamesInstance(m, found.Instance) {
		return "", false
	}
	return m.DispatchID, true
}

// notDispatched answers for a session that isn't its instance's dispatched
// session. With no points asked it reads nothing more. With points, each is
// answered from the level a dispatch with no authority flags would resolve to
// in this instance, the one `niwa authority decide -C <instance>` uses with no
// record, narrowed by the instance's own record when one exists, so the
// answer is never wider than decide's for the same directory: a record that
// can't be read narrows to strict. A dispatcher decider is read as person,
// since nobody dispatched this session. A policy that can't be loaded fails
// the lookup, as it does for decide.
func notDispatched(reason string, found workspace.FoundInstance, points []string) (authority.CheckDoc, error) {
	if len(points) == 0 {
		return authority.CheckNotDispatched(reason, nil), nil
	}
	policy, warnings, err := loadAuthorityPolicy(found.Instance)
	if err != nil {
		var ec *exitCodeError
		if errors.As(err, &ec) {
			err = ec.err
		}
		return authority.CheckDoc{}, readError("resolving the points for a session not dispatched: %v", err)
	}
	report := authority.BuildPolicyReport(policy, warnings)
	level, source, noRecord := report.NoFlagLevel, string(report.NoFlagLevelSource), true
	rec, present, recErr := authorityReadRecord(found.Instance)
	switch {
	case recErr != nil:
		level, source, noRecord = authority.Strict, authority.SourceRecordUnusable+authority.InstanceRecordSuffix, false
	case present && authority.Narrower(level, rec.Level) != level:
		level, source, noRecord = rec.Level, string(rec.LevelSource)+authority.InstanceRecordSuffix, false
	}
	answers := make([]authority.CheckPoint, 0, len(points))
	for _, p := range points {
		a := authority.Decide(p, level, authority.Layer(source), noRecord, authority.NoDeclarations)
		answers = append(answers, authority.PointAnswer(authority.WithoutDispatcher(a)))
	}
	return authority.CheckNotDispatched(reason, answers), nil
}

// boundByRecords reports whether the agent's session records bind sessionID
// to the pending capture. The window is open only while the dispatch that
// wrote the file is still running: its process is alive and started no later
// than the launch the file records, so a dispatch that timed out, refused an
// ambiguous match or was killed, or a process id reused afterwards, opens
// nothing. Once the lineage entry carries a session id the capture has its
// answer and the records are not consulted.
func boundByRecords(sessionID string, found workspace.FoundInstance, pending workspace.CapturePending) bool {
	if e, ok := readLineage(found.WorkspaceRoot, pending.DispatchID); ok && e.SessionID != "" {
		return false
	}
	if !captureProcessRunning(pending) {
		return false
	}
	ag, err := agent.ParseAgent(pending.Agent)
	if err != nil {
		return false
	}
	spec, ok := dispatchLaunchSpec(ag)
	if !ok {
		return false
	}
	root := recordStoreRoot(spec.Records, userHomeDir(), os.Getenv)
	match, ambiguous, err := matchRecordByCwd(root, spec.Records, normalizePath(found.Instance))
	return err == nil && !ambiguous && match.ID == sessionID
}

// captureProcessRunning reports whether the process the pending file names is
// alive and started no later than the file's launch time. A start that can't
// be read counts as not running. On Linux the start can read up to a second
// early, so a process id reused within a second of the launch would pass; a
// reuse that soon after a killed dispatch is the residual this accepts.
func captureProcessRunning(p workspace.CapturePending) bool {
	if !worktree.IsProcessAlive(p.PID) {
		return false
	}
	started, err := worktree.PIDStartedAt(p.PID)
	return err == nil && !started.After(p.LaunchedAt)
}

// readLineage reads one dispatch's lineage entry. An entry that is missing,
// unreadable or in a later version is no evidence.
func readLineage(root, dispatchID string) (lineage.Entry, bool) {
	stored, found, err := workspace.ReadLineageEntry(root, dispatchID)
	if err != nil || !found || stored.Parsed.LaterVersion {
		return lineage.Entry{}, false
	}
	return stored.Parsed.Entry, true
}

// scanLineageFor returns the dispatch id of the first entry in the store that
// match accepts, in the store's file-name order.
func scanLineageFor(root string, match func(lineage.Entry) bool) (string, bool) {
	results, err := workspace.ListLineageEntries(root)
	if err != nil {
		return "", false
	}
	for _, r := range results {
		if r.Err != nil || r.Entry.Parsed.LaterVersion {
			continue
		}
		if match(r.Entry.Parsed.Entry) {
			return r.DispatchID, true
		}
	}
	return "", false
}

// mappingNamesInstance reports whether the mapping's instance_path is the
// instance, symlinks resolved. The path is same-user writable, so anything
// that isn't an absolute path to that very directory names another instance.
func mappingNamesInstance(m workspace.SessionMapping, instance string) bool {
	if m.InstancePath == "" || !filepath.IsAbs(m.InstancePath) {
		return false
	}
	resolved, err := filepath.EvalSymlinks(m.InstancePath)
	return err == nil && resolved == instance
}

// bindToRecord answers for the dispatched session of dispatchID once some
// evidence has tied the session to it: bound when the instance's record is
// usable and names that dispatch, record-unusable otherwise. A bound
// session's grant is the record's resolved against the policy as it stands
// now (grantResolver), so a policy that can't be loaded fails the lookup
// rather than answering from a list the policy may have narrowed since.
func bindToRecord(binding authority.Binding, dispatchID string, found workspace.FoundInstance, points []string) (authority.CheckDoc, error) {
	rec, present, err := authorityReadRecord(found.Instance)
	switch {
	case err != nil:
		// Every class ReadAuthorityRecord reports (a symlink, an unreadable
		// or oversized file, bad contents) is one reason here: the document
		// keeps a two-code vocabulary for a record that exists but can't be
		// used, and each class fails the same way, holding nothing.
		return authority.CheckRecordUnusable(dispatchID, authority.ReasonRecordMalformed, points), nil
	case !present:
		return authority.CheckRecordUnusable(dispatchID, authority.ReasonRecordMissing, points), nil
	case rec.DispatchID != dispatchID:
		return authority.CheckRecordUnusable(dispatchID, authority.ReasonRecordOtherDispatch, points), nil
	}
	policy, _, err := loadAuthorityPolicy(found.WorkspaceRoot)
	if err != nil {
		var ec *exitCodeError
		if errors.As(err, &ec) {
			err = ec.err
		}
		return authority.CheckDoc{}, readError("resolving the grant of dispatch %s: %v", dispatchID, err)
	}
	rec.Grant = grantResolver{root: found.WorkspaceRoot, policy: policy}.grant(rec)
	perm := launchPermission(found.WorkspaceRoot, dispatchID)
	return authority.CheckBound(binding, rec, checkParent(found.WorkspaceRoot, rec), perm, points), nil
}

// launchPermission reads the permission mode dispatchID's worker was last
// launched with from its launch record, the record resume relaunches from.
// The store and the file are read the way resume reads them, so a record
// planted through a symlink or by another user gives no mode. A record that
// is missing, fails those checks, names another dispatch, or holds a mode
// its agent doesn't take reads as not found: the mode is then reported
// unrecorded, never as the agent's default.
func launchPermission(root, dispatchID string) authority.LaunchPermission {
	if err := workspace.CheckLaunchStore(root); err != nil {
		return authority.LaunchPermission{}
	}
	rec, err := authorityReadLaunchRecord(root, dispatchID)
	if err != nil {
		return authority.LaunchPermission{}
	}
	if rec.PermissionMode == "" {
		return authority.LaunchPermission{Found: true}
	}
	ag, err := agent.ParseAgent(rec.Agent)
	if err != nil {
		return authority.LaunchPermission{}
	}
	spec, ok := dispatchLaunchSpec(ag)
	if !ok || !slices.Contains(spec.PermissionModes, rec.PermissionMode) {
		return authority.LaunchPermission{}
	}
	return authority.LaunchPermission{Found: true, Mode: rec.PermissionMode}
}

// checkParent describes the dispatcher seat above a bound session whenever a
// dispatching session is linked: a dispatched one (a parent dispatch id) or a
// root one (a parent session id alone). It is nil only when neither id is
// linked, as for a dispatch run from a plain shell.
//
// The ids come with their sources from the bound dispatch's own lineage
// entry, each id with the source its link recorded, and a link with no id
// (stripped, none) gives neither. The authority record can link a root
// dispatch's parent differently (a mapped link it doesn't record, or an
// older record that predates its keyed link), and its parent_dispatch_source
// says how a parent was found rather than whether it was observed, so a
// source is never paired with the record's id. Only when the entry is
// missing, unreadable or in a later version are the ids the record's, with
// no source, which a reader takes as not observed. The instance comes from
// the parent dispatch's lineage entry while it exists and reads cleanly; the
// session name from parentAddress. A failed read costs only the fact it
// would have given, never the lookup.
func checkParent(root string, rec authority.Record) *authority.CheckParent {
	parent := &authority.CheckParent{DispatchID: rec.ParentDispatchID, SessionID: rec.ParentSessionID}
	if e, ok := readLineage(root, rec.DispatchID); ok {
		parent = &authority.CheckParent{}
		if e.ParentDispatch.ID != "" {
			parent.DispatchID, parent.DispatchSource = e.ParentDispatch.ID, e.ParentDispatch.Source
		}
		if e.ParentSession.ID != "" {
			parent.SessionID, parent.SessionSource = e.ParentSession.ID, e.ParentSession.Source
		}
	}
	if parent.DispatchID == "" && parent.SessionID == "" {
		return nil
	}
	if parent.DispatchID != "" {
		// A later-version entry is read for its dispatch id alone, so it has
		// no instance to give.
		if entry, ok := readLineage(root, parent.DispatchID); ok {
			parent.Instance = entry.Instance
		}
	}
	parent.SessionName, parent.AcceptsSessionMessages = parentAddress(root, parent.DispatchID, parent.SessionID)
	return parent
}

// parentAddress reads the one session mapping keyed by the parent session id,
// and returns the name that session answers to and whether it was launched
// accepting session messages. It keeps them only when the mapping is the
// dispatcher's own: written by a dispatch, for that very session id, for the
// parent dispatch id the seat carries, with a name of the shape
// dispatch forwards (dispatchSessionNameRe, the check `niwa list` applies).
// Anything else (a root dispatcher, which has no parent dispatch id; an id of
// another shape; a missing or unreadable mapping; a hook's; one for another
// dispatch; a name of another shape) returns no name and no flag, and fails
// nothing. The path is built only from an id that passes ValidSessionID.
//
// The mapping is a same-user writable file, so these guards keep a session
// started by hand, or a later one, from being named as the dispatcher by
// accident; they don't stop someone who edits it, and a forged name can only
// misdirect a request, never grant anything.
func parentAddress(root, parentDispatchID, parentSessionID string) (string, *bool) {
	if parentDispatchID == "" || !workspace.ValidSessionID(parentSessionID) {
		return "", nil
	}
	m, err := authorityReadSessionMapping(root, parentSessionID)
	if err != nil ||
		m.Origin != workspace.MappingOriginDispatch ||
		m.SessionID != parentSessionID ||
		m.DispatchID != parentDispatchID ||
		!dispatchSessionNameRe.MatchString(m.SessionName) {
		return "", nil
	}
	accepts := m.AcceptsSessionMessages
	return m.SessionName, &accepts
}
