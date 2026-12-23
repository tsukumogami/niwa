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
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/gate"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/shellops"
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

A bound session's level is the stricter of its record's level and the
current effective level ceiling (the machine's, the overlay's and the
workspace's level, machine then overlay winning a tie), read again on every
call, so lowering the configured level reaches a running session and raising
it changes nothing. When the ceiling narrows the record, the narrowing layer
(machine, overlay or workspace) is the source of the level and of every
point the level answers.

--point is answered in every state, never wider than the state allows: a
bound session's points come from that level; a not-dispatched session's
from the level "niwa authority decide" uses with no record, narrowed by the
instance's own record (strict when it can't be read), with dispatcher read
as person; a record-unusable session's are person with author exclusion on.
Each point says its source. Points outside bound are
routing facts: they grant nothing.

One bound point doesn't come from the level: a point named after a grant
(merge-pr, close-issue, cut-release, or the short names merge, close and
release) whose authority the session's grant, resolved now, lacks. It
answers decider person, author exclusion on, with source "holds <held>;
needs <authority>", the words the gate refuses that command with, and keeps
that source when the level is narrowed too.

A bound answer's parent describes the dispatcher seat above the session as
the session's lineage entry links the original occupant: its dispatch id
when a dispatch is linked, its session id when one is, each with the source
its link recorded (observed, handed, mapped, keyed or unverified), and the name it
answers to only when its own dispatch-written session mapping matches both
ids. With no readable lineage entry the ids are the record's, with no
source. Only observed means niwa saw the link: read an absent or unknown
source as not observed. These are delivery facts: they say where a step can
go, never who may settle or review it, and they are local to this host.

The answer names the roles the session holds and where it holds each from:
"launch record" for a dispatched session's, "machine setting" for the
session a person bound at the instance root with niwa authority bind-root.
Each role lists the commands it lets past an ask rule now, or none, marked
withheld, once niwa authority change has withheld an authority. For a
session niwa didn't dispatch, in an instance with no dispatch marker, the
answer also gives this host's machine identity and the instance's created
time, the two values a machine config's [[instance_roles]] entry names,
and, for a session niwa didn't dispatch whose project directory is the
instance root, the session's own id from its Claude Code session record
and whether the root binding names it.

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
				doc, found, err := checkSessionIn(sessionID, dir, points)
				if err != nil {
					return err
				}
				addRoleFacts(&doc, sessionID, found)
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

// checkSession binds sessionID to the instance holding dir through
// authority.Bind, which holds the binding rules; cliBindReader does its
// reads. It reads the session's own mapping and the instance's record; with
// no mapping, the lineage entries, the capture-pending file and the agent's
// session records; and, for a bound session with a parent, the parent's
// lineage entry and the one session mapping keyed by the parent session id;
// for a bound session, the authority policy and the lineage and records its
// grant is resolved through. It writes nothing. The session id is checked
// before any path is built from it.
func checkSession(sessionID, dir string, points []string) (authority.CheckDoc, error) {
	doc, _, err := checkSessionIn(sessionID, dir, points)
	return doc, err
}

// checkSessionIn is checkSession, also returning the instance it found.
func checkSessionIn(sessionID, dir string, points []string) (authority.CheckDoc, workspace.FoundInstance, error) {
	if !workspace.ValidSessionID(sessionID) {
		return authority.CheckDoc{}, workspace.FoundInstance{}, readError("invalid --session %s: a session id is a lowercase UUID", strconv.Quote(sessionID))
	}
	if err := checkAnchorDir(dir); err != nil {
		return authority.CheckDoc{}, workspace.FoundInstance{}, err
	}
	found, ok, err := workspace.FindInstance(dir)
	if err != nil {
		return authority.CheckDoc{}, workspace.FoundInstance{}, readError("finding the instance containing %s: %v", strconv.Quote(dir), err)
	}
	if !ok {
		return authority.CheckDoc{}, workspace.FoundInstance{}, readError("-C %s is in no instance of a niwa workspace", strconv.Quote(dir))
	}
	r := newCLIBindReader()
	doc, err := bindFound(sessionID, found, points, r)
	if err != nil {
		return authority.CheckDoc{}, workspace.FoundInstance{}, err
	}
	addPassOn(&doc, found.WorkspaceRoot, r)
	addGateOperations(&doc, found.Instance)
	return doc, found, nil
}

// addRoleFacts adds what the command shows about roles to its answer, read
// the way the gate reads them; the gate, the observer and the reviewer read
// the answer without these.
//
// A bound session gets its record's roles, each with the commands the
// policy gives it now (none once niwa authority change has withheld an
// authority). A session niwa didn't dispatch gets the roles the machine
// config gives sessionID as the session bound at the instance root, decided
// as the gate decides them for a payload naming sessionID with this
// process's CLAUDE_PROJECT_DIR and dispatch marker. A not-dispatched answer
// gets this host's identity and the instance's created time, when they can
// be read, unless the instance carries the gate's dispatch marker
// (checkDispatchMarker): an answer there, whatever session it names, is
// read from a worker's context, and the facts are left out to keep that
// context small. The identity isn't a secret on the host.
// A session niwa didn't dispatch whose project directory is the instance
// root, and whose nearest claude process's session record names it, gets
// its own id and whether the root binding names it (rootSessionFact).
//
// Nothing here fails the answer: a read that fails leaves its fact out.
func addRoleFacts(doc *authority.CheckDoc, sessionID string, found workspace.FoundInstance) {
	r := newCLIBindReader()
	policy, _, policyErr := r.loadPolicy(found.WorkspaceRoot)
	switch doc.State {
	case authority.StateBound:
		if policyErr != nil {
			policy = authority.Policy{}
		}
		doc.SetRoleCommands(policy)
	case authority.StateNotDispatched:
		if policyErr == nil {
			doc.SetMachineRoles(policy, authority.MachineRoles(authority.MachineRoleQuery{
				SessionID:    sessionID,
				ProjectDir:   os.Getenv("CLAUDE_PROJECT_DIR"),
				InstanceRoot: found.Instance,
				Marker:       checkDispatchMarker(found.Instance),
				Entries:      policy.InstanceRoles,
				Reads:        machineRoleReads(),
			}))
		}
		if id, bound, ok := rootSessionFact(found.Instance); ok {
			doc.SetRootSession(id, bound)
		}
	}
	if checkDispatchMarker(found.Instance) {
		return
	}
	identity, err := machineIdentity()
	if err != nil {
		identity = ""
	}
	created, err := authority.ReadInstanceCreated(found.Instance)
	if err != nil {
		created = time.Time{}
	}
	doc.SetMachine(identity, created)
}

// checkDispatchMarker is the gate's dispatch marker for a session in
// instance: NIWA_DISPATCH_MODE set, or an authority record in the instance.
func checkDispatchMarker(instance string) bool {
	if os.Getenv(config.DispatchModeEnv) != "" {
		return true
	}
	_, err := os.Lstat(workspace.AuthorityRecordPath(instance))
	return err == nil
}

// rootSessionFact is the calling session at the instance root: its own id,
// from the Claude Code session record of the nearest claude process above
// niwa (callerplace.NearestSessionRecordID, as dispatch places the bound
// session), and whether the root binding passes the reader's checks, was
// written on this host and names that id. ok is false, and there is no fact,
// unless CLAUDE_PROJECT_DIR resolves to the instance root and a record names
// the caller.
func rootSessionFact(instance string) (id string, bound, ok bool) {
	project := os.Getenv("CLAUDE_PROJECT_DIR")
	if project == "" || !filepath.IsAbs(project) {
		return "", false, false
	}
	root, err := filepath.EvalSymlinks(instance)
	if err != nil {
		return "", false, false
	}
	if p, err := filepath.EvalSymlinks(project); err != nil || p != root {
		return "", false, false
	}
	id, ok = callerplace.NearestSessionRecordID()
	if !ok || !workspace.ValidSessionID(id) {
		return "", false, false
	}
	reads := machineRoleReads()
	binding, err := reads.Binding(root)
	if err != nil || binding.SessionID != id {
		return id, false, true
	}
	host, err := reads.Identity()
	return id, err == nil && host != "" && binding.Host == host, true
}

// addPassOn records a bound answer's live passable set (CheckDoc.SetPassOn):
// what grantResolver.passable reads for its dispatch from the workspace-root
// copy, bounded by the ceiling and the dispatchers, under the policy the
// grant was resolved with. The record's stored pass_on member is never the
// answer, so a right written into the instance copy alone reads as none.
func addPassOn(doc *authority.CheckDoc, root string, r cliBindReader) {
	if doc.State != authority.StateBound {
		return
	}
	policy, _, err := r.loadPolicy(root)
	if err != nil {
		// The grant was resolved under this load, so a bound answer has a
		// policy; this only keeps a failed load from widening anything.
		doc.SetPassOn(nil)
		return
	}
	doc.SetPassOn(grantResolver{root: root, policy: policy}.passable(doc.DispatchID, map[string]bool{}))
}

// checkGatePolicy loads the workspace's gate policy the way the gate does
// (newGateContext): the three config layers found from the instance, built
// by config.GatePolicy.
func checkGatePolicy(instance string) (gate.Policy, error) {
	layers, err := loadPolicyLayers(instance)
	if err != nil {
		return gate.Policy{}, err
	}
	p, _, err := config.GatePolicy(layers.cfg, layers.overlay, layers.global)
	return p, err
}

// addGateOperations lists, under each point of a bound answer that names an
// authority, the gate operations that point covers: those the effective
// [gate] table maps to the authority, and those the built-in floor maps to
// it that the table maps to deny. A denied one is refused with the table
// entry as its source and the gate's own reason (gate.FixedReason); the
// point reads as refused only when every one is (CheckDoc.SetOperations).
// The gate itself is only read here: its decisions don't change.
//
// A workspace with no [gate] table has the floor, which denies none of
// them. A table that can't be read leaves the answer as it was and says so
// in GateTable. Only a bound answer is read: outside it the gate decides by
// the session's state, not by the point.
func addGateOperations(doc *authority.CheckDoc, instance string) {
	if doc.State != authority.StateBound || len(doc.Points) == 0 {
		return
	}
	policy, err := checkGatePolicy(instance)
	if err != nil {
		doc.GateTable = authority.GateTableUnreadable
		return
	}
	floor := gate.Floor()
	for i, p := range doc.Points {
		a, ok := authority.PointAuthority(p.Point)
		if !ok {
			continue
		}
		want := gate.Decision(a)
		ops := []authority.CheckOperation{}
		for _, k := range shellops.Catalog {
			d, ok := policy.OperationDecision(k)
			if !ok {
				continue
			}
			fl, _ := floor.OperationDecision(k)
			switch {
			case d == want:
				ops = append(ops, authority.CheckOperation{Operation: string(k)})
			case d == gate.Deny && fl == want:
				ops = append(ops, authority.CheckOperation{
					Operation: string(k),
					Refused:   true,
					Source:    "[gate.operations] " + string(k),
					Reason:    gate.FixedReason(k, gate.Deny),
				})
			}
		}
		doc.SetOperations(i, ops)
	}
}

// bindFound runs authority.Bind for sessionID in the instance found with the
// reader r, and turns its errors into the exit 1 a gate reads as a failed
// lookup.
func bindFound(sessionID string, found workspace.FoundInstance, points []string, r authority.BindReader) (authority.CheckDoc, error) {
	inst := authority.Instance{WorkspaceRoot: found.WorkspaceRoot, Path: found.Instance}
	doc, err := authority.Bind(sessionID, inst, points, r)
	if err != nil {
		return authority.CheckDoc{}, readError("%v", err)
	}
	return doc, nil
}

// cliBindReader does authority.Bind's reads from niwa's stores: the session
// mappings, the authority record, the capture-pending file, the lineage
// store, the agent's session records and launch records, and the authority
// policy. A gate that has loaded the policy already passes it in policy, so
// the config is read once. Otherwise the first load from each directory is
// kept in loads for the reader's life, so the grant and the live level of
// one lookup come from one load and fail with one error.
type cliBindReader struct {
	policy *loadedAuthorityPolicy
	loads  map[string]*loadedAuthorityPolicy
}

// newCLIBindReader is a reader that loads the policy itself, once per
// directory.
func newCLIBindReader() cliBindReader {
	return cliBindReader{loads: map[string]*loadedAuthorityPolicy{}}
}

// loadedAuthorityPolicy is an authority policy load's outcome.
type loadedAuthorityPolicy struct {
	policy   authority.Policy
	warnings []string
	err      error
}

func (r cliBindReader) loadPolicy(dir string) (authority.Policy, []string, error) {
	if r.policy != nil {
		return r.policy.policy, r.policy.warnings, r.policy.err
	}
	if r.loads == nil {
		return loadAuthorityPolicy(dir)
	}
	l, ok := r.loads[dir]
	if !ok {
		p, warnings, err := loadAuthorityPolicy(dir)
		l = &loadedAuthorityPolicy{policy: p, warnings: warnings, err: err}
		r.loads[dir] = l
	}
	return l.policy, l.warnings, l.err
}

// unwrapExit drops the exit code from a loader's error, keeping its text.
func unwrapExit(err error) error {
	var ec *exitCodeError
	if errors.As(err, &ec) {
		return ec.err
	}
	return err
}

func (cliBindReader) SessionMapping(root, sessionID, instance string) (authority.BindMapping, bool, error) {
	m, err := authorityReadSessionMapping(root, sessionID)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return authority.BindMapping{}, false, nil
		}
		return authority.BindMapping{}, true, err
	}
	return authority.BindMapping{
		FromDispatch:  m.Origin == workspace.MappingOriginDispatch,
		FromWatch:     m.Origin == workspace.MappingOriginWatch,
		NamesInstance: mappingNamesInstance(m, instance),
		DispatchID:    m.DispatchID,
	}, true, nil
}

func (cliBindReader) Record(instance string) (authority.Record, bool, error) {
	return authorityReadRecord(instance)
}

func (cliBindReader) RootRecord(root, dispatchID string) (authority.Record, bool, error) {
	return authorityReadCopy(root, dispatchID)
}

func (cliBindReader) CapturePending(instance string) (authority.BindPending, bool) {
	p, found, err := workspace.ReadCapturePending(instance)
	if !found || err != nil {
		return authority.BindPending{}, false
	}
	return authority.BindPending{DispatchID: p.DispatchID, Agent: p.Agent, PID: p.PID, LaunchedAt: p.LaunchedAt}, true
}

func (cliBindReader) Lineage(root, dispatchID string) (authority.BindLineage, bool) {
	e, ok := readLineage(root, dispatchID)
	if !ok {
		return authority.BindLineage{}, false
	}
	return authority.BindLineage{Instance: e.Instance, SessionID: e.SessionID}, true
}

func (cliBindReader) ScanLineage(root string, match func(authority.BindLineage) bool) (string, bool) {
	return scanLineageFor(root, func(e lineage.Entry) bool {
		return match(authority.BindLineage{Instance: e.Instance, SessionID: e.SessionID})
	})
}

func (cliBindReader) CaptureRunning(p authority.BindPending) bool {
	return captureProcessRunning(workspace.CapturePending{DispatchID: p.DispatchID, Agent: p.Agent, PID: p.PID, LaunchedAt: p.LaunchedAt})
}

func (cliBindReader) RecordsMatch(sessionID string, inst authority.Instance, p authority.BindPending) bool {
	return recordsMatch(sessionID, inst.Path, p.Agent)
}

func (cliBindReader) ResumedDispatch(sessionID string, inst authority.Instance) (string, bool) {
	return resumedDispatch(sessionID, workspace.FoundInstance{Instance: inst.Path, WorkspaceRoot: inst.WorkspaceRoot})
}

func (r cliBindReader) NoRecordLevel(dir string) (authority.Level, authority.Layer, error) {
	policy, warnings, err := r.loadPolicy(dir)
	if err != nil {
		return 0, "", unwrapExit(err)
	}
	report := authority.BuildPolicyReport(policy, warnings)
	return report.NoFlagLevel, report.NoFlagLevelSource, nil
}

func (r cliBindReader) Grant(root string, rec authority.Record) ([]authority.GrantEntry, error) {
	policy, _, err := r.loadPolicy(root)
	if err != nil {
		return nil, unwrapExit(err)
	}
	return grantResolver{root: root, policy: policy}.grant(rec), nil
}

func (cliBindReader) LaunchPermission(root, dispatchID string) authority.LaunchPermission {
	return launchPermission(root, dispatchID)
}

func (cliBindReader) Parent(root string, rec authority.Record) *authority.CheckParent {
	return checkParent(root, rec)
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
// ties to nothing. Any read that fails ties to nothing. The tie is
// resumedTie's, which retask and resume follow too.
func resumedDispatch(sessionID string, found workspace.FoundInstance) (string, bool) {
	_, m, ok := resumedTie(sessionID, found.Instance, found.WorkspaceRoot)
	if !ok {
		return "", false
	}
	return m.DispatchID, true
}

// recordsMatch reports whether the session records of the agent the pending
// capture names hold exactly one record claiming the instance, and it is
// sessionID's: the match capture itself is about to make. authority.Bind
// asks only while the capture's window is open (captureProcessRunning) and
// the lineage entry doesn't carry a session id yet.
func recordsMatch(sessionID, instance, agentName string) bool {
	ag, err := agent.ParseAgent(agentName)
	if err != nil {
		return false
	}
	spec, ok := enginebase.DispatchLaunchSpec(ag)
	if !ok {
		return false
	}
	root := removal.RecordStoreRoot(spec.Records, enginebase.HomeDir(), os.Getenv)
	match, ambiguous, err := matchRecordByCwd(root, spec.Records, normalizePath(instance))
	return err == nil && !ambiguous && match.ID == sessionID
}

// captureProcessRunning reports whether the process the pending file names is
// alive and started no later than the file's launch time. A start that can't
// be read counts as not running. On Linux the start can read up to a second
// and one clock tick early, so a process id reused within that long of the
// launch would pass; a reuse that soon after a killed dispatch is the residual
// this accepts.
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
	perm := recordLaunchPermission(rec)
	// The record's written_at is the dispatch time: resume rewrites the
	// record but keeps it. It dates a since-when answer whatever the mode
	// reads as.
	perm.DispatchedAt = rec.WrittenAt
	return perm
}

// recordLaunchPermission is the permission mode check reports for a launch
// record already read: none when it holds no mode, the mode when the record's
// agent takes it, and no record found (unknown) otherwise, so a mode the
// agent doesn't take never reads as the one it runs with.
func recordLaunchPermission(rec workspace.LaunchRecord) authority.LaunchPermission {
	if rec.PermissionMode == "" {
		return authority.LaunchPermission{Found: true}
	}
	ag, err := agent.ParseAgent(rec.Agent)
	if err != nil {
		return authority.LaunchPermission{}
	}
	spec, ok := enginebase.DispatchLaunchSpec(ag)
	if !ok || !slices.Contains(spec.PermissionModes, rec.PermissionMode) {
		return authority.LaunchPermission{}
	}
	return authority.LaunchPermission{Found: true, Mode: rec.PermissionMode}
}

// checkParent describes the dispatcher seat above a bound session whenever a
// dispatching session is linked: a dispatched one (a parent dispatch id) or a
// root one (a parent session id alone). With neither id linked it is nil, as
// for a dispatch run from a plain shell, except when the lineage entry's
// parent session link is stripped: it then holds session_source stripped
// alone, so a reader can tell an unverified dispatching session from none.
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
	stripped := false
	if e, ok := readLineage(root, rec.DispatchID); ok {
		parent = &authority.CheckParent{}
		if e.ParentDispatch.ID != "" {
			parent.DispatchID, parent.DispatchSource = e.ParentDispatch.ID, e.ParentDispatch.Source
		}
		if e.ParentSession.ID != "" {
			parent.SessionID, parent.SessionSource = e.ParentSession.ID, e.ParentSession.Source
		}
		stripped = e.ParentSession.Source == lineage.SourceStripped
	}
	if parent.DispatchID == "" && parent.SessionID == "" {
		// A stripped link has no id, but it says a session ran the dispatch
		// and niwa couldn't verify it, which the authority block tells apart
		// from a plain-shell dispatch. The object then holds the source alone.
		if stripped {
			return &authority.CheckParent{SessionSource: lineage.SourceStripped}
		}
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
