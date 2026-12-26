package cli

import (
	"fmt"
	"io"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// printVerdictsText prints each unit's verdict: its name and verdict, every
// keeping check in rule order with its paths and evidence, and the class of
// every path, directories whose entries share a class collapsed into one
// line. Every unit-sourced string passes removal.ScrubEvidence first; no file
// contents are read or printed.
func printVerdictsText(w io.Writer, vs []removalpass.UnitVerdict) {
	for _, u := range vs {
		fmt.Fprintf(w, "%s: %s\n", removal.ScrubEvidence(u.Name, removalpass.VerdictNameMax), u.VerdictLabel())
		if !u.Reached {
			continue
		}
		for _, line := range verdictOverLines(u.Over) {
			fmt.Fprintln(w, line)
		}
		for _, c := range u.Verdict.Checks {
			fmt.Fprintf(w, "  %s check: %s\n", c.Name, removal.ScrubEvidence(c.Evidence, removalpass.CheckEvidenceMax(c.Name)))
			for _, p := range c.Paths {
				fmt.Fprintf(w, "    %s\n", removal.ScrubEvidence(p, removalpass.VerdictPathMax))
			}
		}
		for _, tree := range u.Verdict.Trim {
			fmt.Fprintf(w, "  trim: %s (idle build tree)\n", removal.ScrubEvidence(tree, removalpass.VerdictPathMax))
		}
		for _, k := range u.Verdict.TrimKept {
			fmt.Fprintf(w, "  build tree kept: %s: %s\n",
				removal.ScrubEvidence(k.Tree, removalpass.VerdictPathMax), removal.ScrubEvidence(k.Reason, removalpass.VerdictEvidenceMax))
		}
		paths := removalpass.CollapsePaths(u.Verdict.Paths)
		if len(paths) == 0 {
			continue
		}
		fmt.Fprintf(w, "  paths:\n")
		for _, pc := range paths {
			notice := ""
			if pc.Notice != "" {
				notice = " (" + string(pc.Notice) + ")"
			}
			fmt.Fprintf(w, "    %s %s%s\n", removal.ScrubEvidence(pc.Path, removalpass.VerdictPathMax), pc.Class, notice)
		}
	}
}

// printLookupStop says, once and after every verdict, why a run stopped asking
// GitHub and which units it left without that check. A branch's own line only
// says it wasn't checked. A name here is no verdict, which stays on the
// instance's own line: normally a keep, but the missing lookup keeps nothing
// when a release, another live remote branch or a merged pull request the run
// had already read covers the commits, an instance whose time ran out prints as
// not finished, and in three cases a `scan` check reports the commits instead
// of a `forge` one: a branch no remote branch holds (`held`), commits checked
// out without a branch (`held`) and commits niwa refused to count
// (`could-not-check`). The `forge` check itself is answered `held`, not
// `could-not-check`, when the run stopped after the question about the remote
// branch and before the one about the commit.
func printLookupStop(w io.Writer, s *removalpass.LookupStop) {
	if s == nil {
		return
	}
	fmt.Fprintf(w, "%s, so niwa stopped asking about pull requests. Instances with a branch it didn't look up:\n",
		removal.ScrubEvidence(removalpass.LookupStopText(s.Reason, s.Limit), removalpass.VerdictEvidenceMax))
	for _, name := range s.NotChecked {
		fmt.Fprintf(w, "  %s\n", removal.ScrubEvidence(name, removalpass.VerdictNameMax))
	}
}

// recordAnswer is the removal answer of a unit record, from its verdict and
// the class of each check that kept it. A unit the rule never judged has
// none. A unit the rule let go but an acting step kept (KeptReason) answers
// by the class stored beside the reason, held when the record has none.
func recordAnswer(u *removal.UnitRecord) string {
	switch {
	case u.Verdict == "":
		return ""
	case u.Verdict == removal.Reap.String() && u.KeptReason == "":
		return clidoc.AnswerRemoved
	}
	held, failed := false, false
	for _, k := range u.KeptBy {
		if k.Held() {
			held = true
		} else {
			failed = true
		}
	}
	if u.KeptReason != "" {
		// A record written before the class existed has none: held.
		if u.KeptReasonClass == removal.UnitClassCouldNotCheck {
			failed = true
		} else {
			held = true
		}
	}
	return clidoc.Combine(held || !failed, failed)
}
