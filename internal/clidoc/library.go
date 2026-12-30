package clidoc

import "slices"

// The reasons only the Go library gives. No command prints one, so they
// aren't in the closed set the niwa.refusal/v1 document draws from, and the
// library's guide lists them rather than program-results.md. The calls also
// give words from that set.
const (
	// ReasonNiwaPathMissing: the request gives no path of a niwa.
	ReasonNiwaPathMissing = "niwa-path-missing"
	// ReasonNiwaPathInvalid: the path given isn't one of a niwa that can be
	// used.
	ReasonNiwaPathInvalid = "niwa-path-invalid"
	// ReasonClaudeNotFound: there is no Claude Code to run.
	ReasonClaudeNotFound = "claude-not-found"
	// ReasonEnvironmentMismatch: a variable the request gives isn't the same
	// as the program's own.
	ReasonEnvironmentMismatch = "environment-mismatch"
	// ReasonPermissionModeUnsupported: a program can't use the permission mode
	// it asked for, the one the machine sets, or the one that the dispatch it
	// runs under leaves.
	ReasonPermissionModeUnsupported = "permission-mode-unsupported"
	// ReasonPermissionModeTooLoose: the permission mode asked for is looser
	// than the machine, the workspace or the dispatch the program runs under
	// allows.
	ReasonPermissionModeTooLoose = "permission-mode-too-loose"
	// ReasonAuthorityUnsupported: the request asks for an authority, which a
	// program's session can't have.
	ReasonAuthorityUnsupported = "authority-unsupported"
	// ReasonInsideAgentSession: the program itself runs inside an agent's
	// session.
	ReasonInsideAgentSession = "inside-agent-session"
	// ReasonRequestInvalid: a value in the request isn't one the call takes.
	ReasonRequestInvalid = "request-invalid"
	// ReasonSessionIDInvalid: the session id isn't a lowercase UUID.
	ReasonSessionIDInvalid = "session-id-invalid"
	// ReasonHolderNameInvalid: a lock was asked for under a name the lock
	// doesn't take.
	ReasonHolderNameInvalid = "holder-name-invalid"
	// ReasonNotInstanceRoot: the path isn't the absolute path of an
	// instance's root.
	ReasonNotInstanceRoot = "not-instance-root"
	// ReasonLockOtherInstance: a verdict was asked under the lock of another
	// instance.
	ReasonLockOtherInstance = "lock-other-instance"
	// ReasonLockReleased: a verdict was asked under a lock already released.
	ReasonLockReleased = "lock-released"
	// ReasonInstanceNotPrepared: the instance isn't one PrepareInstance
	// returned in this process.
	ReasonInstanceNotPrepared = "instance-not-prepared"
	// ReasonInstanceRemoving: the removal of the instance has begun.
	ReasonInstanceRemoving = "instance-removing"
	// ReasonSessionInUse: niwa started a session with the session id, or a
	// program launched one with it in another instance.
	ReasonSessionInUse = "session-in-use"
	// ReasonInstanceUsed: another session was launched in the instance.
	ReasonInstanceUsed = "instance-used"
	// ReasonHoldUnsettled: a call failed, and niwa couldn't make sure that no
	// hold of it is left and that an earlier one is as it was.
	ReasonHoldUnsettled = "hold-unsettled"
	// ReasonSessionNotRegistered: the registration isn't one RegisterSession
	// returned in this process.
	ReasonSessionNotRegistered = "session-not-registered"
	// ReasonHoldEnded: the session's hold in the instance has ended.
	ReasonHoldEnded = "hold-ended"
	// ReasonShellMissing: the instance was prepared without the person's shell.
	ReasonShellMissing = "shell-missing"
	// ReasonHooksNotConfirmed: niwa's start hooks didn't report that they ran in
	// the session.
	ReasonHooksNotConfirmed = "hooks-not-confirmed"
	// ReasonLaunchNotComposed: the launch isn't one niwa composed in this
	// process.
	ReasonLaunchNotComposed = "launch-not-composed"
	// ReasonLaunchAnswered: the launch was confirmed or refused before.
	ReasonLaunchAnswered = "launch-answered"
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
	ReasonNotInstanceRoot,
	ReasonLockOtherInstance,
	ReasonLockReleased,
	ReasonInstanceNotPrepared,
	ReasonInstanceRemoving,
	ReasonSessionInUse,
	ReasonInstanceUsed,
	ReasonHoldUnsettled,
	ReasonSessionNotRegistered,
	ReasonHoldEnded,
	ReasonShellMissing,
	ReasonHooksNotConfirmed,
	ReasonLaunchNotComposed,
	ReasonLaunchAnswered,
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
