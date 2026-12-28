package niwa

import (
	"context"
	"io"
	"slices"
	"strconv"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/gaterecord"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The values of GateEntry.Kind. A later niwa may write others.
const (
	GateStep   = "step"   // niwa's gate decided a call that holds a guarded step
	GateAnswer = "answer" // niwa authority check answered about the session
)

// GateAnswerUnknown is the State of a GateAnswer entry when the check couldn't
// give an answer. Any other State is one of Authority's.
const GateAnswerUnknown = "unknown"

// The values in GateEntry.Disagrees.
const (
	GateDisagreesState     = "state"     // the session's state
	GateDisagreesLevel     = "level"     // the level of a bound session
	GateDisagreesAuthority = "authority" // whether a needed authority is held
)

// GateRecord is what niwa's gate decided about a session's guarded steps,
// beside what niwa authority check answered about the session.
//
// The record can have gaps: an entry that couldn't be written in time is
// missing, so a step that isn't listed doesn't mean nothing happened. Any
// program under the same account can write to it, so it helps to find a
// mistake and proves nothing.
type GateRecord struct {
	// Sessions are the ids whose entries are here: the one asked for, then
	// every other id its dispatch also ran under.
	Sessions []string
	Entries  []GateEntry // oldest first
	Unread   int         // lines of the record that hold no entry niwa can read

	rec gaterecord.Record
}

// GateEntry is one call the gate decided or one answer of the check. It holds
// no text of a command, no argument and no path.
type GateEntry struct {
	Kind string // GateStep or GateAnswer
	// Time is when the session's grant was read, or for a step decided
	// without the grant when it was decided.
	Time       time.Time
	SessionID  string // the id the call came with
	DispatchID string // the dispatch the session was tied to, empty for none
	Instance   string // the instance's name

	// State is one of Authority's states or GateAnswerUnknown, and empty for
	// a step whose grant wasn't read.
	State  string
	Reason string   // why an answer's State isn't AuthorityBound
	Level  string   // the level of a bound session
	Held   []string // the authorities a GateAnswer says the session holds

	// Verdict is the gate's on the whole call of a GateStep: none, ask or
	// deny. With none the call passed the gate, and the agent's own
	// permissions still decided whether it ran.
	Verdict string
	// GrantUnread is true when the gate couldn't read the session's grant and
	// refused the call for that.
	GrantUnread bool
	// JudgedByMarker is true when the gate judged the session as
	// AuthorityRecordUnusable because it carries a dispatch marker, whatever
	// State says.
	JudgedByMarker bool
	// Subagent is true when the call came from an agent inside the session.
	// Such a call carries the session's own id, so nothing else tells the two
	// apart.
	Subagent  bool
	Steps     []GuardedStep
	MoreSteps int // the call's guarded steps that Steps leaves out

	// Disagrees says what a GateStep read otherwise than the last answer
	// before it from the same instance. A grant that changed between the two
	// gives a mark too, and a step refused although its authority is held
	// gives none.
	Disagrees []string
}

// GuardedStep is one guarded step of a call.
type GuardedStep struct {
	// Operation is the gate's name for it, such as pr-merge, or command-rule
	// for a match of a command rule, the workspace's or niwa's own.
	Operation string
	Verdict   string // none, ask or deny
	Needs     []NeededAuthority
	// Possible is true when the step may be the operation and niwa can't
	// tell.
	Possible bool
	Reason   string // for a person to read
}

// NeededAuthority is an authority a guarded step needs.
type NeededAuthority struct {
	Authority string
	Held      bool // the session held it when the gate decided
}

// ReadGateRecord reads the record of the session sessionID, as niwa gate
// record does: the guarded steps niwa's gate decided, the ones that passed
// included, and the answers of niwa authority check about it. It changes
// nothing. The entries of every id the session's dispatch ran under come
// together, whichever of them is asked for.
//
// A session with no record gives no entries, and that is no error: niwa keeps
// a record for 14 days after its last entry, and no gate runs for a session of
// an agent without one. SessionAuthority leaves no entry.
//
// The error is an *Error. An id that isn't a lowercase UUID has the reason
// session-id-invalid, and a record that is there and can't be read the reason
// failed. When the session's record names a dispatch, another session's record
// that can't be read gives failed too: niwa can't tell whether it holds entries
// of the same dispatch. The record is under HOME, as the command's is.
//
// It sets no time limit of its own. Once ctx has ended the call returns ctx's
// error, though a single read of a file isn't cut short. Several goroutines
// may call it at once, and may read one GateRecord.
func ReadGateRecord(ctx context.Context, sessionID string) (*GateRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, newError(err)
	}
	if !workspace.ValidSessionID(sessionID) {
		return nil, newError(enginebase.Refuse(clidoc.ReasonSessionIDInvalid, "the session id %s isn't a lowercase UUID", strconv.Quote(sessionID)))
	}
	rec, err := gaterecord.ReadSession(ctx, gaterecord.Dir(enginebase.HomeDir()), sessionID)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return nil, newError(err)
	}
	r := &GateRecord{Sessions: slices.Clone(rec.Sessions), Unread: rec.Unread, rec: rec}
	for _, e := range rec.Entries {
		r.Entries = append(r.Entries, projectGateEntry(e))
	}
	return r, nil
}

// WriteJSON writes the record as the JSON document niwa gate record --json
// prints for the session. It writes the entries as niwa stored them, not the
// exported fields: changing a field doesn't change it.
//
// Several goroutines may call it at once on one GateRecord, and read its
// fields meanwhile.
func (r *GateRecord) WriteJSON(w io.Writer) error { return r.rec.WriteJSON(w) }

// projectGateEntry fills the exported fields from e, whose strings the reader
// has made printable and short.
func projectGateEntry(e gaterecord.Read) GateEntry {
	out := GateEntry{
		Kind:           e.Kind,
		Time:           e.Time,
		SessionID:      e.Session,
		DispatchID:     e.Dispatch,
		Instance:       e.Instance,
		State:          e.State,
		Reason:         enginebase.Text(e.ReasonCode),
		Level:          e.Level,
		Held:           slices.Clone(e.Authorities),
		Verdict:        e.Verdict,
		GrantUnread:    e.Failure == gaterecord.FailureBind,
		JudgedByMarker: e.JudgedByMarker,
		Subagent:       e.Subagent,
		MoreSteps:      e.More,
		Disagrees:      slices.Clone(e.Disagrees),
	}
	for _, s := range e.Steps {
		step := GuardedStep{Operation: s.Operation, Verdict: s.Verdict, Possible: s.Possible, Reason: enginebase.Text(s.Reason)}
		for _, n := range s.Needs {
			step.Needs = append(step.Needs, NeededAuthority{Authority: n.Authority, Held: n.Held})
		}
		out.Steps = append(out.Steps, step)
	}
	return out
}
