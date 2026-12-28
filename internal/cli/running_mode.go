package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/modecap"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The running mode half of the permission mode cap (dispatch_mode_cap.go). A
// person can switch a session to another mode while it runs, and the gate
// hook keeps the last one it saw (gate_running_mode.go). A worker is held
// within that mode and the one its dispatcher was launched with, both, so a
// wider running mode never lifts the limit the launch mode sets. After a launch
// in bypassPermissions, a session last seen in auto or dontAsk holds its worker to
// that mode, as a launch in it does: a setting of default or acceptEdits becomes
// it, and only plan stays. After a launch in one of those two settings, or with no
// mode niwa knows, auto and dontAsk count as default (rankSeen).

// runningMode is what niwa knows of the mode a dispatcher's session is in now.
// The zero value is a dispatcher it doesn't apply to: one niwa can't name, or
// one whose agent has no permission modes.
type runningMode struct {
	// seen is the mode the session was last seen in, "" when there is none.
	// It can be workspace.RunningModeUnrecognized.
	seen string
	// unsure is why niwa can't tell which mode the session is in now, "" when
	// seen is current.
	unsure string
	// asDefault says that seen counts as default (rankSeen).
	asDefault bool
}

// compared is what the rule compares for the running mode: nothing when no mode
// was seen. One niwa doesn't know counts as default.
func (r runningMode) compared() []modecap.Dispatcher {
	switch {
	case r.seen == "":
		return nil
	case r.asDefault, r.seen == workspace.RunningModeUnrecognized:
		return []modecap.Dispatcher{{Unknown: true}}
	}
	return []modecap.Dispatcher{{Mode: r.seen}}
}

// tellsMore reports whether a message has to name the running mode beside the
// launch mode, launched.
func (r runningMode) tellsMore(launched string) bool {
	if launched == "" {
		launched = modecap.Default
	}
	return r.unsure != "" || r.seen != "" && r.seen != launched
}

// seenIn is the running mode as a message names it.
func (r runningMode) seenIn() string {
	if r.seen == workspace.RunningModeUnrecognized {
		return "a mode niwa doesn't know, which counts as " + modecap.Default
	}
	if r.asDefault {
		return r.seen + ", which counts as " + modecap.Default + " here"
	}
	return r.seen
}

// describeRunning is describe for a dispatcher whose running mode differs from
// its launch mode, or may.
func (d dispatcherMode) describeRunning(who string) string {
	launched := fmt.Sprintf("%s was launched in %s", who, d.mode)
	switch {
	case d.unknown != "":
		launched = fmt.Sprintf("%s has no permission mode on record (%s), so it counts as %s", who, d.unknown, modecap.Default)
	case d.mode == "":
		launched = fmt.Sprintf("%s was launched with no permission mode, which counts as %s", who, modecap.Default)
	}
	switch {
	case d.running.unsure == "":
		return fmt.Sprintf("%s, and niwa last saw it in %s", launched, d.running.seenIn())
	case d.running.seen == "":
		return fmt.Sprintf("%s, and niwa can't tell which mode it runs in now (%s)", launched, d.running.unsure)
	}
	return fmt.Sprintf("%s, and niwa last saw it in %s but can't tell which mode it runs in now (%s)", launched, d.running.seenIn(), d.running.unsure)
}

// describeOwn names the mode the calling session itself was last seen in, for
// one that runs under an id no dispatcher's session is known by.
func (r runningMode) describeOwn() string {
	switch {
	case r.unsure == "":
		return "niwa last saw the calling session in " + r.seenIn()
	case r.seen == "":
		return fmt.Sprintf("niwa can't tell which mode the calling session runs in now (%s)", r.unsure)
	}
	return fmt.Sprintf("niwa last saw the calling session in %s but can't tell which mode it runs in now (%s)", r.seenIn(), r.unsure)
}

// noteRunningUnknown prints one line for each dispatcher whose running mode
// niwa can't tell, and one for the calling session's own (readRunning), for a
// dispatch whose mode wasn't narrowed: a narrowed one says it in its own line.
// Each names the modes dispatch went by, and speaks of no comparison: a worker
// whose agent has no permission modes was allowed by them, not compared. The
// modes of each dispatcher with no line of its own are in the last line: the
// calling session's, or the last dispatcher's where that one isn't printed.
func (c *modeCap) noteRunningUnknown(warn io.Writer) {
	if c == nil {
		return
	}
	last := -1
	for i, d := range c.dispatchers {
		if d.running.unsure != "" {
			last = i
		}
	}
	for i, d := range c.dispatchers {
		if d.running.unsure == "" {
			continue
		}
		by := []string{d.launchedWith("it")}
		if d.running.seen != "" {
			by = append(by, "the one niwa last saw it in, "+d.running.seenIn())
		}
		if c.own.seen != "" {
			by = append(by, "the one niwa last saw the calling session in, "+c.own.seenIn())
		}
		if i == last && c.own.unsure == "" {
			by = append(by, c.modesWithNoLine("the calling session", "the dispatch that made the instance")...)
		}
		fmt.Fprintf(warn, "niwa dispatch: niwa can't tell which permission mode dispatch %s runs in now (%s), so dispatch went by %s\n",
			d.dispatchID, d.running.unsure, strings.Join(by, ", and by "))
	}
	if c.own.unsure == "" {
		return
	}
	var by []string
	if c.own.seen != "" {
		by = append(by, "the one niwa last saw it in, "+c.own.seenIn())
	}
	fmt.Fprintf(warn, "niwa dispatch: niwa can't tell which permission mode the calling session runs in now (%s), so dispatch went by %s\n",
		c.own.unsure, strings.Join(append(by, c.modesWithNoLine("its dispatcher", "its dispatcher")...), ", and by "))
}

// modesWithNoLine names the modes of each dispatcher noteRunningUnknown prints
// no line for, as things dispatch went by. caller and maker are what the line
// calls the two niwa may have no dispatch id for: the calling session and the
// dispatch that made the instance.
func (c *modeCap) modesWithNoLine(caller, maker string) []string {
	var by []string
	for _, d := range c.dispatchers {
		if d.running.unsure != "" {
			continue
		}
		who := caller
		switch {
		case d.dispatchID != "":
			who = "dispatch " + d.dispatchID
		case d.madeInstance:
			who = maker
		}
		by = append(by, d.launchedWith(who))
		if d.running.tellsMore(d.mode) {
			by = append(by, fmt.Sprintf("the one niwa last saw %s in, %s", who, d.running.seenIn()))
		}
	}
	return by
}

// launchedWith names d's launch mode as something dispatch went by. who is the
// dispatcher, as the line names it.
func (d dispatcherMode) launchedWith(who string) string {
	switch {
	case d.unknown != "":
		return fmt.Sprintf("%s, since %s has no permission mode on record (%s)", modecap.Default, who, d.unknown)
	case d.mode == "":
		return fmt.Sprintf("the one %s was launched with, which was none and counts as %s", who, modecap.Default)
	}
	return fmt.Sprintf("the one %s was launched with, %s", who, d.mode)
}

// unrecorded is why the first dispatcher with no launch mode on record has
// none, "" when each has one.
func (c *modeCap) unrecorded() string {
	for _, d := range c.dispatchers {
		if d.unknown != "" {
			return d.unknown
		}
	}
	return ""
}

// readRunning reads the running mode of each dispatcher niwa can name, and
// the calling session's own when its id is none of theirs. That one may be a
// dispatcher's session under a new id niwa can't tie to it, as after /clear,
// so its mode counts beside theirs. With no mode seen for either, own keeps
// only the reason, so that dispatch says the running mode isn't known.
func (c *modeCap) readRunning(records *dispatchRecords, caller callerSession) {
	defer c.rankSeen()
	callerID := modeSessionID(caller)
	known := callerID == "" || len(c.dispatchers) == 0
	for i := range c.dispatchers {
		if d := &c.dispatchers[i]; d.dispatchID != "" {
			var id string
			d.running, id = readRunningMode(records, d.dispatchID, callerID)
			known = known || id == callerID
		}
	}
	if known {
		return
	}
	own := lastSeenMode(records.root, callerID)
	damaged := own.seen == "" && own.unsure != noModeRecorded
	if own.unsure == noModeRecorded {
		// The session may belong to another workspace, whose record isn't
		// read, so nothing is said of what its gate hook did.
		own.unsure = "this workspace has no record of its mode"
	}
	if own.seen != "" {
		c.own = own
		return
	}
	// The calling session has no mode of its own on record. It may be a
	// dispatcher's session under the new id, so a mode seen under the old one
	// isn't called current. A record that can't be read is the reason to give
	// also where the gate hook has recorded nothing under the old id. Any other
	// reason a dispatcher has already stays. When a dispatcher's line gives a
	// reason, own isn't kept: dispatch would say the same twice.
	said := false
	for i := range c.dispatchers {
		r := &c.dispatchers[i].running
		if r.seen != "" && r.unsure == "" || damaged && r.unsure == noModeRecorded {
			r.unsure = "the calling session runs under another id, and " + own.unsure
		}
		said = said || r.unsure != ""
	}
	if !said && c.unrecorded() != "" {
		c.own = own
	}
}

// rankSeen decides which seen modes count as default: auto and dontAsk, after a
// launch in default or acceptEdits, or with no mode niwa knows. They don't
// compare with those, and the only mode within both would be plan, though
// nobody chose a stricter one. The calling session's own mode counts so when
// any dispatcher was launched that way, since the worker is held to that one
// anyway.
func (c *modeCap) rankSeen() {
	for i := range c.dispatchers {
		d := &c.dispatchers[i]
		d.running.asDefault = d.outranked(d.running.seen)
		c.own.asDefault = c.own.asDefault || d.outranked(c.own.seen)
	}
}

// outranked reports whether seen is a mode without a place in the order that
// d's launch mode doesn't allow, though it does allow default.
func (d dispatcherMode) outranked(seen string) bool {
	launched := []modecap.Dispatcher{d.launched()}
	return seen != "" && seen != workspace.RunningModeUnrecognized && !modecap.Ordered(seen) &&
		modecap.Permits(launched, modecap.Default) && !modecap.Permits(launched, seen)
}

// launched is what the rule compares for the launch mode.
func (d dispatcherMode) launched() modecap.Dispatcher {
	return modecap.Dispatcher{Mode: d.mode, Unknown: d.unknown != ""}
}

// launchedInBypass reports whether every launch mode is bypassPermissions, so
// that anything else a worker is held to comes from a mode seen since.
func (c *modeCap) launchedInBypass() bool {
	for _, d := range c.dispatchers {
		if !modecap.Permits([]modecap.Dispatcher{d.launched()}, modecap.Bypass) {
			return false
		}
	}
	return true
}

// modeSessionID is the calling session's id, or "" for one whose agent's launch
// spec declares no session variable. No such agent has permission modes.
func modeSessionID(caller callerSession) string {
	if caller.varName == "" {
		return ""
	}
	return caller.ID()
}

// readRunningMode finds dispatchID's session, by its launch record or, where
// that doesn't read, its lineage entry, and the mode it was last seen in. id
// is the session id it goes by. callerID is the calling session's, "" for none.
func readRunningMode(records *dispatchRecords, dispatchID, callerID string) (mode runningMode, id string) {
	root := records.root
	var sessionID, instance, agentName string
	if rec, err := workspace.ReadLaunchRecordChecked(root, dispatchID); err == nil {
		sessionID, agentName = rec.SessionID, rec.Agent
		if enginebase.ValidInstanceName(rec.InstanceName) {
			instance = filepath.Join(root, rec.InstanceName)
		}
	} else if entry, ok := authcheck.ReadLineage(root, dispatchID); ok {
		sessionID, agentName = entry.SessionID, entry.Agent
	}
	if agentName != "" {
		ag, err := agent.ParseAgent(agentName)
		if err != nil {
			return runningMode{}, ""
		}
		if spec, ok := enginebase.DispatchLaunchSpec(ag); !ok || !authcheck.TakesClaudeModes(spec.Flags) {
			return runningMode{}, ""
		}
	}
	if !workspace.ValidSessionID(sessionID) {
		return runningMode{unsure: "niwa doesn't know its session"}, ""
	}
	seen := lastSeenMode(root, sessionID)
	// A session resumed under a new id is seen under that one. What was seen
	// under the first is then from before the resume.
	running, ok := removalpass.CallerRunningID(sessionID, instance, records.lookup)
	switch {
	case ok && running != sessionID:
		now := lastSeenMode(root, running)
		switch {
		case now.seen != "":
			return now, running
		case now.unsure == noModeRecorded:
			seen.unsure = "it was resumed, and its gate hook has recorded no mode since"
		default:
			seen.unsure = "it was resumed, and the record of its mode since can't be read"
		}
		return seen, running
	case !ok && callerID != sessionID && seen.unsure == "":
		seen.unsure = "niwa can't tell whether it was resumed under a new id since"
	}
	return seen, sessionID
}

// noModeRecorded is lastSeenMode's reason for a session with no record.
// readRunning and readRunningMode compare against it, to tell no record from one
// they can't use.
const noModeRecorded = "its gate hook has recorded none"

// lastSeenMode is the mode on record for sessionID. A word that is no
// permission mode counts as one niwa doesn't know, and is never passed on.
func lastSeenMode(root, sessionID string) runningMode {
	rec, err := workspace.ReadRunningMode(root, sessionID)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return runningMode{unsure: noModeRecorded}
	case err != nil:
		return runningMode{unsure: "the record of it can't be read"}
	}
	if !slices.Contains(config.DispatchPermissionModes, rec.Mode) {
		rec.Mode = workspace.RunningModeUnrecognized
	}
	if rec.Unsettled {
		return runningMode{seen: rec.Mode, unsure: "it changed, and the change couldn't be recorded"}
	}
	return runningMode{seen: rec.Mode}
}
