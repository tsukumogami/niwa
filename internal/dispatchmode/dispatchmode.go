// Package dispatchmode finds the permission mode a dispatched session runs in,
// for the calls that start another session under it: niwa dispatch, and a
// program's launch through niwa's library.
//
// It reads two modes for each dispatch: the one its launch record holds, and
// the one the gate hook last saw its session in. A person can switch a session
// to another mode while it runs, so both count, and a wider running mode never
// lifts the limit the launch mode sets. After a launch in bypassPermissions, a
// session last seen in auto or dontAsk holds a launch to that mode, as one
// launched in it does: every other setting but plan becomes it. A program can't
// use either mode, so its launch is refused there. After a launch in default or
// acceptEdits, or with no mode niwa knows, auto and dontAsk count as default
// (RankSeen).
//
// Which modes are within which is internal/modecap's to say. The package words
// the modes for a message; the rest of it, and what to refuse, is the caller's.
package dispatchmode

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/modecap"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Lookup is a session's own record in the workspace, or an error when there is
// none or it can't be read.
type Lookup func(sessionID string) (workspace.SessionMapping, error)

// Dispatcher is the permission mode of one dispatcher this launch is held to.
type Dispatcher struct {
	// DispatchID is the dispatch whose launch record gave the mode, "" for a
	// calling session niwa can't name and for an instance's dispatch it can't.
	DispatchID string
	// MadeInstance tells those two apart: it is set for the instance's.
	MadeInstance bool
	// Mode is the mode it was last launched with, "" when none was passed.
	Mode string
	// Unknown is why niwa has no mode for it, "" when it has one. It then
	// counts as default (modecap.Dispatcher).
	Unknown string
	// Running is what niwa knows of the mode the session is in now.
	Running Running
}

// Describe names the dispatcher and its mode for a message.
func (d Dispatcher) Describe() string {
	who := "the calling session"
	switch {
	case d.DispatchID != "":
		who = "dispatch " + d.DispatchID
	case d.MadeInstance:
		who = "the dispatch that made the instance"
	}
	if d.Running.TellsMore(d.Mode) {
		return d.describeRunning(who)
	}
	switch {
	case d.Unknown != "":
		return fmt.Sprintf("%s has no permission mode on record (%s), so it counts as %s", who, d.Unknown, modecap.Default)
	case d.Mode == "":
		return fmt.Sprintf("%s was launched with no permission mode, which counts as %s", who, modecap.Default)
	}
	return fmt.Sprintf("%s runs in %s", who, d.Mode)
}

// Held is every dispatcher a launch's permission mode is held to. The zero
// value, or nil, is a launch with none, which nothing here changes.
type Held struct {
	Dispatchers []Dispatcher
	// Unplaced is why niwa can't say who started the calling session, when
	// nothing about it points to a dispatch. It limits nothing.
	Unplaced string
	// Own is the mode the calling session was last seen in, when its id is
	// no dispatcher's, or only why niwa knows none (ReadRunning).
	Own Running
}

// Modes is what the rule compares: the mode each dispatcher was launched in,
// the one it was last seen in and the calling session's own, without the text
// about them.
func (c *Held) Modes() []modecap.Dispatcher {
	if c == nil {
		return nil
	}
	var out []modecap.Dispatcher
	for _, d := range c.Dispatchers {
		out = append(out, d.launched())
		out = append(out, d.Running.compared()...)
	}
	return append(out, c.Own.compared()...)
}

// Permits reports whether every dispatcher's mode has mode within it.
func (c *Held) Permits(mode string) bool {
	return modecap.Permits(c.Modes(), mode)
}

// Hold is the mode a worker that would have started in mode gets: mode itself
// when it is permitted, else the widest one that is. "" is no mode, which
// counts as default, and comes back as "default" spelled out unless
// bypassPermissions is permitted: with no flag, Claude Code takes the default
// mode its settings name, which can be wider than the dispatcher's.
func (c *Held) Hold(mode string) string {
	switch {
	case !c.Permits(mode):
		return modecap.Widest(c.Modes())
	case mode == "" && !c.Permits(modecap.Bypass):
		return modecap.Default
	}
	return mode
}

// Made is the mode of the dispatch that made an instance, for its dispatch id.
// "" is an instance whose record holds none, which has no known mode.
func Made(root, dispatchID string) Dispatcher {
	if dispatchID == "" {
		return Dispatcher{MadeInstance: true, Unknown: "niwa can't tell which dispatch made the instance this runs in"}
	}
	return Launched(root, dispatchID)
}

// Launched reads the mode dispatchID's worker was last launched with, by
// the checks resume and `niwa authority check` read it with. A mode the
// worker's person switched to inside the session is ReadRunning's to find.
func Launched(root, dispatchID string) Dispatcher {
	d := Dispatcher{DispatchID: dispatchID}
	if err := workspace.CheckLaunchStore(root); err != nil && !errors.Is(err, fs.ErrNotExist) {
		d.Unknown = "the workspace's launch records can't be read"
		return d
	}
	rec, err := workspace.ReadLaunchRecordChecked(root, dispatchID)
	if err != nil {
		d.Unknown = "its launch record is missing or fails its checks"
		return d
	}
	ag, err := agent.ParseAgent(rec.Agent)
	if err != nil {
		d.Unknown = "its launch record names an agent niwa doesn't know"
		return d
	}
	if spec, ok := enginebase.DispatchLaunchSpec(ag); !ok || !authcheck.TakesClaudeModes(spec.Flags) {
		d.Unknown = fmt.Sprintf("it is a %s session, which has no permission mode", ag)
		return d
	}
	perm := authcheck.RecordLaunchPermission(rec)
	if !perm.Found {
		d.Unknown = "its launch record holds a mode its agent doesn't have"
		return d
	}
	d.Mode = perm.Mode
	return d
}

// Running is what niwa knows of the mode a dispatcher's session is in now.
// The zero value is a dispatcher it doesn't apply to: one niwa can't name, or
// one whose agent has no permission modes.
type Running struct {
	// Seen is the mode the session was last seen in, "" when there is none.
	// It can be workspace.RunningModeUnrecognized.
	Seen string
	// Unsure is why niwa can't tell which mode the session is in now, "" when
	// Seen is current.
	Unsure string
	// AsDefault says that Seen counts as default (RankSeen).
	AsDefault bool
}

// compared is what the rule compares for the running mode: nothing when no mode
// was seen. One niwa doesn't know counts as default.
func (r Running) compared() []modecap.Dispatcher {
	switch {
	case r.Seen == "":
		return nil
	case r.AsDefault, r.Seen == workspace.RunningModeUnrecognized:
		return []modecap.Dispatcher{{Unknown: true}}
	}
	return []modecap.Dispatcher{{Mode: r.Seen}}
}

// TellsMore reports whether a message has to name the running mode beside the
// launch mode, launched.
func (r Running) TellsMore(launched string) bool {
	if launched == "" {
		launched = modecap.Default
	}
	return r.Unsure != "" || r.Seen != "" && r.Seen != launched
}

// SeenIn is the running mode as a message names it.
func (r Running) SeenIn() string {
	if r.Seen == workspace.RunningModeUnrecognized {
		return "a mode niwa doesn't know, which counts as " + modecap.Default
	}
	if r.AsDefault {
		return r.Seen + ", which counts as " + modecap.Default + " here"
	}
	return r.Seen
}

// describeRunning is Describe for a dispatcher whose running mode differs from
// its launch mode, or may.
func (d Dispatcher) describeRunning(who string) string {
	launched := fmt.Sprintf("%s was launched in %s", who, d.Mode)
	switch {
	case d.Unknown != "":
		launched = fmt.Sprintf("%s has no permission mode on record (%s), so it counts as %s", who, d.Unknown, modecap.Default)
	case d.Mode == "":
		launched = fmt.Sprintf("%s was launched with no permission mode, which counts as %s", who, modecap.Default)
	}
	switch {
	case d.Running.Unsure == "":
		return fmt.Sprintf("%s, and niwa last saw it in %s", launched, d.Running.SeenIn())
	case d.Running.Seen == "":
		return fmt.Sprintf("%s, and niwa can't tell which mode it runs in now (%s)", launched, d.Running.Unsure)
	}
	return fmt.Sprintf("%s, and niwa last saw it in %s but can't tell which mode it runs in now (%s)", launched, d.Running.SeenIn(), d.Running.Unsure)
}

// ReadRunning reads the running mode of each dispatcher niwa can name, and
// the calling session's own when its id is none of theirs. That one may be a
// dispatcher's session under a new id niwa can't tie to it, as after /clear,
// so its mode counts beside theirs. With no mode seen for either, Own keeps
// only the reason, so that dispatch says the running mode isn't known.
func (c *Held) ReadRunning(root string, lookup Lookup, callerID string) {
	defer c.RankSeen()
	known := callerID == "" || len(c.Dispatchers) == 0
	for i := range c.Dispatchers {
		if d := &c.Dispatchers[i]; d.DispatchID != "" {
			var id string
			d.Running, id = ReadOne(root, lookup, d.DispatchID, callerID)
			known = known || id == callerID
		}
	}
	if known {
		return
	}
	own := LastSeen(root, callerID)
	damaged := own.Seen == "" && own.Unsure != noModeRecorded
	if own.Unsure == noModeRecorded {
		// The session may belong to another workspace, whose record isn't
		// read, so nothing is said of what its gate hook did.
		own.Unsure = "this workspace has no record of its mode"
	}
	if own.Seen != "" {
		c.Own = own
		return
	}
	// The calling session has no mode of its own on record. It may be a
	// dispatcher's session under the new id, so a mode seen under the old one
	// isn't called current. A record that can't be read is the reason to give
	// also where the gate hook has recorded nothing under the old id. Any other
	// reason a dispatcher has already stays. When a dispatcher's line gives a
	// reason, Own isn't kept: dispatch would say the same twice. With no reason
	// in any line, no dispatcher has a launch mode on record, and Own says why the
	// running mode isn't known.
	said := false
	for i := range c.Dispatchers {
		r := &c.Dispatchers[i].Running
		if r.Seen != "" && r.Unsure == "" || damaged && r.Unsure == noModeRecorded {
			r.Unsure = "the calling session runs under another id, and " + own.Unsure
		}
		said = said || r.Unsure != ""
	}
	if !said {
		c.Own = own
	}
}

// RankSeen decides which seen modes count as default: auto and dontAsk, after a
// launch in default or acceptEdits, or with no mode niwa knows. They don't
// compare with those, and the only mode within both would be plan, though
// nobody chose a stricter one. The calling session's own mode counts so when
// any dispatcher was launched that way, since the worker is held to that one
// anyway.
func (c *Held) RankSeen() {
	for i := range c.Dispatchers {
		d := &c.Dispatchers[i]
		d.Running.AsDefault = d.outranked(d.Running.Seen)
		c.Own.AsDefault = c.Own.AsDefault || d.outranked(c.Own.Seen)
	}
}

// outranked reports whether seen is a mode without a place in the order that
// d's launch mode doesn't allow, though it does allow default.
func (d Dispatcher) outranked(seen string) bool {
	launched := []modecap.Dispatcher{d.launched()}
	return seen != "" && seen != workspace.RunningModeUnrecognized && !modecap.Ordered(seen) &&
		modecap.Permits(launched, modecap.Default) && !modecap.Permits(launched, seen)
}

// launched is what the rule compares for the launch mode.
func (d Dispatcher) launched() modecap.Dispatcher {
	return modecap.Dispatcher{Mode: d.Mode, Unknown: d.Unknown != ""}
}

// LaunchedInBypass reports whether every launch mode is bypassPermissions, so
// that anything else a worker is held to comes from a mode seen since.
func (c *Held) LaunchedInBypass() bool {
	for _, d := range c.Dispatchers {
		if !modecap.Permits([]modecap.Dispatcher{d.launched()}, modecap.Bypass) {
			return false
		}
	}
	return true
}

// ReadOne finds dispatchID's session, by its launch record or, where
// that doesn't read, its lineage entry, and the mode it was last seen in. id
// is the session id it goes by. callerID is the calling session's, "" for none.
func ReadOne(root string, lookup Lookup, dispatchID, callerID string) (mode Running, id string) {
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
			return Running{}, ""
		}
		if spec, ok := enginebase.DispatchLaunchSpec(ag); !ok || !authcheck.TakesClaudeModes(spec.Flags) {
			return Running{}, ""
		}
	}
	if !workspace.ValidSessionID(sessionID) {
		return Running{Unsure: "niwa doesn't know its session"}, ""
	}
	seen := LastSeen(root, sessionID)
	// A session resumed under a new id is seen under that one. What was seen
	// under the first is then from before the resume.
	running, ok := removalpass.CallerRunningID(sessionID, instance, lookup)
	switch {
	case ok && running != sessionID:
		now := LastSeen(root, running)
		switch {
		case now.Seen != "":
			return now, running
		case now.Unsure == noModeRecorded:
			seen.Unsure = "it was resumed, and its gate hook has recorded no mode since"
		default:
			seen.Unsure = "it was resumed, and the record of its mode since can't be read"
		}
		return seen, running
	case !ok && callerID != sessionID && seen.Unsure == "":
		seen.Unsure = "niwa can't tell whether it was resumed under a new id since"
	}
	return seen, sessionID
}

// noModeRecorded is LastSeen's reason for a session with no record.
// ReadRunning and ReadOne compare against it, to tell no record from one
// they can't use.
const noModeRecorded = "its gate hook has recorded none"

// LastSeen is the mode on record for sessionID. A word that is no
// permission mode counts as one niwa doesn't know, and is never passed on.
func LastSeen(root, sessionID string) Running {
	rec, err := workspace.ReadRunningMode(root, sessionID)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Running{Unsure: noModeRecorded}
	case err != nil:
		return Running{Unsure: "the record of it can't be read"}
	}
	if !slices.Contains(config.DispatchPermissionModes, rec.Mode) {
		rec.Mode = workspace.RunningModeUnrecognized
	}
	if rec.Unsettled {
		return Running{Seen: rec.Mode, Unsure: "it changed, and the change couldn't be recorded"}
	}
	return Running{Seen: rec.Mode}
}
