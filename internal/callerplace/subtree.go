package callerplace

import (
	"fmt"
	"strings"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/linksource"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The dispatch subtree is built over dispatch ids, which survive a resume.
// Session ids don't: niwa resume re-keys a mapping to the session's new id
// while the sessions it dispatched still name the old one as their parent
// session. Each lineage entry names the dispatch that started its session's
// dispatcher as parent_dispatch, and that link is followed only when niwa
// verified it: source keyed or observed, or handed in the one case below. Any
// other link the dispatcher only claimed (handed, mapped, unverified), and a
// lineage entry that is missing, unreadable or of a later version, is never
// followed.
//
// A handed parent dispatch is followed when niwa verified the dispatching
// session by its caller key and that session's own mapping names the same
// dispatch (handedByKeyedSession): the anchor then only repeats what the key
// verified. Dispatch applies the same rule when it writes an entry and marks
// the link keyed (lineage.resolveParentDispatch), so only an entry from an
// older dispatch needs it here. Change the two together. No entry is
// rewritten.
//
// The links are read from every lineage entry in the store, not only from
// the entries of mapped sessions. A reap removes a session's mapping when it
// removes its unit, but nothing removes its lineage entry, so the walk goes
// through a dispatcher that has ended to the sessions it dispatched: they
// stay in the subtree of whoever dispatched it. Only a mapped session is
// ever in a subtree, since a session with no mapping has nothing to act on.
//
// One more link is followed: the one a launch record keeps when niwa placed
// the dispatching caller by its Claude Code session record
// (LaunchRecord.RecordParentDispatch). That caller is a manager dispatched
// before caller keys, which niwa stop, cleanup and retire already place by
// the same record, while its workers' lineage entries say stripped or none,
// or, from an older dispatch, mapped with the manager's own dispatch. It is
// followed only for a worker whose lineage entry is readable and names no
// other parent dispatch, whether or not the worker is still mapped, and only
// to a session whose mapping is
// dispatch-written and holds no caller key hash: a keyed session is placed by
// its key alone, so a record never links one. The trust limit is the
// session record's (see PlaceWithSessionRecord): a process running as the
// same user can write either file.

// Links is the verified parent-dispatch relation among one workspace's
// dispatched sessions, read once.
type Links struct {
	// dispatchOf is each mapped session's dispatch id.
	dispatchOf map[string]string
	// sessionsOf is each dispatch id's mapped sessions.
	sessionsOf map[string][]string
	// children is each dispatch id's directly dispatched dispatch ids, from
	// every lineage entry whether its session is mapped or not.
	children map[string][]string
	// named is each session id's sessions by the parent_session_id their
	// mappings claim, verified or not. Only NamedChildren reads it.
	named map[string][]string
	// linked is each session a followed link places under a dispatcher.
	// HasDispatcher reads it.
	linked map[string]bool
	// linkedDispatch is each dispatch id a followed link places under a
	// dispatcher, its session mapped or not. DispatchHasDispatcher reads it.
	linkedDispatch map[string]bool
}

// followedSource reports whether a parent link is followed on its source
// alone. A handed link isn't, and handedByKeyedSession covers the one that is
// followed anyway.
func followedSource(source string) bool {
	return source == linksource.Keyed || source == linksource.Observed
}

// handedByKeyedSession reports whether e's handed parent dispatch is the
// dispatch of the session whose caller key niwa matched when e was written:
// e's parent session is keyed, and the mapping filed under that session is
// its own, was written by dispatch with a caller key hash, and names the
// parent dispatch. The entry alone is never enough, and a mapping that is
// missing, can't be read or names another session is no match. A resumed
// session's mapping is filed under its new id, so its older workers don't
// match either.
//
// The mapping is read as it is now, not as it was when e was written. The
// rule relies on a session's mapping keeping the dispatch id dispatch gave
// it, and no known path changes one: resume writes the same id again. But
// two writes file a mapping under the session id the capture returned
// without checking for another dispatch's mapping there: dispatch's own in
// internal/cli/dispatch.go, and resume's after its capture
// (writeResumedMappingFunc in internal/cli/resume.go). See issue #1420. A
// change that lets a mapping's dispatch id change has to change this rule
// too.
func handedByKeyedSession(root string, e lineage.Entry) bool {
	if e.ParentDispatch.Source != linksource.Handed || e.ParentSession.Source != linksource.Keyed ||
		!authority.ValidDispatchID(e.ParentDispatch.ID) {
		return false
	}
	m, err := workspace.ReadSessionMapping(root, e.ParentSession.ID)
	return err == nil && m.SessionID == e.ParentSession.ID &&
		m.Origin == workspace.MappingOriginDispatch &&
		keyPattern.MatchString(m.CallerKeySHA256) &&
		m.DispatchID == e.ParentDispatch.ID
}

// ReadLinks reads root's session mappings and every lineage entry. An error
// means the mappings or the lineage store couldn't be listed; an entry that
// can't be read only drops its link.
func ReadLinks(root string) (Links, error) {
	mappings, err := workspace.ListSessionMappings(root)
	if err != nil {
		return Links{}, err
	}
	entries, err := workspace.ListLineageEntries(root)
	if err != nil {
		return Links{}, err
	}
	l := Links{dispatchOf: map[string]string{}, sessionsOf: map[string][]string{}, children: map[string][]string{}, named: map[string][]string{}, linked: map[string]bool{}}
	// linkedDispatch is each dispatch a followed link places under a
	// dispatcher.
	linkedDispatch := map[string]bool{}
	// unlinked is each readable entry whose parent link isn't followed, in
	// file-name order, with the parent dispatch it claims ("" for none): the
	// only dispatches a launch record's link may place. Its session need not
	// be mapped, so a record-linked worker that has ended still links the
	// sessions it dispatched.
	type candidate struct{ dispatch, claimed string }
	var unlinked []candidate
	for _, r := range entries {
		if r.Err != nil || r.Entry.Parsed.LaterVersion {
			continue
		}
		parent := r.Entry.Parsed.Entry.ParentDispatch
		if parent.ID == r.DispatchID {
			continue
		}
		if parent.ID != "" && !authority.ValidDispatchID(parent.ID) {
			continue
		}
		if parent.ID == "" || (!followedSource(parent.Source) && !handedByKeyedSession(root, r.Entry.Parsed.Entry)) {
			unlinked = append(unlinked, candidate{r.DispatchID, parent.ID})
			continue
		}
		linkedDispatch[r.DispatchID] = true
		l.children[parent.ID] = append(l.children[parent.ID], r.DispatchID)
	}
	// keyless maps each dispatch id a dispatch-written mapping with no caller
	// key hash names to that mapping's session: the only sessions a launch
	// record's link may name. cli.launchRecordParentDispatch applies the same
	// rule when dispatch writes the link; change the two together.
	keyless := map[string]string{}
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
		l.sessionsOf[m.DispatchID] = append(l.sessionsOf[m.DispatchID], m.SessionID)
		if m.Origin == workspace.MappingOriginDispatch && m.CallerKeySHA256 == "" {
			keyless[m.DispatchID] = m.SessionID
		}
	}
	for _, c := range unlinked {
		rec, err := workspace.ReadLaunchRecordChecked(root, c.dispatch)
		if err != nil {
			continue
		}
		p := rec.RecordParentDispatch
		// The record's placement must name the session whose mapping holds
		// the dispatch it links to, as dispatch wrote them together, and the
		// entry must name no other parent: an unfollowed link naming the same
		// dispatch (a mapped link an older dispatch wrote from the manager's
		// own mapping) only repeats it.
		parentSession, ok := keyless[p]
		if p == "" || p == c.dispatch || !ok || (c.claimed != "" && c.claimed != p) || rec.Attribution == nil ||
			rec.Attribution.Session != parentSession ||
			!strings.HasPrefix(rec.Attribution.Evidence, EvidenceSessionRecordPrefix) {
			continue
		}
		linkedDispatch[c.dispatch] = true
		l.children[p] = append(l.children[p], c.dispatch)
	}
	l.linkedDispatch = linkedDispatch
	for d := range linkedDispatch {
		for _, s := range l.sessionsOf[d] {
			l.linked[s] = true
		}
	}
	return l, nil
}

// childDispatches is the dispatch ids d dispatched directly, d itself left
// out.
func (l Links) childDispatches(d string) []string {
	var out []string
	for _, c := range l.children[d] {
		if c != d {
			out = append(out, c)
		}
	}
	return out
}

// HasDispatcher reports whether a followed link places session under the
// session that dispatched it. A session with none (one a person started, or
// one dispatched before niwa recorded a keyless dispatcher) is in no
// session's subtree but its own.
func (l Links) HasDispatcher(session string) bool {
	return l.linked[session]
}

// DispatchHasDispatcher is HasDispatcher for a dispatch id, whose session
// need not be mapped any more: a worker that ended and was reaped keeps the
// lineage entry that links it.
func (l Links) DispatchHasDispatcher(dispatch string) bool {
	return l.linkedDispatch[dispatch]
}

// Children is the mapped sessions session dispatched directly, through a
// followed link. None for a session with no mapping or no dispatch id.
func (l Links) Children(session string) []string {
	d, ok := l.dispatchOf[session]
	if !ok {
		return nil
	}
	var out []string
	for _, c := range l.childDispatches(d) {
		for _, s := range l.sessionsOf[c] {
			if s != session {
				out = append(out, s)
			}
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
// so on, through followed links only, and through a dispatcher that has
// ended: the walk is over dispatch ids, and only the sessions still mapped
// are in the result.
func Subtree(root, session string) (map[string]bool, error) {
	l, err := ReadLinks(root)
	if err != nil {
		return nil, fmt.Errorf("the session mappings or lineage entries can't be read, so niwa can't tell which sessions %s dispatched (%v)", session, err)
	}
	return l.Subtree(session), nil
}

// Subtree is Subtree over links already read.
func (l Links) Subtree(session string) map[string]bool {
	out := map[string]bool{session: true}
	d, ok := l.dispatchOf[session]
	if !ok {
		return out
	}
	for c := range l.SubtreeDispatches(session) {
		if c == d {
			continue
		}
		for _, s := range l.sessionsOf[c] {
			out[s] = true
		}
	}
	return out
}

// SubtreeDispatches is the dispatch ids in session's dispatch subtree: its
// own and every dispatch a followed link places below it, whether or not
// that dispatch's session is still mapped. A worker that ended and was
// reaped keeps its lineage entry, so its dispatch is still here when its
// session is gone from Subtree. A session with no mapped dispatch has none.
func (l Links) SubtreeDispatches(session string) map[string]bool {
	d, ok := l.dispatchOf[session]
	if !ok {
		return map[string]bool{}
	}
	// seen guards the walk against a loop the entries describe: each is
	// written by any process of the same user.
	seen := map[string]bool{d: true}
	queue := []string{d}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, c := range l.childDispatches(cur) {
			if seen[c] {
				continue
			}
			seen[c] = true
			queue = append(queue, c)
		}
	}
	return seen
}
