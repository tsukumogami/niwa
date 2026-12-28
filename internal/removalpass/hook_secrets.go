package removalpass

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/secret"
	"github.com/tsukumogami/niwa/internal/shownurl"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// ResolveHookSecrets is the resolution a removal command's secrets list goes
// through. Tests replace it to point the resolver at stand-in providers.
var ResolveHookSecrets = func(ctx context.Context, req workspace.HookSecretsRequest) *workspace.HookSecrets {
	return workspace.ResolveHookSecrets(ctx, req)
}

// hookSecretsRequest is the request for names, optional and settings in the
// workspace at workspaceRoot whose config is cfg, bounded by bound: the personal
// config directory and the registered config source, found the way apply finds
// them, and what niwa's own config on this machine says, which optional names
// and settings go by.
func hookSecretsRequest(workspaceRoot string, cfg *config.WorkspaceConfig, names, optional, settings []string, bound time.Duration) workspace.HookSecretsRequest {
	req := workspace.HookSecretsRequest{
		Names:         names,
		Optional:      optional,
		Settings:      settings,
		Config:        cfg,
		WorkspaceRoot: workspaceRoot,
		Timeout:       bound,
	}
	// The personal config wins over the workspace's, so it is looked for even
	// when niwa's own configuration file can't be loaded.
	recorded, unread := workspace.ReadRootRecords(workspaceRoot)
	if req.GlobalConfigErr = unread; unread == nil {
		req.Choices, req.GlobalConfigErr = recorded.Choices()
	}
	if req.GlobalConfigErr == nil {
		req.GlobalConfigDir, req.GlobalConfigErr = personalConfigDir(req.Choices.SkipGlobal)
	}
	personal := req.GlobalConfigDir
	if personal == "" && req.GlobalConfigErr == nil {
		// Without a home directory there is no config.toml either, and that
		// error is the one below.
		personal, _ = config.GlobalConfigDir()
		req.SkippedGlobalConfigDir = personal
	}
	gc, err := config.LoadGlobalConfig()
	if err != nil {
		req.MachineErr = err
		return req
	}
	req.MachineEnv = gc.HostEnv()
	req.MachineErr = req.MachineEnv.Validate()
	unseen := unread
	if unread == nil {
		req.ConfigSourceURL, unseen = locateLayers(workspaceRoot, recorded, cfg, gc, personal)
	}
	// Asked once more when everything is read, since an apply can replace the
	// config, and with it the source its overlay is found by, at any time.
	req.Unseen = func() error {
		if unseen != nil {
			return unseen
		}
		now, err := config.LoadGlobalConfig()
		if err != nil {
			return workspace.InLayer(workspace.LayerMachine,
				fmt.Errorf("niwa's own configuration could not be read again: %w", config.PathLast(config.ParseProblem("config.toml", err))))
		}
		recorded, err := workspace.ReadRootRecords(workspaceRoot)
		if err != nil {
			return err
		}
		src, err := locateLayers(workspaceRoot, recorded, cfg, now, personal)
		if err == nil && src != req.ConfigSourceURL {
			err = workspace.InLayer(workspace.LayerMachine, errors.New("the workspace's source changed while niwa looked at its configuration"))
		}
		return err
	}
	return req
}

// locateLayers is the workspace's registered config source, and why there may be
// a layer that niwa can't find from here (unlocatedLayers), or nil. It goes by the
// name that recorded, what the workspace's folder holds, gives the workspace. A
// state that can't be read gives it none, as in ResolveEffectiveWorkspaceName.
func locateLayers(workspaceRoot string, recorded *workspace.RootRecords, cfg *config.WorkspaceConfig, gc *config.GlobalConfig, personalDir string) (string, error) {
	name, err := effectiveName(recorded.State, cfg)
	if err != nil {
		return "", workspace.InLayer(workspace.LayerMachine, err)
	}
	entry := gc.LookupWorkspace(name)
	src := ""
	if entry != nil {
		src = entry.SourceURL
	}
	return src, workspace.InLayer(workspace.LayerMachine, unlocatedLayers(workspaceRoot, recorded, entry, gc, personalDir))
}

// unlocatedLayers is why this machine may have a personal config or an overlay for
// the workspace that niwa can't find from here, or nil. `niwa init` registers a
// workspace it is given a name or a source for, so one the registry doesn't know
// may have been set up with another configuration, as when XDG_CONFIG_HOME differs
// between a shell and a timer. One made by `niwa init` with neither isn't known
// before its first `niwa apply`, and until then keeps a path for an optional name
// with no value. `niwa apply` adds no source of its own to an entry, which
// sourceProblem finds. The registry goes by name, so another workspace of the same
// name can have taken this one's entry, and its source says nothing about this
// one. entry is the registry's for the workspace's name, or nil.
func unlocatedLayers(workspaceRoot string, recorded *workspace.RootRecords, entry *config.RegistryEntry, gc *config.GlobalConfig, personalDir string) error {
	if entry == nil {
		return fmt.Errorf("niwa's own configuration (%s) has no entry for this workspace", machineConfigName())
	}
	if !sameDir(entry.Root, workspaceRoot) {
		return fmt.Errorf("the entry for this workspace's name in niwa's own configuration (%s) is for another directory", machineConfigName())
	}
	if err := sourceProblem(recorded, entry.SourceURL); err != nil {
		return workspace.InLayer(workspace.LayerWorkspace, err)
	}
	if gc.GlobalConfig.Repo != "" {
		if _, err := os.Stat(personalDir); err != nil {
			return workspace.InLayer(workspace.LayerPersonal,
				fmt.Errorf("the personal config registered on this machine could not be looked at: %w", config.PathLast(err)))
		}
	}
	return nil
}

// sourceProblem is why the source the registry holds for the workspace may not be
// this workspace's own, or nil. An overlay the workspace's state doesn't name is
// looked for by that source, and `niwa apply` takes an entry over from another
// workspace of the same name with the source it had, so the entry's directory
// alone doesn't settle it. The config's own record of where it was fetched from
// does. niwa fetches a config with that record, and before there was one did it as
// a git clone, so a config that is neither was made here, unless something else
// names a source for it. A workspace with no overlay is asked too: an entry
// without the source is one `niwa apply` made, maybe under a configuration that
// isn't the workspace's.
func sourceProblem(recorded *workspace.RootRecords, registered string) error {
	state, err := recorded.StateOrNone()
	if err != nil {
		return err
	}
	if err = recorded.FetchedErr; err == nil {
		return workspace.InLayer(workspace.LayerMachine, sourcesDiffer(registered, recorded.Fetched.SourceURL))
	}
	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("where the workspace config came from could not be read: %w", config.PathLast(config.ParseProblem(filepath.Join(recorded.Dir, workspace.ProvenanceFile), err)))
	}

	err = recorded.GitErr
	switch {
	case err == nil:
		return fmt.Errorf("the workspace config is a git repository with no record of where niwa fetched it from. `niwa apply` writes one when it can fetch the config again. %s", unsetWayOut)
	case !errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("the workspace config could not be looked at: %w", config.PathLast(err))
	case registered != "" || state.OverlayURL != "" || (state.ConfigSource != nil && state.ConfigSource.URL != ""):
		return fmt.Errorf("a source or an overlay is on record for this workspace, and its config has no record of being fetched from one. %s", unsetWayOut)
	}
	return nil
}

const unsetWayOut = "unset under [env] in niwa's own config.toml leaves out single keys"

// sourcesDiffer is nil when the source the registry holds and the one the config
// was fetched from are one repository, however each is written, and lead niwa to
// one overlay. niwa derives another overlay, or none, from some spellings, and
// then either may be the one that names a key.
func sourcesDiffer(registered, fetched string) error {
	repo := workspace.RepositoryOf(fetched)
	if repo == "" || workspace.RepositoryOf(registered) != repo {
		return fmt.Errorf("the entry for this workspace in niwa's own configuration (%s) doesn't name the source its config was fetched from. %s", machineConfigName(), unsetWayOut)
	}
	a, _ := config.DeriveOverlayURL(registered)
	b, _ := config.DeriveOverlayURL(fetched)
	if !strings.EqualFold(a, b) {
		return fmt.Errorf("the workspace's source is written in two ways that lead niwa to different overlays: %s as source_url in niwa's own configuration, and %s where its config was fetched from. %s",
			shownurl.Source(registered), shownurl.Or(fetched, "another source"), unsetWayOut)
	}
	return nil
}

// sameDir reports whether both paths are one directory. Paths it can't look at
// aren't.
func sameDir(a, b string) bool {
	ia, erra := os.Stat(a)
	ib, errb := os.Stat(b)
	return erra == nil && errb == nil && os.SameFile(ia, ib)
}

// personalConfigDir is the personal config directory a workspace uses, "" for one
// made with --skip-global, which skip says.
func personalConfigDir(skip bool) (string, error) {
	dir, err := config.GlobalConfigDir()
	if err != nil && !skip {
		return "", err
	}
	return workspace.PersonalConfigDir(dir, skip), nil
}

// hookSecretsBound is how long resolving a command's secrets may take: the
// resolver's own bound, or less when the time left for the run is shorter.
// It never takes more than half of what is left, so the command keeps time
// to run.
func hookSecretsBound(left time.Duration) time.Duration {
	bound := workspace.DefaultHookSecretsTimeout
	if half := left / 2; half < bound {
		bound = half
	}
	return max(bound, time.Millisecond)
}

// stepSecrets is one removal step's resolved secrets. They are resolved once,
// on the first run that needs them, and every later run in the step reuses
// them, so a step that judges many sessions asks each provider once
// for each list.
type stepSecrets struct {
	// required says the command isn't started while a name is in
	// HookSecrets.Missing: one of the secrets list with no value, or an optional
	// one whose value couldn't be had. The caller then reports those itself
	// (missingReason), and get prints only what went wrong, if anything did. An
	// optional name this machine gives no value doesn't stop the command, and get
	// says that it runs without it.
	required bool
	done     bool
	secrets  *workspace.HookSecrets
	// optional are the names of the optional list, once resolved.
	optional []string
	// fromConfig says the command's settings all come from the configuration, and
	// noSettings why it can't be started for want of them, or empty
	// (chooseSettings).
	fromConfig bool
	noSettings string
}

// missing is the names with no value that the command needs, and those of the
// optional list whose value couldn't be had.
func (s *stepSecrets) missing() (needed, optional []string) {
	for _, n := range s.secrets.Missing {
		if slices.Contains(s.optional, n) {
			optional = append(optional, n)
		} else {
			needed = append(needed, n)
		}
	}
	return needed, optional
}

// get resolves names, optional and settings once, decides where the settings
// come from, and returns the result. what names the table for the warning lines
// ("on-reap", "before_remove"); warn prints them, once: one for each vault
// project whose stored values were used in its place, and one when a name didn't
// resolve. That one names the keys and why; when they are required it says only
// what niwa ran into, if anything, since missingReason has the rest. The optional
// names the command runs without get one line of their own. For a command the
// settings keep from starting it prints only what niwa ran into. No line holds a
// value.
func (s *stepSecrets) get(ctx context.Context, workspaceRoot string, cfg *config.WorkspaceConfig, names, optional, settings []string, left time.Duration, what string, warn func(string)) *workspace.HookSecrets {
	if len(names)+len(optional)+len(settings) == 0 || cfg == nil {
		return nil
	}
	if s.done {
		return s.secrets
	}
	if left <= 0 {
		// No time to resolve: the run that asked is skipped for the same
		// reason, and a later run asks again.
		return nil
	}
	s.done = true
	s.optional = optional
	s.secrets = ResolveHookSecrets(ctx, hookSecretsRequest(workspaceRoot, cfg, names, optional, settings, hookSecretsBound(left)))
	if s.secrets == nil {
		return nil
	}
	for _, stale := range s.secrets.Stale {
		warn(fmt.Sprintf("niwa: warning: %s: %s", what, ScrubOnReapText(stale, maxStaleNoticeBytes)))
	}
	s.fromConfig, s.noSettings = chooseSettings(settings, s.secrets.Settings)
	if set := s.secrets.Settings; set != nil && set.Problem != "" && set.Problem != s.secrets.Problem {
		warn(fmt.Sprintf("niwa: warning: %s: %s", what, ScrubOnReapText(set.Problem, 400)))
	}
	if s.noSettings != "" || (len(s.secrets.Missing) > 0 && s.required) {
		if s.secrets.Problem != "" {
			// The reason holds fixed words only, so what niwa ran into, such as
			// the file it couldn't read, gets a line of its own.
			warn(fmt.Sprintf("niwa: warning: %s: %s", what, ScrubOnReapText(s.secrets.Problem, 400)))
		}
		// The command isn't started, so no line says what it runs without.
		return s.secrets
	}
	needed, without := s.missing()
	problem := ""
	if s.secrets.Problem != "" {
		problem = "; " + ScrubOnReapText(s.secrets.Problem, 400)
	}
	if len(needed) > 0 {
		warn(fmt.Sprintf("niwa: warning: %s: no value for %s from the workspace's secrets (%s%s); the command runs without them",
			what, strings.Join(needed, ", "), s.secrets.CausesOf(needed), problem))
	}
	if len(without) == 0 || len(needed) > 0 {
		problem = "" // Said above, or about no name in the next line.
	}
	if without = slices.Concat(without, s.secrets.Absent); len(without) > 0 {
		unless := ""
		if s.required {
			unless = ", unless a file niwa checks in the instance gives one or can't be read"
		}
		warn(fmt.Sprintf("niwa: warning: %s: no value for optional secrets: %s%s; the command runs without them%s",
			what, s.secrets.Describe(without), problem, unless))
	}
	return s.secrets
}

// maxStaleNoticeBytes bounds one line about stored values. It holds the
// longest line the notice's own field limits allow in practice.
const maxStaleNoticeBytes = 1200

// missingReason is why [session.before_remove], which needs every listed
// value but those of optional secrets this machine gives none, and its settings
// from one side, isn't started, or empty when nothing is in its way or none was
// resolved yet. Every part is niwa's own words, a listed name, which config load
// checked against the name pattern, or the scrubbed path of niwa's own config.
func (s *stepSecrets) missingReason() string {
	if !s.done || s.secrets == nil || (len(s.secrets.Missing) == 0 && s.noSettings == "") {
		return ""
	}
	needed, optional := s.missing()
	var why []string
	if len(needed) > 0 {
		why = append(why, fmt.Sprintf("its secrets list names keys with no value: %s. "+
			"Either store a value (`niwa apply` does once the vault gives one) or take the key off that list",
			s.secrets.Describe(needed)))
	}
	if len(optional) > 0 {
		why = append(why, fmt.Sprintf("its optional_secrets list names keys whose value could not be had: %s. "+
			"Either store a value (`niwa apply` at an instance's root does once the vault gives one) or, if this machine isn't meant to have a key, add it to unset under [env] in %s",
			s.secrets.Describe(optional), machineConfigName()))
	}
	if s.noSettings != "" {
		why = append(why, s.noSettings)
	}
	return "[session.before_remove] was not started: " + strings.Join(why, "; ")
}

// givenReason is why [session.before_remove] isn't started for path when its
// instance may have been given an optional key that no configuration gives a
// value now, or empty.
func (s *stepSecrets) givenReason(workspaceRoot, path string) string {
	names, err := s.secrets.GivenIn(workspaceRoot, path)
	why, where := "the instance was given one", workspace.LayerInstance
	switch {
	case err != nil:
		why, where = "the instance may have been given one", ScrubGateText(err.Error(), 400)
	case len(names) == 0:
		return ""
	}
	return "[session.before_remove] was not started: its optional_secrets list names keys that have no value now, and " + why + ": " +
		strings.Join(names, ", ") + " (" + where + "). Either give the key its value again or, if the command can do without it on this machine, add it to unset under [env] in " + machineConfigName()
}

// machineConfigName is niwa's own config file on this machine, as a person
// would type its path.
func machineConfigName() string {
	path, err := config.GlobalConfigPath()
	if err != nil || os.Getenv("XDG_CONFIG_HOME") == "" {
		return "~/.config/niwa/config.toml"
	}
	return ScrubGateText(path, 400)
}

// secretsRedactor returns the secrets' Redact, or nil when none were resolved
// for. Redact knows values no name got, so it matters with none resolved too.
func secretsRedactor(h *workspace.HookSecrets) func(string) string {
	if h == nil {
		return nil
	}
	return h.Redact
}

// hideSecrets gives ctx a redactor that knows h's values too, so that the output
// of a command that was given one is searched for all of them at once.
func hideSecrets(ctx context.Context, h *workspace.HookSecrets) context.Context {
	red := secret.RedactorFrom(ctx).Clone()
	h.Register(red)
	return secret.WithRedactor(ctx, red)
}

// withSecrets is env with each resolved secret appended, skipping a name env
// already sets. Values go only into the process environment built here.
func withSecrets(env []string, h *workspace.HookSecrets, names []string) []string {
	if h == nil {
		return env
	}
	set := make(map[string]bool, len(env))
	for _, kv := range env {
		if i := strings.IndexByte(kv, '='); i > 0 {
			set[kv[:i]] = true
		}
	}
	for _, kv := range h.Env(names) {
		name := kv[:strings.IndexByte(kv, '=')]
		if set[name] {
			continue
		}
		set[name] = true
		env = append(env, kv)
	}
	return env
}
