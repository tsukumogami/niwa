package authority

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/linksource"
)

// CheckSchemaV1 is the schema string of the document `niwa authority check`
// prints. Fields added later are additive and don't change it.
const CheckSchemaV1 = "niwa.authority.check/v1"

// CheckState is a session's binding state: whether it is the session its
// instance's dispatch launched.
type CheckState string

const (
	// StateBound is the dispatch's own session, with a usable record.
	StateBound CheckState = "bound"
	// StateRecordUnusable is the dispatch's own session whose record is
	// missing, malformed or names another dispatch. A gate gives it no more
	// than an instance its exemption list doesn't name.
	StateRecordUnusable CheckState = "record-unusable"
	// StateNotDispatched is every other session.
	StateNotDispatched CheckState = "not-dispatched"
)

// Binding is the evidence a bound session was bound through.
type Binding string

// The bindings, in the order dispatch writes the evidence behind them.
const (
	// BindingRecords is the agent's own session records, matched while a
	// capture is pending, before dispatch has recorded the session id.
	BindingRecords Binding = "records"
	// BindingLineage is the dispatch's lineage entry, once dispatch has
	// recorded the session id in it and before it writes the mapping.
	BindingLineage Binding = "lineage"
	// BindingMapping is the session mapping dispatch writes once it has
	// captured the worker's session id.
	BindingMapping Binding = "mapping"
	// BindingResumed is the agent's own record of a resumed session: the
	// session runs under a new id, and the one record naming it as its
	// resume id names the dispatched session, whose mapping names this
	// instance.
	BindingResumed Binding = "resumed"
)

// The reason codes for a state other than bound. They are machine-stable: a
// reader may match on them.
const (
	ReasonNoMapping   = "no-mapping"
	ReasonHookMapping = "hook-mapping"
	// ReasonWatchMapping is a session whose mapping a niwa watch pass wrote
	// for a staged review: a review is never dispatched.
	ReasonWatchMapping        = "watch-mapping"
	ReasonOtherInstance       = "other-instance"
	ReasonRecordMissing       = "record-missing"
	ReasonRecordMalformed     = "record-malformed"
	ReasonRecordOtherDispatch = "record-other-dispatch"
	// ReasonRootCopyMissing is a dispatch whose record exists only in its
	// instance, with no copy at the workspace root (one an older niwa
	// made): the instance copy is within the session's reach, so it holds
	// nothing.
	ReasonRootCopyMissing = "root-copy-missing"
)

// CheckParent is the dispatcher seat above a bound session: the session that
// ran the dispatch, as the session's own lineage entry links it. It describes
// where a step or a review can be delivered, never who may settle or review
// it.
//
// The ids and their sources come in pairs from the bound dispatch's lineage
// entry: DispatchID with DispatchSource from its parent dispatch link,
// SessionID with SessionSource from its parent session link. A source is set
// only beside the id it was recorded with, so a link with no id (a stripped
// or a none link) adds neither. When that entry is missing, unreadable or in
// a later version, the ids are the authority record's and carry no source.
//
// DispatchID is empty when no dispatch is linked as the parent. That is not
// the same as an undispatched root dispatcher: the record links no dispatch
// for a worker whose dispatched coordinator ran niwa dispatch from the
// workspace root without --parent-from, so on the record fallback that
// worker's dispatcher has a session id and no dispatch id. Instance is empty
// when there is no dispatch id or the dispatcher's lineage entry no longer
// exists.
// SessionName and AcceptsSessionMessages are set together, and only when the
// CLI found the dispatcher's own dispatch-written session mapping and it
// matched both ids.
//
// A source is one of linksource.Known that a link with an id carries
// (stripped and none links have none). Only linksource.Observed means niwa
// saw the link for itself: a consumer reads an absent source, and any value
// it doesn't know, as not observed.
type CheckParent struct {
	DispatchID             string `json:"dispatch_id,omitempty"`
	DispatchSource         string `json:"dispatch_source,omitempty"`
	Instance               string `json:"instance,omitempty"`
	SessionID              string `json:"session_id,omitempty"`
	SessionSource          string `json:"session_source,omitempty"`
	SessionName            string `json:"session_name,omitempty"`
	AcceptsSessionMessages *bool  `json:"accepts_session_messages,omitempty"`
}

// dispatcherText is what the plain answer's dispatcher line names: the seat's
// session name when there is one, else its session id, else its dispatch id,
// followed by the source of the id it names, or "no source" when that id
// carries none. It is "" for a parent that carries none of them.
func (p *CheckParent) dispatcherText() string {
	var seat, source string
	switch {
	case p == nil:
		return ""
	case p.SessionName != "":
		seat, source = "session "+p.SessionName, p.SessionSource
	case p.SessionID != "":
		seat, source = "session "+p.SessionID, p.SessionSource
	case p.DispatchID != "":
		seat, source = "dispatch "+p.DispatchID, p.DispatchSource
	default:
		return ""
	}
	return seat + " (" + linkSourceText(source) + ")"
}

// linkSourceText is a parent link source as the plain answer prints it: observed
// alone, any other value followed by "not observed", and an absent source as
// "no source, not observed". A value outside the name pattern prints as
// "unknown", so nothing here can paint the terminal.
func linkSourceText(source string) string {
	switch {
	case source == linksource.Observed:
		return source
	case source == "":
		return "no source, not observed"
	case !namePattern.MatchString(source):
		return "unknown, not observed"
	}
	return source + ", not observed"
}

// SourceRecordUnusable is a point's source in a record-unusable answer: the
// lost record could have held any level, so the point is person with author
// exclusion on, read from no policy.
const SourceRecordUnusable = "record-unusable"

// CheckPoint is one decision point's answer. For a bound session it is
// decided the way `niwa authority decide` decides it, but at the level
// bindToRecord settled: the record's level, narrowed to the live level
// ceiling when that is stricter. A point named after an authority the live
// grant lacks (see PointAuthority) is the exception: person with author
// exclusion on and the gate's NotHeldText as its source. For a session that
// isn't dispatched, it is decided at the level bindNotDispatched resolves;
// for an unusable record, it is person with author exclusion on
// (CheckRecordUnusable). Source says where the answer came from.
//
// Refused says the gate table maps every operation under the point to deny
// (SetOperations): the decider is then person with author exclusion on, as
// for an authority the grant lacks, and the source is the gate's reasons.
type CheckPoint struct {
	Point           string `json:"point"`
	Decider         string `json:"decider"`
	AuthorExclusion string `json:"author_exclusion"`
	Source          string `json:"source"`
	Refused         bool   `json:"refused,omitempty"`
	// MayPassOn says the point's authority is in the session's live
	// passable set (SetPassOn): it may grant it to the sessions it
	// dispatches. It never changes the decider or the source, which stay
	// those of a session without the right.
	MayPassOn bool `json:"may_pass_on,omitempty"`
}

// CheckOperation is one gate operation under a point: an operation the
// workspace's [gate] table maps to the point's authority, or one the
// built-in floor maps there and the table maps to deny. A denied one is
// Refused, with the table entry as its Source and the gate's own reason;
// any other is settled as the point is, and carries the point's Decider.
type CheckOperation struct {
	Operation string `json:"operation"`
	Refused   bool   `json:"refused,omitempty"`
	Source    string `json:"source,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Decider   string `json:"decider,omitempty"`
}

// GateTableUnreadable is CheckDoc.GateTable for a [gate] table the CLI
// couldn't read: the answer is otherwise as before, with no operations.
const GateTableUnreadable = "unreadable"

// SetOperations puts ops under the point at index i, in the order given.
// Each operation not refused takes the point's decider. When ops is not
// empty and every one is refused, the point reads as refused: decider
// person, author exclusion on, and the operations' reasons, joined with
// "; ", as its source. Called with no ops, it records an empty list.
func (d *CheckDoc) SetOperations(i int, ops []CheckOperation) {
	if i < 0 || i >= len(d.Points) {
		return
	}
	p := &d.Points[i]
	out := make([]CheckOperation, len(ops))
	refused := len(ops) > 0
	var reasons []string
	for j, op := range ops {
		if op.Refused {
			reasons = append(reasons, op.Reason)
		} else {
			refused = false
			op.Decider = p.Decider
		}
		out[j] = op
	}
	if refused {
		p.Refused, p.Decider, p.AuthorExclusion, p.Source = true, Person.String(), "on", strings.Join(reasons, "; ")
	}
	if d.operations == nil {
		d.operations = map[int][]CheckOperation{}
	}
	d.operations[i] = out
}

// Operations returns the gate operations recorded under the point at index
// i, and whether any list was recorded for it.
func (d CheckDoc) Operations(i int) ([]CheckOperation, bool) {
	ops, ok := d.operations[i]
	return ops, ok
}

// checkGrantDoc is one entry of a check answer's grant: the authority, its
// sources and, for a bound session, since when its record has held it.
// Since is an RFC 3339 UTC time; SinceAtOrBefore says the history that
// would say exactly was trimmed, so the session has held it since that time
// or earlier.
type checkGrantDoc struct {
	Authority       string   `json:"authority"`
	Sources         []string `json:"sources"`
	Reason          string   `json:"reason"`
	ReasonSource    string   `json:"reason_source"`
	Since           string   `json:"since,omitempty"`
	SinceAtOrBefore bool     `json:"since_at_or_before,omitempty"`
}

// PointAnswer is a's entry in a check document's points list.
func PointAnswer(a Answer) CheckPoint {
	exclusion := "off"
	if a.AuthorExclusion {
		exclusion = "on"
	}
	return CheckPoint{Point: a.Point, Decider: a.Decider.String(), AuthorExclusion: exclusion, Source: a.Source}
}

// CheckSession is the session an answer is about: the --session it was asked
// for and the base name of the instance it was resolved against. It echoes
// the request and proves nothing about who is asking.
type CheckSession struct {
	SessionID string `json:"session_id"`
	Instance  string `json:"instance"`
}

// CheckDoc is the document `niwa authority check` prints. Its fields are
// declared in the order the document writes them; the omitempty ones are
// present only for the states that carry them.
type CheckDoc struct {
	Schema     string          `json:"schema"`
	State      CheckState      `json:"state"`
	Reason     string          `json:"reason,omitempty"`
	Binding    Binding         `json:"binding,omitempty"`
	DispatchID string          `json:"dispatch_id,omitempty"`
	Session    *CheckSession   `json:"session,omitempty"`
	Parent     *CheckParent    `json:"parent,omitempty"`
	Grant      []checkGrantDoc `json:"grant"`
	// PassOn is a bound session's live passable set (SetPassOn): what it
	// may pass on to the sessions it dispatches, held or not. It is
	// written only when the record carries a pass_on member or the set is
	// not empty, so a session with no right reads as before.
	PassOn      *[]string `json:"pass_on,omitempty"`
	Level       string    `json:"level,omitempty"`
	LevelSource string    `json:"level_source,omitempty"`
	// LevelSince and LevelSinceAtOrBefore say since when a bound session's
	// record has held its level (see sinceTime).
	LevelSince           string `json:"level_since,omitempty"`
	LevelSinceAtOrBefore bool   `json:"level_since_at_or_before,omitempty"`
	GrantCeilingSource   string `json:"grant_ceiling_source,omitempty"`
	// Dispatch and DispatchSource are a bound session's share on dispatching
	// further, as its record reads (Record.MayDispatch).
	Dispatch       string `json:"dispatch,omitempty"`
	DispatchSource string `json:"dispatch_source,omitempty"`
	// MCPServers and MCPServersSource are a bound session's tool servers,
	// as its record reads them; MCPServers is left out for a record that
	// caps none (source unrecorded).
	MCPServers       *[]string `json:"mcp_servers,omitempty"`
	MCPServersSource string    `json:"mcp_servers_source,omitempty"`
	// PermissionMode and PermissionModeSource are the permission mode a
	// bound session's worker was launched with, as its launch record reads
	// (see LaunchPermission). It is a launch fact, never a grant: it says
	// how the agent asks before running a tool, not what the session may
	// settle. PermissionMode is left out when no launch record was read.
	PermissionMode       string `json:"permission_mode,omitempty"`
	PermissionModeSource string `json:"permission_mode_source,omitempty"`
	// UntoldChanges is how many changes made with niwa authority change the
	// session hasn't been told about, and UntoldChangesState whether niwa
	// knows (SetUntoldChanges). UntoldChanges is nil, and left out, unless
	// the state is UntoldCounted.
	UntoldChangesState string `json:"untold_changes_state,omitempty"`
	UntoldChanges      *int   `json:"untold_changes,omitempty"`
	// RoleEntries are the roles the session holds, each with where it holds
	// it from and the command entries it gets (SetRoleCommands,
	// SetMachineRoles). Left out when the session holds no role.
	RoleEntries []CheckRole `json:"roles,omitempty"`
	// Machine is this host's identity and the instance's created time, as
	// a machine config's [[instance_roles]] entry names them, for a session
	// niwa didn't dispatch only (SetMachine).
	Machine *CheckMachine `json:"machine,omitempty"`
	// RootSession is, for a session niwa didn't dispatch at an instance
	// root, its own id and whether the root binding names it
	// (SetRootSession).
	RootSession *CheckRootSession `json:"root_session,omitempty"`
	// GateTable is GateTableUnreadable when the CLI couldn't read the
	// workspace's [gate] table, so no point lists its operations.
	GateTable string       `json:"gate_table,omitempty"`
	Points    []CheckPoint `json:"points,omitempty"`

	// operations are the gate operations under each point, by the point's
	// index (SetOperations). They are kept off CheckPoint so a point stays
	// a comparable value, and written under each point by MarshalJSON.
	operations map[int][]CheckOperation

	// changed says the bound record carries a change member, so the plain
	// answer says since when (Text).
	changed bool

	// passOnMember says the bound record carries a pass_on member, so
	// SetPassOn writes the live set even when it is empty.
	passOnMember bool

	mcpText string
	// dispatchLine is the bound record's dispatch line as show prints it
	// (Record.DispatchLine). Only CheckBound sets it.
	dispatchLine string

	// grant is the bound grant as typed entries, which Text renders through
	// GrantListText so the plain line reads like show's. Only CheckBound sets
	// it; a CheckDoc built any other way prints "grant: none".
	grant []GrantEntry

	// principal is the bound record's principal, which the authority block
	// names. It isn't part of the document. Only CheckBound sets it.
	principal *PrincipalDoc
	// roles are the role names the bound record holds (HeldRoles).
	roles []string
	// withheld says the record's change withholds at least one authority,
	// which takes the roles' commands away (RoleCommandRoles).
	withheld bool
	// untold is the bound record's UntoldChanges, nil when the record can't
	// say. Only CheckBound sets it, and only SetUntoldChanges publishes it.
	untold *int
}

// The values of CheckDoc.UntoldChangesState.
const (
	UntoldCounted = "counted" // UntoldChanges holds the number, 0 included
	UntoldUnknown = "unknown" // niwa doesn't know the number
)

// SetUntoldChanges records how many changes the session hasn't been told
// about, from the record a bound answer was decided from, or that niwa
// doesn't know. Every answer without a usable record is unknown: a session
// that isn't dispatched here may be one dispatched to another instance.
func (d *CheckDoc) SetUntoldChanges() {
	d.UntoldChangesState, d.UntoldChanges = UntoldUnknown, nil
	if d.untold != nil {
		n := *d.untold
		d.UntoldChangesState, d.UntoldChanges = UntoldCounted, &n
	}
}

// untoldLine is the plain answer's line for the changes a dispatched session
// hasn't been told about, "" when there are none and for any other session.
func (d CheckDoc) untoldLine() string {
	switch {
	case d.State == StateNotDispatched:
		return ""
	case d.UntoldChangesState == UntoldUnknown:
		return "untold changes: unknown\n"
	case d.UntoldChanges != nil && *d.UntoldChanges > 0:
		return fmt.Sprintf("untold changes: %d\n", *d.UntoldChanges)
	}
	return ""
}

// CheckRole is one role a check answer's session holds: its name, where the
// session holds it from (SourceLaunchRecord or SourceMachineSetting), and the
// command entries the gate lets it run past an ask rule, each as its words
// joined by one space. Withheld says niwa authority change withheld an
// authority from the session, which keeps the role and takes its commands
// away, so Commands is empty.
type CheckRole struct {
	Name     string   `json:"name"`
	Source   string   `json:"source"`
	Commands []string `json:"commands"`
	// Writes are the role's writes entries the gate lets past gate-write,
	// left out when it has none or is withheld.
	Writes []string `json:"writes,omitempty"`
	// GlobWrites are the role's glob_writes entries, under which the gate
	// lets a glob removal past its expansion bounds, left out when it has
	// none or is withheld.
	GlobWrites []string `json:"glob_writes,omitempty"`
	Withheld   bool     `json:"withheld,omitempty"`
}

// CheckMachine is what a machine config's [[instance_roles]] entry has to
// name for the instance: this host's identity (MachineID) and the created
// time in the instance's .niwa/instance.json, RFC 3339 in UTC. Either is
// left out when niwa can't read it.
type CheckMachine struct {
	Identity        string `json:"identity,omitempty"`
	InstanceCreated string `json:"instance_created,omitempty"`
}

// CheckRootSession is a session at an instance root that niwa didn't
// dispatch: its own id, as its Claude Code session record names it, and
// whether the root binding passes the reader's checks, was written on this
// host and names that id.
type CheckRootSession struct {
	SessionID string `json:"session_id"`
	Bound     bool   `json:"bound"`
}

// SetRoleCommands records a bound answer's roles: each role its record holds,
// with source SourceLaunchRecord and its command entries as p declares them
// now. When niwa authority change withheld an authority from the session,
// each role is listed with no commands and marked withheld. Any other answer
// is left as it is.
func (d *CheckDoc) SetRoleCommands(p Policy) {
	if d.State != StateBound {
		return
	}
	d.RoleEntries = checkRoles(p, d.roles, SourceLaunchRecord, d.withheld)
}

// SetMachineRoles records the roles a session niwa didn't dispatch holds
// from the machine config as the session bound at its instance root, with
// source SourceMachineSetting and their command entries as p declares them.
// Any other answer, and an empty list, is left as it is.
func (d *CheckDoc) SetMachineRoles(p Policy, roles []string) {
	if d.State != StateNotDispatched || len(roles) == 0 {
		return
	}
	d.RoleEntries = checkRoles(p, roles, SourceMachineSetting, false)
}

// checkRoles is one CheckRole per role name, in name order, each with its
// command entries as p declares them now, or none and the withheld mark.
func checkRoles(p Policy, roles []string, source string, withheld bool) []CheckRole {
	names := dedupSorted(roles)
	if len(names) == 0 {
		return nil
	}
	out := make([]CheckRole, 0, len(names))
	for _, name := range names {
		r := CheckRole{Name: name, Source: source, Commands: []string{}, Withheld: withheld}
		if !withheld {
			for _, c := range RoleCommandsFor(p, []string{name}, source) {
				r.Commands = append(r.Commands, c.Text())
			}
			for _, w := range RoleWritesFor(p, []string{name}, source) {
				r.Writes = append(r.Writes, w.Pattern)
			}
			for _, w := range RoleGlobWritesFor(p, []string{name}, source) {
				r.GlobWrites = append(r.GlobWrites, w.Pattern)
			}
		}
		out = append(out, r)
	}
	return out
}

// SetMachine records this host's identity and the instance's created time,
// either of which may be unknown ("" and the zero time). With neither the
// answer carries no machine object. Only a not-dispatched answer takes it,
// so a bound or record-unusable answer, a dispatched worker's, never
// carries the host identity. That alone doesn't keep it from a dispatched
// instance: a session there with no mapping still answers not-dispatched,
// and only the caller's check of the instance's dispatch marker
// (checkDispatchMarker in internal/authcheck) keeps the identity out of that
// answer.
func (d *CheckDoc) SetMachine(identity string, created time.Time) {
	if d.State != StateNotDispatched {
		d.Machine = nil
		return
	}
	m := CheckMachine{Identity: identity}
	if !created.IsZero() {
		m.InstanceCreated = created.UTC().Format(time.RFC3339Nano)
	}
	if m == (CheckMachine{}) {
		d.Machine = nil
		return
	}
	d.Machine = &m
}

// SetRootSession records, for a not-dispatched answer, the calling session's
// own id and whether the root binding names it. A bound or record-unusable
// answer is a dispatched session's, which no root binding concerns, so it
// is left as it is.
func (d *CheckDoc) SetRootSession(sessionID string, bound bool) {
	if d.State != StateNotDispatched {
		return
	}
	d.RootSession = &CheckRootSession{SessionID: sessionID, Bound: bound}
}

// identityPattern is the shape of the identities MachineID gives: a host
// UUID or a machine-id. An identity outside it prints quoted.
var identityPattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,128}$`)

// plainName is a role name or identity as the plain answer prints it: as it
// is when it matches pattern, else quoted with Go escaping, so a value a
// hand-edited record or host gives can't paint the terminal or start a line.
func plainName(s string, pattern *regexp.Regexp) string {
	if pattern.MatchString(s) {
		return s
	}
	return strconv.Quote(s)
}

// rolesLine is the plain answer's Roles line, "" when the session holds no
// role.
func (d CheckDoc) rolesLine() string {
	if len(d.RoleEntries) == 0 {
		return ""
	}
	parts := make([]string, len(d.RoleEntries))
	for i, r := range d.RoleEntries {
		what := "no commands"
		switch {
		case r.Withheld:
			what = "commands withheld"
		case len(r.Commands) > 0:
			quoted := make([]string, len(r.Commands))
			for j, c := range r.Commands {
				quoted[j] = strconv.Quote(c)
			}
			what = strings.Join(quoted, ", ")
		}
		source := r.Source
		if source != SourceLaunchRecord && source != SourceMachineSetting {
			source = "unknown"
		}
		parts[i] = plainName(r.Name, namePattern) + " from " + source + ": " + what
	}
	return "Roles: " + strings.Join(parts, "; ") + "\n"
}

// machineLine is the plain answer's Machine line, "" with no machine object.
func (d CheckDoc) machineLine() string {
	if d.Machine == nil {
		return ""
	}
	identity := "no identity"
	if d.Machine.Identity != "" {
		identity = "identity " + plainName(d.Machine.Identity, identityPattern)
	}
	created := "no instance created time"
	if d.Machine.InstanceCreated != "" {
		created = "instance created " + d.Machine.InstanceCreated
	}
	return "Machine: " + identity + ", " + created + "\n"
}

// rootSessionLine is the plain answer's Root session line, "" with no
// root_session object.
func (d CheckDoc) rootSessionLine() string {
	if d.RootSession == nil {
		return ""
	}
	bound := "not bound"
	if d.RootSession.Bound {
		bound = "bound"
	}
	return "Root session: " + plainName(d.RootSession.SessionID, sessionIDPattern) + ", " + bound + "\n"
}

// CheckNotDispatched is the answer for a session that isn't its instance's
// dispatched session, carrying the points the caller resolved for it, in the
// order asked. With no points the document has no points member, as before
// points were answered outside bound.
func CheckNotDispatched(reason string, points []CheckPoint) CheckDoc {
	return CheckDoc{Schema: CheckSchemaV1, State: StateNotDispatched, Reason: reason, Grant: []checkGrantDoc{}, Points: points}
}

// CheckRecordUnusable is the answer for the dispatched session of
// dispatchID whose record can't be used. Every point asked is person with
// author exclusion on: the lost record could have held any level, and nothing
// else answers without risking a wider one.
func CheckRecordUnusable(dispatchID, reason string, points []string) CheckDoc {
	d := CheckDoc{Schema: CheckSchemaV1, State: StateRecordUnusable, Reason: reason, DispatchID: dispatchID, Grant: []checkGrantDoc{}}
	for _, p := range points {
		d.Points = append(d.Points, CheckPoint{Point: p, Decider: Person.String(), AuthorExclusion: "on", Source: SourceRecordUnusable})
	}
	return d
}

// Where a bound session's permission mode was read from.
const (
	// PermissionSourceLaunchRecord: the dispatch's launch record, which
	// holds the mode the worker was last launched with.
	PermissionSourceLaunchRecord = "launch-record"
	// PermissionSourceUnrecorded: no launch record for the dispatch could be
	// read, so the mode isn't known. Read it as unknown, never as the
	// agent's default mode.
	PermissionSourceUnrecorded = "unrecorded"
)

// PermissionModeNone is the permission mode reported for a launch that passed
// no mode, so the agent's own settings decide it.
const PermissionModeNone = "none"

// LaunchPermission is the permission mode a dispatch's launch record holds,
// as CheckDoc reports it. Found says a launch record for the dispatch was
// read; Mode is the recorded mode, "" when the launch passed none.
//
// DispatchedAt is the launch record's written_at: dispatch stamps it and
// resume's rewrite keeps it, so it is the dispatch time a since-when answer
// falls back to. It is zero when no launch record for the dispatch could be
// read, and may be set when Found isn't (a record whose mode can't be used).
type LaunchPermission struct {
	Found        bool
	Mode         string
	DispatchedAt time.Time
}

// fields returns the mode and source CheckDoc carries for p.
func (p LaunchPermission) fields() (mode, source string) {
	if !p.Found {
		return "", PermissionSourceUnrecorded
	}
	if p.Mode == "" {
		return PermissionModeNone, PermissionSourceLaunchRecord
	}
	return p.Mode, PermissionSourceLaunchRecord
}

// PermissionModeIsUnknown says whether check calls a permission mode unknown:
// no launch record was read, or the answer carries no mode. Check's line, the
// block rendered from a check answer and the block a wake sends all decide
// "unknown" through it, so they can't disagree.
func PermissionModeIsUnknown(mode, source string) bool {
	return source == PermissionSourceUnrecorded || mode == ""
}

// PermissionModeLine is the plain line check and show print for a bound
// session's permission mode.
func PermissionModeLine(mode, source string) string {
	if PermissionModeIsUnknown(mode, source) {
		return "permission mode: " + PermissionModeUnknown
	}
	return "permission mode: " + mode + " from " + source
}

// LaunchPermissionMode is the mode to render a block with for p: check's own
// mode for it ("none" when the launch passed none), or PermissionModeUnknown
// wherever check says the mode is unknown. A wake, which renders from the
// launch it keeps rather than from a check answer, passes this.
func LaunchPermissionMode(p LaunchPermission) string {
	mode, source := p.fields()
	if PermissionModeIsUnknown(mode, source) {
		return PermissionModeUnknown
	}
	return mode
}

// PermissionModeText is PermissionModeLine for a LaunchPermission.
func PermissionModeText(p LaunchPermission) string {
	return PermissionModeLine(p.fields())
}

// CheckBound is the answer for a session bound through binding to rec's
// dispatch, with one entry per point in the order given. A record stored in
// a later schema version reads as it always does: no grant, level strict.
func CheckBound(binding Binding, rec Record, parent *CheckParent, perm LaunchPermission, points []string) CheckDoc {
	mode, modeSource := perm.fields()
	d := CheckDoc{
		PermissionMode:       mode,
		PermissionModeSource: modeSource,
		Schema:               CheckSchemaV1,
		State:                StateBound,
		Binding:              binding,
		DispatchID:           rec.DispatchID,
		Parent:               parent,
		Grant:                []checkGrantDoc{},
		Level:                rec.Level.String(),
		LevelSource:          string(rec.LevelSource),
		GrantCeilingSource:   string(rec.GrantCeilingSource),
		Dispatch:             rec.DispatchText(),
		DispatchSource:       string(rec.DispatchSource),
		MCPServersSource:     string(rec.MCPServersSource),
		Points:               []CheckPoint{},
		grant:                rec.Grant,
		mcpText:              MCPServersText(rec),
		dispatchLine:         rec.DispatchLine(),
		principal:            rec.Principal,
		roles:                append([]string{}, rec.Roles...),
	}
	if rec.Change != nil {
		d.roles = append([]string{}, rec.Change.Roles...)
		d.withheld = len(rec.Change.Withheld) > 0
	}
	if !rec.HoldsAllMCPServers() {
		servers := append([]string{}, rec.MCPServers...)
		d.MCPServers = &servers
	}
	if n, known := UntoldChanges(rec); known {
		d.untold = &n
	}
	d.changed = rec.Change != nil
	d.passOnMember = rec.PassOn != nil
	d.LevelSince, d.LevelSinceAtOrBefore = sinceTime(rec, perm.DispatchedAt, func(e HistoryEntry) bool { return e.Level != nil })
	for _, g := range rec.Grant {
		gd := newGrantDoc(g)
		doc := checkGrantDoc{Authority: gd.Authority, Sources: gd.Sources, Reason: gd.Reason, ReasonSource: gd.ReasonSource}
		a := g.Authority
		doc.Since, doc.SinceAtOrBefore = sinceTime(rec, perm.DispatchedAt, func(e HistoryEntry) bool { return slices.Contains(e.Added, a) })
		d.Grant = append(d.Grant, doc)
	}
	held := KnownHeld(rec.Grant)
	for _, p := range points {
		if a, ok := PointAuthority(p); ok && !slices.Contains(held, a) {
			// The gate refuses an authority the grant lacks before it
			// reads any point, so the check answers what the gate does.
			d.Points = append(d.Points, CheckPoint{Point: p, Decider: Person.String(), AuthorExclusion: "on", Source: NotHeldText(held, a)})
			continue
		}
		d.Points = append(d.Points, PointAnswer(Decide(p, rec.Level, rec.LevelSource, false, NoDeclarations)))
	}
	return d
}

// sinceTime is since when rec has held what matches says a history entry
// moved: the time of the newest readable entry matches accepts, else the
// dispatch time. Once the history has been trimmed (dropped above zero) and
// no kept entry matches, the answer is the oldest readable kept entry's
// time, at or before which the session already held it, with atOrBefore
// set: the entry that gave it may be among the dropped ones. A record with
// no change member gives the dispatch time. since is "" when nothing gives
// a time (no matching entry and no launch record to date the dispatch).
func sinceTime(rec Record, dispatched time.Time, matches func(HistoryEntry) bool) (since string, atOrBefore bool) {
	if c := rec.Change; c != nil {
		for i := len(c.History) - 1; i >= 0; i-- {
			if e := c.History[i]; !e.Unreadable && matches(e) {
				return sinceText(e.At), false
			}
		}
		if c.Dropped > 0 {
			for _, e := range c.History {
				if !e.Unreadable {
					return sinceText(e.At), true
				}
			}
			return "", false
		}
	}
	if dispatched.IsZero() {
		return "", false
	}
	return sinceText(dispatched), false
}

// sinceText is a since-when time as the check document writes it: RFC 3339,
// UTC, to the second.
func sinceText(t time.Time) string {
	return t.UTC().Truncate(time.Second).Format(time.RFC3339)
}

// sinceLineText is the plain answer's words for a since-when time.
func sinceLineText(since string, atOrBefore bool) string {
	if atOrBefore {
		return "since " + since + " or earlier"
	}
	return "since " + since
}

// SetPassOn records a bound answer's live passable set: the authorities the
// session may pass on to the sessions it dispatches, held or not, as
// the resolver reads them from the workspace-root copy, never the record's
// stored pass_on member. The set is written as pass_on when the record
// carries a pass_on member or the set is not empty, and each point whose
// authority is in it is marked MayPassOn; its decider and source stay as they
// were. An answer that isn't bound is left as it is.
func (d *CheckDoc) SetPassOn(passable []Authority) {
	if d.State != StateBound || (!d.passOnMember && len(passable) == 0) {
		return
	}
	names := make([]string, 0, len(passable))
	for _, a := range passable {
		names = append(names, string(a))
	}
	d.PassOn = &names
	for i, p := range d.Points {
		if a, ok := PointAuthority(p.Point); ok && slices.Contains(passable, a) {
			d.Points[i].MayPassOn = true
		}
	}
}

// Held lists the known authorities the document's grant holds, in grant
// order, by KnownHeld's rule.
func (d CheckDoc) Held() []Authority {
	names := make([]string, len(d.Grant))
	for i, g := range d.Grant {
		names[i] = g.Authority
	}
	return knownHeldNames(names)
}

// HeldRoles returns the role names a bound answer's launch record holds,
// read from the change member when niwa authority change changed the
// record, as CurrentGrant reads them. Any other answer holds none.
func (d CheckDoc) HeldRoles() []string {
	return append([]string{}, d.roles...)
}

// RoleCommandRoles returns the roles whose commands the session holds: its
// held roles, or none once niwa authority change has withheld any
// authority from it. The change command can't take a role away, so
// withholding is the narrowing a person has, and a narrowed session keeps
// no command a role would let past an ask rule.
func (d CheckDoc) RoleCommandRoles() []string {
	if d.withheld {
		return nil
	}
	return d.HeldRoles()
}

// MarshalJSON writes the document indented, as `niwa authority show --json`
// writes the record. A bound answer always carries its points list, empty
// when no point was asked about.
func (d CheckDoc) MarshalJSON() ([]byte, error) {
	// doc has CheckDoc's fields and none of its methods, so encoding it
	// doesn't call back into this one.
	type doc CheckDoc
	if d.State != StateBound {
		return json.MarshalIndent(doc(d), "", "  ")
	}
	// omitempty would drop an empty points list; a bound answer keeps it. The
	// outer Points shadows the embedded one and is written in its place,
	// last, which holds while Points is CheckDoc's last field.
	//
	// A point with operations recorded (SetOperations) writes them after
	// its own members; a point with none recorded is written as before.
	type pointDoc struct {
		CheckPoint
		Operations *[]CheckOperation `json:"operations,omitempty"`
	}
	type boundDoc struct {
		doc
		Points []pointDoc `json:"points"`
	}
	points := make([]pointDoc, len(d.Points))
	for i, p := range d.Points {
		points[i].CheckPoint = p
		if ops, ok := d.operations[i]; ok {
			ops := append([]CheckOperation{}, ops...)
			points[i].Operations = &ops
		}
	}
	return json.MarshalIndent(boundDoc{doc: doc(d), Points: points}, "", "  ")
}

// Text is what plain `niwa authority check` prints: the session's state, its
// grant, for a bound session its level and, when it has a parent, the
// dispatcher seat above it, and in every state one line per point asked, with
// the point's source. Every value in it is from a closed vocabulary, a
// validated point name, a value that passed ParseRecord or a session name the
// CLI checked against the dispatched-name pattern, so nothing here can paint
// the terminal.
// A bound answer prints one reason line per grant entry after its grant
// line (ReasonLine), the reason quoted with Go escaping.
//
// After the state's own lines, a dispatched session's answer says how many
// changes it hasn't been told about, when there are any or niwa doesn't know
// (untoldLine). Then come the Roles, Machine and Root session
// lines, each only when the answer carries the fact. A command entry is
// always quoted, and a role name, identity or session id outside its
// pattern is quoted, each with Go escaping.
func (d CheckDoc) Text() string {
	var b strings.Builder
	switch d.State {
	case StateBound:
		fmt.Fprintf(&b, "session: bound to dispatch %s (%s)\n", d.DispatchID, d.Binding)
		fmt.Fprintf(&b, "grant: %s\n", GrantListText(d.grant))
		b.WriteString(reasonLines(d.grant))
		if d.changed && d.LevelSince != "" {
			fmt.Fprintf(&b, "level: %s from %s, %s\n", d.Level, d.LevelSource, sinceLineText(d.LevelSince, d.LevelSinceAtOrBefore))
		} else {
			fmt.Fprintf(&b, "level: %s from %s\n", d.Level, d.LevelSource)
		}
		fmt.Fprintf(&b, "dispatch: %s\n", d.dispatchLine)
		fmt.Fprintf(&b, "tool servers: %s from %s\n", d.mcpText, d.MCPServersSource)
		fmt.Fprintf(&b, "%s\n", PermissionModeLine(d.PermissionMode, d.PermissionModeSource))
		if s := d.Parent.dispatcherText(); s != "" {
			fmt.Fprintf(&b, "dispatcher: %s\n", s)
		}
	case StateRecordUnusable:
		fmt.Fprintf(&b, "session: dispatched, record unusable (%s)\n", d.Reason)
		b.WriteString("grant: none\n")
	default:
		fmt.Fprintf(&b, "session: not dispatched (%s)\n", d.Reason)
		b.WriteString("grant: none\n")
	}
	b.WriteString(d.untoldLine())
	b.WriteString(d.rolesLine())
	b.WriteString(d.machineLine())
	b.WriteString(d.rootSessionLine())
	if d.GateTable == GateTableUnreadable {
		b.WriteString("gate table: unreadable, so no operation is listed\n")
	}
	for i, p := range d.Points {
		b.WriteString(d.pointLine(i, p))
		b.WriteString(d.passOnLine(p))
	}
	return b.String()
}

// passOnLine is the plain answer's line for a point the session may pass
// on, empty for any other: it may pass the authority on to the sessions it
// dispatches, and, unless its grant holds it too, doesn't hold it.
func (d CheckDoc) passOnLine(p CheckPoint) string {
	if !p.MayPassOn {
		return ""
	}
	a, _ := PointAuthority(p.Point)
	if slices.Contains(d.Held(), a) {
		return fmt.Sprintf("point %s: may pass %s on to the sessions it dispatches\n", p.Point, a)
	}
	return fmt.Sprintf("point %s: may pass %s on to the sessions it dispatches, and doesn't hold it\n", p.Point, a)
}

// pointLine is the plain answer's one line for the point at index i: its
// decider, author exclusion and source, as before; then, when the record has
// a change member and the point names an authority the grant holds, since
// when; then each operation the gate table denies under it. A point whose
// every operation is denied starts "refused" and lists none, since its
// source already gives their reasons.
func (d CheckDoc) pointLine(i int, p CheckPoint) string {
	var b strings.Builder
	b.WriteString("point " + p.Point + ": ")
	if p.Refused {
		b.WriteString("refused, ")
	}
	fmt.Fprintf(&b, "decider %s, author exclusion %s (%s)", p.Decider, p.AuthorExclusion, p.Source)
	if a, ok := PointAuthority(p.Point); ok && d.changed {
		for _, g := range d.Grant {
			if g.Authority == string(a) && g.Since != "" {
				b.WriteString("; held " + sinceLineText(g.Since, g.SinceAtOrBefore))
				break
			}
		}
	}
	if !p.Refused {
		for _, op := range d.operations[i] {
			if op.Refused {
				fmt.Fprintf(&b, "; refused %s (%s)", op.Operation, op.Reason)
			}
		}
	}
	b.WriteString("\n")
	return b.String()
}

// DispatcherCap is the most a dispatch may give its child: the named
// authorities the dispatcher's own record holds, and the level it runs at.
// Held is empty when that record grants nothing, is in a later schema
// version, or is missing for a dispatcher that was itself dispatched.
type DispatcherCap struct {
	// DispatchID is the dispatcher's dispatch, as its record or its session
	// mapping names it.
	DispatchID string
	Held       []Authority
	// PassOn are the authorities the dispatcher may pass on to a child (its
	// pass-on right, live). One may be in Held too, when the dispatcher also
	// holds it: Held then decides the source a new grant is recorded with,
	// and PassOn still confirms a child's pass-on:dispatcher entry. A child
	// given one that isn't in Held records it with that source.
	PassOn []Authority
	// Derived is the part of Held the dispatcher holds only through pass-on
	// sources of its own. A child given one records it with the source
	// pass-on:lineage.
	Derived []Authority
	// Level is the dispatcher's level, from its record (see CapLevel). A
	// child may run at it or narrower. It is a pointer so that a cap built
	// without it fails closed: the zero Level is autonomous, the widest, so
	// an unset level read as a value would let a child run wider than its
	// dispatcher. A nil Level, and a cap that is Missing or Stripped, is
	// held to strict (see HeldLevel).
	Level *Level
	// Missing says the dispatcher's record is gone or can't be used, which
	// the refusal says rather than naming an empty grant.
	Missing bool
	// Stripped, when set, says the calling session couldn't be identified
	// though the caller runs in an agent session, so it holds none, and is
	// the reason the refusal gives. DispatchID is then empty.
	Stripped string
	// MayDispatch says the dispatcher's share includes dispatching, from its
	// record (see RecordDispatch). The zero value fails closed: a cap built
	// without it gives the child no dispatching.
	MayDispatch bool
	// WithheldBy, when set, is the dispatch whose stored share leaves
	// dispatching out, and WithheldSource where that came from. The dispatch
	// is then refused before anything launches (CapByDispatcher). It is set
	// even on a Missing or Stripped cap when a record that can be read
	// withholds dispatching (narrowerCap, and callerCap in the cli), so
	// keep it there: dropping it lets a session escape the refusal by
	// unsetting its session variable. A Missing or Stripped cap with no
	// such record is not refused; its child gets no dispatching.
	WithheldBy     string
	WithheldSource Layer
	// WithheldByInstance says the withholding share is the one recorded
	// for the instance the dispatch runs in or names (--parent-from), not
	// the calling session's own, so the refusal names the right record.
	// It means something only when WithheldBy is set, and false names the
	// calling session: every cap built from an instance's record sets it.
	WithheldByInstance bool
	// WithheldWord is the stored dispatch word when the withholding share's
	// record holds one this build doesn't know (UnknownDispatch), so the
	// refusal names it.
	WithheldWord string
	// MCPServers are the tool servers the dispatcher's share holds, the
	// most a child may hold (see RecordMCPServers). A cap built without
	// them holds none: nil and empty both mean no server, so the zero value
	// fails closed like Level and MayDispatch. AllMCPServers is set only for
	// a dispatcher record written before the share recorded servers, which
	// caps none.
	MCPServers    []string
	AllMCPServers bool
	// Roles are the roles the dispatcher holds, the only ones it may hand a
	// child (see RecordRoles and HeldRoles). A cap built without them holds
	// none, so the zero value fails closed like MCPServers.
	Roles []string
	// MachineRoles are the roles the machine config gives the session bound
	// at the instance root the dispatch runs in (MachineRoles). Such a
	// session is an agent session no dispatch identifies, so it holds no
	// authority (Stripped), but it may hand a child these roles and no
	// others. They count only on a Stripped cap: a dispatched session's
	// roles come from its record alone.
	MachineRoles []string
}

// RecordRoles fills the cap's roles from the dispatcher's record: the
// roles it was dispatched with, or a changed record's change member, which
// lists every role the session holds. A record niwa authority change has
// withheld any authority from holds none to hand on, as the gate gives such
// a session no role commands (CheckDoc.RoleCommandRoles).
func (c *DispatcherCap) RecordRoles(rec Record) {
	roles := rec.Roles
	if rec.Change != nil {
		roles = rec.Change.Roles
		if len(rec.Change.Withheld) > 0 {
			roles = nil
		}
	}
	c.Roles = nil
	if len(roles) > 0 {
		c.Roles = dedupSorted(roles)
	}
}

// HeldRoles is the roles the cap lets a child take, sorted. A missing
// record holds none, and a caller niwa can't identify holds only the
// machine roles it holds as the session bound at its instance root.
func (c DispatcherCap) HeldRoles() []string {
	if c.Missing {
		return []string{}
	}
	if c.Stripped != "" {
		return append([]string{}, dedupSorted(c.MachineRoles)...)
	}
	return append([]string{}, dedupSorted(c.Roles)...)
}

// RecordDispatch fills the cap's dispatch fields from the dispatcher's
// record. A record that stores withheld refuses the dispatch, and so does one
// whose dispatch word this build doesn't know (UnknownDispatch): a typo such
// as "witheld" must fail narrow, never let the session dispatch, so the word
// is read as withholding and the refusal names it. A later-version record,
// which this build reads as holding nothing, gives the child no dispatching
// without refusing, as a missing record does.
func (c *DispatcherCap) RecordDispatch(rec Record) {
	c.MayDispatch = rec.MayDispatch
	if !rec.MayDispatch && rec.DispatchSource != LayerNewerVersion {
		c.WithheldBy, c.WithheldSource, c.WithheldWord = rec.DispatchID, rec.DispatchSource, rec.UnknownDispatch
	}
}

// HeldDispatch says the cap lets the child dispatch further: only when the
// dispatcher's record is readable, the caller identified, and its share
// includes dispatching.
func (c DispatcherCap) HeldDispatch() bool {
	return c.MayDispatch && !c.Missing && c.Stripped == "" && c.WithheldBy == ""
}

// DispatchWithheldError refuses a dispatch from a session whose share leaves
// out dispatching, naming that share: the calling session's own, or, with
// Instance, the one recorded for the instance the dispatch runs in or names.
// Every form contains "share leaves out dispatching".
type DispatchWithheldError struct {
	DispatchID string
	Source     Layer
	Instance   bool
	// Word is the stored dispatch word this build doesn't know, when that is
	// what withholds.
	Word string
}

func (e *DispatchWithheldError) Error() string {
	how := fmt.Sprintf("its dispatch source is %s", e.Source)
	switch e.Source {
	case LayerFlag:
		how = "it was dispatched with --no-dispatch"
	case LayerDispatcher:
		how = "its own dispatcher's share left dispatching out"
	}
	if e.Word != "" {
		how = fmt.Sprintf("its record stores the dispatch word %q, which this niwa doesn't know, so it reads as withheld (%s)", e.Word, how)
	}
	if e.Instance {
		return fmt.Sprintf("the instance's share leaves out dispatching (the share recorded for the instance this dispatch runs in or names: dispatch %s, dispatch withheld: %s), so nothing can dispatch from it; niwa authority show in that instance reads the share back", e.DispatchID, how)
	}
	return fmt.Sprintf("the dispatching session's share leaves out dispatching (dispatch %s, dispatch withheld: %s), so it can't dispatch; niwa authority show reads the share back", e.DispatchID, how)
}

// CapLevel is a dispatcher's level as a cap's Level: a copy, so the cap
// doesn't share the record's field.
func CapLevel(l Level) *Level { return &l }

// HeldLevel is the widest level the cap lets a child run at: the
// dispatcher's level, or strict when its record can't be read, the caller
// can't be identified or the cap carries no level, the level counterpart of
// holding no authority. Levels order widest first (Autonomous < Strict), so
// a larger Level is narrower.
func (c DispatcherCap) HeldLevel() Level {
	if c.Missing || c.Stripped != "" || c.Level == nil {
		return Strict
	}
	return *c.Level
}

// WiderThanDispatcherError refuses a request wider than the dispatcher: a
// --level wider than its level, and every authority it doesn't hold, each
// with every route that asked for it, one line each, as OutsideCeilingError
// does for the ceiling.
type WiderThanDispatcherError struct {
	// Level is the --level asked for, when it was wider than the
	// dispatcher's.
	Level     *Level
	Offenders []Offender
	// MCPServers are the --mcp-server names the dispatcher's share
	// doesn't hold.
	MCPServers []string
	// Roles are the --role names the dispatcher doesn't hold.
	Roles []string
	Cap   DispatcherCap
}

func (e *WiderThanDispatcherError) Error() string {
	held := "none"
	if len(e.Cap.Held) > 0 {
		names := make([]string, len(e.Cap.Held))
		for i, a := range e.Cap.Held {
			names[i] = string(a)
		}
		held = strings.Join(names, ", ")
	}
	where := fmt.Sprintf("the dispatcher holds %s (dispatch %s)", held, e.Cap.DispatchID)
	at := fmt.Sprintf("the dispatcher is at %s (dispatch %s)", e.Cap.HeldLevel(), e.Cap.DispatchID)
	switch {
	case e.Cap.Stripped != "":
		where = "the dispatcher holds none: " + e.Cap.Stripped
		at = fmt.Sprintf("the dispatcher is held to %s: %s", Strict, e.Cap.Stripped)
	case e.Cap.Missing:
		where = fmt.Sprintf("the dispatcher's record is missing or can't be used, so it holds none (dispatch %s)", e.Cap.DispatchID)
		at = fmt.Sprintf("the dispatcher's record is missing or can't be used, so it is held to %s (dispatch %s)", Strict, e.Cap.DispatchID)
	}
	var lines []string
	if e.Level != nil {
		lines = append(lines, fmt.Sprintf("--level %s is wider than the dispatcher's level: %s", *e.Level, at))
	}
	for _, o := range e.Offenders {
		lines = append(lines, fmt.Sprintf("authority %s (requested by %s) is wider than the dispatcher's grant: %s",
			o.Authority, strings.Join(o.Routes, ", "), where))
	}
	for _, n := range e.MCPServers {
		lines = append(lines, mcpOffenderLine(n, e.Cap))
	}
	for _, r := range e.Roles {
		lines = append(lines, fmt.Sprintf("role %s is wider than the dispatcher's roles: %s", r, e.heldRolesText()))
	}
	return strings.Join(lines, "\n")
}

// heldRolesText says which roles the dispatcher holds, for a role refusal.
func (e *WiderThanDispatcherError) heldRolesText() string {
	switch {
	case e.Cap.Stripped != "" && len(e.Cap.MachineRoles) > 0:
		return fmt.Sprintf("the dispatcher holds roles %s, from the machine config as the session bound at this instance root", strings.Join(e.Cap.HeldRoles(), ", "))
	case e.Cap.Stripped != "":
		return "the dispatcher holds no role: " + e.Cap.Stripped
	case e.Cap.Missing:
		return fmt.Sprintf("the dispatcher's record is missing or can't be used, so it holds no role (dispatch %s)", e.Cap.DispatchID)
	}
	held := e.Cap.HeldRoles()
	if len(held) == 0 {
		return fmt.Sprintf("the dispatcher holds no role (dispatch %s)", e.Cap.DispatchID)
	}
	return fmt.Sprintf("the dispatcher holds roles %s (dispatch %s)", strings.Join(held, ", "), e.Cap.DispatchID)
}

// CapByDispatcher applies the dispatcher's share to a resolved child: a
// requested level wider than the dispatcher's, and every grant entry whose
// authority the cap neither holds nor passes on, refuse it with
// *WiderThanDispatcherError. An entry the cap only passes on is recorded
// with the one source pass-on:dispatcher, and an entry the cap holds only
// through a passed grant (Derived) with the one source pass-on:lineage, so
// the child holds each only while its lineage still allows it.
// With no --level, a dispatcher narrower than the resolved level sets the
// level, with source dispatcher, so a child given no level never runs wider
// than its dispatcher. A dispatcher whose share leaves out dispatching
// refuses the dispatch outright with *DispatchWithheldError, and a child of
// any other dispatcher holds dispatching only when the cap does
// (HeldDispatch), unless --no-dispatch left it out, with source dispatcher.
// A --mcp-server the dispatcher's share doesn't hold refuses it too, in the
// same error, and so does every role the child asks for that the dispatcher
// doesn't hold (HeldRoles), whatever the role grants; with no --mcp-server the child takes the dispatcher's tool
// servers, with source dispatcher. A nil cap is a dispatch with no dispatcher record to compare against,
// which it returns unchanged: the root share caps that one (CapByRootShare).
func CapByDispatcher(resolved Record, req Request, cap *DispatcherCap) (Record, error) {
	if cap == nil {
		return resolved, nil
	}
	if cap.WithheldBy != "" {
		return Record{}, &DispatchWithheldError{DispatchID: cap.WithheldBy, Source: cap.WithheldSource, Instance: cap.WithheldByInstance, Word: cap.WithheldWord}
	}
	var refusal WiderThanDispatcherError
	level := cap.HeldLevel()
	// A smaller Level is wider: a --level below the held one asks for more.
	if req.Level != nil && *req.Level < level {
		l := *req.Level
		refusal.Level = &l
	}
	held, passOn, derived := map[Authority]bool{}, map[Authority]bool{}, map[Authority]bool{}
	for _, a := range cap.Held {
		held[a] = true
	}
	for _, a := range cap.PassOn {
		passOn[a] = true
	}
	for _, a := range cap.Derived {
		derived[a] = true
	}
	marked := make([]GrantEntry, len(resolved.Grant))
	for i, g := range resolved.Grant {
		marked[i] = g
		switch {
		case held[g.Authority] && derived[g.Authority]:
			marked[i].Sources = []Source{SourcePassOnLineage}
			continue
		case held[g.Authority]:
			continue
		case passOn[g.Authority]:
			marked[i].Sources = []Source{SourcePassOnDispatcher}
			continue
		}
		routes := make([]string, len(g.Sources))
		for i, s := range g.Sources {
			routes[i] = sourceRoute(s)
		}
		refusal.Offenders = append(refusal.Offenders, Offender{Authority: g.Authority, Routes: routes})
	}
	heldRoles := map[string]bool{}
	for _, r := range cap.HeldRoles() {
		heldRoles[r] = true
	}
	for _, r := range resolved.Roles {
		if !heldRoles[r] {
			refusal.Roles = append(refusal.Roles, r)
		}
	}
	out := resolved
	out.Grant = marked
	out.MCPServers = append([]string{}, resolved.MCPServers...)
	refusal.MCPServers = capMCPServers(&out, req, *cap)
	if refusal.Level != nil || len(refusal.Offenders) > 0 || len(refusal.MCPServers) > 0 || len(refusal.Roles) > 0 {
		refusal.Cap = *cap
		return Record{}, &refusal
	}
	if req.Level == nil && level > out.Level {
		out.Level, out.LevelSource = level, LayerDispatcher
	}
	if !req.NoDispatch {
		out.MayDispatch, out.DispatchSource = cap.HeldDispatch(), LayerDispatcher
	}
	return out, nil
}

// CombineShares is what a child of two dispatchers may hold, by what each
// allows rather than set by set: an authority is allowed when each has it in
// Held or PassOn; it is held when both hold it; it is passed on when either
// may pass it on, held or not; and it is derived when it is held and either
// holds it only as Derived.
//
// A plain intersection of Held, as before the pass-on right, would drop
// PassOn whenever a dispatch combines two caps, as a dispatch from inside an
// instance combines the session's cap with the instance's (narrowerCap):
// the coordinator's right would vanish and its --grant would be refused.
func CombineShares(a, b DispatcherCap) (held, passOn, derived []Authority) {
	set := func(list []Authority) map[Authority]bool {
		m := map[Authority]bool{}
		for _, x := range list {
			m[x] = true
		}
		return m
	}
	aHeld, aPass, aDer := set(a.Held), set(a.PassOn), set(a.Derived)
	bHeld, bPass, bDer := set(b.Held), set(b.PassOn), set(b.Derived)
	held, passOn, derived = []Authority{}, nil, nil
	for _, x := range knownAuthorities {
		if !(aHeld[x] || aPass[x]) || !(bHeld[x] || bPass[x]) {
			continue
		}
		if aHeld[x] && bHeld[x] {
			held = append(held, x)
			if aDer[x] || bDer[x] {
				derived = append(derived, x)
			}
		}
		if aPass[x] || bPass[x] {
			passOn = append(passOn, x)
		}
	}
	return held, passOn, derived
}

// sourceRoute names how a grant source was asked for, the way Resolve's
// refusals name it: "--grant" for the flag and "role <name>" for a role.
func sourceRoute(s Source) string {
	if s == SourceDispatch {
		return "--grant"
	}
	if isRootShareSource(string(s)) {
		return "the root share"
	}
	return sourceText(string(s))
}

// HeldAuthorities lists the authorities a grant holds, in grant order.
func HeldAuthorities(grant []GrantEntry) []Authority {
	out := make([]Authority, len(grant))
	for i, g := range grant {
		out[i] = g.Authority
	}
	return out
}
