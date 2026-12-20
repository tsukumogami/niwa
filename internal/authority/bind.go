package authority

import (
	"fmt"
	"path/filepath"
	"time"
)

// Instance is the instance a session is checked against: the workspace root
// and the instance directory, symlinks resolved, as the instance lookup
// returns them.
type Instance struct {
	WorkspaceRoot string
	Path          string
}

// BindMapping is what a session's own session mapping says, as Bind needs
// it: whether a dispatch wrote it, whether a niwa watch pass wrote it for a
// staged review, whether its instance path is this very instance, and the
// dispatch it names.
type BindMapping struct {
	FromDispatch  bool
	FromWatch     bool
	NamesInstance bool
	DispatchID    string
}

// BindLineage is what Bind reads from one lineage entry: the instance name
// and the session id the entry records.
type BindLineage struct {
	Instance  string
	SessionID string
}

// BindPending is an instance's capture-pending file: the dispatch whose
// capture of its worker's session id is under way, the agent, and the
// dispatching process with the time it launched the worker.
type BindPending struct {
	DispatchID string
	Agent      string
	PID        int
	LaunchedAt time.Time
}

// BindReader does the reads Bind decides from. Bind does no I/O itself, so
// the binding rules live here, in the leaf package, while the stores they
// read stay with the packages that own them. Every read that fails returns
// "not found" unless its method says otherwise: a failed read is never
// evidence that binds a session.
type BindReader interface {
	// SessionMapping reads the mapping keyed by sessionID under root.
	// found is false, with a nil error, when there is none; an error means
	// a mapping exists but can't be read.
	SessionMapping(root, sessionID, instance string) (m BindMapping, found bool, err error)
	// Record reads the instance's authority record: present is false when
	// it doesn't exist, and err is set when it exists but can't be used.
	// The instance copy is only evidence here: it names a candidate
	// dispatch for the lineage lookup and narrows a not-dispatched answer,
	// and never decides a bound session's grant or level.
	Record(instance string) (rec Record, present bool, err error)
	// RootRecord reads the copy of dispatchID's record that dispatch keeps
	// at the workspace root, the copy a bound session's answer is decided
	// from, with Record's results.
	RootRecord(root, dispatchID string) (rec Record, present bool, err error)
	// CapturePending reads the instance's capture-pending file. ok is false
	// when it is missing or can't be read.
	CapturePending(instance string) (p BindPending, ok bool)
	// Lineage reads one dispatch's lineage entry. ok is false when it is
	// missing, unreadable or in a later version.
	Lineage(root, dispatchID string) (e BindLineage, ok bool)
	// ScanLineage returns the dispatch id of the first entry in the store,
	// in its file-name order, that match accepts.
	ScanLineage(root string, match func(BindLineage) bool) (dispatchID string, ok bool)
	// CaptureRunning reports whether the process p names is alive and
	// started no later than p's launch.
	CaptureRunning(p BindPending) bool
	// RecordsMatch reports whether the agent p names has exactly one session
	// record claiming the instance, and it is sessionID's.
	RecordsMatch(sessionID string, inst Instance, p BindPending) bool
	// ResumedDispatch is the dispatch of the session sessionID resumes, when
	// the agent's own record ties the two and the original id's dispatch
	// mapping names the instance.
	ResumedDispatch(sessionID string, inst Instance) (dispatchID string, ok bool)
	// NoRecordLevel is the level a dispatch with no authority flags would
	// resolve to from dir, and its source: the current effective level
	// ceiling. A not-dispatched session answers from it, and a bound
	// session's level narrows to it when it is stricter than the record's.
	// An error when the authority policy can't be loaded.
	NoRecordLevel(dir string) (Level, Layer, error)
	// Grant is what rec's dispatch holds now, resolved against the policy
	// as it stands; an error when the authority policy can't be loaded.
	Grant(root string, rec Record) ([]GrantEntry, error)
	// LaunchPermission is the permission mode dispatchID's worker was last
	// launched with.
	LaunchPermission(root, dispatchID string) LaunchPermission
	// Parent describes the dispatcher seat above rec's dispatch, nil when
	// none is linked.
	Parent(root string, rec Record) *CheckParent
}

// MappingUnreadableError is the error Bind returns when the session's
// mapping exists but can't be read: it might be a dispatch's, so no state is
// claimed for it.
type MappingUnreadableError struct {
	SessionID string
	Err       error
}

func (e *MappingUnreadableError) Error() string {
	return "the session mapping for --session " + e.SessionID + " can't be read"
}

// Unwrap returns the read error.
func (e *MappingUnreadableError) Unwrap() error { return e.Err }

// CheckDispatch is the answer Bind gives the session dispatchID launched in
// inst, without the session: dispatch renders the authority block before the
// worker has a session id to bind, and a wake knows its dispatch from the
// launch record. The grant and level are resolved live, as for a bound
// session, so the block matches what `niwa authority check` would answer.
// The answer carries no binding and no points.
func CheckDispatch(dispatchID string, inst Instance, r BindReader) (CheckDoc, error) {
	return bindToRecord("", dispatchID, inst, nil, r)
}

// RenderDispatchBlock renders the block for the session dispatchID launched
// in inst, with permissionMode as its launch mode. When the answer can't be
// resolved (a policy that can't be loaded, say), the block says the grant
// couldn't be read, so a delivery never fails on it. It passes the launch's
// own mode, not AnswerPermissionMode: the answer here reads no launch record,
// and the launch being made knows the mode it passes.
func RenderDispatchBlock(dispatchID string, inst Instance, permissionMode string, r BindReader) string {
	ans, err := CheckDispatch(dispatchID, inst, r)
	if err != nil {
		ans = CheckRecordUnusable(dispatchID, ReasonRecordMalformed, nil)
	}
	return RenderBlock(ans, permissionMode)
}

// Bind answers `niwa authority check` for sessionID in inst: through its own
// mapping when it has one, else through the lineage entry, the agent's
// session records while a capture is pending, or a resumed session's
// record, checked in that order; then through the instance's authority
// record. points are answered in every state. Bind does no I/O of its own:
// r does every read. sessionID must already be a valid session id.
//
// An error means no state can be claimed: a mapping that exists but can't be
// read (a *MappingUnreadableError), or an authority policy that can't be
// loaded for a bound session or for a not-dispatched one asked a point. A
// caller that gates on the answer must treat an error as a session it can't
// place, never as not-dispatched.
func Bind(sessionID string, inst Instance, points []string, r BindReader) (CheckDoc, error) {
	return bind(sessionID, inst, points, points, r)
}

// BindDispatchedPoints is Bind with points answered only for a session tied
// to a dispatch (bound or record-unusable): a not-dispatched answer carries
// no points, so it reads nothing more and never fails on an authority policy
// that can't be loaded. It is for a caller that reads no point of a
// not-dispatched answer, as the gate doesn't.
func BindDispatchedPoints(sessionID string, inst Instance, points []string, r BindReader) (CheckDoc, error) {
	return bind(sessionID, inst, points, nil, r)
}

// bind answers points for a dispatched session and ndPoints for a
// not-dispatched one.
func bind(sessionID string, inst Instance, points, ndPoints []string, r BindReader) (CheckDoc, error) {
	doc, err := bindSession(sessionID, inst, points, ndPoints, r)
	if err != nil {
		return CheckDoc{}, err
	}
	doc.Session = &CheckSession{SessionID: sessionID, Instance: filepath.Base(inst.Path)}
	return doc, nil
}

// bindSession answers through the session's own mapping when it has one,
// else through the evidence bindBeforeMapping reads.
func bindSession(sessionID string, inst Instance, points, ndPoints []string, r BindReader) (CheckDoc, error) {
	m, found, err := r.SessionMapping(inst.WorkspaceRoot, sessionID, inst.Path)
	if err != nil {
		return CheckDoc{}, &MappingUnreadableError{SessionID: sessionID, Err: err}
	}
	if !found {
		return bindBeforeMapping(sessionID, inst, points, ndPoints, r)
	}
	// Origin first: a mapping dispatch didn't write is no binding wherever it
	// points, so its reason is hook-mapping even when it names another
	// instance too. A niwa watch review's mapping is no binding either, and
	// says so with a reason of its own.
	if m.FromWatch {
		return bindNotDispatched(ReasonWatchMapping, inst, ndPoints, r)
	}
	if !m.FromDispatch {
		return bindNotDispatched(ReasonHookMapping, inst, ndPoints, r)
	}
	if !m.NamesInstance {
		return bindNotDispatched(ReasonOtherInstance, inst, ndPoints, r)
	}
	return bindToRecord(BindingMapping, m.DispatchID, inst, points, r)
}

// bindBeforeMapping answers for a session with no mapping. Dispatch writes
// the mapping only after it has captured the worker's session id, and a
// worker's first command can come before that, so earlier evidence binds
// it, newest first so the firmest evidence that exists decides:
//
//   - the lineage entry, once dispatch has recorded the session id in it: an
//     entry naming this instance and this session id. Its lookup can scan the
//     whole lineage store, whether or not a capture is pending;
//   - otherwise the agent's own session records, but only while the
//     capture-pending file says a capture is under way: exactly one record
//     claiming the instance, and it is this session's;
//   - otherwise a session the agent resumed under a new id.
//
// Any of these ties the session to a dispatch, so the record decides the
// rest as it does for a mapping. Anything else is not-dispatched.
func bindBeforeMapping(sessionID string, inst Instance, points, ndPoints []string, r BindReader) (CheckDoc, error) {
	rec, present, recErr := r.Record(inst.Path)
	recordUsable := recErr == nil && present
	pending, capturePending := r.CapturePending(inst.Path)

	// The lineage store is keyed by dispatch id, so the entries read first
	// are the ones the record and the pending file name. Only when neither
	// names this session is the store scanned: that finds an entry for
	// another dispatch than the record's, which reads record-other-dispatch,
	// and keeps a dispatched session whose record and mapping are both gone
	// at record-unusable rather than not-dispatched.
	var candidates []string
	if recordUsable {
		candidates = append(candidates, rec.DispatchID)
	}
	if capturePending && (!recordUsable || pending.DispatchID != rec.DispatchID) {
		candidates = append(candidates, pending.DispatchID)
	}
	instanceName := filepath.Base(inst.Path)
	names := func(e BindLineage) bool {
		return e.Instance == instanceName && e.SessionID == sessionID
	}
	for _, id := range candidates {
		if e, ok := r.Lineage(inst.WorkspaceRoot, id); ok && names(e) {
			return bindToRecord(BindingLineage, id, inst, points, r)
		}
	}
	if id, ok := r.ScanLineage(inst.WorkspaceRoot, names); ok {
		return bindToRecord(BindingLineage, id, inst, points, r)
	}

	if capturePending && boundByRecords(sessionID, inst, pending, r) {
		return bindToRecord(BindingRecords, pending.DispatchID, inst, points, r)
	}
	if dispatchID, ok := r.ResumedDispatch(sessionID, inst); ok {
		return bindToRecord(BindingResumed, dispatchID, inst, points, r)
	}
	return bindNotDispatched(ReasonNoMapping, inst, ndPoints, r)
}

// boundByRecords reports whether the agent's session records bind sessionID
// to the pending capture. The window is open only while the dispatch that
// wrote the file is still running, and only until the lineage entry carries
// a session id: then the capture has its answer and the records are not
// consulted.
func boundByRecords(sessionID string, inst Instance, pending BindPending, r BindReader) bool {
	if e, ok := r.Lineage(inst.WorkspaceRoot, pending.DispatchID); ok && e.SessionID != "" {
		return false
	}
	if !r.CaptureRunning(pending) {
		return false
	}
	return r.RecordsMatch(sessionID, inst, pending)
}

// bindNotDispatched answers for a session that isn't its instance's
// dispatched session. With no points asked it reads nothing more. With
// points, each is answered from the level a dispatch with no authority flags
// would resolve to in this instance, narrowed by the instance's own record
// when one exists (strict when it can't be read), with a dispatcher decider
// read as person, since nobody dispatched this session.
func bindNotDispatched(reason string, inst Instance, points []string, r BindReader) (CheckDoc, error) {
	if len(points) == 0 {
		return CheckNotDispatched(reason, nil), nil
	}
	level, layer, err := r.NoRecordLevel(inst.Path)
	if err != nil {
		return CheckDoc{}, fmt.Errorf("resolving the points for a session not dispatched: %w", err)
	}
	source, noRecord := string(layer), true
	rec, present, recErr := r.Record(inst.Path)
	switch {
	case recErr != nil:
		level, source, noRecord = Strict, SourceRecordUnusable+InstanceRecordSuffix, false
	case present && Narrower(level, rec.Level) != level:
		level, source, noRecord = rec.Level, string(rec.LevelSource)+InstanceRecordSuffix, false
	}
	answers := make([]CheckPoint, 0, len(points))
	for _, p := range points {
		a := Decide(p, level, Layer(source), noRecord, NoDeclarations)
		answers = append(answers, PointAnswer(WithoutDispatcher(a)))
	}
	return CheckNotDispatched(reason, answers), nil
}

// bindToRecord answers for the dispatched session of dispatchID once some
// evidence has tied the session to it: bound when the root copy of its
// record is usable and names that dispatch, record-unusable otherwise. The
// instance copy never decides the answer, so a session that edits it changes
// nothing here; a dispatch with no root copy but an instance copy reads as
// root-copy-missing. A bound
// session's grant is resolved against the policy as it stands now, so a
// policy that can't be loaded fails the lookup rather than answering from a
// list the policy may have narrowed since.
//
// Its level is the stricter of the record's and the current effective level
// ceiling, read from the same root as the grant. When the ceiling is
// stricter, the level and its source are the ceiling's, so every
// level-answered point names the narrowing layer; otherwise the record's
// level and source stand unchanged. Only the level moves: a point named
// after a grant the session lacks keeps its holds/needs answer.
func bindToRecord(binding Binding, dispatchID string, inst Instance, points []string, r BindReader) (CheckDoc, error) {
	rec, present, err := r.RootRecord(inst.WorkspaceRoot, dispatchID)
	switch {
	case err != nil:
		// Every class of unreadable record is one reason here: each fails
		// the same way, holding nothing.
		return CheckRecordUnusable(dispatchID, ReasonRecordMalformed, points), nil
	case !present:
		// A dispatch an older niwa made may have only the instance copy,
		// which the session itself can reach, so it holds nothing.
		if irec, ipresent, ierr := r.Record(inst.Path); ierr == nil && ipresent && irec.DispatchID == dispatchID {
			return CheckRecordUnusable(dispatchID, ReasonRootCopyMissing, points), nil
		}
		return CheckRecordUnusable(dispatchID, ReasonRecordMissing, points), nil
	case rec.DispatchID != dispatchID:
		return CheckRecordUnusable(dispatchID, ReasonRecordOtherDispatch, points), nil
	}
	grant, err := r.Grant(inst.WorkspaceRoot, rec)
	if err != nil {
		return CheckDoc{}, fmt.Errorf("resolving the grant of dispatch %s: %w", dispatchID, err)
	}
	rec.Grant = grant
	level, layer, err := r.NoRecordLevel(inst.WorkspaceRoot)
	if err != nil {
		return CheckDoc{}, fmt.Errorf("resolving the level of dispatch %s: %w", dispatchID, err)
	}
	if Narrower(rec.Level, level) != rec.Level {
		rec.Level, rec.LevelSource = level, layer
	}
	perm := r.LaunchPermission(inst.WorkspaceRoot, dispatchID)
	return CheckBound(binding, rec, r.Parent(inst.WorkspaceRoot, rec), perm, points), nil
}
