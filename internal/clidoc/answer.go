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

// AnswerByCaller is the table's entry for a reason whose answer depends on
// the case: removal-gate is held when the gate refused with a reason and
// could-not-check when it timed out or its setting couldn't be read, and
// cleanup-incomplete is held only for a mount found before anything was
// removed. The caller supplies which.
const AnswerByCaller = "by-caller"

// ReasonAnswer is one reason that keeps an instance and the answer it gives.
type ReasonAnswer struct {
	Reason string
	Answer string
}

// reasonAnswers is every refusal reason that keeps an instance, with the
// removal_answer its document carries. A reason that keeps an instance and
// isn't here fails the page test, and so does a row of the page this lacks.
var reasonAnswers = []ReasonAnswer{
	{"session-running", AnswerHeld},
	{"instance-shared", AnswerHeld},
	{"instance-in-use", AnswerHeld},
	{"short-id-shared", AnswerHeld},
	{"unpushed-work", AnswerHeld},
	{ReasonSessionUnrecorded, AnswerHeld},
	{ReasonSessionTwoIDs, AnswerHeld},
	{ReasonSessionUnconfirmed, AnswerCouldNotCheck},
	{ReasonCheckFailed, AnswerCouldNotCheck},
	{"concurrency", AnswerCouldNotCheck},
	{"cleanup-incomplete", AnswerByCaller},
	{ReasonRemovalRecordUnwritten, AnswerCouldNotCheck},
	{"state-unknown", AnswerByCaller},
	{ReasonHeldByProgram, AnswerByCaller},
	{ReasonProtected, AnswerByCaller},
	{"removal-gate", AnswerByCaller},
}

// ReasonAnswers returns the table, in the order the reference page lists it.
func ReasonAnswers() []ReasonAnswer {
	return append([]ReasonAnswer(nil), reasonAnswers...)
}

// AnswerOfReason is the removal answer a refusal reason gives. decided is
// false for a reason that keeps no instance and for one whose answer the
// caller supplies (AnswerByCaller is returned for it).
func AnswerOfReason(reason string) (answer string, decided bool) {
	for _, r := range reasonAnswers {
		if r.Reason == reason {
			return r.Answer, r.Answer != AnswerByCaller
		}
	}
	return "", false
}
