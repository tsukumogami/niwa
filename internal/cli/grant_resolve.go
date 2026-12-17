package cli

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

// grantResolver reads what a dispatch holds now, under one policy, rather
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
// The caps it builds carry Held only, for CurrentGrant, and no Level: they
// aren't for CapByDispatcher, which would hold a child to strict under one.
type grantResolver struct {
	root   string
	policy authority.Policy
}

// grant is what rec's dispatch holds now.
func (r grantResolver) grant(rec authority.Record) []authority.GrantEntry {
	return r.resolve(rec, map[string]bool{})
}

func (r grantResolver) resolve(rec authority.Record, seen map[string]bool) []authority.GrantEntry {
	cap, ok := r.dispatchersCap(rec.DispatchID, &rec, seen)
	if !ok {
		cap = &authority.DispatcherCap{DispatchID: rec.DispatchID, Held: authority.RecordedHeld(r.policy, rec)}
	}
	return authority.CurrentGrant(r.policy, rec, cap)
}

// dispatchersCap is the most dispatch id may hold because of who dispatched
// it: what its dispatchers hold now, nil when it has none. rec is its record,
// nil when its instance is gone. ok is false when the dispatchers can't be
// established or one of them can't be read, when the walk meets a dispatch it
// has already passed on this path, or when it runs past the lineage walk's
// limit.
func (r grantResolver) dispatchersCap(id string, rec *authority.Record, seen map[string]bool) (*authority.DispatcherCap, bool) {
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

	entry, ok := readLineage(r.root, id)
	if !ok || entry.DispatchID != id {
		return nil, false
	}
	ids, ok := dispatchersOf(r.root, entry, rec)
	if !ok {
		return nil, false
	}
	var cap *authority.DispatcherCap
	for _, d := range ids {
		held, ok := r.held(d, path)
		if !ok {
			return nil, false
		}
		cap = intersectCaps(cap, held)
	}
	return cap, true
}

// held is the most a child of dispatch id may hold now: its current grant,
// from the record in its instance or, once the instance is gone, from the
// copy at the workspace root; and what its own dispatchers allow when the
// instance is gone with no copy.
func (r grantResolver) held(id string, seen map[string]bool) (*authority.DispatcherCap, bool) {
	entry, ok := readLineage(r.root, id)
	if !ok || entry.DispatchID != id || entry.Instance == "." || entry.Instance == ".." || filepath.Base(entry.Instance) != entry.Instance {
		return nil, false
	}
	instance := filepath.Join(r.root, entry.Instance)
	var rec authority.Record
	var present bool
	_, err := os.Lstat(instance)
	switch {
	case err == nil:
		rec, present, err = workspace.ReadAuthorityRecord(instance)
	case errors.Is(err, fs.ErrNotExist):
		rec, present, err = workspace.ReadAuthorityCopy(r.root, id)
		if err == nil && !present {
			return r.dispatchersCap(id, nil, seen)
		}
	}
	if err != nil || !present || rec.DispatchID != id {
		return nil, false
	}
	return &authority.DispatcherCap{DispatchID: id, Held: authority.HeldAuthorities(r.resolve(rec, seen))}, true
}

// dispatchersOf names the dispatches that capped entry's dispatch when it
// was dispatched, the way dispatcherCap found them: the parent dispatch (the
// record's parent link, or the dispatch the calling session's mapping named
// at the workspace root, mapped or keyed), and the dispatch a handed or
// keyed calling session's own mapping names. rec is the dispatch's record,
// nil when its instance is gone; a record and an entry that disagree
// establish nothing.
//
// A dispatch made inside an instance with no record has no parent dispatch
// on record, but that instance's dispatch, if it had one, capped it at
// nothing; the calling session's observed or unverified link is the trace it
// leaves, and it establishes nothing either.
func dispatchersOf(root string, entry lineage.Entry, rec *authority.Record) ([]string, bool) {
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
	case entry.ParentSession.Source == lineage.SourceObserved, entry.ParentSession.Source == lineage.SourceUnverified:
		return nil, false
	}
	if callerSessionLink(entry.ParentSession.Source) && workspace.ValidSessionID(entry.ParentSession.ID) {
		m, err := workspace.ReadSessionMapping(root, entry.ParentSession.ID)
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

// callerSessionLink reports whether a parent session source is one whose
// session's own mapping dispatcherCap read for the cap: handed, or keyed
// when a caller key bound the session. Both cap alike.
func callerSessionLink(source string) bool {
	return source == lineage.SourceHanded || source == lineage.SourceKeyed
}

// intersectCaps is the narrower of two caps: nil is no cap, and with both a
// child may hold only what both allow.
func intersectCaps(a, b *authority.DispatcherCap) *authority.DispatcherCap {
	switch {
	case a == nil:
		return b
	case b == nil:
		return a
	}
	inB := map[authority.Authority]bool{}
	for _, x := range b.Held {
		inB[x] = true
	}
	held := []authority.Authority{}
	for _, x := range a.Held {
		if inB[x] {
			held = append(held, x)
		}
	}
	return &authority.DispatcherCap{DispatchID: a.DispatchID, Held: held}
}

// levelOf is the level dispatch id's record holds: the workspace root's copy,
// or the instance's record when there is no copy. A record that can't be
// read, names another dispatch or is of a later version is held to strict,
// the level counterpart of holding none.
func (r grantResolver) levelOf(id string) authority.Level {
	rec, present, err := workspace.ReadAuthorityCopy(r.root, id)
	if err == nil && !present {
		entry, ok := readLineage(r.root, id)
		if !ok || entry.DispatchID != id || entry.Instance == "." || entry.Instance == ".." || filepath.Base(entry.Instance) != entry.Instance {
			return authority.Strict
		}
		rec, present, err = workspace.ReadAuthorityRecord(filepath.Join(r.root, entry.Instance))
	}
	if err != nil || !present || rec.DispatchID != id || rec.NewerVersion != "" {
		return authority.Strict
	}
	return rec.Level
}

// changerShare is what the dispatcher session making a change holds now: its
// live grant, read the way the never-wider check reads a dispatcher's, and
// its recorded level. A dispatch whose grant can't be read holds none, at
// strict.
func (r grantResolver) changerShare(sessionID, dispatchID string) authority.ShareBound {
	who := fmt.Sprintf("the changing session %s (dispatch %s)", sessionID, dispatchID)
	cap, ok := r.held(dispatchID, map[string]bool{})
	if !ok || cap == nil {
		return authority.ShareBound{Held: []authority.Authority{}, Level: authority.Strict, Who: who + ", whose grant niwa can't read, so it holds none"}
	}
	return authority.ShareBound{Held: cap.Held, Level: r.levelOf(dispatchID), Who: who}
}

// dispatcherShare is what rec's dispatchers hold now, the most a change may
// give rec's session: the authorities every one of them holds, read the way
// the never-wider check reads them, at the narrowest of their levels. A
// session with no dispatcher is bounded by the root share instead. When its
// dispatchers can't be established or one of them can't be read, it holds
// none, at strict, so a failed lookup refuses an addition rather than
// letting it through.
func (r grantResolver) dispatcherShare(rec authority.Record) authority.ShareBound {
	who := "the target's dispatcher"
	if rec.ParentDispatchID != "" {
		// The record names its parent's session only when the dispatch
		// could read it; the parent's own lineage entry records the
		// session it started.
		session := rec.ParentSessionID
		if pe, ok := readLineage(r.root, rec.ParentDispatchID); ok && pe.DispatchID == rec.ParentDispatchID && pe.SessionID != "" {
			session = pe.SessionID
		}
		if session != "" {
			who += " session " + session
		}
		who += fmt.Sprintf(" (dispatch %s)", rec.ParentDispatchID)
	}
	none := authority.ShareBound{Held: []authority.Authority{}, Level: authority.Strict, Who: who + ", which niwa can't read, so it holds none"}
	entry, ok := readLineage(r.root, rec.DispatchID)
	if !ok || entry.DispatchID != rec.DispatchID {
		return none
	}
	ids, ok := dispatchersOf(r.root, entry, &rec)
	if !ok {
		return none
	}
	if len(ids) == 0 {
		share := authority.EffectiveRootShare(r.policy)
		return authority.ShareBound{Held: share.Grant, Level: share.Level, Who: fmt.Sprintf("the root share (%s), which bounds a session no other session dispatched", share.Source)}
	}
	var cap *authority.DispatcherCap
	level := authority.Autonomous
	for _, id := range ids {
		held, ok := r.held(id, map[string]bool{rec.DispatchID: true})
		if !ok {
			return none
		}
		cap = intersectCaps(cap, held)
		level = authority.Narrower(level, r.levelOf(id))
	}
	return authority.ShareBound{Held: cap.Held, Level: level, Who: who}
}
