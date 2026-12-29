package launchplan

import (
	"fmt"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/dispatchmode"
)

// programModes are the modes a program that hosts Claude Code can name, from
// the strictest to the loosest.
var programModes = []string{"plan", "default", "acceptEdits", "bypassPermissions"}

// What a program is told about where its launch's permission mode came from.
// Empty says that nothing sets one.
const (
	modeFromRequest    = "request"
	modeFromMachine    = "machine"
	modeFromWorkspace  = "workspace"
	modeFromDispatcher = "dispatcher"
)

// ProgramLimit is what holds the mode of a program's launch when the program
// runs in an instance a dispatch made. The zero value holds nothing.
type ProgramLimit struct {
	// Instance is the instance's name.
	Instance string
	// Held is the mode of the dispatch that made it.
	Held *dispatchmode.Held
}

// why names the instance and the dispatch's mode for a message.
func (l ProgramLimit) why() string {
	var modes []string
	for _, d := range l.Held.Dispatchers {
		modes = append(modes, d.Describe())
	}
	return fmt.Sprintf("this program runs in the instance %s, and a session it starts there is held to the mode of the dispatch that made the instance: %s", l.Instance, strings.Join(modes, "; "))
}

// ProgramMode is the permission mode of a program's launch.
type ProgramMode struct {
	Mode string
	// From is what set it: request, machine, workspace or dispatcher, or
	// empty when nothing did.
	From string
	// Narrowed is why the mode is stricter than the one the machine and the
	// workspace settle on, when From is dispatcher.
	Narrowed string
}

// programSource is the word for the setting DerivePermissionMode decided by.
func programSource(s PermissionSource) string {
	switch s {
	case PermissionSourceHost:
		return modeFromMachine
	case PermissionSourceWorkspace:
		return modeFromWorkspace
	}
	return ""
}

// ProgramModeError refuses the permission mode of a launch a program asks
// for. Allowed is the modes its request may name instead, strictest first,
// empty when there is none.
type ProgramModeError struct {
	Reason  string
	Detail  string
	Allowed []string
}

func (e *ProgramModeError) Error() string { return e.Detail }

// ProgramPermissionMode decides the permission mode of a launch composed for
// a program that hosts Claude Code. The mode the machine and the workspace
// settle on (DerivePermissionMode with nothing explicit) is the loosest it can
// have, with none counting as "default" and coming back as "". requested, when
// set, has to be as strict or stricter. posture is the permissions posture the
// workspace gives a new instance.
//
// limit makes it stricter again: no mode comes back that isn't within the one
// of the dispatch the program runs under, by the rule niwa dispatch holds a
// worker to. A request for more is refused. With no request the launch gets the
// widest mode that dispatch allows, and one with no mode is then in "default"
// spelled out, since Claude Code's own settings could name a wider one. A
// dispatch in "auto" or "dontAsk" leaves only "plan", which has to be asked for.
//
// A machine set to "auto" has no place in that order: a request there has to
// name "plan" or "default", which run less without asking. One set to
// "dontAsk" denies what the others would ask about, so no request can use it,
// and neither can one use a machine's mode that niwa doesn't know.
//
// niwa dispatch doesn't call it: a person can name any mode there.
func ProgramPermissionMode(requested, host, posture string, flags agentplan.LaunchFlags, limit ProgramLimit) (ProgramMode, error) {
	settled, source := DerivePermissionMode("", host, posture, flags)
	because := "nothing on this machine or in the workspace sets a mode, which counts as default"
	switch source {
	case PermissionSourceHost:
		because = fmt.Sprintf("this machine's [global] dispatch_permission_mode is %s", settled)
	case PermissionSourceWorkspace:
		because = fmt.Sprintf("the workspace's permissions setting gives %s", settled)
	}

	var allowed []string
	switch settled {
	case "auto", "":
		allowed = programModes[:2]
	default:
		// None for a mode outside the order.
		allowed = programModes[:slices.Index(programModes, settled)+1]
	}
	allowed = slices.Clone(allowed)
	outside := settled != "" && !slices.Contains(allowed, settled)
	bySettings := allowed
	allowed = slices.DeleteFunc(slices.Clone(allowed), func(mode string) bool { return !limit.Held.Permits(mode) })
	if len(allowed) < len(bySettings) {
		because += "; " + limit.why()
	}

	refuse := func(reason, what string) (ProgramMode, error) {
		may := "a request may name " + strings.Join(allowed, ", ")
		if len(allowed) == 0 {
			may = "no request can be used here until the machine's setting is changed"
		}
		return ProgramMode{}, &ProgramModeError{Reason: reason, Detail: what + ": " + because + "; " + may, Allowed: allowed}
	}
	// What the dispatch leaves of a mode the settings allow.
	left := func(mode string) (held string, usable bool) {
		held = limit.Held.Hold(mode)
		return held, held == mode || slices.Contains(programModes, held)
	}
	switch {
	case requested == "" && outside:
		return refuse(clidoc.ReasonPermissionModeUnsupported, "a program can't start a session in permission mode "+settled)
	case requested == "":
		held, usable := left(settled)
		if !usable {
			return refuse(clidoc.ReasonPermissionModeUnsupported, "a program can't start a session in permission mode "+held)
		}
		if held != settled {
			instead := settled
			if instead == "" {
				instead = "whichever mode Claude Code's own settings name"
			}
			return ProgramMode{Mode: held, From: modeFromDispatcher, Narrowed: fmt.Sprintf("the session's permission mode is %s and not %s: %s", held, instead, limit.why())}, nil
		}
		return ProgramMode{Mode: settled, From: programSource(source)}, nil
	case slices.Contains(allowed, requested):
		return ProgramMode{Mode: requested, From: modeFromRequest}, nil
	case slices.Contains(bySettings, requested):
		reason := clidoc.ReasonPermissionModeTooLoose
		if _, usable := left(requested); !usable {
			reason = clidoc.ReasonPermissionModeUnsupported
		}
		return refuse(reason, fmt.Sprintf("permission mode %q is looser than this launch may have", requested))
	case requested == "auto" || requested == "dontAsk" || outside:
		return refuse(clidoc.ReasonPermissionModeUnsupported, fmt.Sprintf("a program can't use permission mode %q here", requested))
	case slices.Contains(programModes, requested):
		return refuse(clidoc.ReasonPermissionModeTooLoose, fmt.Sprintf("permission mode %q is looser than this launch may have", requested))
	default:
		return refuse(clidoc.ReasonRequestInvalid, fmt.Sprintf("permission mode %q isn't one niwa knows", requested))
	}
}
