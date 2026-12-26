package removalpass

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// UnitSessionFacts reads the facts of every session mapped to the instance at
// instancePath, for the removal rule's Unit.Sessions. It is the one place
// removal reads a session's facts, and it reads them with the readers niwa
// sessions uses, so the two can't disagree. It writes nothing.
//
// A session counts when a mapping niwa dispatch wrote names it with a usable
// session id and an instance path that, canonicalized, is the unit's. A
// mapping whose session id or handle a niwa watch review record names is
// skipped: niwa records no facts for a review session. A damaged record gives
// no session: what keeps the instance then is not this but UnownedWhy, asked by
// the preflight, the liveness re-read or the backstop's check under the lock.
// The bool is false when the session store can't be read, which is printed on
// warn, or when ctx ended before every session was read; the caller then leaves
// the unit unjudged rather than judge it on part of its facts.
//
// jobsDir is Claude Code's jobs root, which tells a deleted Claude session
// (SessionDeleted), and now is the clock the activity is read at, the same
// reading the rule judges with.
//
// The pass and the cleanups call it through UnitSessionFactsFunc, a seam a
// test replaces to cut a read short.
func UnitSessionFacts(ctx context.Context, root, instancePath, jobsDir string, now time.Time, warn io.Writer) ([]removal.SessionFacts, bool) {
	if ctx.Err() != nil {
		return nil, false
	}
	mappings, err := workspace.ListSessionMappings(root)
	if err != nil {
		if unread, ok := ctx.Value(storeNoteKey{}).(*bool); ok {
			*unread = true
		}
		if warn != nil {
			fmt.Fprintf(warn, "niwa: the sessions of %s can't be read: %s\n",
				removal.ScrubEvidence(filepath.Base(instancePath), 80), removal.ScrubEvidence(err.Error(), GateReasonMax))
		}
		return nil, false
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
	// It has no own-facts read: each ask below brings the facts just read.
	gate := NewAnswerGate(enginebase.HomeDir(), AnswerActBudget, warn, nil)
	gate.ctx = ctx
	gate.missingIsErr = true
	var facts []removal.SessionFacts
	for _, c := range sessionlist.JoinCandidates(workspace.CanonicalPath(root), mine, sessionlist.CheckedLaunchRecords(root)) {
		if ctx.Err() != nil {
			return nil, false
		}
		if c.Mapping == nil || review[c.Mapping.SessionID] || (c.Mapping.Handle != "" && review[c.Mapping.Handle]) {
			continue
		}
		// The person's last turn is the read the wake pass's quiet period
		// and wake limit use, so the two can't disagree on who typed.
		person, unattributed := sessionlist.LastPersonTurn(c, now)
		act := sessionlist.ActivityDoc(person, unattributed)
		own := sessionlist.ModeFact(c.WorkspaceRoot, c)
		mode := RemovalMode(own)
		deleted := SessionDeleted(jobsDir, c)
		var koto removal.KotoWait
		if !deleted {
			// A deleted session keeps nothing, so neither its mode nor its
			// wait is asked.
			m := observe.Marker{SessionID: c.SessionID, DispatchID: c.DispatchID, WorkspaceRoot: c.WorkspaceRoot, Instance: c.InstancePath}
			mode.Answer = RemovalModeAnswer(gate.Mode(m, nil, func() (clidoc.ModeFact, clidoc.Activity) { return own, act }), now)
			koto = removalKotoWait(gate, c, now)
		}
		facts = append(facts, removal.SessionFacts{
			ID:                   c.SessionID,
			Deleted:              deleted,
			Mode:                 mode,
			Wait:                 RemovalWait(sessionlist.Hold(c.WorkspaceRoot, c.SessionID)),
			Activity:             RemovalActivity(act),
			UnattributedActivity: RemovalUnattributed(act),
			// To the second, as the two times above are.
			UncountedActivity: person.MaybeAt.Truncate(time.Second),
			// Only an ambiguous claim keeps: the turn it hides read as a
			// person's, and kept, before resumes were claimed.
			UnattributedUnreadable: act.UnattributedReason == clidoc.ActivityReasonAmbiguousClaim,
			KotoWait:               koto,
		})
	}
	return facts, true
}

// removalKotoWait asks the workspace's waits command about session c's koto
// wait, as the wake pass does: by the id the session runs under now, the id
// koto records its wait under. It is asked afresh at each judgment and never
// taken from the pass's last read. A workspace whose configuration loads and
// has no waits table asks nothing and keeps nothing, so niwa's own wait
// record decides as it did before; one whose configuration can't be read, a
// missing file included, is can't tell, which keeps. The ask shares the
// unit's answer gate, so a gate already spent reads as can't tell too.
func removalKotoWait(gate *AnswerGate, c sessionlist.Candidate, now time.Time) removal.KotoWait {
	if l := gate.Load(c.WorkspaceRoot); l.Err == nil && !l.Cfg.Waits.Configured() {
		return removal.KotoWait{}
	}
	running, err := resumedRunningIDOrErr(c.SessionID, c.InstancePath, c.WorkspaceRoot)
	if err != nil {
		return removal.KotoWait{State: removal.KotoWaitCantTell, Reason: "the id the session runs under can't be told: " + err.Error(), AskedAt: now}
	}
	m := observe.Marker{
		SessionID:     running,
		DispatchID:    c.DispatchID,
		WorkspaceRoot: c.WorkspaceRoot,
		Instance:      c.InstancePath,
	}
	return KotoWaitFact(gate.Waits(m), now)
}

// KotoWaitFact is the removal rule's form of a waits read asked at now. The
// earliest time item's time dates a wait that has one; a time item whose
// time doesn't parse leaves the wait with no date it can trust, as does a
// recorded time that doesn't parse.
func KotoWaitFact(a wake.Answer, now time.Time) removal.KotoWait {
	switch a.Kind {
	case wake.NoWait:
		return removal.KotoWait{}
	case wake.CantTell:
		return removal.KotoWait{State: removal.KotoWaitCantTell, Reason: a.Reason, AskedAt: now}
	}
	w := removal.KotoWait{State: removal.KotoWaitInEffect, WaitID: a.WaitID, AskedAt: now}
	if t, err := time.Parse(time.RFC3339, a.RecordedAt); err == nil {
		w.RecordedAt = t
	}
	for _, it := range a.Items {
		if it.Kind != "time" {
			continue
		}
		w.HasTime = true
		t, err := time.Parse(time.RFC3339, it.At)
		if err != nil {
			w.TimeBad = true
			continue
		}
		if w.TimeAt.IsZero() || t.Before(w.TimeAt) {
			w.TimeAt = t
		}
	}
	return w
}

// storeNoteKey is the context key of the note UnitSessionFacts leaves when the
// session store can't be read.
type storeNoteKey struct{}

// withStoreNote is ctx with room for that note, for a caller that words the
// failed read (unreadFacts).
func withStoreNote(ctx context.Context) context.Context {
	return context.WithValue(ctx, storeNoteKey{}, new(bool))
}

// unreadFacts words a facts read under ctx, from withStoreNote, that failed:
// with the limit that ended it, or, when none did, only that the facts could
// not be read. A store that couldn't be read gives the second even when the
// time has run out since, as the limit isn't what ended that read.
func unreadFacts(ctx context.Context) (string, *removal.TimeLimit) {
	unread, ok := ctx.Value(storeNoteKey{}).(*bool)
	limit := removal.LimitThatEnded(ctx)
	if limit == nil || (ok && *unread) {
		return "its sessions' facts could not be read", nil
	}
	return removal.StepTimedOut(ctx, "reading its sessions' facts").Error(), limit
}

// UnitSessionFactsFunc is UnitSessionFacts, called through a variable so a
// test can cut a read short.
var UnitSessionFactsFunc = UnitSessionFacts

// RemovalWait is the removal rule's form of a session's wait record. A set
// time that doesn't parse is left zero, which the rule reads as no date it
// can trust.
func RemovalWait(h *clidoc.HeldForPerson) removal.SessionWait {
	switch {
	case h == nil:
		return removal.SessionWait{}
	case h.Unreadable:
		return removal.SessionWait{Unreadable: true, Refused: h.Refused}
	}
	w := removal.SessionWait{Present: true, Reason: h.Reason}
	if t, err := time.Parse(time.RFC3339, h.SetAt); err == nil {
		w.SetAt = t
	}
	return w
}

// RemovalActivity is the removal rule's form of a session's activity: the
// time a person was last active, or zero when there was none or it isn't
// known. Only a known time can keep a unit.
func RemovalActivity(a clidoc.Activity) time.Time {
	if a.State != clidoc.ActivityAt {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, a.At)
	if err != nil {
		return time.Time{}
	}
	return t
}

// RemovalUnattributed is the removal rule's form of a session's last
// unattributed turn, read like RemovalActivity: zero when there was none or
// it isn't known.
func RemovalUnattributed(a clidoc.Activity) time.Time {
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
// namesWatchReview reads it, and one that can't be read any more names nothing
// further.
func watchReviewNames(root string) map[string]bool {
	handles, err := watch.ListStagedHandles(root)
	if err != nil {
		return nil
	}
	names := make(map[string]bool, 2*len(handles))
	for _, h := range handles {
		names[h] = true
		rec, err := watch.LoadStagedRecord(root, h)
		if config.ConfigDirUnread(err) {
			break
		}
		if err == nil && workspace.ValidSessionID(rec.SessionID) {
			names[rec.SessionID] = true
		}
	}
	return names
}

// RemovalMode is the removal rule's form of a mode fact. A set time that
// doesn't parse is left zero, which the rule reads as no date it can trust.
// A record that is there but can't be read carries no value, only the flag.
func RemovalMode(f clidoc.ModeFact) removal.SessionMode {
	if f.Unreadable {
		return removal.SessionMode{Unreadable: true}
	}
	m := removal.SessionMode{Value: f.Value, SetBy: f.SetBy, Attribution: f.Attribution}
	if t, err := time.Parse(time.RFC3339, f.SetAt); err == nil {
		m.SetAt = t
	}
	return m
}
