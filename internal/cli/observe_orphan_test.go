package cli

import (
	"errors"
	"fmt"
	"testing"

	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	orphanRoot     = "/ws"
	orphanWorkerD  = "d-worker"
	orphanParentD  = "d-parent"
	orphanGrandD   = "d-grand"
	orphanWorkerS  = "55555555-5555-4555-8555-555555555555"
	orphanParentS  = "66666666-6666-4666-8666-666666666666"
	orphanGrandS   = "77777777-7777-4777-8777-777777777777"
	orphanPersonS  = "88888888-8888-4888-8888-888888888888"
	orphanUnreadID = "d-unreadable"
)

// orphanStore is a fake lineage store and job store.
type orphanStore struct {
	entries  map[string]lineage.Entry
	later    map[string]bool
	broken   map[string]bool
	presence map[string]observe.Presence
	reads    int
}

func (s *orphanStore) facts() orphanFacts {
	return orphanFacts{
		read: func(root, id string) (workspace.StoredLineageEntry, bool, error) {
			s.reads++
			if root != orphanRoot {
				return workspace.StoredLineageEntry{}, false, nil
			}
			if s.broken[id] {
				return workspace.StoredLineageEntry{}, true, errors.New("unreadable")
			}
			if s.later[id] {
				return workspace.StoredLineageEntry{Parsed: lineage.Parsed{LaterVersion: true}}, true, nil
			}
			e, ok := s.entries[id]
			if !ok {
				return workspace.StoredLineageEntry{}, false, nil
			}
			return workspace.StoredLineageEntry{Parsed: lineage.Parsed{Entry: e}}, true, nil
		},
		presence: func(id string) observe.Presence {
			if p, ok := s.presence[id]; ok {
				return p
			}
			return observe.PresenceAbsent
		},
	}
}

// orphanEntry is a Claude dispatch entry dispatched from parentDispatch by
// parentSession through a link of source src.
func orphanEntry(dispatch, session, parentDispatch, parentSession, src string) lineage.Entry {
	return lineage.Entry{
		DispatchID:     dispatch,
		SessionID:      session,
		Agent:          "claude",
		ParentSession:  lineage.Link{ID: parentSession, Source: src},
		ParentDispatch: lineage.Link{ID: parentDispatch, Source: src},
	}
}

// orphanChain is a worker dispatched by a coordinator dispatched by a
// grandparent dispatched from a person's chat, every link observed.
func orphanChain() *orphanStore {
	return &orphanStore{
		entries: map[string]lineage.Entry{
			orphanWorkerD: orphanEntry(orphanWorkerD, orphanWorkerS, orphanParentD, orphanParentS, lineage.SourceObserved),
			orphanParentD: orphanEntry(orphanParentD, orphanParentS, orphanGrandD, orphanGrandS, lineage.SourceObserved),
			orphanGrandD:  orphanEntry(orphanGrandD, orphanGrandS, "", orphanPersonS, lineage.SourceKeyed),
		},
		presence: map[string]observe.Presence{},
	}
}

var orphanMarker = observe.Marker{SessionID: orphanWorkerS, DispatchID: orphanWorkerD, WorkspaceRoot: orphanRoot}

func TestOrphanParentSources(t *testing.T) {
	for _, c := range []struct {
		src    string
		parent bool
	}{
		{lineage.SourceObserved, true},
		{lineage.SourceKeyed, true},
		{lineage.SourceHanded, false},
		{lineage.SourceMapped, false},
		{lineage.SourceUnverified, false},
		{lineage.SourceStripped, false},
		{lineage.SourceNone, false},
		{"later-source", false},
	} {
		s := orphanChain()
		e := s.entries[orphanWorkerD]
		e.ParentSession.Source = c.src
		s.entries[orphanWorkerD] = e
		got := s.facts().parent(orphanMarker)
		if !got.OK || (got.SessionID != "") != c.parent {
			t.Errorf("source %s: parent = %+v, want a parent %v", c.src, got, c.parent)
		}
	}
}

// TestOrphanParentKeyedInAnotherInstance: a keyed session link that carries
// the instance's mapped session stands beside a parent dispatch that isn't
// the key's session's, so it names no parent niwa can check, whether or not
// that dispatch's entry holds a session id. A keyed link without one, from
// the workspace root, still does.
func TestOrphanParentKeyedInAnotherInstance(t *testing.T) {
	for _, c := range []struct {
		name, mapped, entrySession string
		parent                     bool
	}{
		{"another instance, its entry holds a session id", orphanGrandS, orphanGrandS, false},
		{"another instance, its entry holds none", orphanGrandS, "", false},
		{"the workspace root, the entry holds none", "", "", true},
	} {
		s := orphanChain()
		w, p := s.entries[orphanWorkerD], s.entries[orphanParentD]
		w.ParentSession = lineage.Link{ID: orphanParentS, Source: lineage.SourceKeyed, MappedSessionID: c.mapped}
		p.SessionID = c.entrySession
		s.entries[orphanWorkerD], s.entries[orphanParentD] = w, p
		if got := s.facts().parent(orphanMarker); !got.OK || (got.SessionID != "") != c.parent {
			t.Errorf("%s: parent = %+v, want a parent %v", c.name, got, c.parent)
		}
	}
}

func TestOrphanParentFacts(t *testing.T) {
	for _, c := range []struct {
		name string
		edit func(s *orphanStore)
		m    observe.Marker
		want observe.ParentFacts
	}{
		{"a gone parent", nil, orphanMarker, observe.ParentFacts{OK: true, SessionID: orphanParentS, Presence: observe.PresenceAbsent}},
		{"a live parent", func(s *orphanStore) { s.presence[orphanParentS] = observe.PresencePresent }, orphanMarker,
			observe.ParentFacts{OK: true, SessionID: orphanParentS, Presence: observe.PresencePresent}},
		{"an unreadable parent entry", func(s *orphanStore) { s.presence[orphanParentS] = observe.PresenceUnknown }, orphanMarker,
			observe.ParentFacts{OK: true, SessionID: orphanParentS, Presence: observe.PresenceUnknown}},
		{"the worker's lineage unreadable", func(s *orphanStore) { s.broken[orphanWorkerD] = true }, orphanMarker, observe.ParentFacts{}},
		{"the worker's lineage of a later version", func(s *orphanStore) { s.later[orphanWorkerD] = true }, orphanMarker, observe.ParentFacts{}},
		{"no lineage entry", func(s *orphanStore) { delete(s.entries, orphanWorkerD) }, orphanMarker, observe.ParentFacts{OK: true}},
		{"a marker with no dispatch", nil, observe.Marker{SessionID: orphanWorkerS, WorkspaceRoot: orphanRoot}, observe.ParentFacts{OK: true}},
		{"a parent dispatch not on record", func(s *orphanStore) { delete(s.entries, orphanParentD) }, orphanMarker, observe.ParentFacts{OK: true}},
		{"a parent dispatch that can't be read", func(s *orphanStore) { s.broken[orphanParentD] = true }, orphanMarker, observe.ParentFacts{}},
		{"a parent dispatch of a later version", func(s *orphanStore) { s.later[orphanParentD] = true }, orphanMarker, observe.ParentFacts{}},
		{"a Codex parent", func(s *orphanStore) {
			e := s.entries[orphanParentD]
			e.Agent = "codex"
			s.entries[orphanParentD] = e
		}, orphanMarker, observe.ParentFacts{OK: true}},
		{"a parent entry naming another session", func(s *orphanStore) {
			e := s.entries[orphanParentD]
			e.SessionID = orphanGrandS
			s.entries[orphanParentD] = e
		}, orphanMarker, observe.ParentFacts{OK: true}},
		{"no parent link", func(s *orphanStore) {
			e := s.entries[orphanWorkerD]
			e.ParentSession, e.ParentDispatch = lineage.Link{Source: lineage.SourceNone}, lineage.Link{Source: lineage.SourceNone}
			s.entries[orphanWorkerD] = e
		}, orphanMarker, observe.ParentFacts{OK: true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := orphanChain()
			s.broken, s.later = map[string]bool{}, map[string]bool{}
			if c.edit != nil {
				c.edit(s)
			}
			if got := s.facts().parent(c.m); got != c.want {
				t.Fatalf("parent = %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestOrphanAncestorWalk(t *testing.T) {
	for _, c := range []struct {
		name string
		edit func(s *orphanStore)
		want observe.AncestorFacts
	}{
		{"everything above is gone", nil, observe.AncestorFacts{}},
		{"a live grandparent", func(s *orphanStore) { s.presence[orphanGrandS] = observe.PresencePresent }, observe.AncestorFacts{Live: orphanGrandS}},
		{"a live person's chat at the root", func(s *orphanStore) { s.presence[orphanPersonS] = observe.PresencePresent }, observe.AncestorFacts{Live: orphanPersonS}},
		{"an unreadable grandparent", func(s *orphanStore) { s.presence[orphanGrandS] = observe.PresenceUnknown }, observe.AncestorFacts{Unknown: orphanGrandS}},
		{"a Codex grandparent", func(s *orphanStore) {
			e := s.entries[orphanGrandD]
			e.Agent = "codex"
			s.entries[orphanGrandD] = e
		}, observe.AncestorFacts{Unknown: orphanGrandS}},
		{"a grandparent entry that can't be read", func(s *orphanStore) { s.broken[orphanGrandD] = true }, observe.AncestorFacts{Unknown: observe.AncestorWalk}},
		{"a grandparent entry of a later version", func(s *orphanStore) { s.later[orphanGrandD] = true }, observe.AncestorFacts{Unknown: observe.AncestorWalk}},
		{"a grandparent dispatch not on record ends the walk", func(s *orphanStore) { delete(s.entries, orphanGrandD) }, observe.AncestorFacts{}},
		{"a link with no session id ends the walk", func(s *orphanStore) {
			e := s.entries[orphanGrandD]
			e.ParentSession = lineage.Link{Source: lineage.SourceStripped}
			s.entries[orphanGrandD] = e
			s.presence[orphanPersonS] = observe.PresencePresent
		}, observe.AncestorFacts{}},
		{"a cycle", func(s *orphanStore) {
			e := s.entries[orphanGrandD]
			e.ParentDispatch.ID = orphanParentD
			s.entries[orphanGrandD] = e
		}, observe.AncestorFacts{Unknown: observe.AncestorWalk}},
		{"the parent no longer the one named", func(s *orphanStore) {
			e := s.entries[orphanWorkerD]
			e.ParentSession.Source = lineage.SourceHanded
			s.entries[orphanWorkerD] = e
		}, observe.AncestorFacts{Unknown: observe.AncestorWalk}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := orphanChain()
			s.broken, s.later = map[string]bool{}, map[string]bool{}
			if c.edit != nil {
				c.edit(s)
			}
			if got := s.facts().ancestors(orphanMarker, orphanParentS); got != c.want {
				t.Fatalf("ancestors = %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestOrphanAncestorWalkStopsAtItsDepth(t *testing.T) {
	s := orphanChain()
	// A chain of gone dispatches longer than the walk reads.
	prev := orphanGrandD
	for i := range maxAncestorLevels + 5 {
		d := fmt.Sprintf("d-%02d", i)
		e := s.entries[prev]
		e.ParentDispatch.ID = d
		e.ParentSession.ID = fmt.Sprintf("99999999-9999-4999-8999-9999999999%02d", i)
		s.entries[prev] = e
		s.entries[d] = orphanEntry(d, e.ParentSession.ID, "", orphanPersonS, lineage.SourceObserved)
		prev = d
	}
	if got := s.facts().ancestors(orphanMarker, orphanParentS); got.Unknown != observe.AncestorWalk {
		t.Fatalf("ancestors = %+v, want a walk that couldn't finish", got)
	}
	if s.reads > maxAncestorLevels+4 {
		t.Fatalf("the walk read %d entries", s.reads)
	}
}
