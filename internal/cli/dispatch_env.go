package cli

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/sessionlist"
)

// touchWakeNeeded touches ~/.niwa/wake/needed after a launch wrote a session
// mapping, so a later niwa command knows a wake daemon should run. A failure
// is a warning only: the stamp is a hint for starting the daemon, and the
// launch has already happened.
func touchWakeNeeded(w io.Writer, cmdName string) {
	home := enginebase.HomeDir()
	if home == "" {
		return
	}
	if err := hostdir.TouchWakeNeeded(home, time.Now()); err != nil {
		fmt.Fprintf(w, "%s: warning: couldn't mark that a wake pass should run: %v\n", cmdName, err)
	}
}

// withheldEnvNames lists, sorted and once each, the names in base that a
// launch with WithholdCredentials removes. It returns names only, never a
// value, so a caller can say what it kept out.
func withheldEnvNames(base []string) []string {
	var names []string
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		if config.ReviewWithheldEnvName(name) && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// dispatchEnvLists reads [session.dispatch_env] from a loaded workspace
// configuration. A configuration that couldn't be loaded declares nothing.
func dispatchEnvLists(cfg *config.WorkspaceConfig) (passthrough, unset []string) {
	if cfg == nil {
		return nil, nil
	}
	return cfg.Session.DispatchEnv.Passthrough, cfg.Session.DispatchEnv.Unset
}

// loadDispatchEnvLists reads [session.dispatch_env] from the workspace
// configuration under workspaceRoot, for a launch path that hasn't loaded it.
//
// A configuration that can't be loaded declares nothing here, as it does for
// dispatch. It isn't reported because a launch can't get this far with one:
// dispatch provisions the instance from the same file first, and `niwa watch`
// loads it at the start of every pass (for the workspace's repository scope)
// and stops the pass when it can't, before either of its launches. The
// on-reap path is stricter because there the file is read after the session
// is gone, and a silent "nothing declared" would skip a close nobody could
// repeat.
func loadDispatchEnvLists(workspaceRoot string) (passthrough, unset []string) {
	cfg, _ := sessionlist.LoadWorkspaceConfig(workspaceRoot)
	return dispatchEnvLists(cfg)
}
