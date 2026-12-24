package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/fallbacknotice"
	"github.com/tsukumogami/niwa/internal/secret"
	"github.com/tsukumogami/niwa/internal/secret/reveal"
	"github.com/tsukumogami/niwa/internal/tomlread"
	"github.com/tsukumogami/niwa/internal/vault"
	"github.com/tsukumogami/niwa/internal/vault/resolve"
	"github.com/tsukumogami/niwa/internal/vault/store"
	"github.com/tsukumogami/niwa/internal/vault/storefallback"
)

// DefaultHookSecretsTimeout bounds one resolution of a removal command's
// secrets when the caller gives no shorter bound.
const DefaultHookSecretsTimeout = 5 * time.Second

// HookSecretsRequest is what ResolveHookSecrets needs to find the values of
// the secrets a [session.on_reap] or [session.before_remove] command lists.
type HookSecretsRequest struct {
	// Names are the listed secrets. The load has already checked each one is
	// declared in Config.
	Names []string
	// Config is the workspace config as config.Load returns it, unresolved.
	Config *config.WorkspaceConfig
	// WorkspaceRoot is the directory holding .niwa/workspace.toml. Its state
	// file, when it has one, says whether a workspace overlay is in use.
	WorkspaceRoot string
	// ConfigSourceURL is the workspace's registered config source, for the
	// convention overlay. Empty means none is looked for.
	ConfigSourceURL string
	// GlobalConfigDir holds the personal config (niwa.toml). Empty means no
	// personal layer.
	GlobalConfigDir string
	// Timeout bounds the whole resolution; zero means
	// DefaultHookSecretsTimeout.
	Timeout time.Duration
	// Registry overrides vault.DefaultRegistry, for tests.
	Registry *vault.Registry
	// SkipCredentialSync leaves the personal credential-sync provider closed,
	// for tests whose stand-in providers take no machine-identity token.
	SkipCredentialSync bool
}

// HookSecrets is the outcome of one resolution. Values reach a command only
// through Env, and every piece of text the command's run hands back to niwa's
// output goes through Redact first.
type HookSecrets struct {
	values map[string]secret.Value
	// Missing lists, sorted, each name no layer supplied a value for.
	Missing []string
	// Problem, when not empty, is why resolution stopped short: the time
	// bound, a configuration layer that couldn't be read, a vault defect. It
	// names layers and keys, never a value, and has passed through Redact.
	Problem string
}

// Env returns NAME=value for each resolved secret, in the order names were
// listed. A value holding a NUL byte is left out, since no process
// environment can carry it.
func (h *HookSecrets) Env(names []string) []string {
	if h == nil {
		return nil
	}
	var env []string
	for _, n := range names {
		v, ok := h.values[n]
		if !ok {
			continue
		}
		b := reveal.UnsafeReveal(v)
		if len(b) == 0 || slices.Contains(b, 0) {
			continue
		}
		env = append(env, n+"="+string(b))
	}
	return env
}

// Redact replaces every resolved value in text with "***". It replaces any
// length, not only the fragments secret.Redactor keeps, so a short value
// can't slip past it.
func (h *HookSecrets) Redact(text string) string {
	if h == nil || len(h.values) == 0 || text == "" {
		return text
	}
	vals := make([]string, 0, len(h.values))
	for _, v := range h.values {
		b := reveal.UnsafeReveal(v)
		if len(b) == 0 {
			continue
		}
		vals = append(vals, string(b))
		// Output is redacted a line at a time, so each line of a
		// multi-line value is replaced on its own too.
		if strings.ContainsAny(string(b), "\r\n") {
			for _, part := range strings.FieldsFunc(string(b), func(r rune) bool { return r == '\n' || r == '\r' }) {
				if strings.TrimSpace(part) != "" {
					vals = append(vals, part)
				}
			}
		}
	}
	// Longest first, so a value that holds another is replaced whole.
	slices.SortFunc(vals, func(a, b string) int { return len(b) - len(a) })
	for _, v := range vals {
		text = strings.ReplaceAll(text, v, "***")
	}
	return text
}

// Resolved reports how many names have a value.
func (h *HookSecrets) Resolved() int {
	if h == nil {
		return 0
	}
	return len(h.values)
}

// ResolveHookSecrets finds the value of each listed secret the way apply
// finds it for an instance, and nothing else.
//
// The layers are apply's: the workspace config resolved against its own
// [vault], the workspace overlay's [env.secrets] resolved against the
// overlay's [vault] (the local clone, never synced here; base wins per key),
// then the personal config's [global] and [workspaces.<name>] tables resolved
// against its [global.vault] and merged with MergeGlobalOverride (personal
// wins per key, [vault].team_only holds). Within the merged result a
// [claude.env.secrets] value wins over an [env.secrets] one, as it does in an
// instance's settings. Provider tokens come from the provider-auth file and
// the personal credential-sync provider, as apply's do, and a provider that
// can't be reached falls back to the last value apply stored.
//
// Before anything is resolved, each layer is cut down to the listed names, so
// no provider is asked for any other key (what a provider fetches to answer,
// such as a whole Infisical folder, is its own) and a layer with none of them
// builds no provider at all. Only the personal secrets tables are read, never
// its [env.vars] or env files. Nothing is written: the store of last-resolved values
// is read, never flushed.
//
// Resolution runs under one time bound. Providers run with no terminal (the
// vault CLIs niwa drives get the null device and a new session), so they
// can't prompt on one; a dialog outside niwa, such as a keyring unlock, or a
// provider that stalls for any other reason is abandoned when the bound ends,
// and the names it hadn't supplied are reported missing. This never fails:
// whatever went wrong is in Missing and Problem, and the command runs with
// what did resolve.
func ResolveHookSecrets(ctx context.Context, req HookSecretsRequest) *HookSecrets {
	out := &HookSecrets{values: map[string]secret.Value{}}
	names := slices.Clone(req.Names)
	slices.Sort(names)
	names = slices.Compact(names)
	if len(names) == 0 || req.Config == nil {
		out.Missing = names
		return out
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = DefaultHookSecretsTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	type result struct {
		values  map[string]secret.Value
		problem error
	}
	// The redactor every resolved value registers with, so a provider
	// error that quotes a fragment of one is scrubbed before it's reported.
	redactor := secret.NewRedactor()
	done := make(chan result, 1)
	go func() {
		values, err := resolveHookSecretLayers(ctx, req, names, redactor)
		done <- result{values, err}
	}()

	var values map[string]secret.Value
	var problem error
	select {
	case r := <-done:
		values, problem = r.values, r.problem
	case <-ctx.Done():
		// A provider that ignores its context keeps its goroutine until it
		// returns; nothing it returns is used.
		problem = fmt.Errorf("resolving took longer than %s and was abandoned", timeout)
	}
	if problem == nil && ctx.Err() != nil {
		problem = fmt.Errorf("resolving took longer than %s and was abandoned", timeout)
	}

	for _, n := range names {
		if v, ok := values[n]; ok && !v.IsEmpty() {
			out.values[n] = v
		} else {
			out.Missing = append(out.Missing, n)
		}
	}
	if problem != nil {
		out.Problem = out.Redact(redactor.Scrub(problem.Error()))
	}
	return out
}

// resolveHookSecretLayers is ResolveHookSecrets's work, without the time
// bound. It returns whatever resolved, and the first problem it met.
func resolveHookSecretLayers(ctx context.Context, req HookSecretsRequest, names []string, redactor *secret.Redactor) (map[string]secret.Value, error) {
	ctx = secret.WithRedactor(ctx, redactor)
	ctx = vault.WithRunState(ctx)
	storeDir, _ := store.Dir()
	// Notices about a stored value served in a provider's place have no one
	// to read them during a removal; apply reports the provider's state.
	fallback := storefallback.NewSession(storeDir, fallbacknotice.New(nil), nil)

	want := make(map[string]bool, len(names))
	for _, n := range names {
		want[n] = true
	}
	var problems []error

	// The personal config, parsed first: its anonymous provider is also the
	// credential-sync source the other layers' tokens come from.
	var personal *config.GlobalConfigOverride
	if req.GlobalConfigDir != "" {
		path := filepath.Join(req.GlobalConfigDir, GlobalConfigOverrideFile)
		data, err := tomlread.ReadFile(path)
		var lerr *tomlread.LimitError
		switch {
		case errors.As(err, &lerr):
			problems = append(problems, personalParseProblem(err))
		case err == nil:
			parsed, perr := config.ParseGlobalConfigOverrideFrom(path, data)
			if perr != nil {
				// A TOML error can quote the text it stopped at, which may be
				// a value; report only where it is.
				problems = append(problems, personalParseProblem(perr))
			} else {
				personal = pruneGlobalOverride(parsed, want)
			}
		case !errors.Is(err, os.ErrNotExist):
			problems = append(problems, fmt.Errorf("the personal config could not be read: %w", err))
		}
	}

	base := pruneWorkspaceConfig(req.Config, want)

	var overlayEnv *config.EnvConfig
	var overlayVault *config.VaultRegistry
	if req.WorkspaceRoot != "" {
		ov, err := ResolveAuthorityOverlay(req.WorkspaceRoot, req.ConfigSourceURL)
		if err != nil {
			problems = append(problems, fmt.Errorf("the workspace overlay could not be read: %w", err))
		} else if ov != nil {
			env := pruneEnv(ov.Env, want)
			if hasValues(env.Secrets) {
				overlayEnv = &env
				overlayVault = ov.Vault
			}
		}
	}

	// Tokens for the team and overlay providers, only when one of them has
	// a listed vault reference to resolve.
	if layerNeedsVault(base.Env.Secrets, base.Claude.Env.Secrets) || (overlayEnv != nil && layerNeedsVault(overlayEnv.Secrets)) {
		pool, closePool, err := hookCredentialPool(ctx, personal, req.SkipCredentialSync)
		if err != nil {
			problems = append(problems, err)
		}
		if closePool != nil {
			defer closePool()
		}
		if pool != nil {
			if err := injectProviderTokens(ctx, pool, base.Vault); err != nil {
				problems = append(problems, err)
			}
			if overlayEnv != nil {
				if err := injectProviderTokens(ctx, pool, overlayVault); err != nil {
					problems = append(problems, err)
				}
			}
		}
	}

	bundle := func(vr *config.VaultRegistry, label string) (*vault.Bundle, error) {
		b, err := resolve.BuildBundle(ctx, req.Registry, vr, label)
		if err != nil {
			return nil, err
		}
		return b.Wrap(fallback.Wrap), nil
	}

	// The workspace config.
	merged := base
	if layerNeedsBundle(base.Env.Secrets, base.Claude.Env.Secrets) {
		b, err := bundle(base.Vault, "workspace config")
		if err != nil {
			problems = append(problems, err)
		} else {
			defer b.CloseAll()
			resolved, err := resolve.ResolveWorkspace(ctx, base, resolve.ResolveOptions{TeamBundle: b})
			if err != nil {
				problems = append(problems, fmt.Errorf("resolving the workspace config's secrets: %w", err))
			} else {
				merged = resolved
			}
		}
	}

	// The workspace overlay: fills only what the workspace config has no
	// value for, as MergeWorkspaceOverlay does.
	if overlayEnv != nil {
		b, err := bundle(overlayVault, "workspace-overlay.toml")
		if err != nil {
			problems = append(problems, err)
		} else {
			defer b.CloseAll()
			resolved, err := resolve.ResolveWorkspace(ctx, &config.WorkspaceConfig{Env: *overlayEnv}, resolve.ResolveOptions{TeamBundle: b})
			if err != nil {
				problems = append(problems, fmt.Errorf("resolving the workspace overlay's secrets: %w", err))
			} else {
				merged = withOverlaySecrets(merged, resolved.Env.Secrets.Values)
			}
		}
	}

	// The personal config: wins per key.
	if personal != nil && globalOverrideHasValues(personal) {
		b, err := bundle(personal.Global.Vault, "global overlay")
		if err != nil {
			problems = append(problems, err)
		} else {
			defer b.CloseAll()
			resolved, err := resolve.ResolveGlobalOverride(ctx, personal, resolve.ResolveOptions{PersonalBundle: b})
			if err != nil {
				problems = append(problems, fmt.Errorf("resolving the personal config's secrets: %w", err))
			} else {
				flat := ResolveGlobalOverride(resolved, req.Config.Workspace.Name)
				m, err := MergeGlobalOverride(merged, flat, req.GlobalConfigDir)
				if err != nil {
					problems = append(problems, err)
				} else {
					merged = m
				}
			}
		}
	}

	values := map[string]secret.Value{}
	for _, n := range names {
		for _, t := range []config.EnvVarsTable{merged.Claude.Env.Secrets, merged.Env.Secrets} {
			ms, ok := t.Values[n]
			if !ok || ms.IsUnresolved() || ms.Secret.IsEmpty() {
				continue
			}
			values[n] = ms.Secret
			break
		}
	}
	return values, errors.Join(problems...)
}

// hookCredentialPool is apply's credential pool: the provider-auth file and,
// when the personal config declares an anonymous provider, that provider as
// the credential-sync source. The returned func closes what it opened.
func hookCredentialPool(ctx context.Context, personal *config.GlobalConfigOverride, skipSync bool) (*CredentialPool, func(), error) {
	var entries []ProviderAuthEntry
	if dir, err := NiwaConfigDir(); err == nil {
		e, err := LoadProviderAuth(dir)
		if err != nil {
			return nil, nil, fmt.Errorf("reading provider credentials: %w", err)
		}
		entries = e
	}
	var loader *vaultCredLoader
	var closer func()
	if personal != nil && !skipSync {
		if spec := pickCredentialSyncSpec(personal.Global); spec != nil {
			syncBundle, provider, err := openCredentialSyncProvider(ctx, *spec)
			if err != nil {
				return NewCredentialPool(entries, nil), nil, fmt.Errorf("opening the credential-sync provider: %w", err)
			}
			closer = func() { _ = syncBundle.CloseAll() }
			project, _ := spec.Config["project"].(string)
			loader = &vaultCredLoader{
				Provider:     provider,
				ProviderName: spec.Name,
				PathPrefix:   CredentialSyncPathPrefix,
				SelfKind:     spec.Kind,
				SelfProject:  project,
			}
		}
	}
	return NewCredentialPool(entries, loader), closer, nil
}

// pruneTable keeps only the wanted names of t, in its values and in each
// requirement table (the resolver reads a key's level there).
func pruneTable(t config.EnvVarsTable, want map[string]bool) config.EnvVarsTable {
	var out config.EnvVarsTable
	for n, v := range t.Values {
		if want[n] {
			if out.Values == nil {
				out.Values = map[string]config.MaybeSecret{}
			}
			out.Values[n] = v
		}
	}
	pick := func(m map[string]string) map[string]string {
		var r map[string]string
		for n, d := range m {
			if want[n] {
				if r == nil {
					r = map[string]string{}
				}
				r[n] = d
			}
		}
		return r
	}
	out.Required = pick(t.Required)
	out.Recommended = pick(t.Recommended)
	out.Optional = pick(t.Optional)
	return out
}

// pruneEnv is an EnvConfig holding only the wanted names of e's secrets.
// Vars and env files are left out: they hold no secret a hook may receive.
func pruneEnv(e config.EnvConfig, want map[string]bool) config.EnvConfig {
	return config.EnvConfig{Secrets: pruneTable(e.Secrets, want)}
}

// pruneWorkspaceConfig is a config holding only the wanted names of cfg's
// [env.secrets] and [claude.env.secrets], its [vault] and its workspace
// name.
func pruneWorkspaceConfig(cfg *config.WorkspaceConfig, want map[string]bool) *config.WorkspaceConfig {
	out := &config.WorkspaceConfig{
		Workspace: cfg.Workspace,
		Vault:     cfg.Vault,
		Env:       pruneEnv(cfg.Env, want),
	}
	out.Claude.Env.Secrets = pruneTable(cfg.Claude.Env.Secrets, want)
	return out
}

// pruneGlobalOverride is g holding only the wanted names of each block's
// [env.secrets] and [claude.env.secrets], with each block's vault registry.
func pruneGlobalOverride(g *config.GlobalConfigOverride, want map[string]bool) *config.GlobalConfigOverride {
	prune := func(o config.GlobalOverride) config.GlobalOverride {
		r := config.GlobalOverride{Env: pruneEnv(o.Env, want), Vault: o.Vault}
		if o.Claude != nil {
			secrets := pruneTable(o.Claude.Env.Secrets, want)
			if hasValues(secrets) {
				r.Claude = &config.ClaudeOverride{Env: config.ClaudeEnvConfig{Secrets: secrets}}
			}
		}
		return r
	}
	out := &config.GlobalConfigOverride{Global: prune(g.Global)}
	for name, ws := range g.Workspaces {
		if out.Workspaces == nil {
			out.Workspaces = map[string]config.GlobalOverride{}
		}
		out.Workspaces[name] = prune(ws)
	}
	return out
}

// globalOverrideHasValues reports whether any block of g holds a value for a
// listed name.
func globalOverrideHasValues(g *config.GlobalConfigOverride) bool {
	blocks := []config.GlobalOverride{g.Global}
	for _, ws := range g.Workspaces {
		blocks = append(blocks, ws)
	}
	for _, b := range blocks {
		if hasValues(b.Env.Secrets) {
			return true
		}
		if b.Claude != nil && hasValues(b.Claude.Env.Secrets) {
			return true
		}
	}
	return false
}

// hasValues reports whether t holds any value.
func hasValues(t config.EnvVarsTable) bool {
	return len(t.Values) > 0
}

// layerNeedsBundle reports whether any of the tables holds a value, so the
// layer has something to resolve.
func layerNeedsBundle(tables ...config.EnvVarsTable) bool {
	for _, t := range tables {
		if hasValues(t) {
			return true
		}
	}
	return false
}

// layerNeedsVault reports whether any of the tables holds a vault reference.
func layerNeedsVault(tables ...config.EnvVarsTable) bool {
	for _, t := range tables {
		for _, v := range t.Values {
			if strings.HasPrefix(v.Plain, "vault://") {
				return true
			}
		}
	}
	return false
}

// withOverlaySecrets is cfg with each overlay value added where cfg's
// [env.secrets] doesn't have the key: the workspace config wins per key,
// even when its own value is empty or didn't resolve, as MergeWorkspaceOverlay
// has it for apply.
func withOverlaySecrets(cfg *config.WorkspaceConfig, overlay map[string]config.MaybeSecret) *config.WorkspaceConfig {
	out := *cfg
	values := make(map[string]config.MaybeSecret, len(cfg.Env.Secrets.Values)+len(overlay))
	for k, v := range cfg.Env.Secrets.Values {
		values[k] = v
	}
	for k, v := range overlay {
		if _, ok := values[k]; ok {
			continue
		}
		values[k] = v
	}
	out.Env.Secrets.Values = values
	return &out
}

// personalParseProblem reports a personal config that didn't parse by line
// only. The parser's message can quote a token from the file, so none of it
// is passed on. An error for a file past a limit quotes nothing, so it is.
func personalParseProblem(err error) error {
	var lerr *tomlread.LimitError
	if errors.As(err, &lerr) {
		return fmt.Errorf("the personal config could not be parsed: %w", lerr)
	}
	var perr toml.ParseError
	if errors.As(err, &perr) && perr.Position.Line > 0 {
		return fmt.Errorf("the personal config could not be parsed (line %d)", perr.Position.Line)
	}
	return errors.New("the personal config could not be loaded")
}

// Holds reports whether text holds a resolved value at least min bytes long.
// It's for refusing a short field outright rather than redacting it, where a
// value as short as an ordinary word would refuse that word everywhere.
func (h *HookSecrets) Holds(text string, min int) bool {
	if h == nil || text == "" {
		return false
	}
	for _, v := range h.values {
		b := reveal.UnsafeReveal(v)
		if len(b) >= min && strings.Contains(text, string(b)) {
			return true
		}
	}
	return false
}
