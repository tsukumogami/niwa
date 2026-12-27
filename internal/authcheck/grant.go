package authcheck

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// GrantResolver reads what a dispatch holds now, under one policy, rather
// than the list dispatch froze into its record. `niwa authority check`
// answers with it and the never-wider check caps a child by it, so a role or
// ceiling change reaches both the same way.
//
// A dispatch holds authority.CurrentGrant of its record, capped by what its
// dispatchers hold now, each resolved the same way. The dispatchers are found
// through the lineage store, which outlives instances. A dispatcher whose
// instance directory is gone is resolved from the copy of its record dispatch
// kept at the workspace root; with no copy (a dispatch an older niwa made) it
// is passed over to its own dispatchers, since it can't act any more and
// nothing says what it held. Anything else that keeps the dispatchers from
// being established or read caps the dispatch at what its record alone holds
// instead (authority.RecordedHeld: the stored grant, plus a changed record's
// roles, minus what a change withheld), so a failed lookup can narrow the
// answer but never widen it.
//
// A dispatcher's share for its child also carries what it may pass on,
// held or not (ChildShare), which CurrentGrant counts only for grant
// entries marked with a pass-on source; what the dispatcher itself holds
// (Held) never includes it.
//
// The caps it builds carry Held, PassOn and Derived, for CurrentGrant, and no Level: they
// aren't for CapByDispatcher, which would hold a child to strict under one.
type GrantResolver struct {
	Root   string
	Policy authority.Policy
	// Session looks up a session's mapping, for a caller that has read them
	// already: an error matching fs.ErrNotExist when there is none, and any
	// other error when it can't be read. nil reads it from the store.
	Session func(sessionID string) (workspace.SessionMapping, error)
}

func (r GrantResolver) session(sessionID string) (workspace.SessionMapping, error) {
	if r.Session != nil {
		return r.Session(sessionID)
	}
	return workspace.ReadSessionMappingOrNone(r.Root, sessionID)
}

// Grant is what rec's dispatch holds now.
func (r GrantResolver) Grant(rec authority.Record) []authority.GrantEntry {
	return r.resolve(rec, map[string]bool{})
}

func (r GrantResolver) resolve(rec authority.Record, seen map[string]bool) []authority.GrantEntry {
	cap, ok := r.DispatchersCap(rec.DispatchID, &rec, seen)
	if !ok {
		cap = &authority.DispatcherCap{DispatchID: rec.DispatchID, Held: authority.RecordedHeld(r.Policy, rec)}
	}
	return authority.CurrentGrant(r.Policy, rec, cap)
}

// DispatchersCap is the most dispatch id may hold because of who dispatched
// it: what its dispatchers hold now, nil when it has none. rec is its record,
// nil when its instance is gone. ok is false when the dispatchers can't be
// established or one of them can't be read, when the walk meets a dispatch it
// has already passed on this path, or when it runs past the lineage walk's
// limit.
func (r GrantResolver) DispatchersCap(id string, rec *authority.Record, seen map[string]bool) (*authority.DispatcherCap, bool) {
	if seen[id] || len(seen) >= lineage.MaxWalkLevels {
		return nil, false
	}
	// Each path up the lineage keeps its own set, so two dispatchers sharing
	// an ancestor aren't read as a cycle.
	path := make(map[string]bool, len(seen)+1)
	for k := range seen {
		path[k] = true
	}
	path[id] = true

	entry, ok := ReadLineage(r.Root, id)
	if !ok || entry.DispatchID != id {
		return nil, false
	}
	ids, ok := r.DispatchersOf(entry, rec)
	if !ok {
		return nil, false
	}
	var cap *authority.DispatcherCap
	for _, d := range ids {
		share, ok := r.ChildShare(d, path)
		if !ok {
			return nil, false
		}
		// What a dispatcher may pass on counts only for a child whose
		// root-copy parent link and lineage entry both name it: the instance
		// copy is the session's to edit, so it can't attach a session to a
		// carrier.
		if share != nil && len(share.PassOn) > 0 && !r.parentLinkNames(id, entry, d) {
			share.PassOn = nil
		}
		cap = intersectCaps(cap, share)
	}
	return cap, true
}

// parentLinkNames reports whether dispatch id's workspace-root copy and its
// lineage entry both name d as its parent dispatch. A pass-on right reaches
// only a child d really dispatched: a record copy inside an instance can be
// rewritten by the session it holds, so a session must not be able to name
// a carrier as its parent and take the carrier's right through it.
func (r GrantResolver) parentLinkNames(id string, entry lineage.Entry, d string) bool {
	if entry.ParentDispatch.ID != d {
		return false
	}
	rec, present, err := workspace.ReadAuthorityCopy(r.Root, id)
	return err == nil && present && rec.DispatchID == id && rec.ParentDispatchID == d
}

// ChildShare is the most a child of dispatch id may hold now: what id holds
// (Held, as Held reads it, with Derived the part it holds only through
// pass-on sources), and what it may pass on (PassOn, its live passable set).
// PassOn keeps an authority id also holds: a child's pass-on:dispatcher
// entry rests on the right alone, so id coming to hold the authority too
// must not take the entry away. (RecordShare leaves such an authority out of
// PassOn: it caps only a new dispatch, whose grant is marked from Held first.)
// Callers that bound what a session itself holds read Held; callers that cap
// a child read ChildShare.
func (r GrantResolver) ChildShare(id string, seen map[string]bool) (*authority.DispatcherCap, bool) {
	cap, ok := r.Held(id, seen)
	if !ok || cap == nil {
		return cap, ok
	}
	share := *cap
	share.PassOn = r.Passable(id, seen)
	return &share, true
}

// Passable is what dispatch id may pass on now, whether or not it holds it:
// the pass_on member of its workspace-root copy, never the instance copy, which
// the session can edit; kept inside the current grant ceiling and inside
// what id's own dispatchers hold now, or the root share when it has none.
// It is empty when the copy can't be read, names another dispatch or is of
// a later version, when id's dispatchers can't be established or read, and
// once id's instance is gone: a retired carrier passes nothing on.
func (r GrantResolver) Passable(id string, seen map[string]bool) []authority.Authority {
	rec, present, err := workspace.ReadAuthorityCopy(r.Root, id)
	if err != nil || !present || rec.DispatchID != id || rec.NewerVersion != "" || len(rec.PassOn) == 0 {
		return nil
	}
	entry, ok := ReadLineage(r.Root, id)
	if !ok || entry.DispatchID != id || entry.Instance == "." || entry.Instance == ".." || filepath.Base(entry.Instance) != entry.Instance {
		return nil
	}
	if _, err := os.Lstat(filepath.Join(r.Root, entry.Instance)); err != nil {
		return nil
	}
	bound := map[authority.Authority]bool{}
	for _, a := range authority.EffectivePolicy(r.Policy).GrantCeiling {
		bound[a] = true
	}
	ids, ok := r.DispatchersOf(entry, &rec)
	if !ok {
		return nil
	}
	path := make(map[string]bool, len(seen)+1)
	for k := range seen {
		path[k] = true
	}
	path[id] = true
	var allowed []authority.Authority
	if len(ids) == 0 {
		allowed = authority.EffectiveRootShare(r.Policy).Grant
	} else {
		var cap *authority.DispatcherCap
		for _, d := range ids {
			// A dispatcher whose share can't be read (no record, no copy,
			// no dispatchers of its own) bounds the right to nothing.
			held, ok := r.Held(d, path)
			if !ok || held == nil {
				return nil
			}
			cap = intersectCaps(cap, &authority.DispatcherCap{Held: held.Held})
		}
		allowed = cap.Held
	}
	inAllowed := map[authority.Authority]bool{}
	for _, a := range allowed {
		inAllowed[a] = true
	}
	var out []authority.Authority
	for _, a := range authority.PassOnAuthorities(rec.PassOn) {
		if bound[a] && inAllowed[a] {
			out = append(out, a)
		}
	}
	return out
}

// RecordShare is the share of the dispatch rec records, for its child: what
// it holds now and the part it holds only through pass-on sources, what it
// may pass on without holding (from its workspace-root copy, see
// GrantResolver.Passable), and its level.
func (r GrantResolver) RecordShare(rec authority.Record) *authority.DispatcherCap {
	grant := r.Grant(rec)
	cap := &authority.DispatcherCap{DispatchID: rec.DispatchID, Held: authority.HeldAuthorities(grant), Derived: authority.DerivedAuthorities(grant), Level: authority.CapLevel(rec.Level)}
	inHeld := map[authority.Authority]bool{}
	for _, a := range cap.Held {
		inHeld[a] = true
	}
	for _, a := range r.Passable(rec.DispatchID, map[string]bool{}) {
		if !inHeld[a] {
			cap.PassOn = append(cap.PassOn, a)
		}
	}
	return cap
}

// Held is the most a child of dispatch id may hold now: its current grant,
// from the copy of its record at the workspace root, never the instance
// copy its session can reach; and what its own dispatchers allow when the
// instance is gone with no copy.
func (r GrantResolver) Held(id string, seen map[string]bool) (*authority.DispatcherCap, bool) {
	entry, ok := ReadLineage(r.Root, id)
	if !ok || entry.DispatchID != id || entry.Instance == "." || entry.Instance == ".." || filepath.Base(entry.Instance) != entry.Instance {
		return nil, false
	}
	rec, present, err := workspace.ReadAuthorityCopy(r.Root, id)
	if err == nil && !present {
		// No root copy: a dispatch an older niwa made. While its instance
		// exists its record there is within its session's reach, so it
		// holds nothing; once the instance is gone it is passed over to its
		// own dispatchers, and what they may pass on never
		// reaches past it, so it is no longer passable.
		if _, lerr := os.Lstat(filepath.Join(r.Root, entry.Instance)); !errors.Is(lerr, fs.ErrNotExist) {
			return nil, false
		}
		cap, ok := r.DispatchersCap(id, nil, seen)
		if ok && cap != nil {
			over := *cap
			over.PassOn = nil
			cap = &over
		}
		return cap, ok
	}
	if err != nil || !present || rec.DispatchID != id {
		return nil, false
	}
	grant := r.resolve(rec, seen)
	return &authority.DispatcherCap{DispatchID: id, Held: authority.HeldAuthorities(grant), Derived: authority.DerivedAuthorities(grant)}, true
}

// DispatchersOf names the dispatches that capped entry's dispatch when it
// was dispatched, the way dispatcherCap in internal/cli found them: the parent dispatch (the
// record's parent link, or the dispatch the calling session's mapping named
// at the workspace root, mapped or keyed), and the dispatch a handed or
// keyed calling session's own mapping names, unless the link contradicts the
// instance the dispatch ran in (callerSessionLink). rec is the dispatch's
// record, nil when its instance is gone; a record and an entry that disagree
// establish nothing.
//
// A dispatch made inside an instance with no record has no parent dispatch
// on record, but that instance's dispatch, if it had one, capped it at
// nothing; the calling session's link is the trace it leaves, observed or
// contradicting that instance (unverified, or keyed with the instance's
// mapped session), and it establishes nothing either.
func (r GrantResolver) DispatchersOf(entry lineage.Entry, rec *authority.Record) ([]string, bool) {
	parent := entry.ParentDispatch
	if rec != nil {
		recorded := rec.ParentDispatchID
		if recorded != "" && parent.ID != recorded {
			return nil, false
		}
		if recorded == "" && parent.ID != "" && !rootMappedLink(parent.Source) {
			return nil, false
		}
	}
	var ids []string
	switch {
	case parent.ID != "":
		if !authority.ValidDispatchID(parent.ID) {
			return nil, false
		}
		ids = append(ids, parent.ID)
	case entry.ParentSession.Source == lineage.SourceObserved, entry.ParentSession.ContradictsInstance():
		return nil, false
	}
	if callerSessionLink(entry.ParentSession) && workspace.ValidSessionID(entry.ParentSession.ID) {
		m, err := r.session(entry.ParentSession.ID)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			// The session's mapping is gone with its instance, or it never
			// had one; either way it caps nothing now.
		case err != nil:
			return nil, false
		case m.Origin == workspace.MappingOriginDispatch && authority.ValidDispatchID(m.DispatchID) && (len(ids) == 0 || ids[0] != m.DispatchID):
			ids = append(ids, m.DispatchID)
		}
	}
	return ids, true
}

// rootMappedLink reports whether a parent dispatch source is one a dispatch
// gets from the calling session's mapping at the workspace root: mapped, or
// keyed when a caller key bound that session. Both name the same dispatch the
// same way, so they cap alike. A mapped link's record names no parent; a
// keyed one's does, except in a record written before the record learned
// keyed, which is why an empty record parent is still accepted for either.
func rootMappedLink(source string) bool {
	return source == lineage.SourceMapped || source == lineage.SourceKeyed
}

// callerSessionLink reports whether link is a parent session link whose
// session's own dispatch DispatchersOf names beside the parent dispatch:
// handed, or keyed when a caller key bound the session at the workspace root.
// Both cap alike. A keyed link from inside another session's instance isn't
// one, and neither was the unverified link such a dispatch used to record: a
// later check caps the child by the instance's dispatch alone, so naming the
// caller there leaves the cap as it was.
func callerSessionLink(link lineage.Link) bool {
	return !link.ContradictsInstance() && (link.Source == lineage.SourceHanded || link.Source == lineage.SourceKeyed)
}

// intersectCaps is the narrower of two caps: nil is no cap, and with both a
// child may hold only what both allow, combined by authority.CombineShares,
// so one dispatcher holding an authority and another passing it on together
// allow it as passed.
func intersectCaps(a, b *authority.DispatcherCap) *authority.DispatcherCap {
	switch {
	case a == nil:
		return b
	case b == nil:
		return a
	}
	held, passOn, derived := authority.CombineShares(*a, *b)
	return &authority.DispatcherCap{DispatchID: a.DispatchID, Held: held, PassOn: passOn, Derived: derived}
}

// levelOf is the level dispatch id's record holds: the workspace root's copy,
// never the instance copy its session can reach. A record that has no root
// copy, can't be read, names another dispatch or is of a later version is
// held to strict, the level counterpart of holding none.
func (r GrantResolver) levelOf(id string) authority.Level {
	rec, present, err := workspace.ReadAuthorityCopy(r.Root, id)
	if err != nil || !present || rec.DispatchID != id || rec.NewerVersion != "" {
		return authority.Strict
	}
	return rec.Level
}

// ChangerShare is what the dispatcher session making a change to target
// allows it: its live grant, read the way the never-wider check reads a
// dispatcher's, what it may pass on to target, and its recorded level. What
// it passes on counts only when target's root-copy parent link and lineage
// entry both name it (parentLinkNames), as on the lineage walk. A dispatch
// whose grant can't be read holds none, at strict.
func (r GrantResolver) ChangerShare(sessionID, dispatchID string, target authority.Record) authority.ShareBound {
	who := fmt.Sprintf("the changing session %s (dispatch %s)", sessionID, dispatchID)
	cap, ok := r.ChildShare(dispatchID, map[string]bool{})
	if !ok || cap == nil {
		return authority.ShareBound{Held: []authority.Authority{}, Level: authority.Strict, Who: who + ", whose grant niwa can't read, so it holds none"}
	}
	share := authority.ShareBound{Held: cap.Held, Derived: cap.Derived, Level: r.levelOf(dispatchID), Who: who}
	if len(cap.PassOn) > 0 {
		if entry, ok := ReadLineage(r.Root, target.DispatchID); ok && entry.DispatchID == target.DispatchID && r.parentLinkNames(target.DispatchID, entry, dispatchID) {
			share.PassOn = cap.PassOn
		}
	}
	return share
}

// DispatcherShare is what rec's dispatchers allow it now, the most a grant
// addition may give rec's session: the authorities every one of them holds
// or passes on to it (ChildShare, combined by intersectCaps as the lineage
// walk combines them), read the way the never-wider check reads them, at the
// narrowest of their levels. A session with no dispatcher is bounded by the
// root share instead. When its dispatchers can't be established or one of
// them can't be read, it holds none, at strict, so a failed lookup refuses
// an addition rather than letting it through.
func (r GrantResolver) DispatcherShare(rec authority.Record) authority.ShareBound {
	return r.targetDispatcherShare(rec, true)
}

// RightDispatcherShare is DispatcherShare without what the dispatchers only
// pass on: what they hold themselves, the bound a pass-on right given in
// place is held to, so the right never bounds itself and stays one hop.
func (r GrantResolver) RightDispatcherShare(rec authority.Record) authority.ShareBound {
	return r.targetDispatcherShare(rec, false)
}

func (r GrantResolver) targetDispatcherShare(rec authority.Record, withPassOn bool) authority.ShareBound {
	who := "the target's dispatcher"
	if rec.ParentDispatchID != "" {
		// The record names its parent's session only when the dispatch
		// could read it; the parent's own lineage entry records the
		// session it started.
		session := rec.ParentSessionID
		if pe, ok := ReadLineage(r.Root, rec.ParentDispatchID); ok && pe.DispatchID == rec.ParentDispatchID && pe.SessionID != "" {
			session = pe.SessionID
		}
		if session != "" {
			who += " session " + session
		}
		who += fmt.Sprintf(" (dispatch %s)", rec.ParentDispatchID)
	}
	none := authority.ShareBound{Held: []authority.Authority{}, Level: authority.Strict, Who: who + ", which niwa can't read, so it holds none"}
	entry, ok := ReadLineage(r.Root, rec.DispatchID)
	if !ok || entry.DispatchID != rec.DispatchID {
		return none
	}
	ids, ok := r.DispatchersOf(entry, &rec)
	if !ok {
		return none
	}
	if len(ids) == 0 {
		share := authority.EffectiveRootShare(r.Policy)
		return authority.ShareBound{Held: share.Grant, Level: share.Level, Who: fmt.Sprintf("the root share (%s), which bounds a session no other session dispatched", share.Source)}
	}
	var cap *authority.DispatcherCap
	level := authority.Autonomous
	for _, id := range ids {
		seen := map[string]bool{rec.DispatchID: true}
		share, ok := r.Held(id, seen)
		if withPassOn {
			share, ok = r.ChildShare(id, seen)
			// As on the lineage walk, what id passes on counts only for a
			// child whose root-copy parent link and lineage entry name it.
			if ok && share != nil && len(share.PassOn) > 0 && !r.parentLinkNames(rec.DispatchID, entry, id) {
				share.PassOn = nil
			}
		}
		if !ok {
			return none
		}
		cap = intersectCaps(cap, share)
		level = authority.Narrower(level, r.levelOf(id))
	}
	if cap == nil {
		// Every dispatcher was passed over to dispatchers of its own that
		// don't cap it; nothing says what they allow, so it holds none.
		return none
	}
	out := authority.ShareBound{Held: cap.Held, Level: level, Who: who}
	if withPassOn {
		out.PassOn, out.Derived = cap.PassOn, cap.Derived
	}
	return out
}
