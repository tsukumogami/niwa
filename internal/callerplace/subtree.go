package callerplace

import (
	"fmt"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/linksource"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The dispatch subtree is built over dispatch ids, which survive a resume.
// Session ids don't: niwa resume re-keys a mapping to the session's new id
// while the sessions it dispatched still name the old one as their parent
// session. Each mapping's lineage entry names the dispatch that started its
// session's dispatcher as parent_dispatch, and that link is followed only
// when niwa verified it: source keyed or observed. A link the dispatcher
// only claimed (handed, mapped, unverified), and a lineage entry that is
// missing, unreadable or of a later version, is never followed.

// Links is the verified parent-dispatch relation among one workspace's
// dispatched sessions, read once.
type Links struct {
	// dispatchOf is each mapped session's dispatch id.
	dispatchOf map[string]string
	// children is each dispatch id's directly dispatched sessions.
	children map[string][]string
	// named is each session id's sessions by the parent_session_id their
	// mappings claim, verified or not. Only NamedChildren reads it.
	named map[string][]string
}

// followedSource reports whether a parent link with this source is followed.
func followedSource(source string) bool {
	return source == linksource.Keyed || source == linksource.Observed
}

// ReadLinks reads root's session mappings and the lineage entry of each. An
// error means the mappings couldn't be listed; an entry that can't be read
// only drops its link.
func ReadLinks(root string) (Links, error) {
	mappings, err := workspace.ListSessionMappings(root)
	if err != nil {
		return Links{}, err
	}
	l := Links{dispatchOf: map[string]string{}, children: map[string][]string{}, named: map[string][]string{}}
	for _, m := range mappings {
		// Mapping files are writable by any process of the same user, so each
		// id is checked before it is used.
		if !workspace.ValidSessionID(m.SessionID) {
			continue
		}
		if authority.ValidSessionID(m.ParentSessionID) && m.ParentSessionID != m.SessionID {
			l.named[m.ParentSessionID] = append(l.named[m.ParentSessionID], m.SessionID)
		}
		if !authority.ValidDispatchID(m.DispatchID) {
			continue
		}
		l.dispatchOf[m.SessionID] = m.DispatchID
		stored, found, err := workspace.ReadLineageEntry(root, m.DispatchID)
		if err != nil || !found || stored.Parsed.LaterVersion {
			continue
		}
		parent := stored.Parsed.Entry.ParentDispatch
		if !followedSource(parent.Source) || !authority.ValidDispatchID(parent.ID) || parent.ID == m.DispatchID {
			continue
		}
		l.children[parent.ID] = append(l.children[parent.ID], m.SessionID)
	}
	return l, nil
}

// Children is the sessions session dispatched directly, through a followed
// link. None for a session with no mapping or no dispatch id.
func (l Links) Children(session string) []string {
	d, ok := l.dispatchOf[session]
	if !ok {
		return nil
	}
	var out []string
	for _, c := range l.children[d] {
		if c != session {
			out = append(out, c)
		}
	}
	return out
}

// NamedChildren is every session session may have dispatched directly: the
// verified Children, plus each mapping whose parent_session_id names session,
// however its lineage link reads. It is for refusals, where a missed child is
// the harm: a session holding while a child it dispatched still runs strands
// that child, so a link niwa didn't verify must still count. It never grants
// anything; Subtree, which decides what a caller may act on, follows verified
// links only.
func (l Links) NamedChildren(session string) []string {
	seen := map[string]bool{session: true}
	var out []string
	for _, c := range append(l.Children(session), l.named[session]...) {
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out
}

// Subtree is every session in the dispatch subtree under session, session
// itself included: the sessions it dispatched, the ones they dispatched, and
// so on, through followed links only.
func Subtree(root, session string) (map[string]bool, error) {
	l, err := ReadLinks(root)
	if err != nil {
		return nil, fmt.Errorf("the session mappings can't be read, so niwa can't tell which sessions %s dispatched (%v)", session, err)
	}
	return l.Subtree(session), nil
}

// Subtree is Subtree over links already read.
func (l Links) Subtree(session string) map[string]bool {
	out := map[string]bool{session: true}
	queue := []string{session}
	for len(queue) > 0 {
		s := queue[0]
		queue = queue[1:]
		for _, c := range l.Children(s) {
			if !out[c] {
				out[c] = true
				queue = append(queue, c)
			}
		}
	}
	return out
}
