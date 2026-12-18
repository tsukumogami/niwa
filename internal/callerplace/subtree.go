package callerplace

import (
	"fmt"
	"strings"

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
//
// One more link is followed: the one a launch record keeps when niwa placed
// the dispatching caller by its Claude Code session record
// (LaunchRecord.RecordParentDispatch). That caller is a manager dispatched
// before caller keys, which niwa stop, cleanup and retire already place by
// the same record, while its workers' lineage entries say stripped or none.
// It is followed only for a worker whose lineage entry is readable and names
// no other parent dispatch, and only to a session whose mapping is
// dispatch-written and holds no caller key hash: a keyed session is placed by
// its key alone, so a record never links one. The trust limit is the
// session record's (see PlaceWithSessionRecord): a process running as the
// same user can write either file.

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
	// linked is each session a followed link places under a dispatcher.
	// HasDispatcher reads it.
	linked map[string]bool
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
	l := Links{dispatchOf: map[string]string{}, children: map[string][]string{}, named: map[string][]string{}, linked: map[string]bool{}}
	// keyless maps each dispatch id a dispatch-written mapping with no caller
	// key hash names to that mapping's session: the only sessions a launch
	// record's link may name. cli.launchRecordParentDispatch applies the same
	// rule when dispatch writes the link; change the two together.
	keyless := map[string]string{}
	// unlinked is each mapping whose lineage entry is readable and names no
	// parent dispatch, in mapping order: the only workers a launch record's
	// link may place.
	var unlinked []workspace.SessionMapping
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
		if m.Origin == workspace.MappingOriginDispatch && m.CallerKeySHA256 == "" {
			keyless[m.DispatchID] = m.SessionID
		}
		stored, found, err := workspace.ReadLineageEntry(root, m.DispatchID)
		if err != nil || !found || stored.Parsed.LaterVersion {
			continue
		}
		parent := stored.Parsed.Entry.ParentDispatch
		if parent.ID == "" {
			unlinked = append(unlinked, m)
			continue
		}
		if !followedSource(parent.Source) || !authority.ValidDispatchID(parent.ID) || parent.ID == m.DispatchID {
			continue
		}
		l.children[parent.ID] = append(l.children[parent.ID], m.SessionID)
		l.linked[m.SessionID] = true
	}
	for _, m := range unlinked {
		rec, err := workspace.ReadLaunchRecordChecked(root, m.DispatchID)
		if err != nil {
			continue
		}
		p := rec.RecordParentDispatch
		// The record's placement must name the session whose mapping holds
		// the dispatch it links to, as dispatch wrote them together.
		parentSession, ok := keyless[p]
		if p == "" || p == m.DispatchID || !ok || rec.Attribution == nil ||
			rec.Attribution.Session != parentSession ||
			!strings.HasPrefix(rec.Attribution.Evidence, EvidenceSessionRecordPrefix) {
			continue
		}
		l.children[p] = append(l.children[p], m.SessionID)
		l.linked[m.SessionID] = true
	}
	return l, nil
}

// HasDispatcher reports whether a followed link places session under the
// session that dispatched it. A session with none (one a person started, or
// one dispatched before niwa recorded a keyless dispatcher) is in no
// session's subtree but its own.
func (l Links) HasDispatcher(session string) bool {
	return l.linked[session]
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
