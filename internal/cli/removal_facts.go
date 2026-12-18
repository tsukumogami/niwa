package cli

import (
	"context"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/observe"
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
//
// jobsDir is Claude Code's jobs root, which tells a deleted Claude session
// (sessionDeleted), and now is the clock the activity is read at, the same
// reading the rule judges with.
//
// The pass and the cleanups call it through unitSessionFactsFunc, a seam a
// test replaces to cut a read short.
func unitSessionFacts(ctx context.Context, root, instancePath, jobsDir string, now time.Time) ([]removal.SessionFacts, bool) {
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
	// The workspace's mode command, when one is configured, answers for
	// each session's mode in place of niwa's own record; one gate for the
	// unit, so the configuration is read once and every ask shares a budget.
	gate := newAnswerGate(userHomeDir(), answerActBudget)
	var facts []removal.SessionFacts
	for _, c := range joinSessionCandidates(workspace.CanonicalPath(root), mine, checkedLaunchRecords(root)) {
		if ctx.Err() != nil {
			return nil, false
		}
		if c.Mapping == nil || review[c.Mapping.SessionID] || (c.Mapping.Handle != "" && review[c.Mapping.Handle]) {
			continue
		}
		act := sessionActivity(c, now)
		own := sessionModeFact(c.WorkspaceRoot, c)
		mode := removalMode(own)
		deleted := sessionDeleted(jobsDir, c)
		if !deleted {
			// A deleted session keeps nothing, so its mode isn't asked.
			m := observe.Marker{SessionID: c.SessionID, DispatchID: c.DispatchID, WorkspaceRoot: c.WorkspaceRoot, Instance: c.InstancePath}
			mode.Answer = removalModeAnswer(gate.mode(m, nil, func() (clidoc.ModeFact, clidoc.Activity) { return own, act }), now)
		}
		facts = append(facts, removal.SessionFacts{
			ID:                   c.SessionID,
			Deleted:              deleted,
			Mode:                 mode,
			Wait:                 removalWait(sessionHold(c.WorkspaceRoot, c.SessionID)),
			Activity:             removalActivity(act),
			UnattributedActivity: removalUnattributed(act),
			// Only an ambiguous claim keeps: the turn it hides read as a
			// person's, and kept, before resumes were claimed.
			UnattributedUnreadable: act.UnattributedReason == clidoc.ActivityReasonAmbiguousClaim,
		})
	}
	return facts, true
}

// unitSessionFactsFunc is unitSessionFacts, called through a variable so a
// test can cut a read short.
var unitSessionFactsFunc = unitSessionFacts

// removalWait is the removal rule's form of a session's wait record. A set
// time that doesn't parse is left zero, which the rule reads as no date it
// can trust.
func removalWait(h *clidoc.HeldForPerson) removal.SessionWait {
	switch {
	case h == nil:
		return removal.SessionWait{}
	case h.Unreadable:
		return removal.SessionWait{Unreadable: true}
	}
	w := removal.SessionWait{Present: true, Reason: h.Reason}
	if t, err := time.Parse(time.RFC3339, h.SetAt); err == nil {
		w.SetAt = t
	}
	return w
}

// removalActivity is the removal rule's form of a session's activity: the
// time a person was last active, or zero when there was none or it isn't
// known. Only a known time can keep a unit.
func removalActivity(a clidoc.Activity) time.Time {
	if a.State != clidoc.ActivityAt {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, a.At)
	if err != nil {
		return time.Time{}
	}
	return t
}

// removalUnattributed is the removal rule's form of a session's last
// unattributed turn, read like removalActivity: zero when there was none or
// it isn't known.
func removalUnattributed(a clidoc.Activity) time.Time {
	if a.LastUnattributedAt == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, a.LastUnattributedAt)
	if err != nil {
		return time.Time{}
	}
	return t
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
// A record that is there but can't be read carries no value, only the flag.
func removalMode(f clidoc.ModeFact) removal.SessionMode {
	if f.Unreadable {
		return removal.SessionMode{Unreadable: true}
	}
	m := removal.SessionMode{Value: f.Value, SetBy: f.SetBy, Attribution: f.Attribution}
	if t, err := time.Parse(time.RFC3339, f.SetAt); err == nil {
		m.SetAt = t
	}
	return m
}
