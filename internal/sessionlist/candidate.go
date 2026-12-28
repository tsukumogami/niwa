package sessionlist

import (
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Candidate is one session in a workspace as the session target
// resolver sees it: its session record and its launch record joined, either
// of which may be missing. The identity fields take the session record's
// value and fall back to the launch record's.
type Candidate struct {
	SessionID   string
	DispatchID  string
	SessionName string
	// ShortID is the handle the session record holds for the session, the
	// string the agent's own verbs accept. A session with no session record
	// has none.
	ShortID      string
	InstanceName string
	// InstancePath is the canonical workspace root joined with InstanceName.
	// It is never copied from a record, and it is empty when InstanceName
	// isn't a single path element.
	InstancePath string
	// WorkspaceRoot is the canonical workspace root.
	WorkspaceRoot string
	Agent         string

	// Mapping is the session record, nil when there is none.
	Mapping *workspace.SessionMapping
	// Launch is the launch record, nil when there is none. For the candidate
	// resolveSessionTarget returns, it has been read a second time, strictly
	// (ReadLaunchRecordChecked).
	Launch *workspace.LaunchRecord

	// ScanTranscript, when set, stands in for the scan of the transcript at
	// path. Only the observer sets it: observerBringBackFacts to the reads it
	// keeps between passes, and observedActivity, for a continued session, to
	// a scan that counts the transcript's opening turn (countOpening). nil, as
	// everywhere else, reads the file each time.
	ScanTranscript func(path string) (activity.Result, error)
}

// JoinCandidates builds one candidate per session record, and one more for every
// launch record no session record took. A launch record goes first to the session
// record with both its ids. Each other session record is then joined to the first
// launch record not yet taken with the same session id, else the same dispatch
// id. A session a program moved to another instance has two launch records, and
// its session record names the later one's dispatch. An instance that held two
// sessions has two session records of one dispatch, and its launch record names
// the later session. canonRoot is the canonical workspace root.
func JoinCandidates(canonRoot string, mappings []workspace.SessionMapping, records []workspace.LaunchRecord) []Candidate {
	taken := make([]bool, len(records))
	find := func(match func(workspace.LaunchRecord) bool) int {
		for i, r := range records {
			if !taken[i] && match(r) {
				return i
			}
		}
		return -1
	}

	both := make([]int, len(mappings))
	for i, m := range mappings {
		both[i] = -1
		if m.SessionID != "" && m.DispatchID != "" {
			both[i] = find(func(r workspace.LaunchRecord) bool { return r.SessionID == m.SessionID && r.DispatchID == m.DispatchID })
		}
		if both[i] >= 0 {
			taken[both[i]] = true
		}
	}

	var out []Candidate
	for i := range mappings {
		m := mappings[i]
		j := both[i]
		if j < 0 && m.SessionID != "" {
			j = find(func(r workspace.LaunchRecord) bool { return r.SessionID == m.SessionID })
		}
		if j < 0 && m.DispatchID != "" {
			j = find(func(r workspace.LaunchRecord) bool { return r.DispatchID == m.DispatchID })
		}
		var rec *workspace.LaunchRecord
		if j >= 0 {
			taken[j] = true
			r := records[j]
			rec = &r
		}
		out = append(out, NewCandidate(canonRoot, &m, rec))
	}
	for i := range records {
		if !taken[i] {
			r := records[i]
			out = append(out, NewCandidate(canonRoot, nil, &r))
		}
	}
	return out
}

// NewCandidate fills a candidate's identity from its records, the
// session record's value first.
func NewCandidate(canonRoot string, m *workspace.SessionMapping, rec *workspace.LaunchRecord) Candidate {
	c := Candidate{WorkspaceRoot: canonRoot, Mapping: m, Launch: rec}
	if m != nil {
		c.SessionID = m.SessionID
		c.DispatchID = m.DispatchID
		c.SessionName = m.SessionName
		c.ShortID = m.Handle
		c.InstanceName = m.InstanceName
		c.Agent = m.Agent
	}
	if rec != nil {
		c.SessionID = FirstNonEmpty(c.SessionID, rec.SessionID)
		c.DispatchID = FirstNonEmpty(c.DispatchID, rec.DispatchID)
		c.SessionName = FirstNonEmpty(c.SessionName, rec.SessionName)
		c.InstanceName = FirstNonEmpty(c.InstanceName, rec.InstanceName)
		c.Agent = FirstNonEmpty(c.Agent, rec.Agent)
	}
	if enginebase.ValidInstanceName(c.InstanceName) {
		c.InstancePath = filepath.Join(canonRoot, c.InstanceName)
	}
	return c
}

// FirstNonEmpty is a, or b when a is empty.
func FirstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// Identity is the session object of the documents that name one
// session (stop, cleanup, retask, resume and each entry of sessions): each
// identity field c holds that passes clidoc.Clean and its format check, and
// nothing else. The agent is the one the records name, an empty name read as
// the default agent.
func Identity(c Candidate) clidoc.Session {
	var s clidoc.Session
	if v, ok := clidoc.Clean(c.DispatchID); ok && clidoc.ValidDispatchID(v) {
		s.DispatchID = v
	}
	if v, ok := clidoc.Clean(c.SessionID); ok && enginebase.ValidSessionID(v) {
		s.SessionID = v
	}
	if v, ok := clidoc.Clean(c.ShortID); ok && clidoc.ValidShortID(v) {
		s.ShortID = v
	}
	if v, ok := clidoc.Clean(c.SessionName); ok && clidoc.ValidSessionName(v) {
		s.SessionName = v
	}
	if v, ok := clidoc.Clean(c.InstanceName); ok && enginebase.ValidInstanceName(v) {
		s.InstanceName = v
	}
	if v, ok := clidoc.Clean(c.InstancePath); ok && filepath.IsAbs(v) {
		s.InstancePath = v
	}
	if v, ok := clidoc.Clean(c.WorkspaceRoot); ok && filepath.IsAbs(v) {
		s.WorkspaceRoot = v
	}
	if ag, err := agent.ParseAgent(c.Agent); err == nil {
		if v, ok := clidoc.Clean(string(ag)); ok {
			s.Agent = v
		}
	}
	return s
}

// sessionDispatchRole is the dispatch_role word for the session m records:
// the role dispatch recorded, or none when it recorded none, when the
// mapping predates the field or wasn't written by dispatch, or when the
// stored value isn't one of the three roles. It reads the mapping only.
func sessionDispatchRole(m workspace.SessionMapping) string {
	if m.Origin == workspace.MappingOriginDispatch && clidoc.ValidDispatchRole(m.DispatchRole) {
		return m.DispatchRole
	}
	return clidoc.DispatchRoleNone
}

// sessionThrowaway reports whether niwa dispatch started the session m records
// under a name that marks it as a throwaway. It reads the slug in the instance
// name, which every dispatch records; the session name is missing for an agent
// that takes none. The slug follows the last "+", since a config name may hold
// one and a slug can't.
func sessionThrowaway(m workspace.SessionMapping) bool {
	i := strings.LastIndexByte(m.InstanceName, '+')
	return m.Origin == workspace.MappingOriginDispatch && i >= 0 &&
		strings.HasPrefix(m.InstanceName[i+1:], clidoc.ThrowawayPrefix)
}
