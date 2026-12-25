package authority

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// noRecordDoc fixes the key order of the no-record document: the schema and
// the "record": false that marks it, the empty grant, and the level a dispatch
// with no authority flags would resolve to with its plain source.
type noRecordDoc struct {
	Schema      string     `json:"schema"`
	Record      bool       `json:"record"`
	Grant       []grantDoc `json:"grant"`
	Level       string     `json:"level"`
	LevelSource string     `json:"level_source"`
}

// NoRecordJSON is the document `niwa authority show --json` prints when no
// record exists for the selected dispatch. It carries the record schema so a
// reader checks one schema string either way, and "record": false is what
// marks it; level_source is a plain layer name, since only the text output and
// decide's source= line add the no-record suffix.
func NoRecordJSON(level Level, levelSource Layer) ([]byte, error) {
	return json.MarshalIndent(noRecordDoc{
		Schema:      SchemaV1,
		Record:      false,
		Grant:       []grantDoc{},
		Level:       level.String(),
		LevelSource: string(levelSource),
	}, "", "  ")
}

// NoRecordText is what plain `niwa authority show` prints with no record: the
// "dispatch record: none" line, the no-flag level with its source marked, and
// an empty grant.
func NoRecordText(level Level, levelSource Layer) string {
	return fmt.Sprintf("dispatch record: none\nlevel: %s from %s%s\ngrant: none\n", level, levelSource, NoRecordSuffix)
}

// sourceText writes a grant source the way dispatch's resolution line does:
// "dispatch", and "role <name>" for the stored "role:<name>". Any other kind
// keeps its name with the separator spelled the same way.
func sourceText(s string) string {
	return strings.Replace(s, ":", " ", 1)
}

func grantText(authority string, sources []string) string {
	parts := make([]string, len(sources))
	for i, s := range sources {
		parts[i] = sourceText(s)
	}
	return fmt.Sprintf("%s (%s)", authority, strings.Join(parts, ", "))
}

// GrantListText writes a grant the way both `niwa authority show` and
// dispatch's resolution line do: each authority with its sources in
// parentheses, joined with ", ", or "none" for an empty grant. Both call it,
// so the two renderings can't drift.
func GrantListText(grant []GrantEntry) string {
	if len(grant) == 0 {
		return "none"
	}
	parts := make([]string, len(grant))
	for i, g := range grant {
		sources := make([]string, len(g.Sources))
		for j, s := range g.Sources {
			sources[j] = string(s)
		}
		parts[i] = grantText(string(g.Authority), sources)
	}
	return strings.Join(parts, ", ")
}

// Text is what plain `niwa authority show` prints for a record that exists.
// Every value in it came through ParseRecord, which refuses control characters
// and names outside their patterns, so nothing here can paint the terminal.
// Each grant entry's reason is on its own line after the grant line
// (ReasonLine), quoted with Go escaping.
//
// A grant entry this build can't hold is never printed on the grant line: it
// goes on its own "not recognised by this niwa" line, so a reader can't
// mistake it for something held. A record stored in a later schema version
// holds nothing, and says so on its first line.
//
// held is a "held now" line giving what the session holds under the policy
// as it stands (CurrentGrant's answer, rendered by the caller): the record
// alone can't say, since a removal scrubs role sources from its grant and a
// pass-on source holds only while a dispatcher still passes the authority
// on. For a changed record it is printed before the history; for any other
// it is printed after the parent and principal lines. An empty held leaves
// the line out, and the caller decides when to give one.
func (r Record) Text(held string) string {
	var b strings.Builder
	if r.NewerVersion != "" {
		fmt.Fprintf(&b, "dispatch record: newer version %s; grant none\n", r.NewerVersion)
		fmt.Fprintf(&b, "dispatch id: %s\n", r.DispatchID)
		return b.String()
	}
	b.WriteString("dispatch record: present\n")
	fmt.Fprintf(&b, "dispatch id: %s\n", r.DispatchID)
	fmt.Fprintf(&b, "level: %s from %s\n", r.Level, r.LevelSource)
	fmt.Fprintf(&b, "level ceiling: %s from %s\n", r.LevelCeiling, r.LevelCeilingSource)
	// Rendered as `niwa authority policy` renders it, so "none" only ever
	// names the source of a ceiling no layer declares.
	fmt.Fprintf(&b, "grant ceiling: %s from %s\n", listText(r.GrantCeiling), r.GrantCeilingSource)
	roles := "none"
	if len(r.Roles) > 0 {
		roles = strings.Join(r.Roles, ", ")
	}
	fmt.Fprintf(&b, "roles: %s\n", roles)
	fmt.Fprintf(&b, "grant: %s\n", GrantListText(r.Grant))
	b.WriteString(reasonLines(r.Grant))
	fmt.Fprintf(&b, "dispatch: %s\n", r.DispatchLine())
	fmt.Fprintf(&b, "tool servers: %s from %s\n", MCPServersText(r), r.MCPServersSource)
	if len(r.UnknownGrant) > 0 {
		parts := make([]string, len(r.UnknownGrant))
		for i, g := range r.UnknownGrant {
			parts[i] = grantText(g.Authority, g.Sources)
		}
		fmt.Fprintf(&b, "not recognised by this niwa, so not held: %s\n", strings.Join(parts, ", "))
	}
	parentSession := r.ParentSessionID
	if parentSession == "" {
		parentSession = "none"
	}
	fmt.Fprintf(&b, "parent session id: %s\n", parentSession)
	if r.ParentDispatchID == "" {
		b.WriteString("parent dispatch id: none\n")
	} else {
		fmt.Fprintf(&b, "parent dispatch id: %s (from %s)\n", r.ParentDispatchID, r.ParentDispatchSource)
	}
	// The advisory fields, as the lineage entry records them; a record
	// written before them, or holding a value this build can't read, says
	// unrecorded.
	sessionSource := r.ParentSessionSource
	if sessionSource == "" {
		sessionSource = "unrecorded"
	}
	fmt.Fprintf(&b, "parent session source: %s\n", sessionSource)
	if p := r.Principal; p == nil {
		b.WriteString("principal: unrecorded\n")
	} else {
		name := p.Name
		if name == "" {
			name = "none"
		}
		fmt.Fprintf(&b, "principal: %s, source %s, trust %s\n", name, p.Source, p.Trust)
	}
	// Only a record the root share applied to has the line, so a root
	// dispatch reads apart from a capped child.
	if rs := r.RootShare; rs != nil {
		grant := "none"
		if len(rs.Grant) > 0 {
			grant = strings.Join(rs.Grant, ", ")
		}
		fmt.Fprintf(&b, "root share: %s root share applied by %s (level %s, grant %s)\n", rs.Source, rs.AppliedBy, rs.Level, grant)
	}
	if r.Change == nil && held != "" {
		fmt.Fprintf(&b, "held now: %s\n", held)
	}
	b.WriteString(r.ChangeText(held))
	return b.String()
}

// MayPassOnText is the line `niwa authority show` prints for a session's
// live passable set, apart from its grant and its held-now line: the
// authorities it may pass on to the sessions it dispatches without holding
// them. It is "" for an empty set, which show leaves out.
func MayPassOnText(passable []Authority) string {
	if len(passable) == 0 {
		return ""
	}
	return "May pass on: " + joinAuthorities(passable) + "\n"
}

// ChangeText is the part of `niwa authority show` that only a changed record
// has, empty for a record nobody changed: the roles the session holds, what
// a change withheld, and the history, oldest first, one line per change
// naming when, who and what changed, with the dropped count when any entry
// was trimmed and the count of changes the session hasn't been told of.
// Every value came through ParseRecord's checks, and a reason is quoted.
func (r Record) ChangeText(held string) string {
	if r.ChangeUnreadable {
		return "changes: the record's change member can't be read by this niwa\n"
	}
	c := r.Change
	if c == nil {
		return ""
	}
	var b strings.Builder
	if held != "" {
		fmt.Fprintf(&b, "held now: %s\n", held)
	}
	fmt.Fprintf(&b, "roles held: %s\n", listOrNone(c.Roles))
	withheld := make([]string, len(c.Withheld))
	for i, a := range c.Withheld {
		withheld[i] = string(a)
	}
	fmt.Fprintf(&b, "withheld: %s\n", listOrNone(withheld))
	if d := c.Dispatched; d != nil {
		fmt.Fprintf(&b, "as dispatched: level %s from %s, roles %s, grant %s\n", d.Level, d.LevelSource, listOrNone(d.Roles), GrantListText(d.Grant))
	}
	b.WriteString("changes, oldest first:\n")
	if c.Dropped > 0 {
		fmt.Fprintf(&b, "  %d earlier change(s) dropped from the history\n", c.Dropped)
	}
	for _, e := range c.History {
		b.WriteString("  " + historyLine(e) + "\n")
	}
	if n := Pending(r); n > 0 {
		fmt.Fprintf(&b, "changes the session hasn't been told of: %d\n", n)
	}
	return b.String()
}

// historyLine is one history entry as show prints it: when, who, how the
// changer was placed, and what changed.
func historyLine(e HistoryEntry) string {
	if e.Unreadable {
		return "a change this niwa can't read"
	}
	who := "a person"
	if e.By.Kind == ActorSession {
		who = fmt.Sprintf("session %s (dispatch %s)", e.By.SessionID, e.By.DispatchID)
	}
	var parts []string
	if len(e.Added) > 0 {
		parts = append(parts, "added "+joinAuthorities(e.Added))
	}
	if len(e.Removed) > 0 {
		parts = append(parts, "removed "+joinAuthorities(e.Removed))
	}
	if e.Level != nil {
		parts = append(parts, fmt.Sprintf("level %s -> %s", e.Level.From, e.Level.To))
	}
	via := e.By.Via
	if e.By.Evidence != "" {
		via += " (" + e.By.Evidence + ")"
	}
	line := fmt.Sprintf("%s by %s via %s: %s", e.At.UTC().Format(time.RFC3339), who, via, strings.Join(parts, "; "))
	if e.Reason != "" {
		line += "; reason " + strconv.Quote(e.Reason)
	}
	return line
}

// DispatchText is the record's dispatch word as stored: allowed or
// withheld, or the unknown word a later niwa wrote (UnknownDispatch).
func (r Record) DispatchText() string {
	if r.UnknownDispatch != "" {
		return r.UnknownDispatch
	}
	return DispatchWord(r.MayDispatch)
}

// DispatchLine is the dispatch line `niwa authority show` and `niwa
// authority check` print, without its label: the word and its source, and
// for a word this build doesn't know, how it reads.
func (r Record) DispatchLine() string {
	line := fmt.Sprintf("%s from %s", r.DispatchText(), r.DispatchSource)
	if r.UnknownDispatch != "" {
		line += " (not known to this niwa, read as withheld)"
	}
	return line
}
