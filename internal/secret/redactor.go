package secret

import (
	"context"
	"slices"
	"sort"
	"strings"
	"sync"
)

// minFragmentLen is the MUST minimum length (in bytes) of a fragment
// registered with a Redactor. Fragments shorter than this collide too
// often with ordinary English/log text to be safely replaced, so the
// Redactor silently refuses them. Secrets that short must be rejected
// at resolution time with a hard error (see Decision 2 Redactor
// Implementation Notes in DESIGN-vault-integration.md).
const minFragmentLen = 6

// redactedPlaceholder is the string used to replace registered
// fragments when Scrub runs.
const redactedPlaceholder = "***"

// Redactor accumulates known secret fragments and scrubs them out of
// arbitrary strings. Redactors are safe for concurrent use.
//
// A Redactor is typically per-apply (or per-resolve-call). The vault
// resolver creates one, threads it through context.Context via
// WithRedactor, and every Wrap/Errorf call within that context
// registers new fragments on it automatically.
type Redactor struct {
	mu        sync.Mutex
	fragments [][]byte
}

// NewRedactor returns an empty Redactor.
func NewRedactor() *Redactor {
	return &Redactor{}
}

// Register adds a fragment to the Redactor's known set. Fragments
// shorter than minFragmentLen (6 bytes) are silently refused and
// will NOT be scrubbed from future strings: such fragments collide
// too often with ordinary text to be safely replaced, so the design
// requires that they be rejected at resolution time as a hard error
// instead. Duplicate fragments are deduplicated.
//
// The fragment's other PrintedForms are added with it, each under the
// same minimum length.
//
// Register copies the input so the caller may reuse or zero its
// buffer after the call returns.
func (r *Redactor) Register(fragment []byte) {
	if len(fragment) < minFragmentLen {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, form := range PrintedForms(string(fragment)) {
		if len(form) < minFragmentLen || slices.ContainsFunc(r.fragments, func(f []byte) bool { return string(f) == form }) {
			continue
		}
		r.fragments = append(r.fragments, []byte(form))
	}
}

// PrintedForms is value and the forms a shell gives it when a command
// uses it unquoted: without the white space around it, and with one
// space for each run of it. White space a shell keeps, such as a carriage
// return, is taken off the ends too, since what reads the output line by
// line may drop it. The forms that equal another are left out, and so is
// an empty one. A command that prints a part of a value, or changes it in
// another way, gets past any list like this.
func PrintedForms(value string) []string {
	var forms []string
	oneSpace := func(s string) string {
		return strings.Join(strings.FieldsFunc(s, func(c rune) bool { return c == ' ' || c == '\t' || c == '\n' }), " ")
	}
	trimmed := strings.TrimSpace(value)
	for _, form := range []string{value, trimmed, oneSpace(value), oneSpace(trimmed)} {
		if form != "" && !slices.Contains(forms, form) {
			forms = append(forms, form)
		}
	}
	return forms
}

// RegisterValue registers a Value's plaintext bytes on the Redactor
// as a single fragment. Empty values are skipped.
func (r *Redactor) RegisterValue(v Value) {
	b := v.bytes()
	if len(b) == 0 {
		return
	}
	r.Register(b)
}

// Scrub returns s with every registered fragment replaced by "***".
// Fragments are matched longest-first so that a short fragment which
// is a substring of a longer fragment does not shadow the longer
// match. Matching is plain-substring; no word-boundary logic is
// applied.
//
// Scrub is safe to call from multiple goroutines, and safe to call
// before any fragments are registered (it returns s unchanged).
func (r *Redactor) Scrub(s string) string {
	frags := r.registered()

	// Longest-first ordering. A stable sort keeps registration
	// order for ties, which is irrelevant to correctness but keeps
	// test output deterministic.
	sort.SliceStable(frags, func(i, j int) bool {
		return len(frags[i]) > len(frags[j])
	})

	out := s
	for _, frag := range frags {
		out = strings.ReplaceAll(out, string(frag), redactedPlaceholder)
	}
	return out
}

// ScrubCleaned returns s as clean leaves it, with every registered
// fragment replaced. clean returns the text it keeps and, for each byte
// of it, that byte's place in what it was given.
//
// Fragments are looked for twice, in s and in the cleaned text, and what
// either search finds is replaced. The cleaned text has a fragment that
// an escape sequence split, with the fragment cleaned the same way; s has
// one whose first bytes clean takes for the end of a sequence. Neither
// replacement is made before both searches are done, since replacing a
// short fragment inside a longer one hides the longer one. A fragment
// that is both split and partly taken gets past, as one a command changed
// in any other way does.
func (r *Redactor) ScrubCleaned(s string, clean func(string) (string, []int)) string {
	text, at := clean(s)
	spans := r.spans(s, text, at, clean)

	var out strings.Builder
	for i := range len(text) {
		for len(spans) > 0 && spans[0][1] <= at[i] {
			out.WriteString(redactedPlaceholder)
			spans = spans[1:]
		}
		if len(spans) == 0 || at[i] < spans[0][0] {
			out.WriteByte(text[i])
		}
	}
	for range spans {
		out.WriteString(redactedPlaceholder)
	}
	return out.String()
}

// ScrubInPlace replaces what ScrubCleaned does, and returns every other byte
// of s as it was.
func (r *Redactor) ScrubInPlace(s string, clean func(string) (string, []int)) string {
	text, at := clean(s)
	var out strings.Builder
	from := 0
	for _, span := range r.spans(s, text, at, clean) {
		out.WriteString(s[from:span[0]])
		out.WriteString(redactedPlaceholder)
		from = span[1]
	}
	out.WriteString(s[from:])
	return out.String()
}

// spans is where fragments are in s, in order and without overlaps. text and
// at are what clean returned for s.
func (r *Redactor) spans(s, text string, at []int, clean func(string) (string, []int)) [][2]int {
	var found [][2]int
	for _, frag := range r.registered() {
		for _, i := range occurrences(s, string(frag)) {
			found = append(found, [2]int{i, i + len(frag)})
		}
		cleaned, _ := clean(string(frag))
		if len(cleaned) < minFragmentLen {
			continue
		}
		for _, i := range occurrences(text, cleaned) {
			found = append(found, [2]int{at[i], at[i+len(cleaned)-1] + 1})
		}
	}
	slices.SortFunc(found, func(a, b [2]int) int { return a[0] - b[0] })
	var spans [][2]int
	for _, f := range found {
		if n := len(spans); n > 0 && f[0] < spans[n-1][1] {
			spans[n-1][1] = max(spans[n-1][1], f[1])
			continue
		}
		spans = append(spans, f)
	}
	return spans
}

// occurrences is where frag starts in s, overlapping ones included.
func occurrences(s, frag string) []int {
	var starts []int
	for from := 0; ; {
		i := strings.Index(s[from:], frag)
		if i < 0 {
			return starts
		}
		starts = append(starts, from+i)
		from += i + 1
	}
}

// registered is a copy of the fragments, so that the replacement work
// needs no lock.
func (r *Redactor) registered() [][]byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.fragments)
}

// redactorKey is the typed context key under which WithRedactor
// stores the Redactor. Using an unexported type prevents collisions
// with any other package that might also stash a value under a
// similar name.
type redactorKey struct{}

// WithRedactor returns a child context that carries r. Subsequent
// calls to RedactorFrom on the returned context (or any context
// derived from it) return r.
//
// Attaching a Redactor to context.Context is a mild anti-pattern —
// Go's standard library discourages context values for non-
// request-scoped data. Per Decision 2 of the vault-integration
// design, the per-apply Redactor IS request-scoped in the HTTP-
// server sense (scoped to a single `niwa apply` invocation), so the
// anti-pattern is accepted deliberately in exchange for letting
// Wrap/Errorf pick up the active Redactor without threading it
// through every function signature in the vault resolution
// pipeline. A future go/analysis linter (deferred to post-v1) will
// catch misuse.
func WithRedactor(ctx context.Context, r *Redactor) context.Context {
	return context.WithValue(ctx, redactorKey{}, r)
}

// RedactorFrom returns the Redactor attached to ctx, or nil if none
// was attached. Callers should be tolerant of a nil return: it
// simply means no fragments have been registered yet, so Scrub is a
// no-op.
func RedactorFrom(ctx context.Context) *Redactor {
	if ctx == nil {
		return nil
	}
	r, _ := ctx.Value(redactorKey{}).(*Redactor)
	return r
}
