package workspace

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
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
	// expired, and no value was stored.
	CauseSecretLoggedOut MissingSecretCause = "the vault sign-in is missing or expired and no earlier value is stored; run `infisical login`"
	// CauseSecretTimedOut: the provider hadn't answered when its time ended.
	// niwa can't know why, so the words say only what it can look like and
	// which command shows it.
	CauseSecretTimedOut MissingSecretCause = "the vault didn't answer in time and no earlier value is stored; an expired sign-in can look like this, and `niwa status --check-vault` in an instance shows it"
	// CauseSecretUnreachable: the provider could not be reached.
	CauseSecretUnreachable MissingSecretCause = "the vault can't be reached and no earlier value is stored"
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

// hookProviders wraps the providers of one resolution so that each call ends
// by a deadline earlier than the resolution's own, and remembers why a call
// failed. It sits under the store fallback, which then sees a call that ran
// out of time as the timed-out failure it is and decides what to serve by the
// rules apply and dispatch use.
type hookProviders struct {
	deadline time.Time

	mu     sync.Mutex
	causes map[hookSecretRef]MissingSecretCause
}

// hookSecretRef is one reference as one configuration layer makes it.
type hookSecretRef struct {
	layer, provider, path, key string
}

func hookRef(layer string, ref vault.Ref) hookSecretRef {
	return hookSecretRef{layer: layer, provider: ref.ProviderName, path: ref.Path, key: ref.Key}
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

func (h *hookProviders) note(ref hookSecretRef, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.causes == nil {
		h.causes = map[hookSecretRef]MissingSecretCause{}
	}
	h.causes[ref] = missingCauseOf(err)
}

// boundedProvider is a provider whose calls end at the deadline.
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

// Resolve asks the provider and stops waiting at the deadline. A call cut off
// there is classified unreachable and timed out, as a backend classifies its
// own time limit: a backend can't do that for a caller that left. An answer
// that is in, a missing key or a refusal among them, is returned untouched.
func (b *boundedProvider) Resolve(ctx context.Context, ref vault.Ref) (secret.Value, vault.VersionToken, error) {
	val, token, err := b.ask(ctx, ref)
	if err != nil {
		b.h.note(hookRef(b.layer, ref), err)
	}
	return val, token, err
}

func (b *boundedProvider) ask(ctx context.Context, ref vault.Ref) (secret.Value, vault.VersionToken, error) {
	ctx, cancel := context.WithDeadline(ctx, b.h.deadline)
	defer cancel()
	timedOut := func() (secret.Value, vault.VersionToken, error) {
		err := fmt.Errorf("provider %q did not answer in time: %w", b.Name(), vault.ErrProviderUnreachable)
		return secret.Value{}, vault.VersionToken{}, vault.Classify(err, vault.FailureClass{Class: vault.ClassUnreachable, Reason: vault.ReasonTimedOut})
	}
	if ctx.Err() != nil {
		return timedOut()
	}
	type answer struct {
		val   secret.Value
		token vault.VersionToken
		err   error
	}
	// Buffered, so a provider that ignores its context can still finish
	// after nobody is waiting; what it returns then is dropped.
	done := make(chan answer, 1)
	go func() {
		val, token, err := b.Provider.Resolve(ctx, ref)
		done <- answer{val, token, err}
	}()
	select {
	case a := <-done:
		if ctx.Err() != nil && cutOff(a.err) {
			return timedOut()
		}
		return a.val, a.token, a.err
	case <-ctx.Done():
		return timedOut()
	}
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
	h.mu.Lock()
	defer h.mu.Unlock()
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
					if c, ok := h.causes[hookRef(l.label, ref)]; ok {
						return c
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
