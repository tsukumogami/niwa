package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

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
	// StoreUnread counts the instances that stayed because the workspace's
	// session records couldn't be read while the pass ran.
	StoreUnread int
}

// countPass gathers the counts for the pass res over the workspace at root:
// the stopped units from the unit records as the pass left them, the rest
// from res.
func countPass(workspaceRoot string, res removalpass.PassResult) passCounts {
	c := passCounts{Reaped: res.Reaped, Trimmed: res.Trimmed, StoreUnread: len(res.StoreUnread)}
	kept := map[string]string{}
	for _, k := range res.Kept {
		if kept[k.Name] != clidoc.AnswerHeld {
			kept[k.Name] = k.Answer()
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
		if o.NotReached() {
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
	line := "niwa: " + c.tail() + c.warningLine()
	if c.StoreUnread > 0 {
		line += "\nniwa: warning: " + c.unreadText()
	}
	return line
}

// unreadText says that the session records couldn't be read and how many
// instances stayed because of it: the last line of a dispatch's pass, and the
// error niwa reap ends with.
func (c passCounts) unreadText() string {
	return fmt.Sprintf("the workspace's session records couldn't be read, so %d %s stayed that might have gone; run niwa reap once .niwa/sessions can be read again",
		c.StoreUnread, plural(c.StoreUnread, "instance", "instances"))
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
		return []string{removal.ScrubEvidence(r.Reason, removalpass.UnitEvidenceMax)}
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
		if len(k.Paths) > 0 && (k.Evidence == "" || !removalpass.JobPaths(k.Paths)) {
			paths := make([]string, len(k.Paths))
			for i, p := range k.Paths {
				paths[i] = removal.ScrubEvidence(p, removalpass.UnitEvidenceMax)
			}
			return strings.Join(paths, ", ")
		}
		return removal.ScrubEvidence(k.Evidence, removalpass.UnitEvidenceMax)
	}
	keptBy := func(prefix string) []string {
		switch {
		case u.Disagreement != nil:
			return []string{fmt.Sprintf("%s by a disagreement: %s refused: %s", prefix,
				removal.ScrubEvidence(u.Disagreement.Step, 80), removal.ScrubEvidence(u.Disagreement.Message, removalpass.GateReasonMax))}
		case len(u.KeptBy) > 0:
			out := []string{fmt.Sprintf("%s by %s: %s", prefix, removal.ScrubEvidence(string(u.KeptBy[0].Check), 40), keepDetail(u.KeptBy[0]))}
			for _, k := range u.KeptBy[1:] {
				out = append(out, fmt.Sprintf("also kept by %s: %s", removal.ScrubEvidence(string(k.Check), 40), keepDetail(k)))
			}
			return out
		case u.KeptReason != "":
			return []string{prefix + ": " + removal.ScrubEvidence(u.KeptReason, removalpass.GateReasonMax)}
		}
		return nil
	}
	switch u.State {
	case removal.UnitNotOver:
		if reason := removal.ScrubEvidence(u.Reason, removalpass.UnitReasonMax); reason != "" {
			lines = append(lines, stopped("not over: "+reason))
		} else {
			lines = append(lines, stopped("not over "+unitExitText(u)))
		}
	case removal.UnitUnknown:
		switch {
		case u.Answer == removal.UnitAnswerOver && u.Note != "":
			// The command did answer, so what stopped the mark comes first:
			// its own reason or exit would say nothing about it.
			lines = append(lines, stopped("over, but not marked: "+removal.ScrubEvidence(u.Note, removalpass.UnitEvidenceMax)))
		case u.Reason != "":
			lines = append(lines, stopped("unknown: "+removal.ScrubEvidence(u.Reason, removalpass.UnitReasonMax)))
		case u.Exit != nil:
			lines = append(lines, stopped(fmt.Sprintf("unknown (exit %d)", *u.Exit)))
		case u.Note != "":
			lines = append(lines, stopped("unknown: "+removal.ScrubEvidence(u.Note, removalpass.UnitEvidenceMax)))
		default:
			lines = append(lines, stopped("unknown"))
		}
	case removal.UnitNoCommand:
		lines = append(lines, stopped("no over command configured"))
	case removal.UnitNotAsked:
		lines = append(lines, stopped("not asked: "+removal.ScrubEvidence(u.Skipped, removalpass.UnitEvidenceMax)))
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
		lines = append(lines, removal.ScrubEvidence(*u.MarkVoided, removalpass.UnitEvidenceMax))
	} else if u.MarkNote != "" {
		lines = append(lines, removal.ScrubEvidence(u.MarkNote, removalpass.UnitEvidenceMax))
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
	if owner := removal.ScrubEvidence(h.Owner, removalpass.UnitReasonMax); owner != "" {
		line += " (owner " + owner + ")"
	}
	if reason := removal.ScrubEvidence(h.Reason, removalpass.UnitReasonMax); reason != "" {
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
