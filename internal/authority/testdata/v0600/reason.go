package authority

import "strings"

// ReasonSource is where a grant entry's reason came from: one value per
// route a reason can be written through, or none.
type ReasonSource string

// The reason sources. Each grant entry of the record
// (niwa.authority.record/v1) and of the check answer
// (niwa.authority.check/v1) carries a reason and its reason_source:
//
//   - none: no reason was given for the authority. The reason is then empty,
//     and the authority is still held: a reason never widens or narrows a
//     grant.
//   - dispatch: the reason was given for the authority on the dispatch
//     itself. It is stored in the record at dispatch, like every other
//     dispatch fact.
//   - role: the reason is the one a role the entry came from gives for the
//     authority. It resolves live in the check, the way the role's grant
//     does, so a successor dispatched under the same role reads the role's
//     current reason with nothing carried.
//
// A reason is written through a role's reason key or niwa dispatch
// --grant-reason (see the reason seam, grantReasons, in
// internal/cli/dispatch_authority.go). Both are optional; an entry neither
// gives one for reads reason_source none with an empty reason. A record
// written before reasons existed, with no reason keys, reads the same way,
// and so does a stored source this build doesn't know.
const (
	ReasonNone     ReasonSource = "none"
	ReasonDispatch ReasonSource = "dispatch"
	ReasonRole     ReasonSource = "role"
)

// knownReasonSources are the sources a stored entry may carry with a
// reason. none carries no reason, so it isn't one of them.
var knownReasonSources = []ReasonSource{ReasonDispatch, ReasonRole}

// GrantReason is the one reason a grant entry carries and where it came
// from. The zero value is no reason: Source "" reads as ReasonNone.
type GrantReason struct {
	Text   string
	Source ReasonSource
}

// Given says the reason was given: it has text and a source other than
// none. Readers of a stored record map an unknown source to none first
// (storedReason), so a reason read from a record that is Given has a known
// source.
func (r GrantReason) Given() bool {
	return r.Text != "" && r.Source != "" && r.Source != ReasonNone
}

// SourceText is the reason's source as the documents write it: none for a
// reason that wasn't given.
func (r GrantReason) SourceText() string {
	if !r.Given() {
		return string(ReasonNone)
	}
	return string(r.Source)
}

// ReasonText is the reason as the documents write it: empty for a reason
// that wasn't given.
func (r GrantReason) ReasonText() string {
	if !r.Given() {
		return ""
	}
	return r.Text
}

// ReasonInputs are the reasons the routes offer for a dispatch's grant
// entries, before the precedence rule picks one per entry.
type ReasonInputs struct {
	// Dispatch maps an authority to the reason given for it on the dispatch
	// itself.
	Dispatch map[Authority]string
	// Roles maps a role name to the reason it gives for each authority it
	// grants.
	Roles map[string]map[Authority]string
}

// For is the one reason grant entry g carries, by the precedence rule: a
// reason given for its authority on the dispatch itself wins, then the
// first role in the entry's source order that gives one, and the result's
// source names whichever won. With neither, it is no reason (ReasonNone).
// The text is cleaned (CleanText) before it is compared, so a reason that
// cleans to nothing gives way to the next one, and the role reasons a check
// resolves live are cleaned the way a stored reason is.
func (in ReasonInputs) For(g GrantEntry) GrantReason {
	if r := cleanReason(GrantReason{Text: in.Dispatch[g.Authority], Source: ReasonDispatch}); r.Given() {
		return r
	}
	for _, s := range g.Sources {
		role, ok := strings.CutPrefix(string(s), "role:")
		if !ok {
			continue
		}
		if r := cleanReason(GrantReason{Text: in.Roles[role][g.Authority], Source: ReasonRole}); r.Given() {
			return r
		}
	}
	return GrantReason{}
}

// WithReasons returns a copy of grant with each entry's reason set from
// reasons, keyed by authority; an entry with no reason there has none. Each
// reason is cleaned (CleanText) before it is kept, so the record never stores
// a control or format character or a line break, and a reason that cleans to
// nothing is none.
func WithReasons(grant []GrantEntry, reasons map[Authority]GrantReason) []GrantEntry {
	out := make([]GrantEntry, len(grant))
	for i, g := range grant {
		g.Sources = append([]Source(nil), g.Sources...)
		g.Reason = cleanReason(reasons[g.Authority])
		out[i] = g
	}
	return out
}

// cleanReason is r with its text cleaned by the block's rule (CleanText),
// unquoted and unescaped, then normalised; quoting belongs to rendering.
func cleanReason(r GrantReason) GrantReason {
	r.Text = CleanText(r.Text)
	return normalReason(r)
}

// normalReason is r with a reason that wasn't given made the zero value, so
// no reason has exactly one form in memory.
func normalReason(r GrantReason) GrantReason {
	if !r.Given() {
		return GrantReason{}
	}
	return r
}

// storedReason reads an entry's stored reason and reason_source leniently:
// both are advisory and no gate reads them, so a missing key, a value of the
// wrong type, a source this build doesn't know, or a source with no reason
// reads as no reason, never as a malformed record. A stored reason is
// cleaned again the way WithReasons cleans one at write, so a format
// character (a bidirectional override, a tag character) a record was edited
// to hold is dropped before show or check prints it; a control character
// already reads as no reason (asString refuses it).
func storedReason(text, source string) GrantReason {
	for _, s := range knownReasonSources {
		if source == string(s) {
			return cleanReason(GrantReason{Text: text, Source: s})
		}
	}
	return GrantReason{}
}

// ReasonLine is the plain line `niwa authority show` and `niwa authority
// check` print for one grant entry's reason. The reason is quoted with Go
// escaping, so a control or format character in it is printed escaped and
// can't paint the terminal, and the line stays one line.
func ReasonLine(g GrantEntry) string {
	if !g.Reason.Given() {
		return "reason " + string(g.Authority) + ": not given (" + string(ReasonNone) + ")"
	}
	return "reason " + string(g.Authority) + ": " + quote(g.Reason.Text) + " (" + string(g.Reason.Source) + ")"
}

// reasonLines is one ReasonLine per grant entry, each ending in a newline,
// in grant order; "" for an empty grant.
func reasonLines(grant []GrantEntry) string {
	var b strings.Builder
	for _, g := range grant {
		b.WriteString(ReasonLine(g))
		b.WriteString("\n")
	}
	return b.String()
}
