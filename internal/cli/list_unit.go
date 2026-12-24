package cli

import (
	"encoding/json"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// listUnit is the unit object for the instance at path in niwa list --json,
// or nil when no pass has left a record there.
func listUnit(ledger removal.LedgerStore, path string, now time.Time) json.RawMessage {
	u, ok := unitDoc(removal.ReadUnit(ledger, path), now)
	if !ok {
		return nil
	}
	b, err := json.Marshal(u)
	if err != nil {
		return nil
	}
	return b
}

// unitDoc is the unit object for the read r, and false when there is no
// record. Every string is scrubbed again, since the record sits where the
// unit's agent can write; whether a keep is due, and how long the unit has
// been stopped, are worked out at now.
func unitDoc(r removal.UnitRead, now time.Time) (clidoc.Unit, bool) {
	switch r.Kind {
	case removal.UnitNone:
		return clidoc.Unit{}, false
	case removal.UnitUnreadable:
		return clidoc.Unit{
			Unreadable: removal.ScrubEvidence(r.Reason, removalpass.UnitEvidenceMax),
			NotReached: true,
			KeptBy:     []clidoc.UnitKeep{},
		}, true
	}
	u := r.Record
	d := clidoc.Unit{
		State:          u.State,
		ReachedAt:      docTime(u.ReachedAt),
		NotReached:     u.NotReached,
		StoppedSince:   docTime(u.StoppedSince),
		SizeBytes:      u.SizeBytes,
		SizeMeasuredAt: docTime(u.SizeMeasuredAt),
		Answer:         u.Answer,
		RemovalAnswer:  recordAnswer(u),
		Exit:           u.Exit,
		Reason:         removal.ScrubEvidence(u.Reason, removalpass.UnitReasonMax),
		Note:           removal.ScrubEvidence(u.Note, removalpass.UnitEvidenceMax),
		AskedAt:        docTime(u.AskedAt),
		Skipped:        removal.ScrubEvidence(u.Skipped, removalpass.UnitEvidenceMax),
		Retired:        u.State == removal.UnitRetired,
		MarkNote:       removal.ScrubEvidence(u.MarkNote, removalpass.UnitEvidenceMax),
		Verdict:        u.Verdict,
		KeptBy:         []clidoc.UnitKeep{},
		KeptReason:     removal.ScrubEvidence(u.KeptReason, removalpass.UnitEvidenceMax),
	}
	if u.StoppedSince != nil {
		s := int64(now.Sub(*u.StoppedSince) / time.Second)
		if s < 0 {
			s = 0
		}
		d.StoppedSeconds = &s
	}
	if u.MarkVoided != nil {
		d.MarkVoided = removal.ScrubEvidence(*u.MarkVoided, removalpass.UnitEvidenceMax)
	}
	for _, k := range u.KeptBy {
		paths := make([]string, 0, len(k.Paths))
		for _, p := range k.Paths {
			paths = append(paths, removal.ScrubEvidence(p, removalpass.UnitEvidenceMax))
		}
		d.KeptBy = append(d.KeptBy, clidoc.UnitKeep{
			Check:    string(k.Check),
			Paths:    paths,
			Evidence: removal.ScrubEvidence(k.Evidence, removalpass.UnitEvidenceMax),
			Review:   docTime(k.Review),
			Due:      k.Due(now),
		})
	}
	if h := u.Held; h != nil {
		d.Held = &clidoc.UnitHeld{
			Owner:  removal.ScrubEvidence(h.Owner, removalpass.UnitReasonMax),
			Reason: removal.ScrubEvidence(h.Reason, removalpass.UnitReasonMax),
			Due:    h.Due(now),
		}
		if h.Review != nil {
			d.Held.ReviewDue = h.Review.UTC().Format(time.DateOnly)
		}
	}
	if g := u.Disagreement; g != nil {
		d.Disagreement = &clidoc.UnitDisagreement{
			Step:    removal.ScrubEvidence(g.Step, 80),
			Message: removal.ScrubEvidence(g.Message, removalpass.UnitEvidenceMax),
		}
		if !g.At.IsZero() {
			d.Disagreement.At = g.At.UTC().Format(time.RFC3339)
		}
	}
	return d, true
}

// docTime is t as RFC 3339 in UTC, or empty for nil.
func docTime(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
