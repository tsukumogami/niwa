package clidoc

// The three answers a command that removes an instance gives, as the
// removal_answer member of its documents carries them. An instance is
// removed, kept because named items are held, or kept because a named check
// couldn't run.
const (
	AnswerRemoved       = "removed"
	AnswerHeld          = "held"
	AnswerCouldNotCheck = "could-not-check"
)

// Combine is the answer for an instance that was kept: held when anything
// is held, whatever else failed to run, could-not-check when only checks
// failed, and removed when neither.
func Combine(held, failed bool) string {
	switch {
	case held:
		return AnswerHeld
	case failed:
		return AnswerCouldNotCheck
	default:
		return AnswerRemoved
	}
}

// FailedCheck is one check that couldn't run: what it was checking, what it
// tried and why that didn't finish. It is an entry of a refusal's checks
// member. Each value passed Clean; one that didn't is replaced by a fixed
// placeholder, never dropped, so a failed check can't hide.
type FailedCheck struct {
	// Check names what was being checked: a rule check's name, or the
	// repository and branch a scan couldn't place.
	Check string `json:"check"`

	// Attempted is what niwa tried to do.
	Attempted string `json:"attempted"`

	// Reason is why it didn't finish.
	Reason string `json:"reason"`
}

// UnprintableCheckValue stands in for a FailedCheck value that failed Clean.
const UnprintableCheckValue = "(not printable)"
