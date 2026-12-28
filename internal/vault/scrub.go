package vault

import (
	"context"

	"github.com/tsukumogami/niwa/internal/secret"
)

// ScrubStderr runs raw through the redaction machinery and returns
// the scrubbed string. It is the canonical entry point for surfacing
// captured provider-CLI stderr into error messages: callers MUST
// route raw stderr through ScrubStderr before interpolating it into
// any error string, log line, or user-facing output.
//
// ScrubStderr looks for the fragments of two layers in one pass:
//
//  1. The Redactor attached to ctx via secret.WithRedactor, if any.
//     This catches fragments registered earlier in the resolve-call
//     lifecycle — e.g., values successfully fetched for other keys
//     before the failing one.
//
//  2. Every Value in known, on a Redactor of its own. This catches
//     fragments that may appear in the stderr even though the Value
//     was not registered on the context redactor (e.g., an auth-
//     failure stderr that echoes part of a supplied token).
//
// Both layers are no-ops for empty input or when no fragments apply.
// ScrubStderr never returns raw stderr unmodified without first
// running it through at least the known-fragments pass.
//
// ScrubStderr does NOT wrap or return an error — it returns a
// scrubbed string for the caller to interpolate into a secret.Errorf
// (or similar) message. The ctx parameter is consulted solely for
// its attached Redactor; cancellation is not checked.
func ScrubStderr(ctx context.Context, raw []byte, known ...secret.Value) string {
	if len(raw) == 0 {
		return ""
	}
	// One pass, since a value of one layer can hold a value of the other.
	// The clone keeps the caller's known fragments out of the
	// context's redactor.
	local := secret.RedactorFrom(ctx).Clone()
	for _, v := range known {
		local.RegisterValue(v)
	}
	return local.Scrub(string(raw))
}
