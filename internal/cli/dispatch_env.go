package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The environment a launched worker starts with.
//
// Every launch niwa makes -- `niwa dispatch`, and `niwa watch`'s review and
// its continuation -- shapes the worker's environment the same way, through
// launchplan.ApplyEnv. Keeping it in one function is the point: a second launch
// path that built its own environment would be the one that leaks a removed
// variable or forgets the reap key.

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
// value, so a caller can say what it kept out. An empty variable counts, and
// the reap key doesn't: niwa gives every session its own.
func withheldEnvNames(base []string) []string {
	var names []string
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		if name != config.ReapKeyEnv && config.ReviewWithheldEnvName(name) && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// recordedSessionStateDirShape reports whether dir has the shape of a
// session-state directory dispatch sets: an absolute, clean path ending in
// <launch store>/<session-state>. Its root isn't compared with the workspace
// a resume runs in: a workspace moved on disk keeps its records, and a
// refusal there would leave its sessions impossible to resume. The value is
// relaunched exactly as recorded, since the saved settings carry it too and a
// different one would read as drift to the next retask.
func recordedSessionStateDirShape(dir string) bool {
	return launchplan.ValidSessionStateDir(dir) && filepath.Base(dir) == workspace.SessionStateDirName &&
		filepath.Base(filepath.Dir(dir)) == workspace.LaunchDirName
}

// checkRecordedSessionStateDir refuses a launch record whose environment or
// settings env holds a NIWA_SESSION_STATE_DIR without the shape dispatch
// gives it, so a planted path never reaches a relaunched worker. A record
// written before dispatch set the name holds none and passes.
func checkRecordedSessionStateDir(rec workspace.LaunchRecord) error {
	var values []string
	if v, ok := rec.Env[config.SessionStateDirEnv]; ok {
		values = append(values, v)
	}
	if rec.Settings != "" {
		var doc struct {
			Env map[string]string `json:"env"`
		}
		if err := json.Unmarshal([]byte(rec.Settings), &doc); err == nil {
			if v, ok := doc.Env[config.SessionStateDirEnv]; ok {
				values = append(values, v)
			}
		}
	}
	for _, v := range values {
		if !recordedSessionStateDirShape(v) {
			return fmt.Errorf("environment variable %s isn't a session-state directory's absolute path", config.SessionStateDirEnv)
		}
	}
	return nil
}

// resumeRecordedEnv is what a resume exports from the launch record into the
// worker's process environment: the record's Env, with NIWA_SESSION_STATE_DIR
// set to root's session-state directory when the record predates the name.
// The settings document is passed as recorded, so a session dispatched before
// the name keeps the settings Claude Code saved and a later retask finds no
// drift; the process environment alone carries the name for it.
func resumeRecordedEnv(root string, recorded map[string]string) map[string]string {
	if _, ok := recorded[config.SessionStateDirEnv]; ok {
		return recorded
	}
	dir := workspace.SessionStateDir(root)
	if !launchplan.ValidSessionStateDir(dir) {
		return recorded
	}
	out := maps.Clone(recorded)
	if out == nil {
		out = map[string]string{}
	}
	out[config.SessionStateDirEnv] = dir
	return out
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
