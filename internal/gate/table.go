package gate

import (
	"github.com/tsukumogami/niwa/internal/authority"
)

// column is one of the verdict table's three columns. An operation's column
// follows the authority it maps to, not its kind, so a script listed under
// merge-pr is judged as a merge.
type column int

const (
	colMerge column = iota
	colClose
	colRelease
)

// columnFor picks the column for an authority. An authority this niwa
// doesn't know takes the merge column, the strictest.
func columnFor(a authority.Authority) column {
	switch a {
	case authority.CloseIssue:
		return colClose
	case authority.CutRelease:
		return colRelease
	}
	return colMerge
}

// The table's cells, by column: merge, close, release.
var (
	cellNotHeld    = [3]severity{sevDeny, sevDeny, sevAsk}
	cellDispatcher = [3]severity{sevDeny, sevDeny, sevDeny}
	cellPerson     = [3]severity{sevDeny, sevAsk, sevAsk}
	cellExclusion  = [3]severity{sevDeny, sevAsk, sevAsk}
	cellUnusable   = [3]severity{sevDeny, sevAsk, sevAsk}
)

// authorityCell decides an operation mapped to authority a for a session
// that is bound or record-unusable (s is never sessNotDispatched here). For
// a bound session the checks run in the table's order: not held, decider
// dispatcher, decider person, author exclusion on, then allow. what names
// the thing decided (an operation kind, or "command <rule>") in the
// not-held reason.
func authorityCell(a authority.Authority, b Binding, s session, fromMarker bool, what string) (severity, string) {
	col := columnFor(a)
	if s != sessBound {
		return cellUnusable[col], unusableReason(b.Reason, fromMarker)
	}
	if !holds(b.Held, a) {
		return cellNotHeld[col], notHeldReason(b.Held, a, what)
	}
	pt, ok := b.Points[a]
	if !ok {
		// A bound answer without the point asked for: nothing says who
		// settles it, so nobody here may.
		return sevDeny, noPointReason(b.Level, a)
	}
	switch pt.Decider {
	case authority.Dispatcher.String():
		return cellDispatcher[col], settledReason(b.Level, a, authority.Dispatcher.String())
	case authority.Person.String():
		return cellPerson[col], settledReason(b.Level, a, authority.Person.String())
	case authority.Session.String():
		// The session decides: the author-exclusion switch below picks
		// the cell.
	default:
		return sevDeny, noPointReason(b.Level, a)
	}
	switch pt.AuthorExclusion {
	case "off":
		return sevNone, ""
	case "on":
		return cellExclusion[col], exclusionReason(a)
	}
	return sevDeny, noPointReason(b.Level, a)
}

func holds(held []authority.Authority, a authority.Authority) bool {
	for _, h := range held {
		if h == a {
			return true
		}
	}
	return false
}
