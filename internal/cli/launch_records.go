package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// dispatchPlace names the session behind a dispatch niwa detected an agent
// for (placedAct), for the launch record and for --pass-on, so a manager
// dispatched before caller keys is recorded as the session that dispatched
// the worker (launchRecordParentDispatch). It places the caller as niwa stop
// and niwa cleanup do, by caller key or, for a keyless dispatched session, by
// its Claude Code session record, looked up in the mappings it is given.
// Dispatch's own rules, the lineage links and the authority cap among them,
// read the walk and the caller key directly and don't change with it. A
// variable so tests can fix the placement.
var dispatchPlace = callerplace.PlaceWithSessionRecordIn

// evidenceUnrecordablePlacement is the evidence dispatch records when its
// caller's placement can't stand in a record.
const evidenceUnrecordablePlacement = "placement could not be recorded"

// placedAct is act with its session named: by key, the caller key, when the
// caller has one, or by dispatchPlace, which knows a keyless dispatched session
// by its Claude Code session record. A person's act, and an agent neither
// sees, stay as they are, and so does one whose session couldn't be looked up.
// The error for that comes from agentCaller, for --pass-on too, when the
// records can't be read at all or the caller has a key or a marker variable to
// look up. A caller with neither stays unnamed when its own record is damaged.
func placedAct(records *dispatchRecords, act attribution.Attribution, key string) attribution.Attribution {
	switch {
	case act.IsPerson() || act.Identified():
		return act
	case act.Evidence == callerplace.EvidenceUnmatchedKey:
		if id, _, _ := records.keySession(key); id != "" {
			act.Session, act.Evidence = id, callerplace.EvidenceCallerKey
		}
		return act
	}
	if placed := dispatchPlace(records.root, records.list); placed.Kind == attribution.Agent {
		return placed
	}
	return act
}

// launchRecordAttribution is the attribution dispatch writes in the launch
// record: whose act the dispatch is, as placedAct gives it, or kind unknown with
// evidenceUnrecordablePlacement when the placement can't stand in a record,
// so the record says niwa couldn't tell rather than say nothing.
func launchRecordAttribution(a attribution.Attribution) *attribution.Attribution {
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
func launchRecordParentDispatch(records *dispatchRecords, self string, a *attribution.Attribution) string {
	if a == nil || a.Kind != attribution.Agent || a.Session == "" ||
		!strings.HasPrefix(a.Evidence, callerplace.EvidenceSessionRecordPrefix) {
		return ""
	}
	m, found, _ := records.record(a.Session)
	if !found || m.Origin != workspace.MappingOriginDispatch || m.CallerKeySHA256 != "" ||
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
		removal.ScrubEvidence(instance, removalpass.VerdictNameMax))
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
		removal.ScrubEvidence(instance, removalpass.VerdictNameMax))
}

// warnUnlinkedWorker prints an unlinked-worker warning, naming instance, when
// the caller is an agent session (callerAgent) that niwa stop, cleanup and
// retire would refuse this worker. It asks what those commands ask: is the
// worker's dispatch in the subtree of the session they place the caller as
// (place). That the worker has some dispatcher isn't enough, since a dispatch
// inside an instance is linked to that instance's dispatch whoever ran it.
// It runs once the worker's lineage entry and mapping are written and its
// launch record was tried, so it reads the links those commands will. A
// person gets nothing, since a person can stop the worker anyway, and links
// that can't be read print nothing, since niwa can't tell.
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
