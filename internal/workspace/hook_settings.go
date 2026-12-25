package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/secret"
	"github.com/tsukumogami/niwa/internal/secret/reveal"
)

// resolveHookSettings finds the value each of names has for a session at an
// instance's root, so a removal command can be given the settings a session was
// given. Its result's Missing are the names niwa can't tell for, with the causes;
// a name in neither its values nor Missing is one the configuration doesn't give a
// session, or gives an empty value.
//
// Which entry wins is apply's own answer: decideHookSettings runs its merges and
// resolveClaudeEnvVars over the layers as written, with each vault reference
// replaced by a mark. So a name that only stands in [env] counts when a promote
// hands it to sessions, and this machine's [env] and [claude.env] tables have the
// last word. The references whose mark is left then go through the walk the
// secrets go through, each in its own layer, with its stored values and its time
// limit. No other reference is asked for.
//
// Not everything a session may see is looked at: a repository's own tables reach
// only the sessions in that repository, and [session.env] can't name what a
// removal command's env does.
func resolveHookSettings(ctx context.Context, req HookSecretsRequest, names []string, redactor *secret.Redactor) *HookSecrets {
	if req.Config == nil {
		return &HookSecrets{}
	}
	if req.MachineErr != nil {
		return machineUnreadable(req, names)
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = DefaultHookSecretsTimeout
	}
	start := time.Now()
	type result struct {
		settingsDecision
		err error
	}
	decided := make(chan result, 1)
	go func() {
		d, err := decideHookSettings(req, names)
		for try := 1; try < lookTries && errors.Is(err, errChangedWhileLooking); try++ {
			time.Sleep(lookPause)
			d, err = decideHookSettings(req, names)
		}
		decided <- result{d, err}
	}()
	out := &HookSecrets{values: map[string]secret.Value{}, causes: map[string]MissingSecretCause{}, from: map[string]string{}}
	miss := func(n string, c MissingSecretCause, layer string) {
		out.Missing = append(out.Missing, n)
		out.causes[n], out.from[n] = c, layer
	}

	var got result
	limit := time.NewTimer(timeout)
	defer limit.Stop()
	select {
	case got = <-decided:
	case <-limit.C:
		for _, n := range names {
			miss(n, CauseSecretAbandoned, "")
		}
		out.Problem = fmt.Sprintf("reading the configuration took longer than %s and was abandoned", timeout)
		return out
	}
	if got.err != nil {
		cause := CauseSecretUnreadable
		if errors.Is(got.err, errChangedWhileLooking) {
			cause = CauseSecretChanged
		}
		for _, n := range names {
			miss(n, cause, layerOf(got.err))
		}
		// Env files are read for the promoted names alone, and unset ones aren't.
		out.UnsetHelps = layerOf(got.err) == LayerEnvFile
		out.Problem = got.err.Error()
		return out
	}
	out.UnsetHelps = true
	for n, v := range got.text {
		// Kept whether or not Env can pass it, so Redact knows it.
		out.values[n] = secret.New([]byte(v), secret.Origin{Key: n})
		if strings.ContainsRune(v, 0) {
			miss(n, CauseSecretUnusable, "")
		}
	}
	for _, n := range got.unknown {
		miss(n, CauseSecretUnreadable, got.layers.overlayErrLayer())
	}

	if len(got.refs) > 0 {
		req.Config, req.layers = got.config, &got.layers
		req.Timeout = max(timeout-time.Since(start), time.Millisecond)
		found := resolveHookNames(ctx, req, slices.Sorted(maps.Keys(got.refs)), false, redactor)
		maps.Copy(out.values, found.values)
		for _, n := range found.Missing {
			miss(n, found.causes[n], got.refs[n])
		}
		for n := range got.refs {
			// A session would be given the blank. Whether that is what was meant
			// can't be told from here, so it isn't read as "none given".
			if v, ok := found.values[n]; ok && strings.TrimSpace(string(reveal.UnsafeReveal(v))) == "" {
				delete(out.values, n)
				miss(n, CauseSecretNoValue, got.refs[n])
			}
		}
		out.Stale, out.Problem, out.arrived = found.Stale, found.Problem, found.arrived
	}
	slices.Sort(out.Missing)
	return out
}

// Given are the names that have a value, sorted.
func (h *HookSecrets) Given() []string {
	if h == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(h.values))
}

// Is reports whether name's value is text.
func (h *HookSecrets) Is(name, text string) bool {
	if h == nil {
		return false
	}
	v, ok := h.values[name]
	return ok && string(reveal.UnsafeReveal(v)) == text
}

// addSettings adds what the settings' own resolution found. They stay apart from
// the secrets, whose Missing and Problem say why a listed secret has no value, but
// the text of either may hold a value of the other.
func (h *HookSecrets) addSettings(set *HookSecrets) {
	h.Settings = set
	h.arrived = append(h.arrived, set.known()...)
	for _, line := range set.Stale {
		if !slices.Contains(h.Stale, line) {
			h.Stale = append(h.Stale, line)
		}
	}
	for i, line := range h.Stale {
		h.Stale[i] = h.Redact(line)
	}
	h.Problem = h.Redact(h.Problem)
	set.Problem = h.Redact(set.Problem)
}

// settingsDecision is which entry each setting's value comes from.
type settingsDecision struct {
	// text holds the values that stand in the configuration as they are.
	text map[string]string
	// refs are the names a vault reference decides, with the layer it stands in,
	// and config and layers hold those references and each layer's own [vault],
	// for the walk that asks them.
	refs   map[string]string
	config *config.WorkspaceConfig
	layers hookLayers
	// unknown are the names an overlay that couldn't be read may give a value.
	unknown []string
}

// decideHookSettings decides each of names from the configuration as written. An
// error is a layer that couldn't be read or a merge apply would refuse too, after
// which niwa can't tell for any name. It holds no value.
func decideHookSettings(req HookSecretsRequest, names []string) (settingsDecision, error) {
	d := settingsDecision{text: map[string]string{}, refs: map[string]string{}}
	want := make(map[string]bool, len(names))
	for _, n := range names {
		want[n] = true
	}
	unchanged := func() bool { return true }
	now := req.Config
	if req.WorkspaceRoot != "" {
		// An env file that isn't there reads as none, so the directory has to
		// be there, and the same one, until the last file is read.
		dir := filepath.Join(req.WorkspaceRoot, config.ConfigDir)
		was, err := os.Stat(dir)
		if err != nil {
			return d, InLayer(LayerWorkspace, errChangedWhileLooking)
		}
		unchanged = func() bool {
			is, err := os.Stat(dir)
			return err == nil && os.SameFile(was, is)
		}
		loaded, err := config.Load(filepath.Join(dir, config.ConfigFile))
		if err != nil {
			return d, InLayer(LayerWorkspace, errChangedWhileLooking)
		}
		now = loaded.Config
	}
	layers, err := readHookLayers(req)
	if err != nil {
		return d, InLayer(LayerPersonal, err)
	}
	marks := settingMarks{want: want}

	// Each layer's tables are cut to the wanted names and copied, since the
	// merges below write into what they are given.
	merged := marks.workspace(req.Config)
	if layers.overlay != nil {
		overlay := &config.WorkspaceOverlay{Env: marks.env(LayerOverlay, layers.overlay.Env)}
		if merged, err = MergeWorkspaceOverlay(merged, overlay, ""); err != nil {
			return d, InLayer(LayerOverlay, err)
		}
	}
	if layers.personal != nil {
		block := func(o config.GlobalOverride) config.GlobalOverride {
			return config.GlobalOverride{Env: marks.env(LayerPersonal, o.Env), Claude: marks.claude(LayerPersonal, o.Claude)}
		}
		name := req.Config.Workspace.Name
		personal := &config.GlobalConfigOverride{Global: block(layers.personal.Global)}
		if ws, ok := layers.personal.Workspaces[name]; ok {
			personal.Workspaces = map[string]config.GlobalOverride{name: block(ws)}
		}
		if merged, err = MergeGlobalOverride(merged, ResolveGlobalOverride(personal, name), req.GlobalConfigDir); err != nil {
			return d, InLayer(LayerPersonal, err)
		}
	}
	merged.HostEnv = req.MachineEnv

	effective := MergeInstanceOverrides(merged)
	mctx := &MaterializeContext{Config: merged, Effective: effective, DiscoveredEnv: &DiscoveredEnv{}, Stderr: io.Discard}
	promoted := effective.Claude.Env.Promote
	// req.Config was loaded before, and the env files are read only now. With an
	// apply in between, the old kind of store would go with a new place. A name
	// promoted, or a reference, in now alone is a difference by itself.
	if !sameSettings(req.Config, now, want, len(promoted) > 0, len(marks.refs) > 0) {
		return d, InLayer(LayerWorkspace, errChangedWhileLooking)
	}
	if req.WorkspaceRoot != "" {
		mctx.ConfigDir = filepath.Join(req.WorkspaceRoot, config.ConfigDir)
		if len(promoted) > 0 && len(effective.Env.Files) == 0 {
			file, _, err := DiscoverEnvFiles(mctx.ConfigDir)
			if err != nil {
				return d, InLayer(LayerEnvFile, fmt.Errorf("the workspace's env files could not be looked for: %w", config.PathLast(err)))
			}
			if file != "" {
				if mctx.DiscoveredEnv.WorkspaceFile, err = filepath.Rel(mctx.ConfigDir, file); err != nil {
					return d, InLayer(LayerEnvFile, err)
				}
			}
		}
	}
	given, _, err := resolveClaudeEnvVars(mctx)
	if !unchanged() {
		return d, InLayer(LayerWorkspace, errChangedWhileLooking)
	}
	if err != nil {
		// Only an env file can fail here: no strict mode is on.
		return d, InLayer(LayerEnvFile, fmt.Errorf("an env file of the workspace could not be read: %w", config.PathLast(err)))
	}

	if layers.overlayErr != nil {
		for _, n := range promoted {
			if overlayMayGive(n, effective, req.MachineEnv) {
				d.unknown = append(d.unknown, n)
				delete(given, n)
			}
		}
	}
	refs := map[string]map[string]config.MaybeSecret{LayerWorkspace: {}, LayerOverlay: {}, LayerPersonal: {}}
	for n, v := range given {
		if r, ok := marks.of(v); ok {
			d.refs[n] = r.layer
			refs[r.layer][n] = config.MaybeSecret{Plain: r.text}
		} else if want[n] && strings.TrimSpace(v) != "" {
			d.text[n] = v
		}
	}
	if len(d.refs) == 0 {
		return d, nil
	}
	table := func(layer string) config.EnvConfig {
		return config.EnvConfig{Secrets: config.EnvVarsTable{Values: refs[layer]}}
	}
	d.config = &config.WorkspaceConfig{Workspace: req.Config.Workspace, Vault: req.Config.Vault, Env: table(LayerWorkspace)}
	if layers.overlay != nil {
		d.layers.overlay = &config.WorkspaceOverlay{Env: table(LayerOverlay), Vault: layers.overlay.Vault}
	}
	if layers.personal != nil {
		// Its [vault] is where the other layers' machine tokens come from too.
		d.layers.personal = &config.GlobalConfigOverride{Global: config.GlobalOverride{Env: table(LayerPersonal), Vault: layers.personal.Global.Vault}}
	}
	return d, nil
}

// overlayMayGive reports whether the workspace overlay could decide the promoted
// name n: nothing that wins over its [env.secrets] has the name.
func overlayMayGive(n string, effective EffectiveConfig, machine *config.HostEnvLayer) bool {
	if _, ok := effective.Claude.Env.Vars.Values[n]; ok {
		return false
	}
	if _, ok := effective.Env.Secrets.Values[n]; ok {
		return false
	}
	if machine == nil {
		return true
	}
	for _, t := range []config.HostEnvTable{machine.Env, machine.Claude} {
		if _, ok := t.Vars[n]; ok || t.Clears(n) {
			return false
		}
	}
	return true
}

// settingMarks cuts tables to the wanted names and puts a mark in place of each
// vault reference, so that apply's merges can tell which one wins without any
// being asked.
type settingMarks struct {
	want map[string]bool
	refs []settingRef
	// keep leaves the references as they are, to compare tables by.
	keep bool
}

type settingRef struct{ layer, text string }

// settingMark starts a mark. No environment can carry a NUL byte, so no value
// that is worth anything starts with it.
const settingMark = "\x00reference "

func (m *settingMarks) of(v string) (settingRef, bool) {
	rest, ok := strings.CutPrefix(v, settingMark)
	if !ok {
		return settingRef{}, false
	}
	i, err := strconv.Atoi(rest)
	if err != nil || i < 0 || i >= len(m.refs) {
		return settingRef{}, false
	}
	return m.refs[i], true
}

func (m *settingMarks) table(layer string, t config.EnvVarsTable) config.EnvVarsTable {
	t = pruneTable(t, m.want)
	for n, v := range t.Values {
		if !m.keep && strings.HasPrefix(v.Plain, "vault://") {
			t.Values[n] = config.MaybeSecret{Plain: settingMark + strconv.Itoa(len(m.refs))}
			m.refs = append(m.refs, settingRef{layer, v.Plain})
		}
	}
	return t
}

// workspace is cfg with nothing but its tables for the wanted names.
func (m *settingMarks) workspace(cfg *config.WorkspaceConfig) *config.WorkspaceConfig {
	cut := &config.WorkspaceConfig{Workspace: cfg.Workspace, Vault: cfg.Vault}
	cut.Env = m.env(LayerWorkspace, cfg.Env)
	cut.Claude.Env = m.claudeEnv(LayerWorkspace, cfg.Claude.Env)
	cut.Instance.Env = m.env(LayerWorkspace, cfg.Instance.Env)
	cut.Instance.Claude = m.claude(LayerWorkspace, cfg.Instance.Claude)
	return cut
}

// sameSettings reports whether a and b say the same about the wanted names. The
// lists of env files count when a wanted name is promoted, in any layer, and the
// vaults when one has a reference. Of those the whole list or table counts, and
// so does the workspace's name, which picks a part of the personal config: where
// it isn't clear that a difference concerns no wanted name, it is one. Of the
// vaults' table, team_only counts always: it locks a plain value too.
func sameSettings(a, b *config.WorkspaceConfig, want map[string]bool, files, vaults bool) bool {
	cut := settingMarks{want: want, keep: true}
	x, y := cut.workspace(a), cut.workspace(b)
	table := func(x, y config.EnvVarsTable) bool {
		return maps.EqualFunc(x.Values, y.Values, func(v, w config.MaybeSecret) bool { return reflect.DeepEqual(v, w) })
	}
	env := func(x, y config.EnvConfig) bool {
		return (!files || slices.Equal(x.Files, y.Files)) && table(x.Vars, y.Vars) && table(x.Secrets, y.Secrets)
	}
	claude := func(x, y config.ClaudeEnvConfig) bool {
		return slices.Equal(x.Promote, y.Promote) && table(x.Vars, y.Vars)
	}
	instance := func(c *config.WorkspaceConfig) config.ClaudeEnvConfig {
		if c.Instance.Claude == nil {
			return config.ClaudeEnvConfig{}
		}
		return c.Instance.Claude.Env
	}
	locked := func(c *config.WorkspaceConfig) map[string]bool {
		out := map[string]bool{}
		if c.Vault != nil {
			for _, n := range c.Vault.TeamOnly {
				if want[n] {
					out[n] = true
				}
			}
		}
		return out
	}
	return x.Workspace.Name == y.Workspace.Name && maps.Equal(locked(a), locked(b)) &&
		(!vaults || reflect.DeepEqual(x.Vault, y.Vault)) &&
		env(x.Env, y.Env) && claude(x.Claude.Env, y.Claude.Env) &&
		env(x.Instance.Env, y.Instance.Env) && claude(instance(x), instance(y))
}

func (m *settingMarks) env(layer string, e config.EnvConfig) config.EnvConfig {
	return config.EnvConfig{Files: slices.Clone(e.Files), Vars: m.table(layer, e.Vars), Secrets: m.table(layer, e.Secrets)}
}

// claudeEnv leaves [claude.env.secrets] out: no session gets a value from there.
func (m *settingMarks) claudeEnv(layer string, e config.ClaudeEnvConfig) config.ClaudeEnvConfig {
	promote := slices.DeleteFunc(slices.Clone(e.Promote), func(n string) bool { return !m.want[n] })
	return config.ClaudeEnvConfig{Promote: promote, Vars: m.table(layer, e.Vars)}
}

func (m *settingMarks) claude(layer string, c *config.ClaudeOverride) *config.ClaudeOverride {
	if c == nil {
		return nil
	}
	return &config.ClaudeOverride{Env: m.claudeEnv(layer, c.Env)}
}
