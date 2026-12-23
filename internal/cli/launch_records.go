package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessiontranscript"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// launchRecordGrace is how young a launch record is kept regardless of its
// transcript. A dispatch writes its record once it has captured the session
// id, which can be before Claude Code has written the first line of the
// transcript, and a reap running alongside it must not read that gap as a
// transcript that is gone.
const launchRecordGrace = time.Hour

// sweepLaunchRecords removes the launch records whose transcripts Claude Code
// no longer holds, and keeps every other one. It returns how many it removed.
//
// A record is the only way back into a worker's launch posture once its
// instance is gone, so the rule only ever removes on positive evidence: the
// transcript's path answers "does not exist" under a projects directory that
// does. The projects directory is the one Claude Code writes to: under
// CLAUDE_CONFIG_DIR when it is set, under home's .claude otherwise. A
// transcript that exists, a projects directory that is missing or can't be
// read, a home that can't be found, a CLAUDE_CONFIG_DIR that isn't an
// absolute path, an agent whose transcripts niwa
// doesn't know how to find, and a record younger than launchRecordGrace all
// keep the record. A file that isn't a record niwa can read is kept with one
// warning line naming it, and the sweep goes on with the others. A path or
// error a warning names passes removal.ScrubEvidence first: a record's
// file name and its decode error come from whatever wrote the file.
func sweepLaunchRecords(workspaceRoot, home string, w io.Writer, now time.Time) int {
	entries, err := workspace.ListLaunchRecords(workspaceRoot)
	if err != nil {
		fmt.Fprintf(w, "niwa: warning: could not read the launch store %s: %s\n",
			removal.ScrubEvidence(workspace.LaunchDir(workspaceRoot), 400), removal.ScrubEvidence(err.Error(), 400))
		return 0
	}
	if len(entries) == 0 {
		return 0
	}
	// Transcripts sit under CLAUDE_CONFIG_DIR when it is set, as Claude Code
	// writes them. A relative value is no evidence of anything: claudeconfig
	// reads it as unset, but a transcript missing from ~/.claude would then
	// remove a record whose transcript sits wherever Claude Code put it, so
	// the sweep keeps every record instead. A directory that isn't absolute
	// is no evidence either.
	claudeDir := claudeconfig.Dir(home, os.Getenv)
	projectsReadable := false
	if !claudeconfig.IgnoredRelative(os.Getenv) && filepath.IsAbs(claudeDir) {
		if info, err := os.Stat(filepath.Join(claudeDir, "projects")); err == nil && info.IsDir() {
			projectsReadable = true
		}
	}
	removed := 0
	for _, e := range entries {
		path := filepath.Join(workspace.LaunchDir(workspaceRoot), e.Name)
		if e.Err != nil {
			fmt.Fprintf(w, "niwa: warning: kept launch record %s: %s\n",
				removal.ScrubEvidence(path, 400), removal.ScrubEvidence(e.Err.Error(), 400))
			continue
		}
		rec := e.Record
		if !workspace.ValidSessionID(rec.SessionID) || !validInstanceName(rec.InstanceName) {
			fmt.Fprintf(w, "niwa: warning: kept launch record %s: it does not name a valid session and instance\n",
				removal.ScrubEvidence(path, 400))
			continue
		}
		if !projectsReadable {
			continue
		}
		if ag, err := agent.ParseAgent(rec.Agent); err != nil || ag != agent.AgentClaude {
			continue
		}
		if now.Sub(rec.WrittenAt) < launchRecordGrace {
			continue
		}
		// Only a session with no file at all loses its record. One niwa can't
		// read, or doesn't accept as this worker's, isn't proof the
		// transcript is gone.
		_, err := sessiontranscript.Find(sessiontranscript.Query{
			ClaudeDir: claudeDir, Instance: filepath.Join(workspaceRoot, rec.InstanceName), SessionID: rec.SessionID, Deep: true,
		})
		var missing *sessiontranscript.NotFoundError
		if !errors.As(err, &missing) || len(missing.Rejected) > 0 {
			continue
		}
		if err := workspace.RemoveLaunchRecord(workspaceRoot, rec.DispatchID); err != nil {
			fmt.Fprintf(w, "niwa: warning: could not remove launch record %s: %s\n",
				removal.ScrubEvidence(path, 400), removal.ScrubEvidence(err.Error(), 400))
			continue
		}
		removed++
	}
	return removed
}

// validInstanceName reports whether name is one path component naming an
// instance under the workspace root, so a record can't point the transcript
// lookup anywhere else.
func validInstanceName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, `/\`)
}

// dispatchPlace places niwa dispatch's caller for the launch record, so the
// dispatch mode records who chose it as a later change records its setter,
// and for --pass-on, which only a person may give, and so a manager
// dispatched before caller keys is recorded as the session that dispatched
// the worker (launchRecordParentDispatch). It places the caller as niwa stop
// and niwa cleanup do, by caller key or, for a keyless dispatched session, by
// its Claude Code session record. Beyond that, dispatch's own rules, the
// lineage links and the authority cap among them, read the walk and the
// caller key directly and don't change with it. A variable so tests can fix
// the placement.
var dispatchPlace = func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }

// evidenceUnrecordablePlacement is the evidence dispatch records when its
// caller's placement can't stand in a record.
const evidenceUnrecordablePlacement = "placement could not be recorded"

// launchRecordAttribution is the attribution dispatch writes in the launch
// record: its caller's placement, or kind unknown with
// evidenceUnrecordablePlacement when the placement can't stand in a record,
// so the record says niwa couldn't tell rather than say nothing.
func launchRecordAttribution(root string) *attribution.Attribution {
	a := dispatchPlace(root)
	if a.Check(workspace.ValidSessionID) != nil {
		a = attribution.Attribution{Kind: attribution.Unknown, Evidence: evidenceUnrecordablePlacement}
	}
	return &a
}

// launchRecordParentDispatch is the dispatch id the launch record keeps as
// the dispatching session's, for a caller placed by its Claude Code session
// record, or "" for any other caller. Such a caller is a keyless
// manager niwa dispatched: its lineage links are recorded as stripped or
// none, since no caller key identified it, so without this nothing ties the
// worker to it, and niwa stop, cleanup and retire would refuse the manager
// its own worker. The id comes from the manager's session mapping, which
// must be dispatch-written, hold no caller key hash and name a dispatch
// other than self, the worker's own. callerplace.ReadLinks applies the same
// rule when it follows the link; change the two together.
func launchRecordParentDispatch(root, self string, a *attribution.Attribution) string {
	if a == nil || a.Kind != attribution.Agent || a.Session == "" ||
		!strings.HasPrefix(a.Evidence, callerplace.EvidenceSessionRecordPrefix) {
		return ""
	}
	m, err := workspace.ReadSessionMapping(root, a.Session)
	if err != nil || m.Origin != workspace.MappingOriginDispatch || m.CallerKeySHA256 != "" ||
		!authority.ValidDispatchID(m.DispatchID) || m.DispatchID == self {
		return ""
	}
	return m.DispatchID
}

// printUnlinkedWorkerWarning prints what dispatch says, with the worker's
// instance name, when no link niwa stop, cleanup and retire follow ties the
// worker to its calling session and niwa can't place that session
// (printPlacedUnlinkedWorkerWarning is for one it can). Two callers mostly
// get it, and it has to fit both: a manager niwa dispatched before caller
// keys, which can't dispatch itself again and so is told who can, and a
// Claude Code session a person started. Any other agent caller niwa can't
// place gets it too, such as one whose caller key matches no session of this
// workspace, which is why it says to dispatch in this workspace. It names no flag and no variable to set: --parent-from records a link
// those commands don't follow, and a variable set by hand is the caller's
// own claim.
func printUnlinkedWorkerWarning(stderr io.Writer, instance string) {
	fmt.Fprintf(stderr, "niwa dispatch: warning: the worker in %s is launched, but no link niwa trusts ties it to the calling session, "+
		"so the calling session can't stop or clean up this worker (niwa stop, cleanup and retire refuse it); "+
		"a person can, from a terminal outside any agent session. "+
		"A session niwa dispatch starts carries a caller key that links its workers to it: "+
		"dispatching the calling session again in this workspace (a person or the session that dispatched it can), "+
		"or starting it with niwa dispatch for a session a person started, "+
		"lets it stop and clean up the workers it dispatches after that\n",
		removal.ScrubEvidence(instance, verdictNameMax))
}

// printPlacedUnlinkedWorkerWarning is printUnlinkedWorkerWarning for a
// calling session niwa can place. Dispatching that session again would change
// nothing, so it says which dispatches do link a worker to it: this one named
// another parent with --parent-from, ran inside an instance that isn't the
// session's own, or couldn't write the launch record that holds a keyless
// manager's only link.
func printPlacedUnlinkedWorkerWarning(stderr io.Writer, instance string) {
	fmt.Fprintf(stderr, "niwa dispatch: warning: the worker in %s is launched, but no link niwa trusts ties it to the calling session, "+
		"so the calling session can't stop or clean up this worker (niwa stop, cleanup and retire refuse it); "+
		"a person can, from a terminal outside any agent session. "+
		"The calling session can stop and clean up the workers it dispatches from the workspace root or from its own instance, without --parent-from, when niwa can write their launch records\n",
		removal.ScrubEvidence(instance, verdictNameMax))
}

// warnUnlinkedWorker prints an unlinked-worker warning, naming instance, when
// the caller is an agent session (callerAgent) that niwa stop, cleanup and
// retire would refuse this worker. It asks what those commands ask: is the
// worker's dispatch in the subtree of the session they place the caller as
// (place). That the worker has some dispatcher isn't enough, since a dispatch
// inside an instance is linked to that instance's dispatch whoever ran it.
// It runs once the worker's lineage entry and mapping are written and its
// launch record was tried, so it reads the links those commands will. A
// person at a terminal gets nothing, since a person can stop the worker
// anyway, and links that can't be read print nothing, since niwa can't tell.
func warnUnlinkedWorker(stderr io.Writer, root, dispatch, instance string, callerAgent bool, place *attribution.Attribution) {
	if !callerAgent {
		return
	}
	if place == nil || !place.Identified() {
		printUnlinkedWorkerWarning(stderr, instance)
		return
	}
	links, err := callerplace.ReadLinks(root)
	if err != nil || links.SubtreeDispatches(place.Session)[dispatch] {
		return
	}
	printPlacedUnlinkedWorkerWarning(stderr, instance)
}
