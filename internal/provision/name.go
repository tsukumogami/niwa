package provision

import (
	"crypto/rand"
	"encoding/hex"
	"io"
	"strings"
)

// MaxSlugRunes caps the sanitized --name slug so it cannot dominate the
// instance directory name (which is "<config>+<slug>-<8hex>"). 40 runes is
// generous for a human-readable label while leaving room below filesystem name
// limits for the config prefix and the "-<8hex>" signature suffix.
const MaxSlugRunes = 40

// RandReader is the random source for the dispatch token. It is a
// package variable so tests can swap it; production reads crypto/rand.
var RandReader io.Reader = rand.Reader

// NewToken returns 8 lowercase hex digits built from exactly 4 bytes
// read from RandReader. io.ReadFull turns a short read into an error
// rather than a token with zeroed bytes.
func NewToken() (string, error) {
	var b [4]byte
	if _, err := io.ReadFull(RandReader, b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// InstancePrefix is the instance name suffix for a token: "<slug>-<token>",
// or "-<token>" with no slug. The provision path joins it to the config name
// with "+", so the "+" is NOT added here.
func InstancePrefix(slug, token string) string {
	if slug == "" {
		return "-" + token
	}
	return slug + "-" + token
}

// SessionName is the display name a named dispatch forwards to the
// agent: "<slug>-<token>", sharing the token with the instance name so the two
// are unique together. With no slug there is no name, and it returns "". It
// spells the join out rather than calling InstancePrefix, because the
// two answer different questions and only agree while a slug is present.
func SessionName(slug, token string) string {
	if slug == "" {
		return ""
	}
	return slug + "-" + token
}

// NameSuffix returns a unique name suffix ending in a mandatory "-" plus
// 8 lowercase hex digits, read from RandReader (crypto/rand in
// production) for collision safety under concurrency without a lock (DESIGN
// Decision 2). The provision path joins this to the config name with "+" (the
// end-of-config marker for dispatch instances). runDispatch mints its token
// directly so it can share it with the session name; this wrapper serves
// `niwa watch`, whose reviews and document sessions take the whole suffix as
// their handle.
//
// With no slug the suffix is "-<8hex>", so the instance dir is "<config>+-<8hex>"
// (the "+" then "-" sit adjacent). With a slug the suffix is "<slug>-<8hex>", so
// the dir is "<config>+<slug>-<8hex>". The "+" is added by the join, NOT here.
// There is no longer a "disp" literal: the dispatch signature is now purely
// structural -- a "+", an optional dash-free slug, a "-", then exactly 8 hex --
// which removalpass.IsDispatchInstanceName recognizes via the regex
// "\+[a-z0-9_]*-[0-9a-f]{8}$". The mandatory "-<8hex>" is what distinguishes a
// dispatch instance from a `create --name` instance ("<config>+<slug>", no
// trailing "-<8hex>"); it relies on slugs being dash-free (Slug)
// so the only "-" after the "+" is the one this suffix adds.
func NameSuffix(slug string) (string, error) {
	token, err := NewToken()
	if err != nil {
		return "", err
	}
	return InstancePrefix(slug, token), nil
}

// Slug normalizes a raw --name value into a filesystem- and
// flag-safe slug: lowercase, every run of characters outside [a-z0-9] collapsed
// to a single underscore, leading/trailing underscores trimmed, and the result
// capped to MaxSlugRunes (re-trimming a trailing underscore the cap may
// expose). It returns "" when nothing usable remains, signaling the caller to
// fall back to the slug-less behavior. The result is guaranteed to contain only
// [a-z0-9_] and to neither lead nor trail with an underscore.
//
// The word separator is an UNDERSCORE, never a dash: even a user-typed dash
// (e.g. "auth-layer") collapses to "_" ("auth_layer"). This dash-free invariant
// is load-bearing: the dispatch instance name is "<config>+<slug>-<8hex>", and
// removalpass.IsDispatchInstanceName keys on the "-" immediately before the 8
// hex digits being the SOLE dash after the "+". If a slug could contain a dash, that
// structural signature would be ambiguous (and a `create --name` instance could
// masquerade as a dispatch one). TestSanitizeInstanceSlug pins this invariant.
//
// It is shared by `niwa dispatch` (which embeds the slug in the ephemeral
// instance name) and `niwa create` (which uses it as the --name suffix), so both
// commands normalize a custom name identically.
func Slug(raw string) string {
	slug := uncutSlug(raw)
	if r := []rune(slug); len(r) > MaxSlugRunes {
		slug = strings.TrimRight(string(r[:MaxSlugRunes]), "_")
	}
	return slug
}

// uncutSlug is Slug before the cap.
func uncutSlug(raw string) string {
	var b strings.Builder
	prevSep := false
	for _, r := range strings.ToLower(raw) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevSep = false
			continue
		}
		if !prevSep {
			b.WriteByte('_')
			prevSep = true
		}
	}
	return strings.Trim(b.String(), "_")
}
