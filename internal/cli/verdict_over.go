package cli

import (
	"fmt"
	"strings"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// verdictOverLines are the text lines for a unit's over question, each
// string scrubbed.
func verdictOverLines(o *removalpass.VerdictOver) []string {
	if o == nil {
		return nil
	}
	scrub := func(s string) string { return removal.ScrubEvidence(s, removalpass.VerdictEvidenceMax) }
	var lines []string
	switch o.State {
	case clidoc.OverStateAsked:
		line := "  over command: " + strings.ReplaceAll(o.Answer, "_", " ")
		if o.Exit >= 0 {
			line += fmt.Sprintf(" (exit %d)", o.Exit)
		}
		if o.Reason != "" {
			line += ": " + scrub(o.Reason)
		}
		if o.Note != "" {
			line += "; " + scrub(o.Note)
		}
		lines = append(lines, line)
		if o.Mark != nil {
			lines = append(lines, "  mark it would write: "+markSummary(o.Mark))
		} else {
			lines = append(lines, "  mark it would write: none")
		}
	case clidoc.OverStateNoCommand:
		lines = append(lines, "  over command: none configured, not asked")
	case clidoc.OverStateWorking:
		line := "  over command: not asked, its session is working"
		if o.Note != "" {
			line += " (" + scrub(o.Note) + ")"
		}
		lines = append(lines, line)
	case clidoc.OverStateMarked:
		lines = append(lines, "  over command: not asked, it carries a valid mark")
		if o.Mark != nil {
			lines = append(lines, "  mark: "+markSummary(o.Mark))
		}
	default:
		lines = append(lines, "  over command: not asked: "+scrub(o.Note))
	}
	return lines
}

// markSummary is one line naming what a mark records, every string
// scrubbed.
func markSummary(m *removal.Mark) string {
	j := removalpass.VerdictMarkJSON(m)
	s := fmt.Sprintf("marked at %s by %s (niwa %s)", j.MarkedAt, j.MarkedBy.Writer, j.MarkedBy.Niwa)
	if len(j.Basis.Sessions) > 0 {
		s += "; sessions " + strings.Join(j.Basis.Sessions, " ")
	}
	if len(j.Basis.Branches) > 0 {
		var bs []string
		for _, b := range j.Basis.Branches {
			bs = append(bs, b.Repo+" "+b.Name+" "+b.Head)
		}
		s += "; branches " + strings.Join(bs, ", ")
	}
	return s
}
