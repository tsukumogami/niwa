package cli

import (
	"os"

	"github.com/tsukumogami/niwa/internal/jobstate"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The orphan path's facts from niwa's own record (observe/orphan.go): a
// worker's parent, read from its dispatch lineage, and the sessions above
// the parent, each read through its Claude Code job entry. Nothing here runs
// a command or reads koto; that's the workspace's question-owner command
// (removalpass.AnswerGate).

// maxAncestorLevels is how far above a worker's parent the walk reads before
// it gives up and reads as a walk that couldn't finish.
const maxAncestorLevels = 32

// orphanFacts reads the orphan path's facts. read is the lineage store's
// read and presence the job entry's, so a test can replace both.
type orphanFacts struct {
	read     func(root, dispatchID string) (workspace.StoredLineageEntry, bool, error)
	presence func(sessionID string) observe.Presence
}

// newOrphanFacts reads the lineage under each marker's workspace root and job
// entries under jobsDir, owned by the current user, trusting the root as the
// removal read does: home is where the way to it starts.
func newOrphanFacts(home, jobsDir string) orphanFacts {
	uid := os.Getuid()
	closed := removal.ClosedOnTheWay(home, removal.GroupIsPrivate)
	return orphanFacts{
		read: workspace.ReadLineageEntry,
		presence: func(sessionID string) observe.Presence {
			return presenceOf(jobstate.ReadPresence(jobsDir, sessionID, uid, removal.GroupIsPrivate, closed))
		},
	}
}

// presenceOf maps the job store's reading onto the observer's.
func presenceOf(p jobstate.Presence) observe.Presence {
	switch p {
	case jobstate.PresencePresent:
		return observe.PresencePresent
	case jobstate.PresenceAbsent:
		return observe.PresenceAbsent
	}
	return observe.PresenceUnknown
}

// entry reads one dispatch's lineage entry. ok is false when it couldn't be
// read or is of a later version; found is false when there's none.
func (o orphanFacts) entry(root, dispatchID string) (e lineage.Entry, found, ok bool) {
	stored, found, err := o.read(root, dispatchID)
	switch {
	case err != nil:
		return lineage.Entry{}, true, false
	case !found:
		return lineage.Entry{}, false, true
	case stored.Parsed.LaterVersion:
		return lineage.Entry{}, true, false
	}
	return stored.Parsed.Entry, true, true
}

// parentEntry is the lineage entry of the dispatch that started m's
// session's parent, and the parent session's id. ok is false when m's own
// entry or the parent's couldn't be read, or is of a later version. The id is
// "" when the lineage names no parent niwa can check: no entry for m, a parent
// session link with no id or a source other than observed or keyed, a keyed
// one that carries another mapped session (the parent dispatch is then that
// instance's, not the linked session's), a parent dispatch with no entry, a
// parent that isn't a Claude session, or one whose entry names another
// session.
func (o orphanFacts) parentEntry(m observe.Marker) (parent lineage.Entry, id string, ok bool) {
	if m.WorkspaceRoot == "" || m.DispatchID == "" {
		return lineage.Entry{}, "", true
	}
	own, found, ok := o.entry(m.WorkspaceRoot, m.DispatchID)
	if !ok {
		return lineage.Entry{}, "", false
	}
	if !found {
		return lineage.Entry{}, "", true
	}
	link := own.ParentSession
	if link.ID == "" || (link.Source != lineage.SourceObserved && link.Source != lineage.SourceKeyed) || link.ContradictsInstance() || own.ParentDispatch.ID == "" {
		return lineage.Entry{}, "", true
	}
	p, found, readable := o.entry(m.WorkspaceRoot, own.ParentDispatch.ID)
	if !readable {
		return lineage.Entry{}, "", false
	}
	if !found || !removalpass.ObservedAgentMapping(p.Agent) || (p.SessionID != "" && p.SessionID != link.ID) {
		return lineage.Entry{}, "", true
	}
	return p, link.ID, true
}

// parent is Config.Parent.
func (o orphanFacts) parent(m observe.Marker) observe.ParentFacts {
	_, id, ok := o.parentEntry(m)
	if !ok {
		return observe.ParentFacts{}
	}
	if id == "" {
		return observe.ParentFacts{OK: true}
	}
	return observe.ParentFacts{OK: true, SessionID: id, Presence: o.presence(id)}
}

// ancestors is Config.Ancestors: the walk above m's parent, through each
// entry's parent session link and parent dispatch. Each level's session is
// read the same three ways as the parent's: a present entry stops the walk
// as live, an unknown one as can't tell, an absent one goes on up. A
// session whose dispatch entry records another agent can't be read and
// stops it as can't tell. The walk ends with nothing found at a link with no
// session id, at a root (no parent dispatch) once its session is read, or at
// a dispatch not on record once its session is read. An entry that can't be
// read, a cycle, more than maxAncestorLevels levels, or a parent that no
// longer reads as the one named stops it as can't tell.
func (o orphanFacts) ancestors(m observe.Marker, parent string) observe.AncestorFacts {
	cur, id, ok := o.parentEntry(m)
	if !ok || id == "" || id != parent {
		return observe.AncestorFacts{Unknown: observe.AncestorWalk}
	}
	visited := map[string]bool{cur.DispatchID: true}
	for level := 0; ; level++ {
		link := cur.ParentSession
		if link.ID == "" {
			return observe.AncestorFacts{}
		}
		if level >= maxAncestorLevels {
			return observe.AncestorFacts{Unknown: observe.AncestorWalk}
		}
		var next *lineage.Entry
		if d := cur.ParentDispatch.ID; d != "" {
			if visited[d] {
				return observe.AncestorFacts{Unknown: observe.AncestorWalk}
			}
			visited[d] = true
			e, found, readable := o.entry(m.WorkspaceRoot, d)
			if !readable {
				return observe.AncestorFacts{Unknown: observe.AncestorWalk}
			}
			if found {
				if !removalpass.ObservedAgentMapping(e.Agent) {
					return observe.AncestorFacts{Unknown: link.ID}
				}
				next = &e
			}
		}
		switch o.presence(link.ID) {
		case observe.PresencePresent:
			return observe.AncestorFacts{Live: link.ID}
		case observe.PresenceUnknown:
			return observe.AncestorFacts{Unknown: link.ID}
		}
		if next == nil {
			return observe.AncestorFacts{}
		}
		cur = *next
	}
}
