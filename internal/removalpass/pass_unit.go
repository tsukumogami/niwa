package removalpass

import (
	"errors"
	"io/fs"
	"math/rand/v2"
	"os"
	"sort"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
)

// The unit record: after an acting pass, every unit it took or meant to take
// that is still in place gets <instance>/.niwa/unit.json, written under the
// instance's lock through the ledger (removal.WriteUnit). niwa list, the
// dispatch line, reap's counts and the next pass's order read it back
// through removal.ReadUnit, so they read nothing else and nothing off the
// machine. The record is written only after the unit's take is over, so
// the rule's own re-read and the check after the flip never see it change.

// Bounds on what one record stores from a verdict, so it stays well under
// the record cap: the first keeping checks in rule order, and the first
// paths of each.
const (
	UnitKeepsMax     = 32
	UnitKeepPathsMax = 20
	UnitReasonMax    = 200
	UnitEvidenceMax  = 400
)

// recordUnits writes the unit record of every outcome a unit is still in
// place for. A reaped unit is gone; one whose lock was held, or that was
// gone already, gets nothing.
func (a *PassActor) recordUnits(outcomes []UnitOutcome) {
	for _, o := range outcomes {
		a.RecordUnit(o)
	}
}

// RecordUnit writes one unit's record under its lock, taken without
// blocking (or already held for a one-unit reap). The record carries the
// previous one forward where this pass learned nothing new: a unit the pass
// never started keeps its earlier record, marked not reached. Its size is
// measured now, within the pass's deadline; a walk the deadline stops keeps
// the earlier size.
func (a *PassActor) RecordUnit(o UnitOutcome) {
	switch o.Kind {
	case OutcomeReapedOnMark, OutcomeReapedOnDeletedSession, outcomeReapedBackstop:
		return
	}
	if o.NoRecord || o.InstancePath == "" {
		return
	}
	if !a.LockHeld {
		release, err := instancelock.Take(o.InstancePath, a.LockHolder)
		if err != nil {
			return
		}
		defer release()
	}
	if _, err := os.Lstat(o.InstancePath); errors.Is(err, fs.ErrNotExist) {
		return
	}
	home := enginebase.HomeDir()
	ledger := removal.NewLedgerStore(home, a.Root)
	var prev *removal.UnitRecord
	if r := removal.ReadUnit(ledger, o.InstancePath); r.Kind == removal.UnitValid {
		prev = r.Record
	}
	now := time.Now().UTC().Truncate(time.Second)
	var stopped time.Time
	if o.Over == nil && o.SessionID != "" {
		stopped = StoppedActivity(a.JobsDir, home, o.InstancePath, o.SessionID)
	}
	var size *int64
	if o.Reach != ReachNone && a.Ctx.Err() == nil {
		if n, err := removal.MeasureSize(a.Ctx, o.InstancePath); err == nil {
			size = &n
		}
	}
	rec := BuildUnitRecord(o, prev, stopped, size, now)
	_ = removal.WriteUnit(ledger, o.InstancePath, rec, now)
}

// BuildUnitRecord is the record a pass writes for outcome o, given the
// unit's previous record (nil when it had none that counts), when its
// session stopped (zero when unknown or carried by o.Over), the size the
// pass measured (nil when it didn't), and the time. Every string is
// scrubbed here.
func BuildUnitRecord(o UnitOutcome, prev *removal.UnitRecord, stopped time.Time, size *int64, now time.Time) removal.UnitRecord {
	if o.Reach == ReachNone {
		// Never started: no answer, no mark and no new reached_at, so the
		// unit stays at the front of the next pass's order.
		if prev != nil {
			r := *prev
			r.NotReached = true
			return r
		}
		return removal.UnitRecord{State: removal.UnitNotReached, NotReached: true, Mark: removal.MarkNone.String()}
	}
	reached := now
	r := removal.UnitRecord{ReachedAt: &reached, NotReached: o.Reach == ReachCut, Mark: removal.MarkNone.String()}
	if prev != nil {
		// What this pass may not learn again: the last answer, the size and
		// a restore's time.
		r.Answer, r.Exit, r.Reason, r.Note, r.AskedAt = prev.Answer, prev.Exit, prev.Reason, prev.Note, prev.AskedAt
		r.SizeBytes, r.SizeMeasuredAt = prev.SizeBytes, prev.SizeMeasuredAt
		r.StoppedSince = prev.StoppedSince
		r.RestoredAt = prev.RestoredAt
	}
	if !stopped.IsZero() {
		r.StoppedSince = utcTime(stopped)
	}
	if size != nil {
		n := *size
		r.SizeBytes, r.SizeMeasuredAt = &n, &reached
	}
	if v := o.Over; v != nil {
		if !v.StoppedSince.IsZero() {
			r.StoppedSince = utcTime(v.StoppedSince)
		}
		switch {
		case v.Asked:
			r.Answer = v.Answer
			r.Exit = nil
			if v.Exit >= 0 {
				exit := v.Exit
				r.Exit = &exit
			}
			r.Reason = removal.ScrubEvidence(v.Reason, UnitReasonMax)
			r.Note = removal.ScrubEvidence(v.Note, UnitEvidenceMax)
			r.AskedAt = utcTime(v.AskedAt)
		case v.Answer == OverAnswerNoCommand:
			r.Answer, r.Exit, r.Reason, r.Note, r.AskedAt = OverAnswerNoCommand, nil, "", "", nil
		default:
			r.Skipped = removal.ScrubEvidence(v.Skipped, UnitEvidenceMax)
		}
		r.Mark = v.Mark.String()
		r.MarkNote = removal.ScrubEvidence(v.MarkReason, UnitEvidenceMax)
		if v.VoidedReason != "" {
			why := removal.ScrubEvidence(v.VoidedReason, UnitEvidenceMax)
			r.MarkVoided = &why
		}
		r.Disagreement = ScrubDisagreement(v.Disagreement)
	}
	if o.Marked {
		r.Mark = removal.MarkValid.String()
	}
	if o.Judged {
		r.Verdict = removal.Keep.String()
		if len(o.Checks) == 0 {
			r.Verdict = removal.Reap.String()
		}
		for i, c := range o.Checks {
			if i == UnitKeepsMax {
				break
			}
			k := removal.UnitKeepOf(c)
			k.Evidence = removal.ScrubEvidence(k.Evidence, UnitEvidenceMax)
			if len(k.Paths) > UnitKeepPathsMax {
				k.Paths = k.Paths[:UnitKeepPathsMax]
			}
			for j, p := range k.Paths {
				k.Paths[j] = removal.ScrubEvidence(p, UnitEvidenceMax)
			}
			r.KeptBy = append(r.KeptBy, k)
		}
		if o.Kind == OutcomeKept && o.Keep == nil && o.Reason != "" {
			// The rule let the unit go and an acting step kept it.
			r.KeptReason = removal.ScrubEvidence(o.Reason, UnitEvidenceMax)
			if o.ReasonClass == clidoc.AnswerCouldNotCheck {
				r.KeptReasonClass = removal.UnitClassCouldNotCheck
			}
		}
	}
	if o.Disagreement != nil {
		r.Disagreement = ScrubDisagreement(o.Disagreement)
	}
	if h := keepHoldOf(o); h != nil {
		r.Held = removal.UnitHeldOf(removal.KeepHold{
			Owner:  removal.ScrubEvidence(h.Owner, UnitReasonMax),
			Reason: removal.ScrubEvidence(h.Reason, UnitReasonMax),
			Review: h.Review,
		})
	}
	r.State = unitState(o, prev)
	return r
}

// keepHoldOf is the keep record's hold this pass found on outcome o: the
// one that kept it from the over question, or the rule's hold check's keep
// for it. Nil when neither found one.
func keepHoldOf(o UnitOutcome) *removal.KeepHold {
	if o.Over != nil && o.Over.Held != nil {
		return o.Over.Held
	}
	for _, c := range o.Checks {
		if c.Hold != nil {
			return c.Hold
		}
	}
	return nil
}

// unitState is the state word for outcome o, the unit's previous record
// standing in when the deadline cut the pass short before it learned one.
func unitState(o UnitOutcome, prev *removal.UnitRecord) string {
	v := o.Over
	switch {
	case o.Marked || (v != nil && v.Mark == removal.MarkValid):
		return removal.UnitRetired
	case v == nil && o.Reach == ReachDone:
		return removal.UnitKept
	case v == nil:
		if prev != nil {
			return prev.State
		}
		return removal.UnitNotReached
	case v.Answer == OverAnswerNoCommand:
		return removal.UnitNoCommand
	case v.Asked && v.Answer == removal.UnitAnswerNotOver:
		return removal.UnitNotOver
	case v.Asked:
		// Unknown, or over with no mark written.
		return removal.UnitUnknown
	case v.Reach != ReachDone:
		if prev != nil {
			return prev.State
		}
		return removal.UnitNotReached
	}
	return removal.UnitNotAsked
}

// ScrubDisagreement is d with its step and message scrubbed, or nil.
func ScrubDisagreement(d *removal.Disagreement) *removal.Disagreement {
	if d == nil {
		return nil
	}
	c := *d
	c.Step = removal.ScrubEvidence(c.Step, 80)
	c.Message = removal.ScrubEvidence(c.Message, UnitEvidenceMax)
	c.At = c.At.UTC()
	return &c
}

// utcTime is t in UTC to the second, as a pointer, or nil for a zero t.
func utcTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	u := t.UTC().Truncate(time.Second)
	return &u
}

// OrderByReached sorts items by when a pass last reached each one, read from
// its ledger-matched unit record: units with no record that counts first,
// then the oldest. Items that tie keep a random order, so a unit that is
// never reached in time can't starve the same others every pass.
func OrderByReached[T any](ledger removal.LedgerStore, items []T, path func(T) string) {
	rand.Shuffle(len(items), func(i, j int) { items[i], items[j] = items[j], items[i] })
	type key struct {
		at      time.Time
		reached bool
	}
	keys := make(map[string]key, len(items))
	for _, it := range items {
		p := path(it)
		if _, ok := keys[p]; ok {
			continue
		}
		at, ok := removal.ReadUnit(ledger, p).Reached()
		keys[p] = key{at: at, reached: ok}
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := keys[path(items[i])], keys[path(items[j])]
		if a.reached != b.reached {
			return !a.reached
		}
		return a.at.Before(b.at)
	})
}
