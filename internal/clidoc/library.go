package clidoc

import "slices"

// The reasons only the Go library gives. No command prints one,
// so they aren't in the closed set the niwa.refusal/v1 document draws from,
// and the library's guide lists them rather than program-results.md. The
// calls also give words from that set.
const (
	ReasonNiwaPathMissing           = "niwa-path-missing"
	ReasonNiwaPathInvalid           = "niwa-path-invalid"
	ReasonClaudeNotFound            = "claude-not-found"
	ReasonEnvironmentMismatch       = "environment-mismatch"
	ReasonPermissionModeUnsupported = "permission-mode-unsupported"
	ReasonPermissionModeTooLoose    = "permission-mode-too-loose"
	ReasonAuthorityUnsupported      = "authority-unsupported"
	ReasonInsideAgentSession        = "inside-agent-session"
	ReasonRequestInvalid            = "request-invalid"
	ReasonSessionIDInvalid          = "session-id-invalid"
	ReasonHolderNameInvalid         = "holder-name-invalid"
	ReasonSessionIDInUse            = "session-id-in-use"
	ReasonSessionNotRegistered      = "session-not-registered"
	// ReasonNotInstanceRoot: the path isn't the absolute path of an
	// instance's root.
	ReasonNotInstanceRoot = "not-instance-root"
	// ReasonLockOtherInstance: a verdict was asked under the lock of another
	// instance.
	ReasonLockOtherInstance = "lock-other-instance"
	// ReasonLockReleased: a verdict was asked under a lock already released.
	ReasonLockReleased = "lock-released"
	// ReasonSessionStarted: a program said its session never started, and the
	// session has a conversation.
	ReasonSessionStarted = "session-started"
	// ReasonHooksNotConfirmed: a start hook of niwa's left no mark in the start a
	// program asked about.
	ReasonHooksNotConfirmed = "hooks-not-confirmed"
)

var libraryReasons = []string{
	ReasonNiwaPathMissing,
	ReasonNiwaPathInvalid,
	ReasonClaudeNotFound,
	ReasonEnvironmentMismatch,
	ReasonPermissionModeUnsupported,
	ReasonPermissionModeTooLoose,
	ReasonAuthorityUnsupported,
	ReasonInsideAgentSession,
	ReasonRequestInvalid,
	ReasonSessionIDInvalid,
	ReasonHolderNameInvalid,
	ReasonSessionIDInUse,
	ReasonSessionNotRegistered,
	ReasonNotInstanceRoot,
	ReasonLockOtherInstance,
	ReasonLockReleased,
	ReasonSessionStarted,
	ReasonHooksNotConfirmed,
}

// LibraryReasons returns the words only the library gives.
func LibraryReasons() []string { return slices.Clone(libraryReasons) }

// LibraryReasonWord returns word when the library may give it, as one of its
// own or as one a command gives too, and ReasonFailed otherwise.
func LibraryReasonWord(word string) string {
	if slices.Contains(libraryReasons, word) {
		return word
	}
	return ReasonWord(word)
}
