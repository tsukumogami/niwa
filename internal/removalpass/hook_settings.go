package removalpass

import (
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A removal command's env list names settings that belong together, such as the
// kind and the place of the store its sessions' records are in. niwa started from
// a session has them in its environment. Started from a plain terminal, a timer or
// another program it has none, and a command left without them would look in
// another place and find nothing that keeps the session. So niwa compares its own
// environment with what the workspace's configuration gives a session, over the
// whole list, and takes all of them from one side:
//
//  1. niwa's environment has none of them: the configuration's.
//  2. It has each one the configuration gives, with the same value: its own, and
//     with them any other name on the list it has.
//  3. It has some, and one the configuration gives is missing there or differs:
//     neither. The command isn't started, since niwa can't tell which side the
//     session was started with, and half of each would be a third place.
//  4. The configuration gives none: its own, whatever it has.
//
// A setting whose value can't be had keeps the command from starting too, whatever
// niwa's environment has. A blank value counts as none on both sides, but one a
// vault gives counts as one that can't be had.

// settingNames is the env list less what niwa sets itself for every command.
func settingNames(list []string) []string {
	return slices.DeleteFunc(slices.Clone(list), func(n string) bool { return n == "PATH" || n == "HOME" })
}

// callerSetting is a setting in niwa's own environment, and whether it is there.
func callerSetting(name string) (string, bool) {
	v, ok := enginebase.LookupChildEnv(name)
	return v, ok && strings.TrimSpace(v) != ""
}

// chooseSettings decides where the settings names come from, given what the
// configuration has for them. fromConfig says they all come from there. problem is
// why the command can't be started, in niwa's own words, the listed names and the
// layers: never a value.
func chooseSettings(names []string, given *workspace.HookSecrets) (fromConfig bool, problem string) {
	if given == nil {
		return false, ""
	}
	if len(given.Missing) > 0 {
		problem = "its env list names settings whose value could not be had: " + given.Describe(given.Missing)
		if given.UnsetHelps {
			problem += ". If this machine isn't meant to have them, add all the settings on that list that belong together to unset under [claude.env] in " + machineConfigName()
		}
		return false, problem
	}
	configured := given.Given()
	if len(configured) == 0 {
		return false, ""
	}
	if !slices.ContainsFunc(names, func(n string) bool { _, ok := callerSetting(n); return ok }) {
		return true, ""
	}
	var missing, different []string
	for _, n := range configured {
		v, ok := callerSetting(n)
		switch {
		case !ok:
			missing = append(missing, n)
		case !given.Is(n, v):
			different = append(different, n)
		}
	}
	if len(missing)+len(different) == 0 {
		return false, ""
	}
	var how []string
	if len(missing) > 0 {
		how = append(how, "not set: "+strings.Join(missing, ", "))
	}
	if len(different) > 0 {
		how = append(how, "another value: "+strings.Join(different, ", "))
	}
	return false, "niwa's environment has some of the settings its env list names, but not as the workspace's configuration gives them to a session (" +
		strings.Join(how, "; ") + "). Start niwa from a session of the workspace, or with none of the settings on that list set"
}

// commandEnv is the environment of one run of the command: base builds it from
// niwa's own environment for the names it is given, and the settings and secrets
// the configuration gives come after.
func (s *stepSecrets) commandEnv(base func(declared []string) []string, declared, secrets []string) []string {
	if !s.fromConfig {
		return withSecrets(base(declared), s.secrets, secrets)
	}
	env := withSecrets(base(nil), s.secrets.Settings, declared)
	return withSecrets(env, s.secrets, secrets)
}

// configGone is the error for a workspace.toml that went away since the step
// loaded it, or nil. Its settings can't be had then, and the missing file is the
// reason to give.
func configGone(workspaceRoot string) error {
	if _, err := os.Stat(sessionlist.WorkspaceConfigPath(workspaceRoot)); errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
