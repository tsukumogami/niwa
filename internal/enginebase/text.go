package enginebase

import (
	"errors"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/scrub"
)

// maxText is the most characters a text the library returns keeps.
const maxText = 2048

// Text makes s safe to hand to a program outside niwa: credentials are
// redacted and terminal escapes removed, as niwa reap does for its own
// errors, and the rest is cut to a fixed length. Every error message and
// warning the library returns passes through here, and so does every string
// that came from a file or a child process, but for a path, an id or an
// instance's name, which has to stay what it names.
func Text(s string) string { return scrub.ScrubEvidence(s, maxText) }

// Reason is the reason value the library gives for err: the one a command's
// JSON output gives for it, or one of the library's own.
func Reason(err error) string {
	var r *Refusal
	if errors.As(err, &r) {
		return clidoc.LibraryReasonWord(r.Reason)
	}
	return clidoc.ReasonFailed
}

// Message is err's message as the library returns it.
func Message(err error) string { return Text(Detail(err)) }

// Detail is err's message before Text: a refusal's detail, without the prefix a
// command prints it after.
func Detail(err error) string {
	var r *Refusal
	if errors.As(err, &r) {
		return r.Detail
	}
	return err.Error()
}
