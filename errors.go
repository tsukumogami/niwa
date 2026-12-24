package niwa

import (
	"context"
	"errors"

	"github.com/tsukumogami/niwa/internal/enginebase"
)

// Error is a refusal or a failure of one of this package's calls.
type Error struct {
	// Reason is the reason value the matching command's JSON output gives
	// for the same refusal, such as workspace-unknown or
	// global-config-invalid. It is failed for an error the command has no
	// value for.
	//
	// Five reasons are the library's own, and no command prints them:
	//   - not-instance-root: the path isn't the absolute path of an
	//     instance's root
	//   - session-id-invalid: the session id isn't a lowercase UUID
	//   - holder-name-invalid: LockInstance doesn't take the holder's name
	//   - lock-other-instance: VerdictOptions.Lock is another instance's lock
	//   - lock-released: VerdictOptions.Lock has been released
	Reason string
	// Err says what went wrong, with credentials and terminal escapes
	// removed. It is the context's error when the context ended the call.
	Err error
}

func (e *Error) Error() string { return "niwa: " + e.Err.Error() }

// Unwrap returns Err.
func (e *Error) Unwrap() error { return e.Err }

// newError is the *Error for an engine's error. The engine's own error may
// hold text from a file, so only its cleaned message is kept.
func newError(err error) error {
	for _, end := range []error{context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, end) {
			return &Error{Reason: enginebase.Reason(err), Err: end}
		}
	}
	return &Error{Reason: enginebase.Reason(err), Err: errors.New(enginebase.Message(err))}
}
