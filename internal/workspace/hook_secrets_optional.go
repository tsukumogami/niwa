package workspace

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/secret"
)

// An optional secret may be missing only when niwa found that this machine
// gives it no value: every place a value could come from was read, and none has
// one, or the machine's own config leaves the name out. That is found from the
// configuration as written, never concluded from a failure, so a failure of any
// kind, a new one included, leaves the name in Missing.

// splitOptional sorts req's optional names into the ones to resolve and the
// ones this machine's config leaves out. A name that is required too is
// required.
func splitOptional(req HookSecretsRequest, required []string) (resolve, leftOut []string) {
	for _, n := range sortedNames(req.Optional) {
		switch {
		case slices.Contains(required, n):
		case req.MachineErr == nil && req.MachineEnv != nil && req.MachineEnv.Env.Clears(n):
			leftOut = append(leftOut, n)
		default:
			resolve = append(resolve, n)
		}
	}
	return resolve, leftOut
}

func sortedNames(names []string) []string {
	out := slices.Clone(names)
	slices.Sort(out)
	return slices.Compact(out)
}

// withOwnVault is cfg with a copy of its [vault] providers. Resolving puts
// machine tokens into them, and the two lists resolve at the same time.
func withOwnVault(cfg *config.WorkspaceConfig) *config.WorkspaceConfig {
	if cfg == nil || cfg.Vault == nil {
		return cfg
	}
	v := *cfg.Vault
	if v.Provider != nil {
		p := *v.Provider
		p.Config = maps.Clone(p.Config)
		v.Provider = &p
	}
	v.Providers = maps.Clone(v.Providers)
	for name, p := range v.Providers {
		p.Config = maps.Clone(p.Config)
		v.Providers[name] = p
	}
	out := *cfg
	out.Vault = &v
	return &out
}

// addOptional adds what resolving the optional names found.
func (h *HookSecrets) addOptional(opt *HookSecrets) {
	maps.Copy(h.values, opt.values)
	maps.Copy(h.causes, opt.causes)
	h.arrived = append(h.arrived, opt.arrived...)
	h.Missing = sortedNames(append(h.Missing, opt.Missing...))
	h.Absent = sortedNames(append(h.Absent, opt.Absent...))
	for _, line := range opt.Stale {
		if !slices.Contains(h.Stale, line) {
			h.Stale = append(h.Stale, line)
		}
	}
	switch {
	case h.Problem == "":
		h.Problem = opt.Problem
	case opt.Problem != "" && opt.Problem != h.Problem:
		h.Problem += "; " + opt.Problem
	}
	// Each half was redacted with its own values only.
	h.Problem = h.Redact(h.Problem)
	for i, line := range h.Stale {
		h.Stale[i] = h.Redact(line)
	}
}

// absence tells, for names no layer resolved a value for, which this machine
// gives no value.
type absence struct {
	req HookSecretsRequest
	// tables are the secrets tables resolution read, as written.
	tables []hookSecretLayer
	// personal and overlay are those layers whole, nil when there is none.
	personal *config.GlobalConfigOverride
	overlay  *config.WorkspaceOverlay
	// unread is set when a layer couldn't be read or looked for.
	unread bool
	// elsewhere holds the names lookElsewhere found, once it was called.
	elsewhere map[string]bool
}

// newAbsence looks at everything but the names. The error is what it couldn't
// read; the names' values may be there, so none of them is judged missing.
func newAbsence(a absence) (*absence, error) {
	unseen := unseenLayer(a.req, a.overlay)
	var err error
	a.elsewhere, err = a.lookElsewhere()
	err = errors.Join(unseen, err)
	a.unread = a.unread || err != nil
	return &a, err
}

// judge returns whether name may be missing, and why it has no value. cause is
// what resolving it found.
func (a *absence) judge(name string, cause MissingSecretCause) (bool, MissingSecretCause) {
	switch {
	case cause != CauseSecretNoValue:
		return false, cause
	case a.unread:
		return false, CauseSecretUnreadable
	case a.written(name):
		return false, CauseSecretEmptied
	case a.elsewhere[name]:
		return false, CauseSecretElsewhere
	}
	return true, CauseSecretNoValue
}

// written reports whether any secrets table gives name something other than an
// empty value.
func (a *absence) written(name string) bool {
	for _, l := range a.tables {
		for _, t := range l.tables {
			if gives(t, name) {
				return true
			}
		}
	}
	return false
}

func gives(t config.EnvVarsTable, name string) bool {
	ms, ok := t.Values[name]
	return ok && (ms.Plain != "" || !ms.Secret.IsEmpty())
}

// lookElsewhere finds every name that has a value in a place apply reads and a
// removal command's secrets don't come from: a vars table, a per-repo or
// instance table, an env file, or the machine's own config. An example file in
// a repository isn't a value.
func (a *absence) lookElsewhere() (map[string]bool, error) {
	found := map[string]bool{}
	var files []string
	table := func(ts ...config.EnvVarsTable) {
		for _, t := range ts {
			for n := range t.Values {
				if gives(t, n) {
					found[n] = true
				}
			}
		}
	}
	env := func(e config.EnvConfig) {
		table(e.Vars, e.Secrets)
		files = append(files, e.Files...)
	}
	claude := func(c *config.ClaudeOverride) {
		if c != nil {
			table(c.Env.Vars, c.Env.Secrets)
		}
	}
	repos := func(rs map[string]config.RepoOverride) {
		for _, r := range rs {
			env(r.Env)
			claude(r.Claude)
		}
	}

	cfg := a.req.Config
	env(cfg.Env)
	table(cfg.Claude.Env.Vars, cfg.Session.Env.Vars)
	repos(cfg.Repos)
	env(cfg.Instance.Env)
	claude(cfg.Instance.Claude)
	if a.overlay != nil {
		env(a.overlay.Env)
		repos(a.overlay.Repos)
	}
	if a.personal != nil {
		for _, o := range []config.GlobalOverride{a.personal.Global, a.personal.Workspaces[cfg.Workspace.Name]} {
			env(o.Env)
			claude(o.Claude)
		}
	}
	plain := func(vars map[string]string) {
		for n, v := range vars {
			if v != "" {
				found[n] = true
			}
		}
	}
	if m := a.req.MachineEnv; m != nil {
		plain(m.Env.Vars)
		plain(m.Claude.Vars)
	}
	if a.req.WorkspaceRoot == "" {
		return found, nil
	}

	// apply looks for every layer's files under the workspace's config
	// directory, and fails on one that isn't there.
	configDir := filepath.Join(a.req.WorkspaceRoot, config.ConfigDir)
	for i, f := range files {
		files[i] = filepath.Join(configDir, f)
		if err := checkContainment(files[i], configDir); err != nil {
			return nil, fmt.Errorf("an env file is outside the config directory: %w", err)
		}
	}
	workspaceFile, repoFiles, err := DiscoverEnvFiles(configDir)
	if err != nil {
		return nil, fmt.Errorf("the workspace's env files could not be looked for: %w", config.PathLast(err))
	}
	if workspaceFile != "" {
		files = append(files, workspaceFile)
	}
	files = slices.AppendSeq(files, maps.Values(repoFiles))
	slices.Sort(files)
	for _, f := range slices.Compact(files) {
		vars, err := parseEnvFile(f)
		if err != nil {
			return nil, fmt.Errorf("an env file could not be read: %w", config.PathLast(err))
		}
		plain(vars)
	}
	return found, nil
}

// errNoOverlayCopy says what an overlay is too: a workspace without one meets
// this line first. It has to fit the length a problem is printed at.
var errNoOverlayCopy = errors.New("this machine has no copy of a workspace overlay, a second config repository beside the workspace config's that may name keys too. " +
	"If there is one, `niwa apply` fetches it. If there is none, `niwa init --no-overlay` says so when the workspace is set up, " +
	"and unset under [env] in niwa's own config.toml does for single keys")

// unseenLayer is why a layer that reads as absent may be there all the same,
// or nil. The shared lookup passes over an overlay that has no clone, as apply
// passes over one it couldn't fetch. A failed fetch leaves nothing behind that
// tells an overlay that doesn't exist from one this machine didn't reach, so a
// missing clone says nothing about the names. A workspace that chose to have no
// overlay is certain.
func unseenLayer(req HookSecretsRequest, overlay *config.WorkspaceOverlay) error {
	if req.Unseen != nil {
		return req.Unseen
	}
	if overlay != nil || req.WorkspaceRoot == "" || req.ConfigSourceURL == "" {
		return nil
	}
	if state, err := LoadState(req.WorkspaceRoot); err == nil && state.NoOverlay {
		return nil
	}
	url, ok := config.DeriveOverlayURL(req.ConfigSourceURL)
	if !ok {
		return nil
	}
	dir, err := config.OverlayDir(url)
	if err == nil {
		_, err = os.Stat(dir)
	}
	if errors.Is(err, os.ErrNotExist) {
		return errNoOverlayCopy
	}
	if err != nil {
		return fmt.Errorf("the workspace overlay could not be looked for: %w", config.PathLast(err))
	}
	return nil
}

// machineUnreadable is the outcome for optional names when this machine's own
// config can't be read: it may leave any of them out, so none gets a value.
func machineUnreadable(req HookSecretsRequest, names []string) *HookSecrets {
	out := &HookSecrets{values: map[string]secret.Value{}, causes: map[string]MissingSecretCause{}, Missing: names}
	for _, n := range names {
		out.causes[n] = CauseSecretUnreadable
	}
	out.Problem = fmt.Sprintf("niwa's own configuration could not be read: %v", config.PathLast(config.ParseProblem("config.toml", req.MachineErr)))
	return out
}
