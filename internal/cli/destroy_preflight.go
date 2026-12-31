package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// destroyPreflight finds the instances among instanceDirs that something
// still needs, before destroy prompts or removes anything. Two things keep an
// instance. One is a session Claude Code lists as running: the Claude session
// mapped to it and, when it has one, any other session working inside it. The
// other is the workspace's [session.before_remove] command, asked once per
// instance under step, after the sessions are read: it hears that they ended
// when none of them is running, each reads stopped or gone, and no process is
// left in the instance (removalpass.ReadSessionsEnded). A reading that can't say so
// doesn't keep the instance by itself; it is named beside the command's
// refusal when the command refuses. Every reason is collected, not only the first, so a
// refusal can say everything that stands in the way at once.
//
// list is asked at most once, and only when some instance has a mapped Claude
// session: an instance nobody mapped a session to has no
// owner the listing could report. A listing that fails is itself a reason for
// each instance that has a mapped session, since niwa can't then tell whether
// that session is running. So is a mapping, or a running session's directory,
// whose path can't be resolved and might be the instance's: an unplaced path
// never reads as no session. And so is a damaged session record that may name the
// instance (removalpass.UnreadMayName): the command isn't asked then, since it
// is told the instance's sessions and niwa doesn't know them all. So is a session
// started for the instance that has no session record and is still listed, which
// takes a listing of its own (removalpass.UnrecordedSessionWhy).
//
// A third is a wake niwa owes a session of the instance, or gave up on
// (removalpass.OwedWakeItems), read after the command was asked.
//
// It prints none of what it found: the caller reports that. w takes only the
// warnings the gate's secrets give, such as stored values that may be stale,
// which the caller couldn't know of otherwise.
func destroyPreflight(w io.Writer, workspaceRoot string, instanceDirs []string, step string, list removalpass.ClaudeSessionLister) []removalpass.DestroyKept {
	cc := newClaudeCalls(workspaceRoot)
	defer cc.Close()
	return removalpass.PreflightKept(removalpass.PreflightRun{
		Calls: cc, Root: workspaceRoot, Dirs: instanceDirs, Step: step, List: list, Out: w, Grace: idleGraceWarning,
		JobsRoot: oneUnitJobsRoot, OwedWakes: true,
		Processes: func() *removal.Listing {
			return removalpass.ListProcessesFunc(context.Background(), removal.NewProcessEnv(os.Getenv("PATH"), workspaceRoot))
		},
	})
}

// reportDestroyKept lists every kept instance with its reasons. With force
// the reasons are printed as overridden; without it, as what stopped the
// destroy.
func reportDestroyKept(w io.Writer, kept []removalpass.DestroyKept, force bool) {
	for _, k := range kept {
		name := removalpass.SanitizeRemovalGateText(filepath.Base(k.Instance), 80)
		if force {
			fmt.Fprintf(w, "niwa: --force overrides what still needs %s:\n", name)
		} else if k.Answer == clidoc.AnswerCouldNotCheck {
			// Nothing was found: a check couldn't run, so the kept line
			// says that rather than that the instance is needed.
			fmt.Fprintf(w, "niwa: %s was kept because a check couldn't run:\n", name)
		} else {
			fmt.Fprintf(w, "niwa: %s is still needed:\n", name)
		}
		for _, r := range k.Reasons {
			fmt.Fprintf(w, "  - %s\n", r)
		}
		if force && k.GateUnasked {
			fmt.Fprintln(w, "  - the workspace's own check ([session.before_remove]) wasn't asked, and niwa doesn't know what it would have kept; to get its answer, repair the file first and run the command again")
		}
		if force && k.Damaged != "" {
			fmt.Fprintf(w, "  - %s stays in .niwa/sessions and can hold up other removals until it is repaired or moved out\n", k.Damaged)
		}
	}
}
