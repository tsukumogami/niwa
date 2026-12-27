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
// failure always reads the same and nothing can leak through it. The one thing
// ever put before one is the layer of an optional secret (see Describe).
type MissingSecretCause string

const (
	// CauseSecretLoggedOut: the provider said its sign-in is missing or
	// expired, and no stored value could be used in its place.
	CauseSecretLoggedOut MissingSecretCause = "the vault sign-in is missing or expired and niwa has no stored value it can use; run `infisical login`"
	// CauseSecretTimedOut: the provider hadn't answered when its time ended.
	// niwa can't know why, so the words say only what it can look like and
	// which command can show it. That command asks only the vaults
	// workspace.toml declares, never the overlay's or a personal one.
	CauseSecretTimedOut MissingSecretCause = "the vault didn't answer in time and niwa has no stored value it can use; an expired sign-in can look like this, and `niwa status --check-vault` in an instance can show it for a vault that workspace.toml declares"
	// CauseSecretUnreachable: the provider could not be reached.
	CauseSecretUnreachable MissingSecretCause = "the vault can't be reached and niwa has no stored value it can use"
	// CauseSecretNotFound: the provider answered that it has no such key.
	CauseSecretNotFound MissingSecretCause = "the vault has no such key"
	// CauseSecretRefused: the provider answered with a refusal.
	CauseSecretRefused MissingSecretCause = "the vault refused access"
	// CauseSecretNoClient: the provider's command-line client is missing.
	CauseSecretNoClient MissingSecretCause = "the vault's client is not installed"
	// CauseSecretNoValue: no configuration layer names the secret, or the one
	// that decides gives it an empty value.
	CauseSecretNoValue MissingSecretCause = "the configuration gives no value"
	// CauseSecretUnreadable: a layer that couldn't be read may give the name a
	// value: the personal config, which would then win over any other, or the
	// workspace overlay, for a name no other layer has.
	CauseSecretUnreadable MissingSecretCause = "a configuration layer that may give the value could not be read; repair it first"
	// CauseSecretChanged: the workspace's configuration isn't the one the command
	// was loaded from any more, so its values may not belong together.
	CauseSecretChanged MissingSecretCause = "it changed while niwa looked at it; the next run goes by what it says then"
	// CauseSecretNoOverlayCopy: the workspace may have an overlay, and this machine
	// has no copy of it (see errNoOverlayCopy). The reason of a kept path has to
	// say so itself: the warning that explains it is cut when it gets long.
	CauseSecretNoOverlayCopy MissingSecretCause = "this machine has no copy of one; if there is one, `niwa apply` at an instance's root fetches it"
	// CauseSecretLeftOut: niwa's own config on this machine lists an optional
	// secret in [env] unset.
	CauseSecretLeftOut MissingSecretCause = "this machine's own config leaves it out"
	// CauseSecretEmptied: the entry that decides an optional secret is empty,
	// and another entry, in the same layer or another, has something for it.
	CauseSecretEmptied MissingSecretCause = "the configuration entry that decides it is empty, and another entry isn't"
	// CauseSecretElsewhere: an optional secret's name stands in a file that can
	// give it a value, where a removal command's secrets don't come from. The
	// file and line stand before it, never what the line says.
	CauseSecretElsewhere MissingSecretCause = "its name stands where a value may be set that removal commands don't get"
	// CauseSecretUnusable: the value holds a NUL byte, which no process
	// environment can carry.
	CauseSecretUnusable MissingSecretCause = "the value can't be put in an environment"
	// CauseSecretStopped: the name's own reference may be fine, but another
	// key's failure ended the reading of the layer that decides its value.
	CauseSecretStopped MissingSecretCause = "niwa stopped reading the configuration layer when another key in it failed"
	// CauseSecretAbandoned: the whole bound passed with something still
	// running outside the providers' own calls, so no vault is to blame.
	CauseSecretAbandoned MissingSecretCause = "niwa ran out of time before it could tell"
	// CauseSecretOther: anything else.
	CauseSecretOther MissingSecretCause = "resolving the value failed"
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

	// The walk fills the rest, one call at a time.

	// causes says why a reference the walk came to has no value, stored
	// values included.
	causes map[hookSecretRef]MissingSecretCause
	// unanswered is the vault project a stored value would have to come from,
	// for each reference its provider gave no value for.
	unanswered map[hookSecretRef]vault.Identity
	// given holds every value the walk got, stored ones included.
	given []secret.Value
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
		ctx:        ctx,
		calls:      map[hookSecretRef]*hookCall{},
		causes:     map[hookSecretRef]MissingSecretCause{},
		unanswered: map[hookSecretRef]vault.Identity{},
	}
}

// start asks b's providers for every reference in those of tables that are
// layer's. Each provider answers its own keys one at a time, in a fixed order,
// since a backend remembers what its first call found.
func (h *hookProviders) start(b *vault.Bundle, layer string, tables []hookSecretLayer) {
	mode := vault.ParseAnonymous
	if b.HasNamedProviders() {
		mode = vault.ParseNamed
	}
	redactor := secret.RedactorFrom(h.ctx)
	queues := map[string][]*hookCall{}
	ask := func(t config.EnvVarsTable) {
		for _, name := range slices.Sorted(maps.Keys(t.Values)) {
			ref, err := vault.ParseRef(t.Values[name].Plain, mode)
			if err != nil {
				continue // Not a reference, or one the walk reports.
			}
			key := hookRef(layer, ref)
			if h.calls[key] == nil {
				h.calls[key] = &hookCall{done: make(chan struct{}), ref: ref}
				queues[ref.ProviderName] = append(queues[ref.ProviderName], h.calls[key])
			}
		}
	}
	for _, l := range tables {
		if l.label == layer {
			for _, t := range l.tables {
				ask(t)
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
				// The walk may never come to this value, and another
				// provider's error could still quote it.
				if c.err == nil && redactor != nil {
					redactor.RegisterValue(c.val)
				}
				close(c.done)
			}
		}()
	}
}

// wrap returns b as layer's walk reads it: its providers answer from the calls
// already started, fallback stands in for one that couldn't be asked, and what
// comes out of the two is noted. The time bound sits under fallback, which so
// judges a call that ran out of time as it does any other failure. fallback
// keeps its values by vault project, so a provider that names none (no
// vault.StoreIdentifier) has no stored values and goes without it.
func (h *hookProviders) wrap(b *vault.Bundle, layer string, fallback func(vault.Provider) vault.Provider) *vault.Bundle {
	return b.Wrap(func(p vault.Provider) vault.Provider {
		var asked vault.Provider
		bounded := &boundedProvider{Provider: p, layer: layer, h: h}
		if ider, ok := p.(vault.StoreIdentifier); ok {
			asked = fallback(&boundedIdentifier{boundedProvider: bounded, StoreIdentifier: ider})
		} else {
			asked = bounded
		}
		return &notedProvider{Provider: asked, layer: layer, h: h}
	})
}

// notedProvider notes what the walk was finally given for each reference. It
// sits above the store fallback, so a reference a stored value answered has no
// cause, whatever its provider did.
type notedProvider struct {
	vault.Provider
	layer string
	h     *hookProviders
}

func (n *notedProvider) Resolve(ctx context.Context, ref vault.Ref) (secret.Value, vault.VersionToken, error) {
	val, token, err := n.Provider.Resolve(ctx, ref)
	if err != nil {
		n.h.causes[hookRef(n.layer, ref)] = missingCauseOf(err)
	} else {
		n.h.given = append(n.h.given, val)
	}
	return val, token, err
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
	return b.h.answer(b.Name(), b.h.calls[hookRef(b.layer, ref)])
}

// Resolve is boundedProvider's, and notes where a stored value would come from
// when there is no answer.
func (b *boundedIdentifier) Resolve(ctx context.Context, ref vault.Ref) (secret.Value, vault.VersionToken, error) {
	val, token, err := b.boundedProvider.Resolve(ctx, ref)
	if err != nil {
		if id, ok := b.StoreIdentity(ref); ok {
			b.h.unanswered[hookRef(b.layer, ref)] = vault.NormalizeIdentity(id)
		}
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
// the call was stopped: it carries neither a class nor a definite answer. A
// backend can't start its client once the time has ended, and reports that as
// a client that isn't installed. The context's error tells the two apart, so a
// backend has to wrap it there (%w), as infisical does.
func cutOff(err error) bool {
	var class *vault.FailureClass
	switch {
	case err == nil, errors.As(err, &class), errors.Is(err, vault.ErrKeyNotFound):
		return false
	case errors.Is(err, vault.ErrClientNotInstalled):
		return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
	}
	return true
}

// hookSecretLayer is secrets tables of one configuration layer, as written.
type hookSecretLayer struct {
	label  string
	tables []config.EnvVarsTable
}

// decidingEntry is the entry that decides name's value: the first that names
// it in tables, which are given highest precedence first. An entry that gives
// no value still decides, so a lower one is never used in its place.
func decidingEntry(name string, tables []hookSecretLayer) (layer string, entry config.MaybeSecret, ok bool) {
	for _, l := range tables {
		for _, t := range l.tables {
			if ms, ok := t.Values[name]; ok {
				return l.label, ms, true
			}
		}
	}
	return "", config.MaybeSecret{}, false
}

// refOf is the call that was started for entry, if it is a reference.
func (h *hookProviders) refOf(layer string, entry config.MaybeSecret) (hookSecretRef, bool) {
	// A layer reads its references as named or anonymous, never both, so at
	// most one of the two readings was asked.
	for _, mode := range []vault.ParseMode{vault.ParseNamed, vault.ParseAnonymous} {
		if ref, err := vault.ParseRef(entry.Plain, mode); err == nil {
			if key := hookRef(layer, ref); h.calls[key] != nil {
				return key, true
			}
		}
	}
	return hookSecretRef{}, false
}

// cause is why name has no value: the failure of the reference that decides it
// (see decidingEntry), else what stopped that layer (failed, by label) before
// it reached the name.
func (h *hookProviders) cause(name string, tables []hookSecretLayer, failed map[string]MissingSecretCause) MissingSecretCause {
	layer, entry, ok := decidingEntry(name, tables)
	if !ok {
		return CauseSecretNoValue
	}
	stopped := failed[layer]
	if key, ok := h.refOf(layer, entry); ok {
		if c, ok := h.causes[key]; ok {
			return c
		}
		if stopped != "" {
			if c, ok := h.unread(key); ok {
				return c
			}
		}
	}
	switch {
	case stopped != "":
		return stopped
	case strings.HasPrefix(entry.Plain, "vault://"):
		return CauseSecretOther
	}
	return CauseSecretNoValue
}

// storedFor is the vault project name's value was stored for, when it is a
// stored one: the reference that decides it has no answer of its own.
func (h *hookProviders) storedFor(name string, tables []hookSecretLayer) (vault.Identity, bool) {
	layer, entry, _ := decidingEntry(name, tables)
	key, ok := h.refOf(layer, entry)
	if !ok {
		return vault.Identity{}, false
	}
	id, ok := h.unanswered[key]
	return id, ok
}

// arrived is every value a provider or the store gave, used or not. One can
// be unused because the walk of its layer stopped, or another layer won.
func (h *hookProviders) arrived() []secret.Value {
	out := slices.Clone(h.given)
	for _, c := range h.calls {
		select {
		case <-c.done:
			if c.err == nil {
				out = append(out, c.val)
			}
		default:
		}
	}
	return out
}

// unread is the cause for a call the walk never got to, when its own answer is
// one no stored value could stand in for: the user has that key to fix too.
// key is one refOf gave, so its call was started.
func (h *hookProviders) unread(key hookSecretRef) (MissingSecretCause, bool) {
	if _, _, err := h.answer(key.provider, h.calls[key]); err != nil {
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

// CausesOf is why the given names, each without a value, have none, for text
// that has already named them: the one cause they share, or Describe's list.
func (h *HookSecrets) CausesOf(names []string) string {
	if h == nil || len(names) == 0 {
		return ""
	}
	first := h.causeOf(names[0])
	for _, n := range names {
		if h.causeOf(n) != first {
			return h.Describe(names)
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

// Describe names each of the given secrets, none with a value, with its cause,
// grouping the names that share one in the order they come in. It is empty for
// no names. An optional secret's layer comes before its cause, so a reader sees
// first what to change. Only names, the fixed causes and layers are in it, and
// the line of a config file.
func (h *HookSecrets) Describe(missing []string) string {
	if h == nil || len(missing) == 0 {
		return ""
	}
	var order []string
	names := map[string][]string{}
	for _, n := range missing {
		c := string(h.causeOf(n))
		if from := h.from[n]; from != "" {
			c = from + ": " + c
		}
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

// staleNotices are the served warnings of notices for the vault projects in
// used, in the words apply and dispatch print, one line each without the
// "warning: " lead. A project none of whose stored values were used gets none:
// its layer stopped, or another layer's value won. Nothing else the collector
// holds is about a removal: nothing is written to the store here.
func staleNotices(notices *fallbacknotice.Collector, used map[vault.Identity]bool) []string {
	served := fallbacknotice.New(notices.Now)
	for _, n := range notices.ServedNotes() {
		if used[vault.Identity(n.Identity)] {
			served.Served(n.Identity, n.Reason, n.OldestResolvedAt)
		}
	}
	var out []string
	for _, line := range strings.Split(served.RenderText(), "\n") {
		if line = strings.TrimPrefix(line, "warning: "); line != "" {
			out = append(out, line)
		}
	}
	return out
}
