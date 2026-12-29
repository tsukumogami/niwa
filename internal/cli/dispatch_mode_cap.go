package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strconv"
	"strings"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/modecap"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The permission mode cap: a dispatched worker's permission mode is always
// within its dispatcher's, wherever the mode came from. It sits beside the
// level and grant caps and names its dispatchers the same way (callerCap),
// but it reads the mode from each dispatch's launch record, which is where
// niwa writes the mode a worker was last launched with. The mode the session
// was last seen in is compared beside it (running_mode.go).
//
// A mode that a flag asked for is refused, before anything is created: the
// caller named it, so launching with another would ignore what it said. A
// mode that a setting gives is narrowed, and dispatch prints one line saying
// so: nobody typed it, and refusing would stop every dispatch on a machine
// whose setting is wider than one session's mode.
//
// Which modes are within which is internal/modecap's to say. This file finds
// the dispatchers, decides which have no known mode, and words what is printed.

// dispatcherMode is the permission mode of one dispatcher this dispatch is
// held to.
type dispatcherMode struct {
	// dispatchID is the dispatch whose launch record gave the mode, "" for a
	// calling session niwa can't name and for an instance's dispatch it can't.
	dispatchID string
	// madeInstance tells those two apart: it is set for the instance's.
	madeInstance bool
	// mode is the mode it was last launched with, "" when none was passed.
	mode string
	// unknown is why niwa has no mode for it, "" when it has one. It then
	// counts as default (modecap.Dispatcher).
	unknown string
	// running is what niwa knows of the mode the session is in now.
	running runningMode
}

// describe names the dispatcher and its mode for a message.
func (d dispatcherMode) describe() string {
	who := "the calling session"
	switch {
	case d.dispatchID != "":
		who = "dispatch " + d.dispatchID
	case d.madeInstance:
		who = "the dispatch that made the instance"
	}
	if d.running.tellsMore(d.mode) {
		return d.describeRunning(who)
	}
	switch {
	case d.unknown != "":
		return fmt.Sprintf("%s has no permission mode on record (%s), so it counts as %s", who, d.unknown, modecap.Default)
	case d.mode == "":
		return fmt.Sprintf("%s was launched with no permission mode, which counts as %s", who, modecap.Default)
	}
	return fmt.Sprintf("%s runs in %s", who, d.mode)
}

// modeCap is every dispatcher a dispatch's permission mode is held to. The
// zero value, or nil, is a dispatch with none, which nothing here changes.
type modeCap struct {
	dispatchers []dispatcherMode
	// unplaced is why niwa can't say who started the calling session, when
	// nothing about it points to a dispatch. It limits nothing.
	unplaced string
	// own is the mode the calling session was last seen in, when its id is
	// no dispatcher's, or only why niwa knows none (readRunning).
	own runningMode
}

// modes is what the rule compares: the mode each dispatcher was launched in,
// the one it was last seen in and the calling session's own, without the text
// about them.
func (c *modeCap) modes() []modecap.Dispatcher {
	if c == nil {
		return nil
	}
	var out []modecap.Dispatcher
	for _, d := range c.dispatchers {
		out = append(out, d.launched())
		out = append(out, d.running.compared()...)
	}
	return append(out, c.own.compared()...)
}

// permits reports whether every dispatcher's mode has mode within it.
func (c *modeCap) permits(mode string) bool {
	return modecap.Permits(c.modes(), mode)
}

// why names every mode the rule compares, and what a person can do about it.
// A session can't widen its own mode, so each way out is a person's.
func (c *modeCap) why(wanted string) string {
	var modes []string
	unknown := false
	for _, d := range c.dispatchers {
		// d is a copy, so this changes only what is said. The calling session
		// may be this dispatcher's, whose old id's mode is then out of date.
		if c.own.seen != "" && d.running.seen != "" && d.running.unsure == "" {
			d.running.unsure = "the calling session runs under another id"
		}
		modes = append(modes, d.describe())
		unknown = unknown || d.unknown != ""
	}
	if c.own != (runningMode{}) {
		modes = append(modes, c.own.describeOwn())
	}
	terminal := "run this dispatch from a terminal outside any agent session, at the workspace root"
	if wanted != "" {
		terminal += ", with --permission-mode " + wanted
	}
	if unknown {
		return fmt.Sprintf("%s. A session can't change this for itself; a person has to: %s, or dispatch the calling session's work again so that its mode is recorded (only a Claude Code session has one)",
			strings.Join(modes, "; "), terminal)
	}
	return fmt.Sprintf("%s. A session can't change this for itself; a person can %s", strings.Join(modes, "; "), terminal)
}

// refuseWider refuses a dispatch whose caller asked for more than a
// dispatcher's mode allows: an explicit --permission-mode that isn't within
// it, or an agent that takes no Claude permission mode, whose sandbox niwa
// can't compare with one, unless every mode the rule compares is
// bypassPermissions. It runs before anything is created.
func (c *modeCap) refuseWider(explicit string, ag agent.Agent, flags agentplan.LaunchFlags) error {
	if c == nil || len(c.dispatchers) == 0 {
		return nil
	}
	if !authcheck.TakesClaudeModes(flags) {
		if c.permits(modecap.Bypass) {
			return nil
		}
		return refuse("only a dispatcher in %s can start a %s worker, since niwa can't compare that agent's sandbox with a permission mode: %s",
			modecap.Bypass, ag, c.why(""))
	}
	if explicit == "" || c.permits(explicit) {
		return nil
	}
	return refuse("--permission-mode %s isn't within the dispatcher's own permission mode, and a worker's never goes past it: %s",
		strconv.Quote(explicit), c.why(explicit))
}

// narrow holds the mode launchplan.DerivePermissionMode gave to every
// dispatcher's. A mode within them comes back as it was with its source, and
// nothing is printed unless a running mode isn't known (noteRunningUnknown).
// Any other becomes the widest one allowed, with one line saying what it would
// have been and why, and launchplan.PermissionSourceNone, so the line for the
// setting it replaces isn't printed too. With no mode from any source the
// worker would start in the agent's default, and that is compared as one. It
// is then passed as "default" spelled out, unless every dispatcher is in
// bypassPermissions: with no flag, Claude Code takes the default mode its
// settings name, which can be wider than the dispatcher's. A line says so when
// the mode last seen is why.
// When no limit applies because niwa can't place the caller, one line says so.
func (c *modeCap) narrow(warn io.Writer, mode string, source launchplan.PermissionSource, flags agentplan.LaunchFlags, cfgPath string) (string, launchplan.PermissionSource) {
	if c != nil && c.unplaced != "" && len(c.dispatchers) == 0 {
		fmt.Fprintf(warn, "niwa dispatch: no limit was applied to the worker's permission mode, because niwa can't tell who started the calling session: %s\n", c.unplaced)
	}
	if c == nil || !authcheck.TakesClaudeModes(flags) {
		c.noteRunningUnknown(warn)
		return mode, source
	}
	if mode == "" && c.permits(mode) && c.launchedInBypass() && !c.permits(modecap.Bypass) {
		fmt.Fprintf(warn, "niwa dispatch: the worker launches with --permission-mode %s, though no permission mode is set for it, because a worker's mode is held within its dispatcher's: %s\n",
			modecap.Default, c.why(""))
		return modecap.Default, source
	}
	if c.permits(mode) {
		c.noteRunningUnknown(warn)
		if mode == "" && !c.permits(modecap.Bypass) {
			return modecap.Default, source
		}
		return mode, source
	}
	capped := modecap.Widest(c.modes())
	from := fmt.Sprintf("not in %s, which a worker with no permission mode set starts in", modecap.Default)
	switch source {
	case launchplan.PermissionSourceFlag:
		// refuseWider has already refused this one. It is narrowed here too,
		// so the launch never depends on that call having run.
		from = fmt.Sprintf("not in %s from --permission-mode", mode)
	case launchplan.PermissionSourceHost:
		from = fmt.Sprintf("not in %s from [global] dispatch_permission_mode in %s", mode, cfgPath)
	case launchplan.PermissionSourceWorkspace:
		from = fmt.Sprintf("not in %s from the workspace's declared permissions posture", mode)
	}
	wanted := mode
	if wanted == "" {
		wanted = modecap.Default
	}
	fmt.Fprintf(warn, "niwa dispatch: the worker launches with --permission-mode %s, %s, because a worker's mode is held within its dispatcher's: %s%s\n",
		capped, from, c.why(wanted), wakeNote(capped))
	return capped, launchplan.PermissionSourceNone
}

// wakeNote says what a worker narrowed to mode loses: resume and retask refuse
// a recorded mode they can't order (launchplan.CheckRecord). "" for one they can.
func wakeNote(mode string) string {
	if mode == "" || modecap.Ordered(mode) {
		return ""
	}
	return fmt.Sprintf(". niwa resume and niwa retask refuse a worker launched in %s, so continue its work with a new dispatch", mode)
}

// dispatcherModes finds the modes this dispatch is held to, from the same
// dispatchers cap names: the dispatch of the instance it runs in or anchors
// to (anchored, instanceCap's), and the calling session's own. No cap is no
// dispatcher, and so is an agent session that shows no sign of one
// (placeUnkeyedCaller). Every other caller niwa can't verify has an unknown
// mode.
func dispatcherModes(records *dispatchRecords, caller callerSession, cap, anchored *authority.DispatcherCap) *modeCap {
	if cap == nil {
		return nil
	}
	c := &modeCap{}
	switch {
	case anchored == nil:
	case anchored.DispatchID == "":
		// The record naming the instance holds no dispatch id.
		c.dispatchers = append(c.dispatchers, dispatcherMode{madeInstance: true, unknown: "niwa can't tell which dispatch made the instance this runs in"})
	default:
		c.dispatchers = append(c.dispatchers, launchedMode(records.root, anchored.DispatchID))
	}
	switch {
	case cap.Stripped == "":
		if anchored == nil || cap.DispatchID != anchored.DispatchID {
			c.dispatchers = append(c.dispatchers, launchedMode(records.root, cap.DispatchID))
		}
	default:
		origin := placeUnkeyedCaller(records, caller)
		c.unplaced = origin.unplaced
		if origin.unknown != "" {
			c.dispatchers = append(c.dispatchers, dispatcherMode{unknown: origin.unknown})
		}
	}
	c.readRunning(records, caller)
	return c
}

// launchedMode reads the mode dispatchID's worker was last launched with, by
// the checks resume and `niwa authority check` read it with. A mode the
// worker's person switched to inside the session is readRunning's to find.
func launchedMode(root, dispatchID string) dispatcherMode {
	d := dispatcherMode{dispatchID: dispatchID}
	if err := workspace.CheckLaunchStore(root); err != nil && !errors.Is(err, fs.ErrNotExist) {
		d.unknown = "the workspace's launch records can't be read"
		return d
	}
	rec, err := workspace.ReadLaunchRecordChecked(root, dispatchID)
	if err != nil {
		d.unknown = "its launch record is missing or fails its checks"
		return d
	}
	ag, err := agent.ParseAgent(rec.Agent)
	if err != nil {
		d.unknown = "its launch record names an agent niwa doesn't know"
		return d
	}
	if spec, ok := enginebase.DispatchLaunchSpec(ag); !ok || !authcheck.TakesClaudeModes(spec.Flags) {
		d.unknown = fmt.Sprintf("it is a %s session, which has no permission mode", ag)
		return d
	}
	perm := authcheck.RecordLaunchPermission(rec)
	if !perm.Found {
		d.unknown = "its launch record holds a mode its agent doesn't have"
		return d
	}
	d.mode = perm.Mode
	return d
}
