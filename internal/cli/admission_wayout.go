package cli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
)

// wayOutHintMax is how many characters of [session.admission] way_out a
// refusal prints.
const wayOutHintMax = 200

const (
	wayOutHeading = "way out (the opportunistic reap has already run; nothing here is removed):"
	// The command names one instance: over a whole workspace it asks GitHub
	// about every unlanded branch.
	wayOutClosing = "pull requests weren't checked here; run 'niwa reap --verdict-only <instance>' for every check and path of one instance."
)

// wayOutBlock returns the block a refused launch ends with: what a reap would
// remove, what it keeps and why, and the workspace's own hint. It runs one
// verdict-only pass, which removes nothing, and only the refusing path calls
// it. The pass asks GitHub nothing: a launch can be refused many times an hour,
// and every one would send the same questions. When the pass can't judge, the
// block says so and points at the command.
func wayOutBlock(workspaceRoot string) string {
	hint := workspaceWayOutHint(workspaceRoot)
	jobsDir, jobsErr := passJobsRoot()
	res, err := runPass(context.Background(), workspaceRoot, removalpass.PassVerdictOnly,
		removalpass.PassScope{JobsDir: jobsDir, JobsErr: jobsErr, Now: time.Now(), NoPullLookups: true})
	if err != nil || res.SettingsInvalid {
		return formatWayOut(nil, false, hint)
	}
	return formatWayOut(res.Verdicts, true, hint)
}

// formatWayOut renders the block. judged is false when the verdict pass
// couldn't judge. No line carries a size or a path.
func formatWayOut(vs []removalpass.UnitVerdict, judged bool, hint string) string {
	var b strings.Builder
	b.WriteString(wayOutHeading + "\n")
	if !judged {
		b.WriteString("  the verdict pass could not judge the instances; run 'niwa reap --verdict-only <instance>' with any one of them to see why.\n")
		return strings.TrimSuffix(b.String(), "\n")
	}
	var reap, kept []removalpass.UnitVerdict
	for _, u := range vs {
		if u.Reached && u.Verdict.Kind == removal.Reap {
			reap = append(reap, u)
		} else {
			kept = append(kept, u)
		}
	}
	if len(reap) == 0 {
		b.WriteString("  reap would remove: none\n")
	} else {
		b.WriteString("  reap would remove:\n")
		for _, u := range reap {
			fmt.Fprintf(&b, "    %s\n", removal.ScrubEvidence(u.Name, removalpass.VerdictNameMax))
		}
	}
	noun := "instances"
	if len(kept) == 1 {
		noun = "instance"
	}
	fmt.Fprintf(&b, "  reap keeps %d %s:\n", len(kept), noun)
	for _, u := range kept {
		name := removal.ScrubEvidence(u.Name, removalpass.VerdictNameMax)
		if !u.Reached {
			fmt.Fprintf(&b, "    %s: %s\n", name, u.VerdictLabel())
			continue
		}
		c, ok := u.Verdict.First()
		if !ok {
			fmt.Fprintf(&b, "    %s: kept\n", name)
			continue
		}
		fmt.Fprintf(&b, "    %s: %s check: %s\n", name, c.Name, removal.ScrubEvidence(c.Evidence, removalpass.VerdictEvidenceMax))
	}
	b.WriteString("  " + wayOutClosing + "\n")
	if hint = scrubWayOutHint(hint); hint != "" {
		b.WriteString("  " + hint + "\n")
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// scrubWayOutHint is the workspace's [session.admission] way_out text as every
// admission message prints it: scrubbed, cut to wayOutHintMax and trimmed.
func scrubWayOutHint(hint string) string {
	return strings.TrimSpace(removal.ScrubEvidence(hint, wayOutHintMax))
}

// workspaceWayOutHint reads the hint from the workspace config. A config that
// doesn't load sets none.
func workspaceWayOutHint(workspaceRoot string) string {
	if cfg, err := sessionlist.LoadWorkspaceConfig(workspaceRoot); err == nil && cfg != nil {
		return cfg.Session.Admission.WayOut
	}
	return ""
}
