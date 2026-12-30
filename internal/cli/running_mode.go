package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/tsukumogami/niwa/internal/dispatchmode"
	"github.com/tsukumogami/niwa/internal/modecap"
)

// The running mode half of the permission mode cap (dispatch_mode_cap.go). A
// person can switch a session to another mode while it runs, and the gate
// hook keeps the last one it saw (gate_running_mode.go). A worker is held
// within that mode and the one its dispatcher was launched with, both.
// internal/dispatchmode reads and ranks them. This file words what a dispatch
// prints about a running mode.

// describeOwn names the mode the calling session itself was last seen in, for
// one that runs under an id no dispatcher's session is known by.
func describeOwn(r dispatchmode.Running) string {
	switch {
	case r.Unsure == "":
		return "niwa last saw the calling session in " + r.SeenIn()
	case r.Seen == "":
		return fmt.Sprintf("niwa can't tell which mode the calling session runs in now (%s)", r.Unsure)
	}
	return fmt.Sprintf("niwa last saw the calling session in %s but can't tell which mode it runs in now (%s)", r.SeenIn(), r.Unsure)
}

// noteRunningUnknown prints one line for each dispatcher whose running mode
// niwa can't tell, and one for the calling session's own (ReadRunning), for a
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
	for i, d := range c.Dispatchers {
		if d.Running.Unsure != "" {
			last = i
		}
	}
	for i, d := range c.Dispatchers {
		if d.Running.Unsure == "" {
			continue
		}
		by := []string{launchedWith(d, "it")}
		if d.Running.Seen != "" {
			by = append(by, "the one niwa last saw it in, "+d.Running.SeenIn())
		}
		if c.Own.Seen != "" {
			by = append(by, "the one niwa last saw the calling session in, "+c.Own.SeenIn())
		}
		if i == last && c.Own.Unsure == "" {
			by = append(by, c.modesWithNoLine("the calling session", "the dispatch that made the instance")...)
		}
		fmt.Fprintf(warn, "niwa dispatch: niwa can't tell which permission mode dispatch %s runs in now (%s), so dispatch went by %s\n",
			d.DispatchID, d.Running.Unsure, strings.Join(by, ", and by "))
	}
	if c.Own.Unsure == "" {
		return
	}
	var by []string
	if c.Own.Seen != "" {
		by = append(by, "the one niwa last saw it in, "+c.Own.SeenIn())
	}
	fmt.Fprintf(warn, "niwa dispatch: niwa can't tell which permission mode the calling session runs in now (%s), so dispatch went by %s\n",
		c.Own.Unsure, strings.Join(append(by, c.modesWithNoLine("its dispatcher", "its dispatcher")...), ", and by "))
}

// modesWithNoLine names the modes of each dispatcher noteRunningUnknown prints
// no line for, as things dispatch went by. caller and maker are what the line
// calls the two niwa may have no dispatch id for: the calling session and the
// dispatch that made the instance.
func (c *modeCap) modesWithNoLine(caller, maker string) []string {
	var by []string
	for _, d := range c.Dispatchers {
		if d.Running.Unsure != "" {
			continue
		}
		who := caller
		switch {
		case d.DispatchID != "":
			who = "dispatch " + d.DispatchID
		case d.MadeInstance:
			who = maker
		}
		by = append(by, launchedWith(d, who))
		if d.Running.TellsMore(d.Mode) {
			by = append(by, fmt.Sprintf("the one niwa last saw %s in, %s", who, d.Running.SeenIn()))
		}
	}
	return by
}

// launchedWith names d's launch mode as something dispatch went by. who is the
// dispatcher, as the line names it.
func launchedWith(d dispatchmode.Dispatcher, who string) string {
	switch {
	case d.Unknown != "":
		return fmt.Sprintf("%s, since %s has no permission mode on record (%s)", modecap.Default, who, d.Unknown)
	case d.Mode == "":
		return fmt.Sprintf("the one %s was launched with, which was none and counts as %s", who, modecap.Default)
	}
	return fmt.Sprintf("the one %s was launched with, %s", who, d.Mode)
}

// modeSessionID is the calling session's id, or "" for one whose agent's launch
// spec declares no session variable. No such agent has permission modes.
func modeSessionID(caller callerSession) string {
	if caller.varName == "" {
		return ""
	}
	return caller.ID()
}
