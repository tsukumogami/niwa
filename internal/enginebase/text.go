package enginebase

import (
	"errors"
	"slices"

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

// The reasons only the library gives.
const (
	// ReasonNotInstanceRoot: the path isn't the absolute path of an
	// instance's root.
	ReasonNotInstanceRoot = "not-instance-root"
	// ReasonSessionIDInvalid: the session id isn't a lowercase UUID.
	ReasonSessionIDInvalid = "session-id-invalid"
	// ReasonHolderNameInvalid: a lock was asked for under a name the lock
	// doesn't take.
	ReasonHolderNameInvalid = "holder-name-invalid"
	// ReasonLockOtherInstance: a verdict was asked under the lock of another
	// instance.
	ReasonLockOtherInstance = "lock-other-instance"
	// ReasonLockReleased: a verdict was asked under a lock already released.
	ReasonLockReleased = "lock-released"
)

// libraryReasons are the reasons only the library gives. A command has no use
// for them, so clidoc's closed set doesn't hold them.
var libraryReasons = []string{ReasonNotInstanceRoot, ReasonSessionIDInvalid, ReasonHolderNameInvalid, ReasonLockOtherInstance, ReasonLockReleased}

// Reason is the reason value a command's JSON output gives for err, or one
// of libraryReasons.
func Reason(err error) string {
	var r *Refusal
	if errors.As(err, &r) {
		if slices.Contains(libraryReasons, r.Reason) {
			return r.Reason
		}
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
