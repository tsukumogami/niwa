package authority

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
)

// SchemaV1 is the schema string of the record format this niwa writes.
const SchemaV1 = "niwa.authority.record/v1"

// Values of a record's parent_dispatch_source.
const (
	ParentSourceAnchor = "anchor" // --parent-from found the parent's record
	ParentSourceCwd    = "cwd"    // the working directory did
	// ParentSourceKeyed: no record was found from the working directory or
	// an anchor, and the parent is the dispatch named by the mapping of the
	// root session the caller key bound: the parent the lineage entry links
	// as keyed. A niwa that predates the value reads it as none with an
	// empty id, which is what it wrote itself for the same dispatch.
	ParentSourceKeyed = "keyed"
	ParentSourceNone  = "none" // no parent record was found
)

// ParentSources is every parent_dispatch_source this niwa writes and reads,
// the one list ParseRecord checks a stored value against. It is a separate
// vocabulary from the lineage link sources (internal/linksource): it says how
// dispatch found the parent's record, not whether niwa observed the link. A
// value is added to the constants above and here together; the package's
// tests fail on a constant left out, and on a guide table naming a value this
// list doesn't hold.
var ParentSources = []string{ParentSourceCwd, ParentSourceAnchor, ParentSourceKeyed, ParentSourceNone}

// schemaPattern matches every version of the record format. Only v1 is read
// in full; any later version is read as holding nothing.
var schemaPattern = regexp.MustCompile(`^niwa\.authority\.record/v([1-9][0-9]*)$`)

// Record is one dispatch's authority: what it was granted and under what
// policy. Dispatch writes it into the instance before the worker starts;
// every reader reads it through ParseRecord.
type Record struct {
	Schema               string // SchemaV1
	Present              bool   // encoded as "record"; true for every written record
	DispatchID           string
	ParentSessionID      string
	ParentDispatchID     string
	ParentDispatchSource string // ParentSourceAnchor, ParentSourceCwd, ParentSourceKeyed or ParentSourceNone
	// ParentSessionSource and Principal are advisory: the lineage entry's
	// parent_session.source and principal, written from the same resolution.
	// No gate reads them, so a value this build can't read is unrecorded ("",
	// nil), never a malformed record.
	ParentSessionSource string
	Principal           *PrincipalDoc
	Level               Level
	LevelSource         Layer
	LevelCeiling        Level
	LevelCeilingSource  Layer
	GrantCeiling        []Authority
	GrantCeilingSource  Layer
	Roles               []string // name order
	Grant               []GrantEntry
	// MayDispatch says the session's share includes dispatching further,
	// and DispatchSource where that came from: flag (--no-dispatch), the
	// dispatcher, the root share, or unrecorded for a record written before
	// the share recorded it, which reads as allowed. A later-version record
	// reads as withheld, from newer-version, and isn't refused. An unknown
	// word (UnknownDispatch) reads false too and is refused like withheld,
	// so a refusal goes through RecordDispatch, not a bare !MayDispatch.
	MayDispatch    bool
	DispatchSource Layer
	// UnknownDispatch is read-side: the stored dispatch word when it is one
	// this build doesn't know, such as a typo or a value a later niwa
	// writes. The share is then read as withholding (MayDispatch false),
	// DispatchSource keeps the stored source, and the word is written back
	// as stored. A record this build writes never has one.
	UnknownDispatch string
	// MCPServers are the tool servers the session's share holds, in name
	// order, and MCPServersSource where they came from: flag
	// (--mcp-server), the dispatcher, the root share, or unrecorded for a
	// record written before the share recorded servers, which holds every
	// declared server (HoldsAllMCPServers) and has nil MCPServers. A
	// later-version record holds none, from newer-version.
	MCPServers       []string
	MCPServersSource Layer
	// RootShare is set when the root share applied to the dispatch: niwa
	// watch started it, or a dispatch with no dispatcher was capped by it.
	// It is advisory, read leniently like the principal: a value this build
	// can't read is unrecorded (nil), never a malformed record.
	RootShare *RootShareDoc
	// Change is the change member: set once niwa authority change has
	// changed the session, nil for a record nobody changed, which is written
	// without the member and so stays byte-identical to what dispatch wrote.
	// The top-level members are always the safe projection Apply writes.
	Change *Change
	// ChangeUnreadable is read-side: the record holds a change member this
	// build can't read. Change is then nil, so the record reads from its top
	// level, which is never wider than the member; the member is kept as
	// stored on a rewrite (its key is one the typed record leaves out), and
	// the change command refuses to change such a record.
	ChangeUnreadable bool
	// PassOn is the pass-on right: the named authorities a person gave this
	// session the right to grant to the sessions it dispatches, without
	// holding them. It is never read as held. nil is a record with no
	// pass_on member, which is written without one, so a record without the
	// right stays byte-identical to what dispatch wrote; an empty, non-nil
	// list is written as [] (the right was taken away). Only the
	// workspace-root copy counts (see the resolver's passable).
	PassOn []PassOnEntry
	// UnknownGrant is read-side: stored entries this build can't hold, in
	// authority name order. A record this build writes always has none.
	UnknownGrant []RawGrantEntry
	// NewerVersion is read-side: the stored schema when it is a later version
	// than v1. Such a record is read as holding nothing and is never written.
	NewerVersion string
}

// PassOnEntry is one authority of the pass-on right and when it was given.
type PassOnEntry struct {
	Authority Authority `json:"authority"`
	Since     string    `json:"since"`
}

// PassOnAuthorities lists the authorities of a pass-on member, in its order.
func PassOnAuthorities(entries []PassOnEntry) []Authority {
	out := make([]Authority, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Authority)
	}
	return out
}

// PrincipalDoc is the person a dispatch acts for, as the lineage entry's
// principal records it. It is declared here, not taken from internal/lineage,
// because that package imports this one.
type PrincipalDoc struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	Trust  string `json:"trust"`
}

// grantDoc is one grant entry as the record and the check answer write it.
// reason and reason_source were added beside the existing keys, with no new
// schema version: a reader that predates them reads authority and sources
// and ignores the rest. reason_source is none, with reason empty, when no
// reason was given (see ReasonSource).
type grantDoc struct {
	Authority    string   `json:"authority"`
	Sources      []string `json:"sources"`
	Reason       string   `json:"reason"`
	ReasonSource string   `json:"reason_source"`
}

// newGrantDoc is g as a grant entry document.
func newGrantDoc(g GrantEntry) grantDoc {
	d := grantDoc{Authority: string(g.Authority), Sources: []string{}, Reason: g.Reason.ReasonText(), ReasonSource: g.Reason.SourceText()}
	for _, s := range g.Sources {
		d.Sources = append(d.Sources, string(s))
	}
	return d
}

// rawGrantDoc is an unknown_grant entry, which keeps the shape it had
// before grant entries carried reasons: an entry this build can't hold is
// never held, so it has no reason to report.
type rawGrantDoc struct {
	Authority string   `json:"authority"`
	Sources   []string `json:"sources"`
}

// recordDoc fixes the document's key order: encoding/json writes struct
// fields in declaration order.
type recordDoc struct {
	Schema               string        `json:"schema"`
	Record               bool          `json:"record"`
	RecordVersion        string        `json:"record_version,omitempty"`
	DispatchID           string        `json:"dispatch_id"`
	ParentSessionID      string        `json:"parent_session_id"`
	ParentDispatchID     string        `json:"parent_dispatch_id"`
	ParentDispatchSource string        `json:"parent_dispatch_source"`
	ParentSessionSource  string        `json:"parent_session_source,omitempty"`
	Principal            *PrincipalDoc `json:"principal,omitempty"`
	Level                string        `json:"level"`
	LevelSource          string        `json:"level_source"`
	LevelCeiling         string        `json:"level_ceiling"`
	LevelCeilingSource   string        `json:"level_ceiling_source"`
	GrantCeiling         []string      `json:"grant_ceiling"`
	GrantCeilingSource   string        `json:"grant_ceiling_source"`
	Roles                []string      `json:"roles"`
	Grant                []grantDoc    `json:"grant"`
	UnknownGrant         []rawGrantDoc `json:"unknown_grant"`
	Dispatch             string        `json:"dispatch"`
	DispatchSource       string        `json:"dispatch_source"`
	// MCPServers is nil, and left out, only for a record that caps no
	// server (unrecorded); an empty share is written as [].
	MCPServers       *[]string     `json:"mcp_servers,omitempty"`
	MCPServersSource string        `json:"mcp_servers_source"`
	RootShare        *RootShareDoc `json:"root_share,omitempty"`
	// PassOn is nil, and left out, for a record without the right.
	PassOn *[]PassOnEntry `json:"pass_on,omitempty"`
	// MayPassOn is show's live passable set (ShowJSON). The record file
	// never stores it: MarshalJSON leaves it nil.
	MayPassOn *[]string `json:"may_pass_on,omitempty"`
	// Change is the last member, so a changed record keeps every member an
	// unchanged one has in the same place.
	Change *Change `json:"change,omitempty"`
}

// MarshalJSON writes the one document the record file stores and `niwa
// authority show --json` prints, indented, with "record": true. A record
// read from a later schema version is written as a complete v1 document with
// record_version naming the stored schema right after "record"; a v1
// record's document has no record_version key. The no-record answer is not a
// Record and is built by its caller.
func (r Record) MarshalJSON() ([]byte, error) {
	return r.marshal(nil)
}

// ShowJSON is the document `niwa authority show --json` prints for a record
// that exists: the record as MarshalJSON writes it, plus may_pass_on, the
// live passable set the caller read (the resolver's, from the
// workspace-root copy), after the stored pass_on member. may_pass_on is
// written when the record carries a pass_on member or the set is not empty,
// so a record without the right prints as before, and a right stored only
// in a copy that doesn't count reads as an empty may_pass_on.
func (r Record) ShowJSON(mayPassOn []Authority) ([]byte, error) {
	if r.PassOn == nil && len(mayPassOn) == 0 {
		return r.marshal(nil)
	}
	names := make([]string, 0, len(mayPassOn))
	for _, a := range mayPassOn {
		names = append(names, string(a))
	}
	return r.marshal(&names)
}

func (r Record) marshal(mayPassOn *[]string) ([]byte, error) {
	doc := recordDoc{
		MayPassOn:            mayPassOn,
		Schema:               SchemaV1,
		Record:               true,
		RecordVersion:        r.NewerVersion,
		DispatchID:           r.DispatchID,
		ParentSessionID:      r.ParentSessionID,
		ParentDispatchID:     r.ParentDispatchID,
		ParentDispatchSource: r.ParentDispatchSource,
		ParentSessionSource:  r.ParentSessionSource,
		Principal:            r.Principal,
		Level:                r.Level.String(),
		LevelSource:          string(r.LevelSource),
		LevelCeiling:         r.LevelCeiling.String(),
		LevelCeilingSource:   string(r.LevelCeilingSource),
		GrantCeiling:         []string{},
		GrantCeilingSource:   string(r.GrantCeilingSource),
		Roles:                []string{},
		Grant:                []grantDoc{},
		UnknownGrant:         []rawGrantDoc{},
		Dispatch:             r.DispatchText(),
		DispatchSource:       string(r.DispatchSource),
		MCPServersSource:     string(r.MCPServersSource),
		RootShare:            r.RootShare,
		Change:               r.Change,
	}
	if r.PassOn != nil {
		entries := append([]PassOnEntry{}, r.PassOn...)
		doc.PassOn = &entries
	}
	if !r.HoldsAllMCPServers() {
		servers := append([]string{}, r.MCPServers...)
		doc.MCPServers = &servers
	}
	for _, a := range r.GrantCeiling {
		doc.GrantCeiling = append(doc.GrantCeiling, string(a))
	}
	doc.Roles = append(doc.Roles, r.Roles...)
	for _, g := range r.Grant {
		doc.Grant = append(doc.Grant, newGrantDoc(g))
	}
	for _, g := range r.UnknownGrant {
		doc.UnknownGrant = append(doc.UnknownGrant, rawGrantDoc{Authority: g.Authority, Sources: append([]string{}, g.Sources...)})
	}
	// The encoder, not json.MarshalIndent, so nothing is HTML-escaped: a
	// rewrite merges these bytes over the stored ones, and a string escaped
	// differently on two writes would change bytes nobody changed. No string
	// a valid record holds today contains <, > or &, so every record written
	// before this reads back byte-identical.
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// MalformedRecordError is a record that can't be read: niwa fails closed on
// it rather than reading it as no record.
type MalformedRecordError struct {
	Reason string
}

func (e *MalformedRecordError) Error() string {
	return "malformed authority record: " + e.Reason
}

func malformed(format string, args ...any) error {
	return &MalformedRecordError{Reason: fmt.Sprintf(format, args...)}
}

// v1Fields are the fields every v1 record carries, each required.
var v1Fields = []string{
	"record", "dispatch_id", "parent_session_id", "parent_dispatch_id",
	"parent_dispatch_source", "level", "level_source", "level_ceiling",
	"level_ceiling_source", "grant_ceiling", "grant_ceiling_source", "roles",
	"grant", "unknown_grant",
}

// v1Optional holds the fields added within v1 after its first release, each
// with the JSON default a reader uses when a record an older niwa wrote
// lacks it. A field added later goes here, not in the required list, so
// records written before it keep reading.
var v1Optional = map[string]string{
	"parent_session_source": `""`,
	"principal":             `null`,
	"root_share":            `null`,
	"change":                `null`,
	"pass_on":               `null`,
}

// The shapes of the advisory fields, the lineage entry's patterns repeated
// here because internal/lineage imports this package; change them together.
var (
	nameValuePattern = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
	principalPattern = regexp.MustCompile(`^[A-Za-z0-9._@+-]{1,128}$`)
)

// lenientNameValue reads an advisory name value: anything but a string of
// the name-value shape reads as "" (unrecorded).
func lenientNameValue(raw json.RawMessage) string {
	s, err := asString(raw)
	if err != nil || !nameValuePattern.MatchString(s) {
		return ""
	}
	return s
}

// lenientPrincipal reads the advisory principal: anything but an object with
// a name (empty or of the principal shape) and a source and trust of the
// name-value shape reads as nil (unrecorded). Members it doesn't know are
// ignored.
func lenientPrincipal(raw json.RawMessage) *PrincipalDoc {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}
	name, err := asString(m["name"])
	if err != nil || (name != "" && !principalPattern.MatchString(name)) {
		return nil
	}
	source, trust := lenientNameValue(m["source"]), lenientNameValue(m["trust"])
	if source == "" || trust == "" {
		return nil
	}
	return &PrincipalDoc{Name: name, Source: source, Trust: trust}
}

// lenientRootShare reads the advisory root_share: anything but an object
// whose applied_by and source are names this build knows, whose level is a
// known level and whose grant is a list of known authorities reads as nil
// (unrecorded). Members it doesn't know are ignored.
func lenientRootShare(raw json.RawMessage) *RootShareDoc {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}
	appliedBy, err := asString(m["applied_by"])
	if err != nil || (appliedBy != RootAppliedWatch && appliedBy != RootAppliedDispatch) {
		return nil
	}
	source, err := asString(m["source"])
	if err != nil || (source != RootShareWorkspace && source != RootShareDefault && source != RootShareWatchDefault) {
		return nil
	}
	level, err := asString(m["level"])
	if _, ok := levelByName(level); err != nil || !ok {
		return nil
	}
	grant, err := asStrings(m["grant"])
	if err != nil {
		return nil
	}
	for _, a := range grant {
		if !Authority(a).Known() {
			return nil
		}
	}
	return &RootShareDoc{AppliedBy: appliedBy, Source: source, Level: level, Grant: grant}
}

// lenientPassOn reads the pass_on member. null (or no member) reads as nil.
// Anything but an array reads as an empty right, and so does each entry that
// isn't an object with a known authority and a since string: a member this
// build can't use passes nothing on, never voids the record. Entries come
// back in R3 order with no duplicates.
func lenientPassOn(raw json.RawMessage) []PassOnEntry {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	out := []PassOnEntry{}
	items, err := asArray(raw)
	if err != nil {
		return out
	}
	seen := map[Authority]bool{}
	for _, item := range items {
		item = bytes.TrimSpace(item)
		if len(item) == 0 || item[0] != '{' {
			continue
		}
		var e map[string]json.RawMessage
		if json.Unmarshal(item, &e) != nil {
			continue
		}
		name, err := asString(e["authority"])
		a := Authority(name)
		if err != nil || !a.Known() || seen[a] {
			continue
		}
		since, err := asString(e["since"])
		if err != nil {
			continue
		}
		seen[a] = true
		out = append(out, PassOnEntry{Authority: a, Since: since})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Authority.rank() < out[j].Authority.rank() })
	return out
}

// ParseRecord reads a stored record.
//
// v1 is additive: an unknown field is ignored; a grant entry whose authority
// this build doesn't know, or whose sources are all of unknown kinds, is kept
// out of Grant (so it is never held) and listed in UnknownGrant as stored; an
// entry with at least one known source stays in Grant with its known sources
// only; an unknown name in grant_ceiling is dropped and listed nowhere; an
// unknown parent_dispatch_source reads as "none" with an empty
// ParentDispatchID; an unknown grant_ceiling_source is kept as stored, never
// read as none. The advisory parent_session_source and principal are read
// leniently: missing, of the wrong type or outside their shapes, each reads
// as unrecorded and the rest of the record reads as usual.
//
// A later schema version (niwa.authority.record/v2 and up) is not malformed:
// only schema and the version-independent dispatch_id, which must be a UUID,
// are read, and the record holds nothing: Level and LevelCeiling Strict,
// every source newer-version, empty parents and lists.
//
// Anything else wrong fails with *MalformedRecordError: not a JSON object, a
// schema matching no version, a missing or wrongly typed v1 field, an
// unknown level, a name or id failing its pattern, a known authority out of
// R3 order, control characters in any field, or a v1 source of none or
// newer-version where neither belongs.
func ParseRecord(b []byte) (Record, error) {
	if len(b) > MaxRecordBytes {
		return Record{}, malformed("larger than %d bytes", MaxRecordBytes)
	}
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return Record{}, malformed("not a JSON object")
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &m); err != nil {
		return Record{}, malformed("not valid JSON")
	}
	schema, err := field(m, "schema", asString)
	if err != nil {
		return Record{}, err
	}
	match := schemaPattern.FindStringSubmatch(schema)
	if match == nil {
		return Record{}, malformed("schema %s is not a niwa.authority.record version", quote(schema))
	}
	dispatchID, err := field(m, "dispatch_id", asString)
	if err != nil {
		return Record{}, err
	}
	if !ValidDispatchID(dispatchID) {
		return Record{}, malformed("dispatch_id is not a UUID")
	}
	if match[1] != "1" {
		return newerVersionRecord(schema, dispatchID), nil
	}
	return parseV1(m, dispatchID)
}

func newerVersionRecord(schema, dispatchID string) Record {
	return Record{
		Schema:               SchemaV1,
		Present:              true,
		NewerVersion:         schema,
		DispatchID:           dispatchID,
		ParentDispatchSource: ParentSourceNone,
		Level:                Strict,
		LevelSource:          LayerNewerVersion,
		LevelCeiling:         Strict,
		LevelCeilingSource:   LayerNewerVersion,
		GrantCeiling:         []Authority{},
		GrantCeilingSource:   LayerNewerVersion,
		Roles:                []string{},
		Grant:                []GrantEntry{},
		UnknownGrant:         []RawGrantEntry{},
		DispatchSource:       LayerNewerVersion,
		MCPServers:           []string{},
		MCPServersSource:     LayerNewerVersion,
	}
}

func parseV1(m map[string]json.RawMessage, dispatchID string) (Record, error) {
	for key, def := range v1Optional {
		if _, ok := m[key]; !ok {
			m[key] = json.RawMessage(def)
		}
	}
	for _, key := range v1Fields {
		if _, ok := m[key]; !ok {
			return Record{}, malformed("missing field %s", key)
		}
	}
	r := Record{Schema: SchemaV1, DispatchID: dispatchID}

	present, err := field(m, "record", asBool)
	if err != nil {
		return Record{}, err
	}
	if !present {
		return Record{}, malformed("record is false in a stored record")
	}
	r.Present = true

	if r.ParentSessionID, err = field(m, "parent_session_id", asString); err != nil {
		return Record{}, err
	}
	if r.ParentSessionID != "" && !ValidSessionID(r.ParentSessionID) {
		return Record{}, malformed("parent_session_id does not match the session id pattern")
	}
	if r.ParentDispatchID, err = field(m, "parent_dispatch_id", asString); err != nil {
		return Record{}, err
	}
	if r.ParentDispatchID != "" && !ValidDispatchID(r.ParentDispatchID) {
		return Record{}, malformed("parent_dispatch_id is neither a UUID nor empty")
	}
	if r.ParentDispatchSource, err = field(m, "parent_dispatch_source", asString); err != nil {
		return Record{}, err
	}
	if !slices.Contains(ParentSources, r.ParentDispatchSource) {
		// A later value costs only the parent link.
		r.ParentDispatchSource, r.ParentDispatchID = ParentSourceNone, ""
	}
	r.ParentSessionSource = lenientNameValue(m["parent_session_source"])
	r.Principal = lenientPrincipal(m["principal"])
	r.RootShare = lenientRootShare(m["root_share"])
	r.Change, r.ChangeUnreadable = parseChange(m["change"])
	r.PassOn = lenientPassOn(m["pass_on"])

	if r.Level, err = levelField(m, "level"); err != nil {
		return Record{}, err
	}
	if r.LevelCeiling, err = levelField(m, "level_ceiling"); err != nil {
		return Record{}, err
	}
	if r.LevelSource, err = sourceField(m, "level_source", false); err != nil {
		return Record{}, err
	}
	if r.LevelCeilingSource, err = sourceField(m, "level_ceiling_source", false); err != nil {
		return Record{}, err
	}
	if r.GrantCeilingSource, err = sourceField(m, "grant_ceiling_source", true); err != nil {
		return Record{}, err
	}

	ceiling, err := field(m, "grant_ceiling", asStrings)
	if err != nil {
		return Record{}, err
	}
	r.GrantCeiling = []Authority{}
	seen := map[Authority]bool{}
	for _, name := range ceiling {
		if !ValidName(name) {
			return Record{}, malformed("grant_ceiling entry %s does not match the name pattern", quote(name))
		}
		if a := Authority(name); a.Known() && !seen[a] {
			seen[a] = true
			r.GrantCeiling = append(r.GrantCeiling, a)
		}
	}
	sortAuthorities(r.GrantCeiling)

	roles, err := field(m, "roles", asStrings)
	if err != nil {
		return Record{}, err
	}
	for _, role := range roles {
		if !ValidName(role) {
			return Record{}, malformed("role %s does not match the name pattern", quote(role))
		}
	}
	r.Roles = dedupSorted(roles)

	grant, reasons, err := grantField(m, "grant")
	if err != nil {
		return Record{}, err
	}
	stored, _, err := grantField(m, "unknown_grant")
	if err != nil {
		return Record{}, err
	}
	r.Grant = []GrantEntry{}
	r.UnknownGrant = append([]RawGrantEntry{}, stored...)
	lastRank := -1
	for i, g := range grant {
		a := Authority(g.Authority)
		if !a.Known() {
			r.UnknownGrant = append(r.UnknownGrant, g)
			continue
		}
		if a.rank() <= lastRank {
			return Record{}, malformed("grant lists %s out of order", a)
		}
		lastRank = a.rank()
		known := knownSources(g.Sources)
		if len(known) == 0 {
			r.UnknownGrant = append(r.UnknownGrant, g)
			continue
		}
		r.Grant = append(r.Grant, GrantEntry{Authority: a, Sources: known, Reason: reasons[i]})
	}
	sort.SliceStable(r.UnknownGrant, func(i, j int) bool {
		return r.UnknownGrant[i].Authority < r.UnknownGrant[j].Authority
	})
	if r.MayDispatch, r.DispatchSource, r.UnknownDispatch, err = dispatchField(m); err != nil {
		return Record{}, err
	}
	if r.MCPServers, r.MCPServersSource, err = mcpServersField(m); err != nil {
		return Record{}, err
	}
	return r, nil
}

// dispatchField reads dispatch and dispatch_source. A record with no
// dispatch was written before the share recorded dispatching, when every
// session could dispatch: it reads as allowed, from unrecorded. With
// dispatch present its source is required, read like a level source.
//
// A dispatch word of the name shape that this build doesn't know (a value a
// later niwa might add) doesn't void the record: the share reads as not
// holding dispatching, and the word comes back as the third value so the
// record keeps and reports it. A word outside the name shape is malformed.
func dispatchField(m map[string]json.RawMessage) (bool, Layer, string, error) {
	if _, ok := m["dispatch"]; !ok {
		return true, LayerUnrecorded, "", nil
	}
	word, err := field(m, "dispatch", asString)
	if err != nil {
		return false, "", "", err
	}
	var may bool
	unknown := ""
	switch word {
	case DispatchAllowed:
		may = true
	case DispatchWithheld:
	default:
		if !ValidName(word) {
			return false, "", "", malformed("dispatch %s is neither %s nor %s, nor a name a later niwa could write", quote(word), DispatchAllowed, DispatchWithheld)
		}
		unknown = word
	}
	if _, ok := m["dispatch_source"]; !ok {
		return false, "", "", malformed("missing field dispatch_source")
	}
	source, err := sourceField(m, "dispatch_source", false)
	if err != nil {
		return false, "", "", err
	}
	return may, source, unknown, nil
}

// knownSources keeps the sources this build knows, dispatch first, then the
// root share, then roles by name, then the pass-on sources.
func knownSources(sources []string) []Source {
	var dispatch, passDispatcher, passLineage bool
	var root []Source
	var roles []string
	for _, s := range sources {
		switch {
		case s == string(SourceDispatch):
			dispatch = true
		case isRootShareSource(s):
			if len(root) == 0 {
				root = append(root, Source(s))
			}
		case strings.HasPrefix(s, "role:"):
			roles = append(roles, strings.TrimPrefix(s, "role:"))
		case s == string(SourcePassOnDispatcher):
			passDispatcher = true
		case s == string(SourcePassOnLineage):
			passLineage = true
		}
	}
	var out []Source
	if dispatch {
		out = append(out, SourceDispatch)
	}
	out = append(out, root...)
	for _, role := range dedupSorted(roles) {
		out = append(out, RoleSource(role))
	}
	if passDispatcher {
		out = append(out, SourcePassOnDispatcher)
	}
	if passLineage {
		out = append(out, SourcePassOnLineage)
	}
	return out
}

// validSource reports whether s is "dispatch" or "<kind>:<name>" with both
// halves matching the name pattern.
func validSource(s string) bool {
	if s == string(SourceDispatch) {
		return true
	}
	kind, name, ok := strings.Cut(s, ":")
	return ok && ValidName(kind) && ValidName(name)
}

var errWrongType = errors.New("wrong type")

// field decodes m[key] with conv, failing malformed when it is missing or of
// the wrong type, or when any string in it holds a control character.
func field[T any](m map[string]json.RawMessage, key string, conv func(json.RawMessage) (T, error)) (T, error) {
	var zero T
	raw, ok := m[key]
	if !ok {
		return zero, malformed("missing field %s", key)
	}
	v, err := conv(raw)
	if err != nil {
		if errors.Is(err, errControl) {
			return zero, malformed("field %s contains a control character", key)
		}
		return zero, malformed("field %s has the wrong type", key)
	}
	return v, nil
}

var errControl = errors.New("control character")

func asString(raw json.RawMessage) (string, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '"' {
		return "", errWrongType
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", errWrongType
	}
	for _, c := range s {
		if unicode.IsControl(c) {
			return "", errControl
		}
	}
	return s, nil
}

func asBool(raw json.RawMessage) (bool, error) {
	switch string(bytes.TrimSpace(raw)) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, errWrongType
}

func asArray(raw json.RawMessage) ([]json.RawMessage, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '[' {
		return nil, errWrongType
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, errWrongType
	}
	return items, nil
}

func asStrings(raw json.RawMessage) ([]string, error) {
	items, err := asArray(raw)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		s, err := asString(item)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

func levelField(m map[string]json.RawMessage, key string) (Level, error) {
	s, err := field(m, key, asString)
	if err != nil {
		return 0, err
	}
	l, ok := levelByName(s)
	if !ok {
		return 0, malformed("%s %s is not a known level", key, quote(s))
	}
	return l, nil
}

// sourceField reads a level or ceiling source. A name this build doesn't
// know is kept as stored when it matches the name pattern, so a later source
// value reads as declared. none is valid only for the grant ceiling, and
// newer-version never appears in a stored v1 record.
func sourceField(m map[string]json.RawMessage, key string, allowNone bool) (Layer, error) {
	s, err := field(m, key, asString)
	if err != nil {
		return "", err
	}
	if !ValidName(s) {
		return "", malformed("%s %s does not match the name pattern", key, quote(s))
	}
	switch Layer(s) {
	case LayerNewerVersion:
		return "", malformed("%s is %s in a v1 record", key, s)
	case LayerNone:
		if !allowNone {
			return "", malformed("%s is none, which only a grant ceiling may carry", key)
		}
	}
	return Layer(s), nil
}

// grantField reads a list of grant entries, checking each name against its
// pattern but not against this build's vocabulary, and each entry's reason,
// in the same order, read leniently by storedReason: an entry written before
// reasons existed reads as no reason.
func grantField(m map[string]json.RawMessage, key string) ([]RawGrantEntry, []GrantReason, error) {
	items, err := field(m, key, asArray)
	if err != nil {
		return nil, nil, err
	}
	out := []RawGrantEntry{}
	reasons := []GrantReason{}
	for _, item := range items {
		item = bytes.TrimSpace(item)
		if len(item) == 0 || item[0] != '{' {
			return nil, nil, malformed("%s entry is not an object", key)
		}
		var entry map[string]json.RawMessage
		if err := json.Unmarshal(item, &entry); err != nil {
			return nil, nil, malformed("%s entry is not an object", key)
		}
		name, err := field(entry, "authority", asString)
		if err != nil {
			return nil, nil, malformed("%s entry: %s", key, err.(*MalformedRecordError).Reason)
		}
		if !ValidName(name) {
			return nil, nil, malformed("%s authority %s does not match the name pattern", key, quote(name))
		}
		sources, err := field(entry, "sources", asStrings)
		if err != nil {
			return nil, nil, malformed("%s entry: %s", key, err.(*MalformedRecordError).Reason)
		}
		if len(sources) == 0 {
			return nil, nil, malformed("%s entry %s has no sources", key, name)
		}
		for _, s := range sources {
			if !validSource(s) {
				return nil, nil, malformed("%s source %s does not match the source pattern", key, quote(s))
			}
		}
		out = append(out, RawGrantEntry{Authority: name, Sources: sources})
		text, _ := asString(entry["reason"])
		source, _ := asString(entry["reason_source"])
		reasons = append(reasons, storedReason(text, source))
	}
	return out, reasons, nil
}
