package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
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
	unitKeepsMax     = 32
	unitKeepPathsMax = 20
	unitReasonMax    = 200
	unitEvidenceMax  = 400
)

// recordUnits writes the unit record of every outcome a unit is still in
// place for. A reaped unit is gone; one whose lock was held, or that was
// gone already, gets nothing.
func (a *passActor) recordUnits(outcomes []unitOutcome) {
	for _, o := range outcomes {
		a.recordUnit(o)
	}
}

// recordUnit writes one unit's record under its lock, taken without
// blocking (or already held for a one-unit reap). The record carries the
// previous one forward where this pass learned nothing new: a unit the pass
// never started keeps its earlier record, marked not reached. Its size is
// measured now, within the pass's deadline; a walk the deadline stops keeps
// the earlier size.
func (a *passActor) recordUnit(o unitOutcome) {
	switch o.Kind {
	case outcomeReapedOnMark, outcomeReapedOnDeletedSession, outcomeReapedBackstop:
		return
	}
	if o.NoRecord || o.InstancePath == "" {
		return
	}
	if !a.lockHeld {
		release, err := instancelock.Take(o.InstancePath, a.lockHolder)
		if err != nil {
			return
		}
		defer release()
	}
	if _, err := os.Lstat(o.InstancePath); errors.Is(err, fs.ErrNotExist) {
		return
	}
	home := enginebase.HomeDir()
	ledger := removal.NewLedgerStore(home, a.root)
	var prev *removal.UnitRecord
	if r := removal.ReadUnit(ledger, o.InstancePath); r.Kind == removal.UnitValid {
		prev = r.Record
	}
	now := time.Now().UTC().Truncate(time.Second)
	var stopped time.Time
	if o.Over == nil && o.SessionID != "" {
		stopped = stoppedActivity(a.jobsDir, home, o.InstancePath, o.SessionID)
	}
	var size *int64
	if o.Reach != reachNone && a.ctx.Err() == nil {
		if n, err := removal.MeasureSize(a.ctx, o.InstancePath); err == nil {
			size = &n
		}
	}
	rec := buildUnitRecord(o, prev, stopped, size, now)
	_ = removal.WriteUnit(ledger, o.InstancePath, rec, now)
}

// buildUnitRecord is the record a pass writes for outcome o, given the
// unit's previous record (nil when it had none that counts), when its
// session stopped (zero when unknown or carried by o.Over), the size the
// pass measured (nil when it didn't), and the time. Every string is
// scrubbed here.
func buildUnitRecord(o unitOutcome, prev *removal.UnitRecord, stopped time.Time, size *int64, now time.Time) removal.UnitRecord {
	if o.Reach == reachNone {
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
	r := removal.UnitRecord{ReachedAt: &reached, NotReached: o.Reach == reachCut, Mark: removal.MarkNone.String()}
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
			r.Reason = removal.ScrubEvidence(v.Reason, unitReasonMax)
			r.Note = removal.ScrubEvidence(v.Note, unitEvidenceMax)
			r.AskedAt = utcTime(v.AskedAt)
		case v.Answer == overAnswerNoCommand:
			r.Answer, r.Exit, r.Reason, r.Note, r.AskedAt = overAnswerNoCommand, nil, "", "", nil
		default:
			r.Skipped = removal.ScrubEvidence(v.Skipped, unitEvidenceMax)
		}
		r.Mark = v.Mark.String()
		r.MarkNote = removal.ScrubEvidence(v.MarkReason, unitEvidenceMax)
		if v.VoidedReason != "" {
			why := removal.ScrubEvidence(v.VoidedReason, unitEvidenceMax)
			r.MarkVoided = &why
		}
		r.Disagreement = scrubDisagreement(v.Disagreement)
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
			if i == unitKeepsMax {
				break
			}
			k := removal.UnitKeepOf(c)
			k.Evidence = removal.ScrubEvidence(k.Evidence, unitEvidenceMax)
			if len(k.Paths) > unitKeepPathsMax {
				k.Paths = k.Paths[:unitKeepPathsMax]
			}
			for j, p := range k.Paths {
				k.Paths[j] = removal.ScrubEvidence(p, unitEvidenceMax)
			}
			r.KeptBy = append(r.KeptBy, k)
		}
		if o.Kind == outcomeKept && o.Keep == nil && o.Reason != "" {
			// The rule let the unit go and an acting step kept it.
			r.KeptReason = removal.ScrubEvidence(o.Reason, unitEvidenceMax)
			if o.ReasonClass == clidoc.AnswerCouldNotCheck {
				r.KeptReasonClass = removal.UnitClassCouldNotCheck
			}
		}
	}
	if o.Disagreement != nil {
		r.Disagreement = scrubDisagreement(o.Disagreement)
	}
	if h := keepHoldOf(o); h != nil {
		r.Held = removal.UnitHeldOf(removal.KeepHold{
			Owner:  removal.ScrubEvidence(h.Owner, unitReasonMax),
			Reason: removal.ScrubEvidence(h.Reason, unitReasonMax),
			Review: h.Review,
		})
	}
	r.State = unitState(o, prev)
	return r
}

// keepHoldOf is the keep record's hold this pass found on outcome o: the
// one that kept it from the over question, or the rule's hold check's keep
// for it. Nil when neither found one.
func keepHoldOf(o unitOutcome) *removal.KeepHold {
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
func unitState(o unitOutcome, prev *removal.UnitRecord) string {
	v := o.Over
	switch {
	case o.Marked || (v != nil && v.Mark == removal.MarkValid):
		return removal.UnitRetired
	case v == nil && o.Reach == reachDone:
		return removal.UnitKept
	case v == nil:
		if prev != nil {
			return prev.State
		}
		return removal.UnitNotReached
	case v.Answer == overAnswerNoCommand:
		return removal.UnitNoCommand
	case v.Asked && v.Answer == removal.UnitAnswerNotOver:
		return removal.UnitNotOver
	case v.Asked:
		// Unknown, or over with no mark written.
		return removal.UnitUnknown
	case v.Reach != reachDone:
		if prev != nil {
			return prev.State
		}
		return removal.UnitNotReached
	}
	return removal.UnitNotAsked
}

// scrubDisagreement is d with its step and message scrubbed, or nil.
func scrubDisagreement(d *removal.Disagreement) *removal.Disagreement {
	if d == nil {
		return nil
	}
	c := *d
	c.Step = removal.ScrubEvidence(c.Step, 80)
	c.Message = removal.ScrubEvidence(c.Message, unitEvidenceMax)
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

// orderByReached sorts items by when a pass last reached each one, read from
// its ledger-matched unit record: units with no record that counts first,
// then the oldest. Items that tie keep a random order, so a unit that is
// never reached in time can't starve the same others every pass.
func orderByReached[T any](ledger removal.LedgerStore, items []T, path func(T) string) {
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

// unitStoppedStates are the states of a stopped unit nobody retired: the
// ones the dispatch line counts.
var unitStoppedStates = map[string]bool{
	removal.UnitNotOver:   true,
	removal.UnitUnknown:   true,
	removal.UnitNoCommand: true,
	removal.UnitNotAsked:  true,
}

// passCounts are the counts the dispatch line and reap's count line print.
type passCounts struct {
	Reaped int
	// Kept counts the distinct units kept, and Held and CouldNotCheck split
	// them by the unit's answer: held wins when a unit has both.
	Kept          int
	Held          int
	CouldNotCheck int
	Trimmed       int
	// Stopped counts the stopped units nobody retired, and StoppedBytes
	// adds up their sizes, from their unit records. A retired unit the rule
	// keeps is left out; the listing shows it.
	Stopped      int
	StoppedBytes int64
	// KeptSetDue counts the kept-set entries due: an entry counts while
	// either of its parts is.
	KeptSetDue int
	// KeptSetWarning is the warning for a kept set at or past its size
	// limit, printed on a line of its own after the count line; empty
	// otherwise.
	KeptSetWarning string
	// NotReached counts the units the pass didn't reach or was cut short in.
	NotReached int
}

// countPass gathers the counts for the pass res over the workspace at root:
// the stopped units from the unit records as the pass left them, the rest
// from res.
func countPass(workspaceRoot string, res passResult) passCounts {
	c := passCounts{Reaped: res.Reaped, Trimmed: res.Trimmed}
	kept := map[string]string{}
	for _, k := range res.Kept {
		if kept[k.Name] != clidoc.AnswerHeld {
			kept[k.Name] = k.answer()
		}
	}
	c.Kept = len(kept)
	for _, a := range kept {
		if a == clidoc.AnswerCouldNotCheck {
			c.CouldNotCheck++
		} else {
			c.Held++
		}
	}
	for _, o := range res.Outcomes {
		if o.notReached() {
			c.NotReached++
		}
	}
	c.Stopped, c.StoppedBytes = countStopped(workspaceRoot)
	ks := keptSummary(workspaceRoot, time.Now())
	c.KeptSetDue, c.KeptSetWarning = ks.Due, ks.LimitWarning()
	return c
}

// countStopped counts the stopped units nobody retired in the workspace at
// root and adds up their sizes, read only from their unit records.
func countStopped(workspaceRoot string) (int, int64) {
	dirs, err := workspace.EnumerateInstances(workspaceRoot)
	if err != nil {
		return 0, 0
	}
	ledger := removal.NewLedgerStore(enginebase.HomeDir(), workspaceRoot)
	var n int
	var size int64
	for _, dir := range dirs {
		r := removal.ReadUnit(ledger, dir)
		if r.Kind != removal.UnitValid || !unitStoppedStates[r.Record.State] {
			continue
		}
		n++
		if r.Record.SizeBytes != nil && *r.Record.SizeBytes > 0 {
			size += *r.Record.SizeBytes
		}
	}
	return n, size
}

// tail is the part of the dispatch line and reap's count line after the
// reap's own counts.
func (c passCounts) tail() string {
	return fmt.Sprintf("%d stopped %s not retired, %s; %d kept-set %s due; %d %s not reached (niwa list)",
		c.Stopped, plural(c.Stopped, "unit", "units"), formatSize(c.StoppedBytes),
		c.KeptSetDue, plural(c.KeptSetDue, "entry", "entries"),
		c.NotReached, plural(c.NotReached, "unit", "units"))
}

// dispatchLine is the line each dispatch prints after its opportunistic
// pass.
func (c passCounts) dispatchLine() string {
	return "niwa: " + c.tail() + c.warningLine()
}

// warningLine is the kept set's size warning as a line of its own, with
// the newline that ends the count line before it, or "".
func (c passCounts) warningLine() string {
	if c.KeptSetWarning == "" {
		return ""
	}
	return "\nniwa: warning: " + c.KeptSetWarning
}

// reapLine is the line niwa reap prints: its reaped, trimmed and kept
// counts, then the dispatch line's counts. The trimmed count is the build
// trees the trim removed from units that stay.
func (c passCounts) reapLine() string {
	return fmt.Sprintf("niwa: reaped %d %s, trimmed %d %s, kept %d (%d held, %d could not check); %s",
		c.Reaped, plural(c.Reaped, "unit", "units"),
		c.Trimmed, plural(c.Trimmed, "build tree", "build trees"),
		c.Kept, c.Held, c.CouldNotCheck, c.tail()) + c.warningLine()
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// formatSize is n bytes in binary units: whole bytes under 1 KiB, one
// decimal place under 10 of a unit, whole units above (0 B, 412 MiB,
// 4.2 GiB).
func formatSize(n int64) string {
	if n < 1024 {
		if n < 0 {
			n = 0
		}
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}
	v := float64(n) / 1024
	i := 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	if v < 10 {
		s := fmt.Sprintf("%.1f", v)
		if s == "10.0" {
			return "10 " + units[i]
		}
		return s + " " + units[i]
	}
	return fmt.Sprintf("%.0f %s", v, units[i])
}

// formatAge is a duration as the listing shows a unit's time stopped: days
// and hours, hours and minutes, or minutes.
func formatAge(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	days := int(d / (24 * time.Hour))
	hours := int(d%(24*time.Hour)) / int(time.Hour)
	mins := int(d%time.Hour) / int(time.Minute)
	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh", days, hours)
	case hours > 0:
		return fmt.Sprintf("%dh %dm", hours, mins)
	}
	return fmt.Sprintf("%dm", mins)
}

// unitStateLines are the lines niwa list prints under an instance's name for
// its unit record, read with removal.ReadUnit, each string scrubbed again
// since the record sits where the unit's agent can write. A unit with no
// record prints none; one whose record doesn't count prints that it is
// unreadable.
func unitStateLines(r removal.UnitRead, now time.Time) []string {
	switch r.Kind {
	case removal.UnitNone:
		return nil
	case removal.UnitUnreadable:
		return []string{removal.ScrubEvidence(r.Reason, unitEvidenceMax)}
	}
	u := r.Record
	var lines []string
	stopped := func(tail string) string {
		age := "stopped"
		if u.StoppedSince != nil {
			age = "stopped " + formatAge(now.Sub(*u.StoppedSince))
		}
		size := "size unknown"
		if u.SizeBytes != nil {
			size = formatSize(*u.SizeBytes)
		}
		return age + ", " + size + ", " + tail
	}
	keepDetail := func(k removal.UnitKeep) string {
		// A job path alone doesn't say whose job directory it is in; the
		// evidence names the session and the directory.
		if len(k.Paths) > 0 && (k.Evidence == "" || !jobPaths(k.Paths)) {
			paths := make([]string, len(k.Paths))
			for i, p := range k.Paths {
				paths[i] = removal.ScrubEvidence(p, unitEvidenceMax)
			}
			return strings.Join(paths, ", ")
		}
		return removal.ScrubEvidence(k.Evidence, unitEvidenceMax)
	}
	keptBy := func(prefix string) []string {
		switch {
		case u.Disagreement != nil:
			return []string{fmt.Sprintf("%s by a disagreement: %s refused: %s", prefix,
				removal.ScrubEvidence(u.Disagreement.Step, 80), removal.ScrubEvidence(u.Disagreement.Message, unitEvidenceMax))}
		case len(u.KeptBy) > 0:
			out := []string{fmt.Sprintf("%s by %s: %s", prefix, removal.ScrubEvidence(string(u.KeptBy[0].Check), 40), keepDetail(u.KeptBy[0]))}
			for _, k := range u.KeptBy[1:] {
				out = append(out, fmt.Sprintf("also kept by %s: %s", removal.ScrubEvidence(string(k.Check), 40), keepDetail(k)))
			}
			return out
		case u.KeptReason != "":
			return []string{prefix + ": " + removal.ScrubEvidence(u.KeptReason, unitEvidenceMax)}
		}
		return nil
	}
	switch u.State {
	case removal.UnitNotOver:
		if reason := removal.ScrubEvidence(u.Reason, unitReasonMax); reason != "" {
			lines = append(lines, stopped("not over: "+reason))
		} else {
			lines = append(lines, stopped("not over "+unitExitText(u)))
		}
	case removal.UnitUnknown:
		switch {
		case u.Answer == removal.UnitAnswerOver && u.Note != "":
			// The command did answer, so what stopped the mark comes first:
			// its own reason or exit would say nothing about it.
			lines = append(lines, stopped("over, but not marked: "+removal.ScrubEvidence(u.Note, unitEvidenceMax)))
		case u.Reason != "":
			lines = append(lines, stopped("unknown: "+removal.ScrubEvidence(u.Reason, unitReasonMax)))
		case u.Exit != nil:
			lines = append(lines, stopped(fmt.Sprintf("unknown (exit %d)", *u.Exit)))
		case u.Note != "":
			lines = append(lines, stopped("unknown: "+removal.ScrubEvidence(u.Note, unitEvidenceMax)))
		default:
			lines = append(lines, stopped("unknown"))
		}
	case removal.UnitNoCommand:
		lines = append(lines, stopped("no over command configured"))
	case removal.UnitNotAsked:
		lines = append(lines, stopped("not asked: "+removal.ScrubEvidence(u.Skipped, unitEvidenceMax)))
	case removal.UnitRetired:
		if k := keptBy("retired, kept"); len(k) > 0 {
			lines = append(lines, k...)
		} else {
			lines = append(lines, "retired")
		}
	case removal.UnitKept:
		if k := keptBy("kept"); len(k) > 0 {
			lines = append(lines, k...)
		} else {
			lines = append(lines, "kept")
		}
	case removal.UnitNotReached:
		lines = append(lines, "not reached by the last pass")
	}
	if u.NotReached && u.State != removal.UnitNotReached {
		lines = append(lines, "not reached by the last pass")
	}
	if u.MarkVoided != nil {
		lines = append(lines, removal.ScrubEvidence(*u.MarkVoided, unitEvidenceMax))
	} else if u.MarkNote != "" {
		lines = append(lines, removal.ScrubEvidence(u.MarkNote, unitEvidenceMax))
	}
	if h := u.Held; h != nil {
		lines = append(lines, heldLine(*h))
	}
	return lines
}

// heldLine is the listing's line for a keep record's hold:
// "held by keep record (owner <o>): <reason>; review due <date>", the owner,
// reason and review each left out when the record gives none. Every string
// is scrubbed again.
func heldLine(h removal.UnitHeld) string {
	line := removal.EvidenceKeepHold
	if owner := removal.ScrubEvidence(h.Owner, unitReasonMax); owner != "" {
		line += " (owner " + owner + ")"
	}
	if reason := removal.ScrubEvidence(h.Reason, unitReasonMax); reason != "" {
		line += ": " + reason
	}
	if h.Review != nil {
		line += "; review due " + h.Review.UTC().Format(time.DateOnly)
	}
	return line
}

// unitExitText is a not-over answer with no reason line: the exit status
// the command gave.
func unitExitText(u *removal.UnitRecord) string {
	if u.Exit != nil {
		return fmt.Sprintf("(exit %d)", *u.Exit)
	}
	return "(no reason given)"
}
