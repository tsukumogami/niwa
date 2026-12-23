package enginebase

import (
	"errors"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/jobstate"
	"github.com/tsukumogami/niwa/internal/scrub"
)

// maxText is the most characters a text the library returns keeps.
const maxText = 2048

// Text makes s safe to hand to a program outside niwa: credentials are
// redacted and terminal escapes removed, as niwa reap does for its own
// errors, and the rest is cut to a fixed length. Every error message and
// warning the library returns passes through here, and so does every string
// that came from a file or a child process, but for a path or an id, which
// has to stay what it names.
func Text(s string) string { return scrub.ScrubEvidence(s, maxText) }

// Reason is the reason value a command's JSON output gives for err.
func Reason(err error) string {
	var r *Refusal
	if errors.As(err, &r) {
		return clidoc.ReasonWord(r.Reason)
	}
	return clidoc.ReasonFailed
}

// Message is err's message as the library returns it: a refusal's detail,
// without the prefix a command prints it after.
func Message(err error) string {
	var r *Refusal
	if errors.As(err, &r) {
		return Text(r.Detail)
	}
	return Text(err.Error())
}

// ValidSessionID reports whether id has the form of a session id, a lowercase
// UUID, so no id can name a path outside the store it is looked up in.
func ValidSessionID(id string) bool { return jobstate.ValidSessionID(id) }
