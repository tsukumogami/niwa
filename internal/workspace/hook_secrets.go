package workspace

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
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
	// Optional are the names the command can do without on a machine that
	// gives them no value (optional_secrets). They resolve beside Names, never
	// before them, so they take no time or answer from a required name.
	Optional []string
	// Settings are the names of the command's env list. For these the result's
	// Settings says what the configuration gives a session.
	Settings []string
	// Config is the workspace config as config.Load returns it, unresolved.
	Config *config.WorkspaceConfig
	// WorkspaceRoot is the directory holding .niwa/workspace.toml. Its state
	// file, when it has one, says whether a workspace overlay is in use.
	WorkspaceRoot string
	// Choices is that state as RecordedChoices read it, for a caller that has
	// already gone by it, such as for GlobalConfigDir. nil reads it here.
	Choices *InstanceState
	// ConfigSourceURL is the workspace's registered config source, for the
	// convention overlay. Empty means none is looked for.
	ConfigSourceURL string
	// GlobalConfigDir holds the personal config (niwa.toml). Empty means no
	// personal layer.
	GlobalConfigDir string
	// SkippedGlobalConfigDir is the personal config directory of a workspace
	// that uses none (--skip-global). No secret resolves from it. An optional
	// name that stands there isn't Absent, since an instance's own apply reads
	// it all the same.
	SkippedGlobalConfigDir string
	// GlobalConfigErr is why GlobalConfigDir couldn't be found. Set, it counts
	// as a personal config that can't be read.
	GlobalConfigErr error
	// Unseen, when set, says why a layer may exist that this request can't
	// point at, such as a workspace this machine's registry doesn't know, or
	// returns nil. It is asked last. An optional name no layer names isn't
	// Absent when it gives a reason but Missing.
	Unseen func() error
	// MachineEnv is the host-local env layer of niwa's own config.toml. The
	// settings go by it as a session's do, and of the secrets only optional
	// names: [env] unset leaves one out. nil means none.
	MachineEnv *config.HostEnvLayer
	// MachineErr is why niwa's own config.toml couldn't be read. No optional
	// name and no setting gets a value then.
	MachineErr error
	// Timeout bounds the whole resolution; zero means
	// DefaultHookSecretsTimeout.
	Timeout time.Duration
	// Registry overrides vault.DefaultRegistry, for tests.
	Registry *vault.Registry
	// SkipCredentialSync leaves the personal credential-sync provider closed,
	// for tests whose stand-in providers take no machine-identity token.
	SkipCredentialSync bool

	// layers, when set, stands for the personal config and the overlay, which
	// are then not read.
	layers *hookLayers
}

// hookLayers are the layers beside the workspace config, whole, as they stand on
// this machine.
type hookLayers struct {
	// personal and overlay are nil where there is none.
	personal *config.GlobalConfigOverride
	overlay  *config.WorkspaceOverlay
	// overlayErr is why the overlay couldn't be read. It only fills gaps, so a
	// name the workspace config has keeps its value.
	overlayErr error
}

// overlayErrLayer is the layer overlayErr is about: the overlay, or the workspace
// config when which overlay is used couldn't be told.
func (l *hookLayers) overlayErrLayer() string {
	return cmp.Or(layerOf(l.overlayErr), LayerOverlay)
}

// RecordedChoices is the state of the workspace at root, which says whether it uses
// a personal config and which overlay, and is empty for one that never recorded
// any. The caller has loaded the workspace's config, so a state that isn't there
// beside a config that is gone too isn't a workspace without choices: its .niwa was
// taken away meanwhile, and that is an error. An apply swaps that directory in two
// steps, so a missing state is read again once the config is seen to be there.
func RecordedChoices(root string) (*InstanceState, error) {
	for range 2 {
		state, err := LoadState(root)
		if err == nil {
			return state, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, InLayer(LayerWorkspace, fmt.Errorf("reading the workspace's state: %w", config.PathLast(err)))
		}
		if _, err := os.Stat(filepath.Join(root, config.ConfigDir, config.ConfigFile)); err != nil {
			return nil, InLayer(LayerWorkspace, fmt.Errorf("the workspace's configuration was there and is not any more: %w", config.PathLast(err)))
		}
	}
	return &InstanceState{}, nil
}

// readHookLayers reads the personal config and the overlay. The error is a
// personal config that can't be read or looked for: it may give any name a value
// that wins.
func readHookLayers(req HookSecretsRequest) (hookLayers, error) {
	var l hookLayers
	if req.GlobalConfigErr != nil {
		return l, fmt.Errorf("the personal config could not be looked for: %w", req.GlobalConfigErr)
	}
	if req.GlobalConfigDir != "" {
		path := filepath.Join(req.GlobalConfigDir, GlobalConfigOverrideFile)
		data, err := tomlread.ReadFile(path)
		var lerr *tomlread.LimitError
		switch {
		case errors.As(err, &lerr):
			return l, personalParseProblem(err)
		case err == nil:
			if l.personal, err = config.ParseGlobalConfigOverrideFrom(path, data); err != nil {
				// A TOML error can quote the text it stopped at, which may be
				// a value; report only where it is.
				return l, personalParseProblem(err)
			}
		case !errors.Is(err, os.ErrNotExist):
			return l, fmt.Errorf("the personal config could not be read: %w", config.PathLast(err))
		}
	}
	if req.WorkspaceRoot != "" {
		choices, err := req.Choices, error(nil)
		if choices == nil {
			choices, err = RecordedChoices(req.WorkspaceRoot)
		}
		if err == nil {
			l.overlay, _, err = overlayChosen(choices, req.ConfigSourceURL)
		}
		if err != nil {
			l.overlay = nil
			l.overlayErr = fmt.Errorf("the workspace overlay could not be read: %w", config.PathLast(config.ParseProblem(overlayLayer, err)))
		}
	}
	return l, nil
}

// HookSecrets is the outcome of one resolution. Values reach a command only
// through Env, and every piece of text the command's run hands back to niwa's
// output goes through Redact first.
type HookSecrets struct {
	values map[string]secret.Value
	// Missing lists, sorted, each name Env has no value for. A name whose
	// value holds a NUL byte is here and in values both: no environment can
	// carry it, and Redact still has to know it.
	Missing []string
	// Absent lists, sorted, each optional name niwa found this machine gives
	// no value. A command may run without these; none of them is in Missing.
	Absent []string
	// Problem, when not empty, is why resolution stopped short: the time
	// bound, a configuration layer that couldn't be read, a vault defect. It
	// names layers and keys, never a value, and has passed through Redact.
	Problem string
	// Stale holds one line for each vault project whose stored values were
	// used because it couldn't be asked, in the words apply and dispatch print
	// for it. The lines name the project, never a value.
	Stale []string
	// Settings is the same for the request's Settings, nil when it lists none.
	// Its values are what the configuration gives a session, its Missing the
	// names niwa can't tell for, and a name in neither has none. Redact covers
	// its values too.
	Settings *HookSecrets
	// UnsetHelps says, in Settings, that Missing would be empty with its names
	// under unset in [claude.env] of this machine's config. It isn't so when a
	// layer niwa needs for every name couldn't be read, or when niwa ran out of
	// time.
	UnsetHelps bool
	// causes says why each name in Missing and Absent has no value.
	causes map[string]MissingSecretCause
	// from is the layer each optional name in Missing has, or may have, its
	// source in, where that is known. A cause doesn't say it.
	from map[string]string
	// arrived holds every value a vault or the store gave, whether a name got
	// it or not. It reaches no command; it is there for Redact and Holds.
	arrived []secret.Value
}

// known is every value a vault or the store gave, used or not, and every value
// a name got, which a configuration can also give as text. One can be in both.
func (h *HookSecrets) known() []secret.Value {
	return slices.AppendSeq(slices.Clone(h.arrived), maps.Values(h.values))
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

// Redact replaces with "***" every value in text that a vault or the store
// gave, used or not, or that a name got. It replaces any length, not only the
// fragments secret.Redactor keeps, so a short value can't slip past it, and each
// in the forms a shell may give it (secret.PrintedForms).
func (h *HookSecrets) Redact(text string) string {
	if h == nil || text == "" {
		return text
	}
	var vals []string
	for _, v := range h.known() {
		b := reveal.UnsafeReveal(v)
		if len(b) == 0 {
			continue
		}
		vals = append(vals, secret.PrintedForms(string(b))...)
		// Output is redacted a line at a time, so each line of a
		// multi-line value is replaced on its own too.
		if strings.ContainsAny(string(b), "\r\n") {
			for _, part := range strings.FieldsFunc(string(b), func(r rune) bool { return r == '\n' || r == '\r' }) {
				if strings.TrimSpace(part) != "" {
					vals = append(vals, secret.PrintedForms(part)...)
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
// instance's settings.
//
// The entry that wins for a name decides alone. When it gives no value, since
// its vault refused, has no such key or didn't answer with nothing stored, the
// name is missing: a lower entry's value may be another credential, and an
// answer obtained with the wrong one can remove an instance. A personal config
// that can't be read may name anything, so every listed name is missing then.
// A layer that isn't there or doesn't name the secret passes it on, as in
// apply.
//
// Provider tokens come from the provider-auth file and
// the personal credential-sync provider, as apply's do, and a provider that
// can't be reached falls back to the last value apply stored, by the same
// rules: only for the project and key it was stored for, and never for a key
// the provider says is missing or refuses.
//
// Before anything is resolved, each layer is cut down to the listed names, so
// no provider is asked for any other key (what a provider fetches to answer,
// such as a whole Infisical folder, is its own) and a layer with none of them
// builds no provider at all. Of the personal config, only the secrets tables
// give a value, never its [env.vars] or env files. For optional names those and
// niwa's own config are read too, for the names alone (see look): one that
// stands there, or a file that can't be read, keeps the name in Missing. A layer
// added here has to be added to lookOnce too, or a name only it has would count
// as one nobody gave a value.
//
// Nothing is written: the store of last-resolved values is read, never flushed.
//
// Resolution runs under one time bound. Providers run with no terminal (the
// vault CLIs niwa drives get the null device and a new session), so they
// can't prompt on one. They get the bound less a short reserve
// (hookSecretsAskTime): a provider still silent then, behind a keyring dialog
// or an expired sign-in it is slow to report, counts as timed out, and the
// reserve is for reading the stored values in its place. This never fails:
// whatever went wrong is in Missing, Absent and Problem, and the
// caller decides whether its command runs with what did resolve.
//
// The optional names are resolved on their own, at the same time and under the
// same bound. A provider that holds names of both lists is asked by each, so
// neither a slow optional key nor one whose failure ends the reading of a layer
// can cost a required name its value.
//
// So are the settings, by resolveHookSettings, which reads every layer again and
// has its own rule for what counts: what a session gets, plain text included.
func ResolveHookSecrets(ctx context.Context, req HookSecretsRequest) *HookSecrets {
	// The redactor every resolved value registers with, so a provider
	// error that quotes a fragment of one is scrubbed before it's reported.
	redactor := secret.NewRedactor()
	settings := sortedNames(req.Settings)
	if len(settings) == 0 {
		return resolveHookLists(ctx, req, redactor)
	}
	setReq := req
	setReq.Config = withOwnVault(req.Config)
	done := make(chan *HookSecrets, 1)
	go func() { done <- resolveHookSettings(ctx, setReq, settings, redactor) }()
	out := resolveHookLists(ctx, req, redactor)
	out.addSettings(<-done)
	return out
}

// resolveHookLists is ResolveHookSecrets for the two lists of secrets.
func resolveHookLists(ctx context.Context, req HookSecretsRequest, redactor *secret.Redactor) *HookSecrets {
	names := sortedNames(req.Names)
	optional, leftOut := splitOptional(req, names)
	if len(optional) == 0 && len(leftOut) == 0 {
		return resolveHookNames(ctx, req, names, false, redactor)
	}

	var opt *HookSecrets
	done := make(chan struct{})
	optReq := req
	optReq.Config = withOwnVault(req.Config)
	go func() {
		defer close(done)
		if req.MachineErr != nil {
			opt = machineUnreadable(req, optional)
			return
		}
		opt = resolveHookNames(ctx, optReq, optional, true, redactor)
	}()
	out := resolveHookNames(ctx, req, names, false, redactor)
	<-done
	out.addOptional(opt)
	for _, n := range leftOut {
		out.causes[n] = CauseSecretLeftOut
	}
	out.Absent = sortedNames(append(out.Absent, leftOut...))
	return out
}

// resolveHookNames is ResolveHookSecrets for one of the two lists.
func resolveHookNames(ctx context.Context, req HookSecretsRequest, names []string, optional bool, redactor *secret.Redactor) *HookSecrets {
	out := &HookSecrets{values: map[string]secret.Value{}}
	if len(names) == 0 || req.Config == nil {
		out.Missing = names
		out.causes = map[string]MissingSecretCause{}
		for _, n := range names {
			out.causes[n] = CauseSecretNoValue
		}
		return out
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = DefaultHookSecretsTimeout
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	type result struct {
		hookSecretLayersResult
		problem error
	}
	done := make(chan result, 1)
	sources := make(chan map[string]string, 1)
	go func() {
		r, err := resolveHookSecretLayers(ctx, start.Add(hookSecretsAskTime(timeout)), req, names, optional, redactor, sources)
		done <- result{r, err}
	}()

	var got hookSecretLayersResult
	var problem error
	select {
	case r := <-done:
		got, problem = r.hookSecretLayersResult, r.problem
	case <-ctx.Done():
		// Something outside the providers' own calls took the whole bound.
		// Its goroutine lives until it returns; nothing it returns is used.
		problem = fmt.Errorf("resolving took longer than %s and was abandoned", timeout)
		select {
		case got.from = <-sources:
		default:
		}
	}
	out.from = got.from
	if problem == nil && ctx.Err() != nil {
		problem = fmt.Errorf("resolving took longer than %s and was abandoned", timeout)
	}

	out.causes = map[string]MissingSecretCause{}
	miss := func(n string, c MissingSecretCause) {
		out.Missing = append(out.Missing, n)
		out.causes[n] = c
	}
	for _, n := range names {
		v, ok := got.values[n]
		switch {
		case ok && !v.IsEmpty():
			// Kept whether or not Env can pass it, so Redact knows it.
			out.values[n] = v
			if slices.Contains(reveal.UnsafeReveal(v), 0) {
				miss(n, CauseSecretUnusable)
			}
		case got.absent[n]:
			out.Absent = append(out.Absent, n)
			out.causes[n] = got.causes[n]
		case got.causes != nil:
			miss(n, got.causes[n])
		default:
			// No causes at all: the layers' work was abandoned above.
			miss(n, CauseSecretAbandoned)
		}
	}
	out.arrived = got.arrived
	for _, line := range got.stale {
		out.Stale = append(out.Stale, out.Redact(redactor.Scrub(line)))
	}
	if problem != nil {
		out.Problem = out.Redact(redactor.Scrub(problem.Error()))
	}
	return out
}

// hookSecretLayersResult is what one walk of the layers found: the values,
// why each name without one has none, which of those this machine gives no
// value (told for optional names only), what to say about stored values, and
// every value that arrived, whether a name got it or not.
type hookSecretLayersResult struct {
	values  map[string]secret.Value
	causes  map[string]MissingSecretCause
	from    map[string]string
	absent  map[string]bool
	stale   []string
	arrived []secret.Value
}

// resolveHookSecretLayers is ResolveHookSecrets's work. Nothing asks a
// provider past askUntil; ctx's own end is later, and leaves time to read the
// stored values. It returns whatever resolved, and every problem it met. Which
// layer decides each optional name goes to sources as soon as it is known, for a
// caller that can't wait for the rest.
func resolveHookSecretLayers(ctx context.Context, askUntil time.Time, req HookSecretsRequest, names []string, optional bool, redactor *secret.Redactor, sources chan<- map[string]string) (hookSecretLayersResult, error) {
	ctx = secret.WithRedactor(ctx, redactor)
	ctx = vault.WithRunState(ctx)
	storeDir, _ := store.Dir()
	notices := fallbacknotice.New(nil)
	fallback := storefallback.NewSession(storeDir, notices, nil)
	askCtx, stopAsking := context.WithDeadline(ctx, askUntil)
	defer stopAsking()
	providers := newHookProviders(askCtx)
	// failed is what stopped a whole layer, by its label.
	failed := map[string]MissingSecretCause{}
	overlayUnreadable := false
	var firstLook *look
	var firstLookErr error
	if optional {
		firstLook, firstLookErr = lookForNames(req, names)
	}

	want := make(map[string]bool, len(names))
	for _, n := range names {
		want[n] = true
	}
	var problems []error

	// The personal config, parsed first: its anonymous provider is also the
	// credential-sync source the other layers' tokens come from.
	var personal *config.GlobalConfigOverride
	// unreadable ends the walk: a personal config that can't be read may give
	// any name a value that wins, so none is looked for further down.
	unreadable := func(problem error) (hookSecretLayersResult, error) {
		causes, from := map[string]MissingSecretCause{}, map[string]string{}
		for _, n := range names {
			causes[n] = CauseSecretUnreadable
			if optional {
				from[n] = LayerPersonal
			}
		}
		return hookSecretLayersResult{causes: causes, from: from}, problem
	}
	layers := req.layers
	if layers == nil {
		read, err := readHookLayers(req)
		if err != nil {
			return unreadable(err)
		}
		layers = &read
	}
	if layers.personal != nil {
		personal = pruneGlobalOverride(layers.personal, req.Config.Workspace.Name, want)
	}

	base := pruneWorkspaceConfig(req.Config, want)

	var overlayEnv *config.EnvConfig
	var overlayVault *config.VaultRegistry
	if layers.overlayErr != nil {
		overlayUnreadable = true
		problems = append(problems, layers.overlayErr)
	} else if layers.overlay != nil {
		env := pruneEnv(layers.overlay.Env, want)
		if hasValues(env.Secrets) {
			overlayEnv = &env
			overlayVault = layers.overlay.Vault
		}
	}

	// The tables by precedence: every layer's [claude.env.secrets] before any
	// layer's [env.secrets], and within each the personal config, the
	// workspace config, then the overlay. The values below come from the
	// merged config, the causes and stale notices from this order: a change to
	// what the merges let win has to be made here too.
	var claudeTables, envTables []hookSecretLayer
	if personal != nil {
		claude, env := personalTables(personal, req.Config.Workspace.Name)
		claudeTables = append(claudeTables, hookSecretLayer{personalLayer, claude})
		envTables = append(envTables, hookSecretLayer{personalLayer, env})
	}
	claudeTables = append(claudeTables, hookSecretLayer{baseLayer, []config.EnvVarsTable{base.Claude.Env.Secrets}})
	envTables = append(envTables, hookSecretLayer{baseLayer, []config.EnvVarsTable{base.Env.Secrets}})
	if overlayEnv != nil {
		envTables = append(envTables, hookSecretLayer{overlayLayer, []config.EnvVarsTable{overlayEnv.Secrets}})
	}
	tables := slices.Concat(claudeTables, envTables)

	from := map[string]string{}
	if optional {
		for _, n := range names {
			if label, _, ok := decidingEntry(n, tables); ok {
				from[n] = layerOfLabel[label]
			}
		}
		sources <- maps.Clone(from)
	}

	// Tokens for the team and overlay providers, only when one of them has
	// a listed vault reference to resolve.
	if layerNeedsVault(base.Env.Secrets, base.Claude.Env.Secrets) || (overlayEnv != nil && layerNeedsVault(overlayEnv.Secrets)) {
		// Fetching a token asks a provider too, so it comes out of their time.
		pool, closePool, err := hookCredentialPool(askCtx, personal, req.SkipCredentialSync)
		if err != nil {
			problems = append(problems, err)
		}
		if closePool != nil {
			defer closePool()
		}
		if pool != nil {
			if err := injectProviderTokens(askCtx, pool, base.Vault); err != nil {
				problems = append(problems, err)
			}
			if overlayEnv != nil {
				if err := injectProviderTokens(askCtx, pool, overlayVault); err != nil {
					problems = append(problems, err)
				}
			}
		}
	}

	var bundles []*vault.Bundle
	defer func() {
		stopAsking()
		for _, b := range bundles {
			_ = b.CloseAll()
		}
	}()
	// bundle opens a layer's providers and starts asking them. Every layer's
	// is opened before the first is walked, so they are all asked at once.
	bundle := func(vr *config.VaultRegistry, label string) *vault.Bundle {
		b, err := resolve.BuildBundle(ctx, req.Registry, vr, label)
		if err != nil {
			failed[label] = CauseSecretOther
			problems = append(problems, err)
			return nil
		}
		bundles = append(bundles, b)
		providers.start(b, label, tables)
		return providers.wrap(b, label, fallback.Wrap)
	}
	// stop records what a failed walk means for the layer's names. A refusal
	// is said in full by its cause, so the vault's own text isn't repeated.
	stop := func(label, what string, err error) {
		failed[label] = providers.stopped(label)
		if missingCauseOf(err) != CauseSecretRefused {
			problems = append(problems, fmt.Errorf("resolving %s's secrets: %w", what, err))
		}
	}
	var baseBundle, overlayBundle, personalBundle *vault.Bundle
	if layerNeedsBundle(base.Env.Secrets, base.Claude.Env.Secrets) {
		baseBundle = bundle(base.Vault, baseLayer)
	}
	if overlayEnv != nil {
		overlayBundle = bundle(overlayVault, overlayLayer)
	}
	if personal != nil && globalOverrideHasValues(personal) {
		personalBundle = bundle(personal.Global.Vault, personalLayer)
	}

	// The workspace config. Left unresolved when its walk fails, its entries
	// still win over the overlay's, and give no value.
	merged := base
	if baseBundle != nil {
		resolved, err := resolve.ResolveWorkspace(ctx, base, resolve.ResolveOptions{TeamBundle: baseBundle})
		if err != nil {
			stop(baseLayer, "the workspace config", err)
		} else {
			merged = resolved
		}
	}

	// The workspace overlay: fills only what the workspace config has no
	// value for, as MergeWorkspaceOverlay does.
	if overlayBundle != nil {
		resolved, err := resolve.ResolveWorkspace(ctx, &config.WorkspaceConfig{Env: *overlayEnv}, resolve.ResolveOptions{TeamBundle: overlayBundle})
		if err != nil {
			stop(overlayLayer, "the workspace overlay", err)
		} else {
			merged = withOverlaySecrets(merged, resolved.Env.Secrets.Values)
		}
	}

	// The personal config: wins per key.
	if personalBundle != nil {
		resolved, err := resolve.ResolveGlobalOverride(ctx, personal, resolve.ResolveOptions{PersonalBundle: personalBundle})
		if err != nil {
			stop(personalLayer, "the personal config", err)
		} else {
			flat := ResolveGlobalOverride(resolved, req.Config.Workspace.Name)
			m, err := MergeGlobalOverride(merged, flat, req.GlobalConfigDir)
			if err != nil {
				failed[personalLayer] = CauseSecretOther
				problems = append(problems, err)
			} else {
				merged = m
			}
		}
	}
	// It wins when it failed too, and has no value to give. A failed merge is
	// a key [vault].team_only locks, which stops apply as a whole.
	if failed[personalLayer] != "" {
		merged = withoutValues(merged, ResolveGlobalOverride(personal, req.Config.Workspace.Name))
	}

	values := map[string]secret.Value{}
	causes := map[string]MissingSecretCause{}
	stale := map[vault.Identity]bool{}
	absent := map[string]bool{}
	var absences *absence
	if optional {
		var err error
		absences, err = newAbsence(req, names, tables, firstLook, firstLookErr)
		if err != nil {
			problems = append(problems, err)
		}
	}
	for _, n := range names {
		ms, ok := merged.Claude.Env.Secrets.Values[n]
		if !ok {
			ms, ok = merged.Env.Secrets.Values[n]
		}
		if ok && !ms.IsUnresolved() && !ms.Secret.IsEmpty() {
			values[n] = ms.Secret
			if id, ok := providers.storedFor(n, tables); ok {
				stale[id] = true
			}
			continue
		}
		causes[n] = providers.cause(n, tables, failed)
		if _, _, named := decidingEntry(n, tables); !named && overlayUnreadable {
			causes[n] = CauseSecretUnreadable
			if optional {
				from[n] = layers.overlayErrLayer()
			}
		}
		if absences != nil {
			absent[n], causes[n], from[n] = absences.judge(n, causes[n], from[n])
		}
	}
	return hookSecretLayersResult{values, causes, from, absent, staleNotices(notices, stale), providers.arrived()}, errors.Join(problems...)
}

// The labels the three layers' vault bundles carry in errors.
const (
	baseLayer     = "workspace config"
	overlayLayer  = "workspace-overlay.toml"
	personalLayer = "global overlay"
)

// personalTables are the [claude.env.secrets] and [env.secrets] tables of g
// that apply to the workspace, the workspace's own block first in each.
func personalTables(g *config.GlobalConfigOverride, workspaceName string) (claude, env []config.EnvVarsTable) {
	for _, o := range []config.GlobalOverride{g.Workspaces[workspaceName], g.Global} {
		if o.Claude != nil {
			claude = append(claude, o.Claude.Env.Secrets)
		}
		env = append(env, o.Env.Secrets)
	}
	return claude, env
}

// hookCredentialPool is apply's credential pool: the provider-auth file and,
// when the personal config declares an anonymous provider, that provider as
// the credential-sync source. The returned func closes what it opened.
func hookCredentialPool(ctx context.Context, personal *config.GlobalConfigOverride, skipSync bool) (*CredentialPool, func(), error) {
	var entries []ProviderAuthEntry
	if dir, err := NiwaConfigDir(); err == nil {
		e, err := LoadProviderAuth(dir)
		if err != nil {
			return nil, nil, fmt.Errorf("reading the provider credentials file: %w", config.PathLast(config.ParseProblem(providerAuthFile, err)))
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

// pruneGlobalOverride is g holding only the wanted names of [env.secrets] and
// [claude.env.secrets], with the vault registry, in the two blocks that apply
// to the workspace: [global] and its own. The resolver walks every block it is
// given, so another workspace's would have the vault asked for a key this one
// has no use for, and that key's failure would stop this one's.
func pruneGlobalOverride(g *config.GlobalConfigOverride, workspaceName string, want map[string]bool) *config.GlobalConfigOverride {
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
	if ws, ok := g.Workspaces[workspaceName]; ok {
		out.Workspaces = map[string]config.GlobalOverride{workspaceName: prune(ws)}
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

// withoutValues is cfg with no value for any secret g names, in the table g
// names it in.
func withoutValues(cfg *config.WorkspaceConfig, g config.GlobalOverride) *config.WorkspaceConfig {
	blank := func(t config.EnvVarsTable, names config.EnvVarsTable) config.EnvVarsTable {
		t = copyEnvVarsTable(t)
		for n := range names.Values {
			if t.Values == nil {
				t.Values = map[string]config.MaybeSecret{}
			}
			t.Values[n] = config.MaybeSecret{}
		}
		return t
	}
	out := *cfg
	out.Env.Secrets = blank(cfg.Env.Secrets, g.Env.Secrets)
	if g.Claude != nil {
		out.Claude.Env.Secrets = blank(cfg.Claude.Env.Secrets, g.Claude.Env.Secrets)
	}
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
	if !errors.As(err, new(toml.ParseError)) {
		return errors.New("the personal config could not be loaded")
	}
	return config.ParseProblem("the personal config", err)
}

// Holds reports whether text holds a value Redact replaces, min bytes or longer.
// It's for refusing a short field outright rather than redacting it, where a
// value as short as an ordinary word would refuse that word everywhere.
func (h *HookSecrets) Holds(text string, min int) bool {
	if h == nil || text == "" {
		return false
	}
	for _, v := range h.known() {
		b := reveal.UnsafeReveal(v)
		if len(b) >= min && strings.Contains(text, string(b)) {
			return true
		}
	}
	return false
}
