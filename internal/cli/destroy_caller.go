package cli

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// destroyPlace places the caller of niwa destroy against the workspace at
// root. A variable so a test can place its caller.
var destroyPlace = func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }

// destroyRefusal is a refusal of destroy's caller check, whose line is the
// whole text a person reads. Its document's detail is the line without the
// leading "niwa: ".
type destroyRefusal struct {
	reason string
	text   string
}

func (e *destroyRefusal) Error() string         { return e.text }
func (e *destroyRefusal) RefusalReason() string { return e.reason }
func (e *destroyRefusal) RefusalDetail() string { return strings.TrimPrefix(e.text, "niwa: ") }

func destroyRefuse(reason, format string, args ...any) error {
	return &destroyRefusal{reason: reason, text: "niwa: " + fmt.Sprintf(format, args...)}
}

// destroyUndone is what every caller refusal of destroy leaves as it was.
const destroyUndone = "nothing was destroyed"

// destroySession is one session that records the instance destroy was
// given: a mapped session, or a worker's lineage entry, which outlives the
// mapping once the worker has ended and been reaped.
type destroySession struct {
	session  string
	dispatch string
	mapped   bool
}

// destroyInstanceSessions is every session that records the instance at
// instanceDir under root: the session mappings whose instance it is and the
// lineage entries that name it. A mapping that names it by path or by name
// alone counts, since counting more sessions only makes the check stricter.
// An entry that can't be read names no instance and is left out.
func destroyInstanceSessions(root, instanceDir string) ([]destroySession, error) {
	mappings, err := workspace.ListSessionMappings(root)
	if err != nil {
		return nil, err
	}
	entries, err := workspace.ListLineageEntries(root)
	if err != nil {
		return nil, err
	}
	name := filepath.Base(instanceDir)
	clean := filepath.Clean(instanceDir)
	var out []destroySession
	for _, m := range mappings {
		if (m.InstancePath != "" && filepath.Clean(m.InstancePath) == clean) || m.InstanceName == name {
			out = append(out, destroySession{session: m.SessionID, dispatch: m.DispatchID, mapped: true})
		}
	}
	for _, r := range entries {
		if r.Err != nil || r.Entry.Parsed.Entry.Instance != name {
			continue
		}
		out = append(out, destroySession{session: r.Entry.Parsed.Entry.SessionID, dispatch: r.DispatchID})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].session < out[j].session })
	return out, nil
}

// destroyCallerRefusal is the refusal for a caller, placed as place, that
// may not destroy the instance at instanceDir, or nil when it may. A person
// may destroy any instance. An identified agent may destroy an instance that
// at least one session records when every such session is in its dispatch
// subtree: a mapped session through Subtree, and a worker whose mapping is
// gone through its lineage entry's dispatch. An instance no session records
// (one made by hand, or before lineage) is a person's to destroy, and an
// unidentified agent or a caller niwa can't place destroys nothing. The
// check runs before the instance's lock, the pre-removal checks and the
// scan, and --force doesn't reach it.
func destroyCallerRefusal(root, instanceDir string, place attribution.Attribution) error {
	return instanceCallerRefusal(verbDestroy, root, instanceDir, place)
}

// instanceVerb is a command that removes an instance, as its caller
// refusals word it: niwa <cmd> <name>, "<cmd>s nothing", "nothing was
// <past>".
type instanceVerb struct{ cmd, past string }

var (
	verbDestroy = instanceVerb{cmd: "destroy", past: "destroyed"}
	verbReset   = instanceVerb{cmd: "reset", past: "reset"}
)

// instanceCallerRefusal is destroyCallerRefusal for any command that removes
// an instance, destroy and reset among them: the same rules, worded for v.
func instanceCallerRefusal(v instanceVerb, root, instanceDir string, place attribution.Attribution) error {
	name := filepath.Base(instanceDir)
	run := v.cmd + " " + name
	undone := "nothing was " + v.past
	switch {
	case place.IsPerson():
		return nil
	case place.Kind == attribution.Unknown:
		return destroyRefuse(clidoc.ReasonCallerUnplaced, "cannot %s %s: niwa can't place this caller as a person at a terminal or as a dispatched session (%s), so it %ss nothing; %s%s; %s", v.cmd, name, place.Evidence, v.cmd, personRuns(run), unattendedAdds(place, v.cmd), undone)
	case !place.Identified():
		return destroyRefuse(clidoc.ReasonUnboundSession, "cannot %s %s: this runs in an agent session niwa can't place (%s): it carries no caller key, and niwa can't match its Claude Code session to a record niwa dispatch wrote (%s); %s, so %s; %s", v.cmd, name, place.Evidence, unplacedAgentRoute, unplacedAgentRefusedEverywhere, personRuns(run), undone)
	}
	sessions, err := destroyInstanceSessions(root, instanceDir)
	if err != nil {
		return destroyRefuse(retaskStateUnknown, "cannot %s %s: the session mappings or lineage entries can't be read, so niwa can't tell which sessions the instance holds (%v); %s", v.cmd, name, err, undone)
	}
	if len(sessions) == 0 {
		return destroyRefuse(clidoc.ReasonNotDispatched, "cannot %s %s: no session mapping or lineage entry records the instance, so nothing places it in the dispatch subtree of session %s, which runs this; %s; %s", v.cmd, name, place.Session, personRuns(run), undone)
	}
	links, err := callerplace.ReadLinks(root)
	if err != nil {
		return destroyRefuse(retaskStateUnknown, "cannot %s %s: the session mappings or lineage entries can't be read, so niwa can't tell which sessions %s dispatched (%v); %s", v.cmd, name, place.Session, err, undone)
	}
	subtree := links.Subtree(place.Session)
	dispatches := links.SubtreeDispatches(place.Session)
	for _, s := range sessions {
		if s.mapped && subtree[s.session] {
			continue
		}
		if !s.mapped && dispatches[s.dispatch] {
			continue
		}
		label := "session " + s.session
		if s.session == "" {
			label = "the session of dispatch " + s.dispatch
		}
		route := outsideSubtreeRoute(links, s.session, run)
		if !s.mapped {
			route = destroyEndedRoute(links, s.dispatch, run)
		}
		return destroyRefuse(clidoc.ReasonSessionContext, "cannot %s %s: its %s isn't in the dispatch subtree of session %s, which runs this; %s; %s", v.cmd, name, label, place.Session, route, undone)
	}
	return nil
}

// destroyEndedRoute is outsideSubtreeRoute for a worker whose mapping is
// gone, judged by its lineage entry's dispatch.
func destroyEndedRoute(links callerplace.Links, dispatch, run string) string {
	if links.DispatchHasDispatcher(dispatch) {
		return aboveOrPersonRuns + " niwa " + run + ", since a ! command typed in an agent session runs as that session"
	}
	return outsideSubtreeNoDispatcher + personRuns(run)
}

// destroyWorkspaceRefusal is the refusal for a caller, placed as place, that
// may not destroy the whole workspace at root, which a person removes with
// niwa <run>, or nil when it may. Only a person destroys a workspace: no
// session's dispatch subtree holds the root and every instance in it.
func destroyWorkspaceRefusal(root, run string, place attribution.Attribution) error {
	if place.IsPerson() {
		return nil
	}
	reason := clidoc.ReasonSessionContext
	switch {
	case place.Kind == attribution.Unknown:
		reason = clidoc.ReasonCallerUnplaced
	case !place.Identified():
		reason = clidoc.ReasonUnboundSession
	}
	return destroyRefuse(reason, "cannot destroy the workspace at %s: only a person destroys a whole workspace, and niwa doesn't place this caller as one (%s); %s%s; %s", root, place.Evidence, personRuns(run), unattendedAdds(place, "destroy"), destroyUndone)
}

// unattendedAdds is the route a refusal of command adds for a caller whose
// only mark is that it has no controlling terminal, the one placement the
// machine key lets through, and "" for any other caller.
func unattendedAdds(place attribution.Attribution, command string) string {
	if place.Kind == attribution.Unknown && place.Evidence == callerplace.EvidenceNoTerminal {
		return "; " + unattendedRoute(command)
	}
	return ""
}
