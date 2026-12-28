package authcheck

import (
	"errors"
	"io/fs"
	"os"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// Bind runs authority.Bind for sessionID in the instance found with the
// reader r.
func Bind(sessionID string, found workspace.FoundInstance, points []string, r authority.BindReader) (authority.CheckDoc, error) {
	inst := authority.Instance{WorkspaceRoot: found.WorkspaceRoot, Path: found.Instance}
	return authority.Bind(sessionID, inst, points, r)
}

// BindReader does authority.Bind's reads from niwa's stores: the session
// mappings, the authority record, the capture-pending file, the lineage
// store, the agent's session records and launch records, and the authority
// policy. A gate that has loaded the policy already passes it in Policy, so
// the config is read once. Otherwise the first load from each directory is
// kept in loads for the reader's life, so the grant and the live level of
// one lookup come from one load and fail with one error.
type BindReader struct {
	Policy *LoadedPolicy
	// Session is GrantResolver.Session, for the grant and the parent's
	// address. nil reads the store, as every caller but a dispatch does.
	Session func(sessionID string) (workspace.SessionMapping, error)
	// Find finds the config of a workspace whose policy r loads. nil is
	// config.DiscoverReadOnly, which changes nothing; a command that is to put
	// back a config dir an interrupted refresh left aside sets config.Discover.
	Find  Finder
	loads map[string]*LoadedPolicy
	// launchRecord reads a dispatch's launch record; nil is
	// workspace.ReadLaunchRecordChecked. A test replaces it.
	launchRecord launchRecordReader
}

// NewBindReader is a reader that loads the policy itself, once per
// directory.
func NewBindReader() BindReader {
	return BindReader{loads: map[string]*LoadedPolicy{}}
}

// LoadedPolicy is an authority policy load's outcome.
type LoadedPolicy struct {
	Policy   authority.Policy
	Warnings []string
	Err      error
}

// finder is how r finds a workspace's config.
func (r BindReader) finder() Finder {
	if r.Find == nil {
		return config.DiscoverReadOnly
	}
	return r.Find
}

func (r BindReader) loadPolicy(dir string) (authority.Policy, []string, error) {
	if r.Policy != nil {
		return r.Policy.Policy, r.Policy.Warnings, r.Policy.Err
	}
	if r.loads == nil {
		return policyFoundBy(r.finder(), dir)
	}
	l, ok := r.loads[dir]
	if !ok {
		p, warnings, err := policyFoundBy(r.finder(), dir)
		l = &LoadedPolicy{Policy: p, Warnings: warnings, Err: err}
		r.loads[dir] = l
	}
	return l.Policy, l.Warnings, l.Err
}

func (BindReader) SessionMapping(root, sessionID, instance string) (authority.BindMapping, bool, error) {
	m, err := removalpass.AuthorityReadSessionMapping(root, sessionID)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return authority.BindMapping{}, false, nil
		}
		return authority.BindMapping{}, true, err
	}
	return authority.BindMapping{
		FromDispatch:  m.Origin == workspace.MappingOriginDispatch,
		FromWatch:     m.Origin == workspace.MappingOriginWatch,
		NamesInstance: removalpass.MappingNamesInstance(m, instance),
		DispatchID:    m.DispatchID,
	}, true, nil
}

func (BindReader) Record(instance string) (authority.Record, bool, error) {
	return ReadRecord(instance)
}

func (BindReader) RootRecord(root, dispatchID string) (authority.Record, bool, error) {
	return ReadCopy(root, dispatchID)
}

func (BindReader) CapturePending(instance string) (authority.BindPending, bool) {
	p, found, err := workspace.ReadCapturePending(instance)
	if !found || err != nil {
		return authority.BindPending{}, false
	}
	return authority.BindPending{DispatchID: p.DispatchID, Agent: p.Agent, PID: p.PID, LaunchedAt: p.LaunchedAt}, true
}

func (BindReader) Lineage(root, dispatchID string) (authority.BindLineage, bool) {
	e, ok := ReadLineage(root, dispatchID)
	if !ok {
		return authority.BindLineage{}, false
	}
	return authority.BindLineage{Instance: e.Instance, SessionID: e.SessionID}, true
}

func (BindReader) ScanLineage(root string, match func(authority.BindLineage) bool) (string, bool) {
	return ScanLineageFor(root, func(e lineage.Entry) bool {
		return match(authority.BindLineage{Instance: e.Instance, SessionID: e.SessionID})
	})
}

func (BindReader) CaptureRunning(p authority.BindPending) bool {
	return captureProcessRunning(workspace.CapturePending{DispatchID: p.DispatchID, Agent: p.Agent, PID: p.PID, LaunchedAt: p.LaunchedAt})
}

func (BindReader) RecordsMatch(sessionID string, inst authority.Instance, p authority.BindPending) bool {
	return recordsMatch(sessionID, inst.Path, p.Agent)
}

func (BindReader) ResumedDispatch(sessionID string, inst authority.Instance) (string, bool) {
	return resumedDispatch(sessionID, workspace.FoundInstance{Instance: inst.Path, WorkspaceRoot: inst.WorkspaceRoot})
}

func (r BindReader) NoRecordLevel(dir string) (authority.Level, authority.Layer, error) {
	policy, warnings, err := r.loadPolicy(dir)
	if err != nil {
		return 0, "", err
	}
	report := authority.BuildPolicyReport(policy, warnings)
	return report.NoFlagLevel, report.NoFlagLevelSource, nil
}

func (r BindReader) Grant(root string, rec authority.Record) ([]authority.GrantEntry, error) {
	policy, _, err := r.loadPolicy(root)
	if err != nil {
		return nil, err
	}
	return GrantResolver{Root: root, Policy: policy, Session: r.Session}.Grant(rec), nil
}

func (r BindReader) LaunchPermission(root, dispatchID string) authority.LaunchPermission {
	if r.launchRecord == nil {
		return LaunchPermission(root, dispatchID)
	}
	return launchPermission(root, dispatchID, r.launchRecord)
}

func (r BindReader) Parent(root string, rec authority.Record) *authority.CheckParent {
	return checkParent(root, rec, GrantResolver{Root: root, Session: r.Session}.session)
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
//     database names (removalpass.CallerRecordsRoot: never $HOME or the agent's
//     relocation variable), names sessionID as its resume id. A record is
//     read only as removalpass.ReadSessionRecordDoc allows: a real directory, a regular
//     file opened without following a symlink, owned by the current user,
//     no larger than removalpass.MaxCallerRecordBytes. Two records naming it identify
//     nobody;
//   - that record's own id is a different, valid session id, and its working
//     directory is at or under the instance;
//   - that id's dispatch-written session mapping names the instance.
//
// The dispatch is the mapping's, and bindToRecord still requires the
// instance's record to name it. A bare session id with no record behind it
// ties to nothing. Any read that fails ties to nothing. The tie is
// removalpass.ResumedTie's, which retask and resume follow too.
func resumedDispatch(sessionID string, found workspace.FoundInstance) (string, bool) {
	_, m, ok := removalpass.ResumedTie(sessionID, found.Instance, found.WorkspaceRoot)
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
	match, ambiguous, err := MatchRecordByCwd(root, spec.Records, removalpass.NormalizePath(instance))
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
func checkParent(root string, rec authority.Record, session func(string) (workspace.SessionMapping, error)) *authority.CheckParent {
	parent := &authority.CheckParent{DispatchID: rec.ParentDispatchID, SessionID: rec.ParentSessionID}
	stripped := false
	if e, ok := ReadLineage(root, rec.DispatchID); ok {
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
		if entry, ok := ReadLineage(root, parent.DispatchID); ok {
			parent.Instance = entry.Instance
		}
	}
	parent.SessionName, parent.AcceptsSessionMessages = parentAddress(session, parent.DispatchID, parent.SessionID)
	return parent
}

// parentAddress looks up the one session mapping keyed by the parent session id,
// and returns the name that session answers to and whether it was launched
// accepting session messages. It keeps them only when the mapping is the
// dispatcher's own: written by a dispatch, for that very session id, for the
// parent dispatch id the seat carries, with a name of the shape
// dispatch forwards (SessionNameRe, the check `niwa list` applies).
// Anything else (a root dispatcher, which has no parent dispatch id; an id of
// another shape; a missing or unreadable mapping; a hook's; one for another
// dispatch; a name of another shape) returns no name and no flag, and fails
// nothing. The path is built only from an id that passes ValidSessionID.
//
// The mapping is a same-user writable file, so these guards keep a session
// started by hand, or a later one, from being named as the dispatcher by
// accident; they don't stop someone who edits it, and a forged name can only
// misdirect a request, never grant anything.
func parentAddress(session func(string) (workspace.SessionMapping, error), parentDispatchID, parentSessionID string) (string, *bool) {
	if parentDispatchID == "" || !workspace.ValidSessionID(parentSessionID) {
		return "", nil
	}
	m, err := session(parentSessionID)
	if err != nil ||
		m.Origin != workspace.MappingOriginDispatch ||
		m.SessionID != parentSessionID ||
		m.DispatchID != parentDispatchID ||
		!SessionNameRe.MatchString(m.SessionName) {
		return "", nil
	}
	accepts := m.AcceptsSessionMessages
	return m.SessionName, &accepts
}
