package cli

import (
	"context"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// unitSessionFacts reads the facts of every session mapped to the instance at
// instancePath, for the removal rule's Unit.Sessions. It is the one place
// removal reads a session's facts, and it reads them with the readers niwa
// sessions uses, so the two can't disagree. It writes nothing.
//
// A session counts when a mapping niwa dispatch wrote names it with a usable
// session id and an instance path that, canonicalized, is the unit's. A
// mapping whose session id or handle a niwa watch review record names is
// skipped: niwa records no facts for a review session. A session store that
// can't be read gives no sessions, as a unit with no mapping has none. The
// bool is false when ctx ended before every session was read; the caller then
// leaves the unit unjudged rather than judge it on part of its facts.
func unitSessionFacts(ctx context.Context, root, instancePath string) ([]removal.SessionFacts, bool) {
	if ctx.Err() != nil {
		return nil, false
	}
	mappings, err := workspace.ListSessionMappings(root)
	if err != nil {
		return nil, true
	}
	want := workspace.CanonicalPath(instancePath)
	var mine []workspace.SessionMapping
	for _, m := range mappings {
		if m.Origin != workspace.MappingOriginDispatch || !workspace.ValidSessionID(m.SessionID) {
			continue
		}
		if m.InstancePath == "" || workspace.CanonicalPath(m.InstancePath) != want {
			continue
		}
		mine = append(mine, m)
	}
	if len(mine) == 0 {
		return nil, true
	}
	review := watchReviewNames(root)
	var facts []removal.SessionFacts
	for _, c := range joinSessionCandidates(workspace.CanonicalPath(root), mine, checkedLaunchRecords(root)) {
		if ctx.Err() != nil {
			return nil, false
		}
		if c.Mapping == nil || review[c.Mapping.SessionID] || (c.Mapping.Handle != "" && review[c.Mapping.Handle]) {
			continue
		}
		facts = append(facts, removal.SessionFacts{
			ID:   c.SessionID,
			Mode: removalMode(sessionModeFact(c.WorkspaceRoot, c)),
		})
	}
	return facts, true
}

// watchReviewNames is every handle and session id a niwa watch review record
// under root names, read once. A store that can't be read names nothing, as
// namesWatchReview reads it.
func watchReviewNames(root string) map[string]bool {
	handles, err := watch.ListStagedHandles(root)
	if err != nil {
		return nil
	}
	names := make(map[string]bool, 2*len(handles))
	for _, h := range handles {
		names[h] = true
		if rec, err := watch.LoadStagedRecord(root, h); err == nil && workspace.ValidSessionID(rec.SessionID) {
			names[rec.SessionID] = true
		}
	}
	return names
}

// removalMode is the removal rule's form of a mode fact. A set time that
// doesn't parse is left zero, which the rule reads as no date it can trust.
func removalMode(f clidoc.ModeFact) removal.SessionMode {
	m := removal.SessionMode{Value: f.Value, SetBy: f.SetBy}
	if t, err := time.Parse(time.RFC3339, f.SetAt); err == nil {
		m.SetAt = t
	}
	return m
}
