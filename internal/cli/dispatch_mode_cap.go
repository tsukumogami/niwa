package cli

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/dispatchmode"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/modecap"
)

// The permission mode cap: a dispatched worker's permission mode is always
// within its dispatcher's, wherever the mode came from. It sits beside the
// level and grant caps and names its dispatchers the same way (callerCap),
// but it reads the mode from each dispatch's launch record, which is where
// niwa writes the mode a worker was last launched with. The mode the session
// was last seen in is compared beside it (internal/dispatchmode).
//
// A mode that a flag asked for is refused, before anything is created: the
// caller named it, so launching with another would ignore what it said. A
// mode that a setting gives is narrowed, and dispatch prints one line saying
// so: nobody typed it, and refusing would stop every dispatch on a machine
// whose setting is wider than one session's mode.
//
// Which modes are within which is internal/modecap's to say, and what mode a
// dispatch runs in internal/dispatchmode's, which niwa's library asks too. This
// file finds the dispatchers and words what is printed.

// modeCap is every dispatcher a dispatch's permission mode is held to
// (dispatchmode.Held), for what niwa dispatch refuses and prints.
type modeCap dispatchmode.Held

func (c *modeCap) asHeld() *dispatchmode.Held { return (*dispatchmode.Held)(c) }

// why names every mode the rule compares, and what a person can do about it.
// A session can't widen its own mode, so each way out is a person's.
func (c *modeCap) why(wanted string) string {
	var modes []string
	unknown := false
	for _, d := range c.Dispatchers {
		// d is a copy, so this changes only what is said. The calling session
		// may be this dispatcher's, whose old id's mode is then out of date.
		if c.Own.Seen != "" && d.Running.Seen != "" && d.Running.Unsure == "" {
			d.Running.Unsure = "the calling session runs under another id"
		}
		modes = append(modes, d.Describe())
		unknown = unknown || d.Unknown != ""
	}
	if c.Own != (dispatchmode.Running{}) {
		modes = append(modes, describeOwn(c.Own))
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
	if c == nil || len(c.Dispatchers) == 0 {
		return nil
	}
	if !authcheck.TakesClaudeModes(flags) {
		if c.asHeld().Permits(modecap.Bypass) {
			return nil
		}
		return refuse("only a dispatcher in %s can start a %s worker, since niwa can't compare that agent's sandbox with a permission mode: %s",
			modecap.Bypass, ag, c.why(""))
	}
	if explicit == "" || c.asHeld().Permits(explicit) {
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
	if c != nil && c.Unplaced != "" && len(c.Dispatchers) == 0 {
		fmt.Fprintf(warn, "niwa dispatch: no limit was applied to the worker's permission mode, because niwa can't tell who started the calling session: %s\n", c.Unplaced)
	}
	if c == nil || !authcheck.TakesClaudeModes(flags) {
		c.noteRunningUnknown(warn)
		return mode, source
	}
	if mode == "" && c.asHeld().Permits(mode) && c.asHeld().LaunchedInBypass() && !c.asHeld().Permits(modecap.Bypass) {
		fmt.Fprintf(warn, "niwa dispatch: the worker launches with --permission-mode %s, though no permission mode is set for it, because a worker's mode is held within its dispatcher's: %s\n",
			modecap.Default, c.why(""))
		return modecap.Default, source
	}
	if c.asHeld().Permits(mode) {
		c.noteRunningUnknown(warn)
		return c.asHeld().Hold(mode), source
	}
	capped := c.asHeld().Hold(mode)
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
		capped, from, c.why(wanted), wakeNote(capped, mode))
	return capped, launchplan.PermissionSourceNone
}

// wakeNote says what a worker narrowed to capped loses while current policy
// gives policy, the mode it was narrowed from: retask won't wake it, and resume
// brings it back in another mode (launchplan.WakePermissionMode). "" for one
// retask wakes.
func wakeNote(capped, policy string) string {
	mode, kept := launchplan.WakePermissionMode(capped, policy)
	if kept {
		return ""
	}
	return fmt.Sprintf(". niwa retask won't wake this worker while current policy gives %s, %s; once its job is out of Claude Code, niwa resume brings it back in %s",
		displayMode(policy), policyAgainst(capped, policy, mode), mode)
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
	if anchored != nil {
		c.Dispatchers = append(c.Dispatchers, dispatchmode.Made(records.root, anchored.DispatchID))
	}
	switch {
	case cap.Stripped == "":
		if anchored == nil || cap.DispatchID != anchored.DispatchID {
			c.Dispatchers = append(c.Dispatchers, dispatchmode.Launched(records.root, cap.DispatchID))
		}
	default:
		origin := placeUnkeyedCaller(records, caller)
		c.Unplaced = origin.unplaced
		if origin.unknown != "" {
			c.Dispatchers = append(c.Dispatchers, dispatchmode.Dispatcher{Unknown: origin.unknown})
		}
	}
	c.asHeld().ReadRunning(records.root, records.lookup, modeSessionID(caller))
	return c
}
