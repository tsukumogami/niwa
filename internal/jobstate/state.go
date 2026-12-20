package jobstate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
)

// sessionUUIDRe validates Claude session IDs against the canonical UUID
// format (8-4-4-4-12 lowercase hex, with the version/variant nibbles left
// unconstrained so any UUID variant Claude Code emits is accepted). A
// session_id flows from untrusted hook stdin straight into a path component
// and command arguments, so it MUST be validated before use; anything that
// does not match this pattern is rejected without touching the filesystem.
var sessionUUIDRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ValidSessionID reports whether id is a syntactically valid Claude session
// id (a lowercase UUID). workspace.ValidSessionID is this check; it lives in
// this leaf so the removal rule's liveness reading can apply it without
// importing internal/workspace.
func ValidSessionID(id string) bool {
	return sessionUUIDRe.MatchString(id)
}

// State is the subset of ~/.claude/jobs/<id>/state.json niwa reads. The dir
// name is the session-id prefix; the full SessionID inside confirms the match.
//
// Its readers are Claude Code's harness surface rather than a general-purpose
// reader: the SessionStart guard keys on Template == "bg" to confirm a
// dispatched background worker; the removal rule's liveness reading keys on
// the entry being present and on Cwd; the dispatch path reads Cwd; and `niwa
// watch`'s review continuation reads the lifecycle and tempo fields.
//
// Decode and Find are the lenient read the liveness reading depends on: a
// file that doesn't decode into State is no entry at all. ReadChecked is the
// read for a caller about to act on a session.
//
// state.json is an undocumented internal Claude Code file, so absent fields
// decode to their zero value and every reader fails safe on a miss.
type State struct {
	SessionID string `json:"sessionId"`
	Template  string `json:"template"`
	// Cwd is the working directory the background worker launched in.
	// Absent decodes to "".
	Cwd string `json:"cwd"`
	// The remaining fields feed only the watch continuation classifier.
	// They are the job lifecycle and tempo fields the liveness reading
	// deliberately ignores. Absent decodes to the zero value, so a state.json
	// without them classifies dead or unknown (fail-closed), never a wrong
	// Continue.
	//
	// State is the job lifecycle ("done", "working", "blocked"); Tempo is the
	// session tempo ("idle", "active", "blocked").
	State string `json:"state"`
	Tempo string `json:"tempo"`
	// InFlight.Tasks counts in-flight sub-tasks. Advisory only: a nonzero
	// value forces busy unless every task is an armed session_cron self-wake,
	// but a zero value is not sufficient for idle on its own (stale teammate
	// counts persist after a turn ends).
	//
	// InFlight.Kinds lists the kinds of the in-flight tasks ("session_cron",
	// "local_bash", ...). It is lenient: any shape other than an array of
	// strings decodes as empty instead of failing the whole decode, so a
	// change in this field can never break the liveness reading.
	InFlight InFlight `json:"inFlight"`
	// Block is present (non-nil) when the session is blocked on a pending
	// question; Needs is non-empty when it needs a human answer. Either marks
	// the session as awaiting a human (the "attached" proxy).
	Block json.RawMessage `json:"block"`
	Needs string          `json:"needs"`
	// NeedsAsk is the question the session asked in prose as its turn ended,
	// when the job state holds one. Only whether it is there is read.
	NeedsAsk json.RawMessage `json:"needsAsk"`
}

// InFlight is inFlight: what the session still has running or queued.
type InFlight struct {
	Tasks int
	Kinds TaskKinds
	// Empty is true only when the job state states both counts, tasks and
	// queued, and each is 0. A missing or null inFlight, a missing count or a
	// queued that isn't a number leaves it false: nothing says the session has
	// nothing to do. A queued message counts because its turn is about to
	// start.
	Empty bool
	// NothingQueued is true only when the job state states tasks and a
	// queued count of 0. Like Empty, a missing or odd queued leaves it false.
	NothingQueued bool
}

// UnmarshalJSON decodes inFlight and works out Empty. Only a shape that
// failed the decode before (inFlight that isn't an object, tasks that isn't a
// number) fails it now. An odd queued only leaves Empty false, so it can
// never break the liveness reading.
func (f *InFlight) UnmarshalJSON(data []byte) error {
	var raw struct {
		Tasks  *int            `json:"tasks"`
		Queued json.RawMessage `json:"queued"`
		Kinds  TaskKinds       `json:"kinds"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*f = InFlight{Kinds: raw.Kinds}
	if raw.Tasks == nil {
		return nil
	}
	f.Tasks = *raw.Tasks
	var queued *int
	if json.Unmarshal(raw.Queued, &queued) == nil && queued != nil {
		f.NothingQueued = *queued == 0
		f.Empty = f.Tasks == 0 && f.NothingQueued
	}
	return nil
}

// TaskKinds is inFlight.kinds. Its decoder never fails: a value that is not
// an array of strings leaves it empty, and the classifier then counts every
// in-flight task as busy.
type TaskKinds []string

func (k *TaskKinds) UnmarshalJSON(data []byte) error {
	var kinds []string
	if err := json.Unmarshal(data, &kinds); err != nil {
		*k = nil
		return nil
	}
	*k = kinds
	return nil
}

// Find locates the job-state file for sessionID under jobsDir and decodes it.
// The job dir name is the session-id prefix, so it first tries an exact match
// on the full id, then falls back to scanning for a directory whose name is a
// prefix of sessionID (the empirically observed layout). It returns ok=false
// on any miss or decode failure.
func Find(jobsDir, sessionID string) (State, bool) {
	// Fast path: a directory named by the full session id.
	if js, ok := Decode(filepath.Join(jobsDir, sessionID, "state.json")); ok {
		return js, true
	}

	// Fall back to scanning for a job dir whose name is a prefix of the
	// session id (the observed layout uses a leading slice of the UUID).
	entries, err := os.ReadDir(jobsDir)
	if err != nil {
		return State{}, false
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if name == "" || len(name) > len(sessionID) {
			continue
		}
		if sessionID[:len(name)] != name {
			continue
		}
		if js, ok := Decode(filepath.Join(jobsDir, name, "state.json")); ok {
			return js, true
		}
	}
	return State{}, false
}

// Decode reads and decodes a single job-state file. ok=false on any read or
// parse failure.
func Decode(path string) (State, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return State{}, false
	}
	var js State
	if err := json.Unmarshal(data, &js); err != nil {
		return State{}, false
	}
	return js, true
}
