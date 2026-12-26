package launchplan

import (
	"fmt"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/clidoc"
)

// programModes are the modes a program that hosts Claude Code can name, from
// the strictest to the loosest.
var programModes = []string{"plan", "default", "acceptEdits", "bypassPermissions"}

// What a program is told about where its launch's permission mode came from.
// Empty says that nothing sets one.
const (
	modeFromRequest   = "request"
	modeFromMachine   = "machine"
	modeFromWorkspace = "workspace"
	modeFromRecord    = "recorded"
)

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
// set, has to be as strict or stricter. from is "request" when it is set, else
// "machine" or "workspace" for the setting that decided, or empty.
//
// A machine set to "auto" has no place in that order: a request there has to
// name "plan" or "default", which run less without asking. One set to
// "dontAsk" denies what the others would ask about, so no request can use it.
//
// niwa dispatch doesn't call it: a person can name any mode there.
func ProgramPermissionMode(requested, host, recorded string, flags agentplan.LaunchFlags) (mode, from string, err error) {
	settled, source := DerivePermissionMode("", host, recorded, flags)
	because := "nothing on this machine or in the workspace sets a mode, which counts as default"
	switch source {
	case PermissionSourceHost:
		because = fmt.Sprintf("this machine's [global] dispatch_permission_mode is %s", settled)
	case PermissionSourceWorkspace:
		because = fmt.Sprintf("the workspace's permissions setting gives %s", settled)
	}

	var allowed []string
	switch settled {
	case "dontAsk":
	case "auto", "":
		allowed = programModes[:2]
	default:
		allowed = programModes[:slices.Index(programModes, settled)+1]
	}
	allowed = slices.Clone(allowed)

	refuse := func(reason, what string) (string, string, error) {
		may := "a request may name " + strings.Join(allowed, ", ")
		if len(allowed) == 0 {
			may = "no request can be used here until the machine's setting is changed"
		}
		return "", "", &ProgramModeError{Reason: reason, Detail: what + ": " + because + "; " + may, Allowed: allowed}
	}
	switch {
	case requested == "" && (settled == "auto" || settled == "dontAsk"):
		return refuse(clidoc.ReasonPermissionModeUnsupported, "a program can't start a session in permission mode "+settled)
	case requested == "":
		return settled, programSource(source), nil
	case slices.Contains(allowed, requested):
		return requested, modeFromRequest, nil
	case requested == "auto" || requested == "dontAsk" || settled == "auto" || settled == "dontAsk":
		return refuse(clidoc.ReasonPermissionModeUnsupported, fmt.Sprintf("a program can't use permission mode %q here", requested))
	case slices.Contains(programModes, requested):
		return refuse(clidoc.ReasonPermissionModeTooLoose, fmt.Sprintf("permission mode %q is looser than this launch may have", requested))
	default:
		return refuse(clidoc.ReasonRequestInvalid, fmt.Sprintf("permission mode %q isn't one niwa knows", requested))
	}
}

// ProgramResumeMode decides the permission mode of a session a program starts
// again: the stricter of the recorded mode and the one the machine and the
// workspace settle on now, by the rule niwa resume uses. narrowed reports that
// it's the current one. from is "recorded", or for a narrower current mode the
// setting that gives it. It's empty when "default" stands for a current one
// nothing sets, and whenever mode is. A machine now set to "auto" or "dontAsk" has
// no place in the order, so it's set aside, which setAside names, and the recorded
// mode stays.
func ProgramResumeMode(recorded, host, posture string, spec agentplan.LaunchSpec) (mode, from string, narrowed bool, setAside string) {
	current, source := DerivePermissionMode("", host, posture, spec.Flags)
	if current == "auto" || current == "dontAsk" {
		setAside, current = current, ""
		mode = recorded
	} else {
		mode, narrowed = StricterPermissionMode(spec.PermissionModes, recorded, current)
	}
	switch {
	case mode == "":
	case narrowed:
		from = programSource(source)
	default:
		from = modeFromRecord
	}
	return mode, from, narrowed, setAside
}
