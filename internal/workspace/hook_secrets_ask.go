package workspace

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/fallbacknotice"
	"github.com/tsukumogami/niwa/internal/secret"
	"github.com/tsukumogami/niwa/internal/vault"
)

// maxHookSecretsReserve is the most of a resolution's time bound kept back
// from the providers. A provider can take far longer than the bound to say it
// can't answer, and the stored values are read only once its answer is in, so
// the providers have to be stopped while there is still time to read them.
const maxHookSecretsReserve = time.Second

// hookSecretsAskTime is how much of a resolution bounded by timeout the
// providers get: all of it but a fifth, and never more than a second less.
func hookSecretsAskTime(timeout time.Duration) time.Duration {
	return timeout - min(maxHookSecretsReserve, timeout/5)
}

// MissingSecretCause is why a listed secret has no value, in niwa's own fixed
// words: it never holds a provider's text, a duration or a value, so the same
// failure always reads the same and nothing can leak through it.
type MissingSecretCause string

const (
	// CauseSecretLoggedOut: the provider said its sign-in is missing or
	// expired, and no stored value could be used in its place.
	CauseSecretLoggedOut MissingSecretCause = "the vault sign-in is missing or expired and niwa has no stored value it can use; run `infisical login`"
	// CauseSecretTimedOut: the provider hadn't answered when its time ended.
	// niwa can't know why, so the words say only what it can look like and
	// which command can show it. That command asks only the vaults the
	// workspace's own configuration declares, never a personal one.
	CauseSecretTimedOut MissingSecretCause = "the vault didn't answer in time and niwa has no stored value it can use; an expired sign-in can look like this, and `niwa status --check-vault` in an instance can show it for a vault the workspace declares"
	// CauseSecretUnreachable: the provider could not be reached.
	CauseSecretUnreachable MissingSecretCause = "the vault can't be reached and niwa has no stored value it can use"
	// CauseSecretNotFound: the provider answered that it has no such key.
	CauseSecretNotFound MissingSecretCause = "the vault has no such key"
	// CauseSecretRefused: the provider answered with a refusal.
	CauseSecretRefused MissingSecretCause = "the vault refused access to it"
	// CauseSecretNoClient: the provider's command-line client is missing.
	CauseSecretNoClient MissingSecretCause = "the vault's client is not installed"
	// CauseSecretNoValue: no configuration layer gives the name a value.
	CauseSecretNoValue MissingSecretCause = "no configuration layer gives it a value"
	// CauseSecretUnreadable: no layer that could be read gives the name a
	// value, and one couldn't be read.
	CauseSecretUnreadable MissingSecretCause = "a configuration layer that may hold it could not be read"
	// CauseSecretUnusable: the value holds a NUL byte, which no process
	// environment can carry.
	CauseSecretUnusable MissingSecretCause = "its value can't be put in an environment"
	// CauseSecretStopped: the name's own reference may be fine, but another
	// key's failure ended the reading of the layer that holds it.
	CauseSecretStopped MissingSecretCause = "niwa stopped reading its configuration layer when another key failed"
	// CauseSecretAbandoned: the whole bound passed with something still
	// running outside the providers' own calls, so no vault is to blame.
	CauseSecretAbandoned MissingSecretCause = "niwa ran out of time before it could tell"
	// CauseSecretOther: anything else.
	CauseSecretOther MissingSecretCause = "it could not be resolved"
)

// missingCauseOf is the cause a provider's error stands for. It reads the same
// classes and sentinels the store fallback and the resolver decide by.
func missingCauseOf(err error) MissingSecretCause {
	switch {
	case errors.Is(err, vault.ErrKeyNotFound):
		return CauseSecretNotFound
	case errors.Is(err, vault.ErrClientNotInstalled):
		return CauseSecretNoClient
	}
	var class *vault.FailureClass
	if errors.As(err, &class) {
		switch {
		case class.Class == vault.ClassUnauthenticated:
			return CauseSecretLoggedOut
		case class.Class == vault.ClassUnreachable && class.Reason == vault.ReasonTimedOut:
			return CauseSecretTimedOut
		case class.Class == vault.ClassUnreachable:
			return CauseSecretUnreachable
		case class.HTTPStatus == 401 || class.HTTPStatus == 403:
			return CauseSecretRefused
		}
		return CauseSecretOther
	}
	if errors.Is(err, vault.ErrProviderUnreachable) {
		return CauseSecretUnreachable
	}
	return CauseSecretOther
}

// hookProviders asks the providers of one resolution, all at once and each
// until the same moment, earlier than the resolution's own end. One slow vault
// then costs only its own keys, never the time to ask the next. The layers are
// still walked one after the other, by the shared resolver: its calls get the
// answers from here. Fetching machine credentials comes before all this, since
// the providers are opened with them, and does use up their time.
//
// It sits under the store fallback, which sees a call that ran out of time as
// the timed-out failure it is and decides what to serve by the rules apply and
// dispatch use.
type hookProviders struct {
	// ctx ends when the providers' time does.
	ctx context.Context

	// calls holds every call started. It is filled before the walk begins and
	// only read after.
	calls map[hookSecretRef]*hookCall
	// causes says why a call the walk asked for gave no value.
	causes map[hookSecretRef]MissingSecretCause
}

// hookSecretRef is one reference as one configuration layer makes it.
type hookSecretRef struct {
	layer, provider, path, key string
}

func hookRef(layer string, ref vault.Ref) hookSecretRef {
	return hookSecretRef{layer: layer, provider: ref.ProviderName, path: ref.Path, key: ref.Key}
}

// hookCall is one call to a provider. The other fields are set before done
// closes.
type hookCall struct {
	done  chan struct{}
	ref   vault.Ref
	val   secret.Value
	token vault.VersionToken
	err   error
	// late is set when the answer came after the providers' time had ended.
	late bool
}

func newHookProviders(ctx context.Context) *hookProviders {
	return &hookProviders{
		ctx:    ctx,
		calls:  map[hookSecretRef]*hookCall{},
		causes: map[hookSecretRef]MissingSecretCause{},
	}
}

// start asks b's providers for every reference in layer's tables. Each
// provider answers its own keys one at a time, in a fixed order, since a
// backend remembers what its first call found.
func (h *hookProviders) start(b *vault.Bundle, layer hookSecretLayer) {
	mode := vault.ParseAnonymous
	if b.HasNamedProviders() {
		mode = vault.ParseNamed
	}
	queues := map[string][]*hookCall{}
	for _, t := range layer.tables {
		for _, name := range slices.Sorted(maps.Keys(t.Values)) {
			ref, err := vault.ParseRef(t.Values[name].Plain, mode)
			if err != nil {
				continue // Not a reference, or one the walk reports.
			}
			key := hookRef(layer.label, ref)
			if h.calls[key] == nil {
				h.calls[key] = &hookCall{done: make(chan struct{}), ref: ref}
				queues[ref.ProviderName] = append(queues[ref.ProviderName], h.calls[key])
			}
		}
	}
	for name, queue := range queues {
		p, err := b.Get(name)
		if err != nil {
			continue // Undeclared; parsing the configuration refuses that.
		}
		go func() {
			for _, c := range queue {
				if h.ctx.Err() != nil {
					return
				}
				c.val, c.token, c.err = p.Resolve(h.ctx, c.ref)
				c.late = h.ctx.Err() != nil
				close(c.done)
			}
		}()
	}
}

// wrap returns the function a layer's bundle wraps its providers with.
func (h *hookProviders) wrap(layer string) func(vault.Provider) vault.Provider {
	return func(p vault.Provider) vault.Provider {
		b := &boundedProvider{Provider: p, layer: layer, h: h}
		if ider, ok := p.(vault.StoreIdentifier); ok {
			return &boundedIdentifier{boundedProvider: b, StoreIdentifier: ider}
		}
		return b
	}
}

// boundedProvider is a provider that answers from the calls already started.
type boundedProvider struct {
	vault.Provider
	layer string
	h     *hookProviders
}

// boundedIdentifier is a boundedProvider for a backend whose values can be
// stored. They are two types because the store fallback goes by whether the
// provider names an identity at all.
type boundedIdentifier struct {
	*boundedProvider
	vault.StoreIdentifier
}

// Resolve waits for the call's answer, until the providers' time ends. A call
// with no answer by then is classified unreachable and timed out, as a backend
// classifies its own time limit: a backend can't do that for a caller that
// left. An answer that is in, a missing key or a refusal among them, is
// returned untouched.
func (b *boundedProvider) Resolve(_ context.Context, ref vault.Ref) (secret.Value, vault.VersionToken, error) {
	key := hookRef(b.layer, ref)
	val, token, err := b.h.answer(b.Name(), b.h.calls[key])
	if err != nil {
		b.h.causes[key] = missingCauseOf(err)
	}
	return val, token, err
}

// answer waits for c's answer, until the providers' time ends.
func (h *hookProviders) answer(provider string, c *hookCall) (secret.Value, vault.VersionToken, error) {
	if c == nil {
		return secret.Value{}, vault.VersionToken{}, fmt.Errorf("provider %q was asked for a key no secrets table names", provider)
	}
	select {
	case <-c.done:
	case <-h.ctx.Done():
		// The walk may get here long after an answer came in, so an answer
		// that is there still counts.
		select {
		case <-c.done:
		default:
			return timedOut(provider)
		}
	}
	if c.late && cutOff(c.err) {
		return timedOut(provider)
	}
	return c.val, c.token, c.err
}

func timedOut(provider string) (secret.Value, vault.VersionToken, error) {
	err := fmt.Errorf("provider %q did not answer in time: %w", provider, vault.ErrProviderUnreachable)
	return secret.Value{}, vault.VersionToken{}, vault.Classify(err, vault.FailureClass{Class: vault.ClassUnreachable, Reason: vault.ReasonTimedOut})
}

// cutOff reports whether err, returned after the time ended, says only that
// the call was stopped: it carries neither a class nor a definite answer.
func cutOff(err error) bool {
	var class *vault.FailureClass
	return err != nil && !errors.As(err, &class) &&
		!errors.Is(err, vault.ErrKeyNotFound) && !errors.Is(err, vault.ErrClientNotInstalled)
}

// hookSecretLayer is one configuration layer's secrets tables, for finding
// where a missing name was meant to come from.
type hookSecretLayer struct {
	label  string
	tables []config.EnvVarsTable
}

// cause is why name has no value: the failure of the first reference to it, in
// the order the layers are given (highest precedence first), else what stopped
// that layer (failed, by label) before it reached the name.
func (h *hookProviders) cause(name string, layers []hookSecretLayer, failed map[string]MissingSecretCause) MissingSecretCause {
	found := CauseSecretNoValue
	for _, l := range layers {
		for _, t := range l.tables {
			ms, ok := t.Values[name]
			if !ok {
				continue
			}
			// A layer reads its references as named or anonymous, never both,
			// so at most one of the two readings was asked.
			for _, mode := range []vault.ParseMode{vault.ParseNamed, vault.ParseAnonymous} {
				if ref, err := vault.ParseRef(ms.Plain, mode); err == nil {
					key := hookRef(l.label, ref)
					if c, ok := h.causes[key]; ok {
						return c
					}
					if failed[l.label] != "" {
						if c, ok := h.unread(key); ok {
							return c
						}
					}
				}
			}
			if c, ok := failed[l.label]; ok {
				return c
			}
			if strings.HasPrefix(ms.Plain, "vault://") {
				found = CauseSecretOther
			}
		}
	}
	return found
}

// unread is the cause for a call the walk never got to, when its own answer is
// one no stored value could stand in for: the user has that key to fix too.
func (h *hookProviders) unread(key hookSecretRef) (MissingSecretCause, bool) {
	c := h.calls[key]
	if c == nil {
		return "", false
	}
	if _, _, err := h.answer(key.provider, c); err != nil {
		switch cause := missingCauseOf(err); cause {
		case CauseSecretRefused, CauseSecretNotFound, CauseSecretNoClient, CauseSecretOther:
			return cause, true
		}
	}
	return "", false
}

// stopped is the cause for the names a failed walk of layer took with it. Only
// a refusal or a failure the resolver doesn't know ends a walk; with neither
// among the layer's calls, something else did, and no other key is to blame.
func (h *hookProviders) stopped(layer string) MissingSecretCause {
	for ref, c := range h.causes {
		if ref.layer == layer && (c == CauseSecretRefused || c == CauseSecretOther) {
			return CauseSecretStopped
		}
	}
	return CauseSecretOther
}

// MissingCauses is why the missing secrets have no value, for text that has
// already named them: the one cause they share, or DescribeMissing's list.
func (h *HookSecrets) MissingCauses() string {
	if h == nil || len(h.Missing) == 0 {
		return ""
	}
	first := h.causeOf(h.Missing[0])
	for _, n := range h.Missing {
		if h.causeOf(n) != first {
			return h.DescribeMissing()
		}
	}
	return string(first)
}

func (h *HookSecrets) causeOf(name string) MissingSecretCause {
	if c := h.causes[name]; c != "" {
		return c
	}
	return CauseSecretOther
}

// DescribeMissing names each missing secret with its cause, grouping the names
// that share one, in the order Missing lists them. It is empty when nothing is
// missing. Only names and the fixed causes are in it.
func (h *HookSecrets) DescribeMissing() string {
	if h == nil || len(h.Missing) == 0 {
		return ""
	}
	var order []MissingSecretCause
	names := map[MissingSecretCause][]string{}
	for _, n := range h.Missing {
		c := h.causeOf(n)
		if !slices.Contains(order, c) {
			order = append(order, c)
		}
		names[c] = append(names[c], n)
	}
	parts := make([]string, len(order))
	for i, c := range order {
		parts[i] = fmt.Sprintf("%s (%s)", strings.Join(names[c], ", "), c)
	}
	return strings.Join(parts, ", ")
}

// staleNotices are the served warnings of notices, in the words apply and
// dispatch print, one line each without the "warning: " lead. Nothing else the
// collector holds is about a removal: nothing is written to the store here.
func staleNotices(notices *fallbacknotice.Collector) []string {
	served := fallbacknotice.New(notices.Now)
	for _, n := range notices.ServedNotes() {
		served.Served(n.Identity, n.Reason, n.OldestResolvedAt)
	}
	var out []string
	for _, line := range strings.Split(served.RenderText(), "\n") {
		if line = strings.TrimPrefix(line, "warning: "); line != "" {
			out = append(out, line)
		}
	}
	return out
}
