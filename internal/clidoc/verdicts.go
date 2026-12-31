package clidoc

// The over object on a niwa.verdicts/v1 unit: what the verdict-only mode
// found of the unit's over question. The reference page's "Over states"
// section lists the same state words, and its "Each over object:" table the
// same fields.
const (
	// OverStateAsked: the over command ran for the unit, and Answer says
	// what it answered.
	OverStateAsked = "asked"
	// OverStateNoCommand: the unit is stopped and unmarked, and the
	// workspace has no [session.over] command to ask.
	OverStateNoCommand = "no-command"
	// OverStateWorking: the unit's session is working, so it isn't asked.
	OverStateWorking = "working"
	// OverStateMarked: the unit carries a valid mark its ledger vouches
	// for, so it isn't asked; Mark is that mark.
	OverStateMarked = "marked"
	// OverStateNotAsked: the unit is stopped and unmarked and wasn't asked,
	// for the reason in Note.
	OverStateNotAsked = "not-asked"
)

// OverStates returns every over state word, in the order the reference
// page lists them.
func OverStates() []string {
	return []string{
		OverStateAsked,
		OverStateNoCommand,
		OverStateWorking,
		OverStateMarked,
		OverStateNotAsked,
	}
}

// Why a verdict-only run stopped asking GitHub about pull requests, the
// reason of a niwa.verdicts/v1 document's lookups_stopped object. The
// reference page's "Lookup stop reasons" section lists the same words.
const (
	// LookupStopRateLimit: GitHub answered with a rate limit.
	LookupStopRateLimit = "rate-limit"
	// LookupStopCredentials: GitHub refused the login.
	LookupStopCredentials = "credentials"
	// LookupStopLimit: the run reached niwa's own limit of requests.
	LookupStopLimit = "limit"
)

// LookupStopReasons returns every lookup stop reason, in the order the
// reference page lists them.
func LookupStopReasons() []string {
	return []string{LookupStopRateLimit, LookupStopCredentials, LookupStopLimit}
}

// CheckReasonStoppedUnmarked is the reason of a niwa.verdicts/v1 liveness
// check: the session is stopped and the instance carries no valid retire mark
// (none, or one that is voided, damaged, unreadable, made for another instance
// or not vouched for by niwa's ledger). Stopped is what the session's job entry
// says, so an open but idle session has it too. It says why that one check
// keeps the instance and permits nothing. The reference page's "Verdict check
// reasons" section lists the same words.
const CheckReasonStoppedUnmarked = "stopped-unmarked"

// VerdictCheckReasons returns every reason word a check can carry, in the
// order the reference page lists them.
func VerdictCheckReasons() []string {
	return []string{CheckReasonStoppedUnmarked}
}

// VerdictItemKinds is every kind word a scan or forge check's item can
// carry on a niwa.verdicts/v1 check, the scan's own loss kinds. The
// reference page's "Each item" table lists the same words.
func VerdictItemKinds() []string {
	return []string{
		"dirty", "untracked", "unpushed", "local-only", "unlanded",
		"unverified", "scan-error", "stash", "detached", "external-wt",
	}
}

// VerdictOver is a niwa.verdicts/v1 unit's over object. Answer takes the
// values of the unit object's answer in niwa list --json (over, not_over,
// unknown, no_command). Exit is left out when the command has no exit
// status. Mark is the mark an over answer would write, or the valid mark a
// marked unit carries, and null otherwise. Every string came from the unit
// or a command and is scrubbed.
type VerdictOver struct {
	State  string       `json:"state"`
	Answer string       `json:"answer,omitempty"`
	Exit   *int         `json:"exit,omitempty"`
	Reason string       `json:"reason,omitempty"`
	Note   string       `json:"note,omitempty"`
	Mark   *VerdictMark `json:"mark"`
}

// VerdictMark is a retire mark as the verdict-only mode shows it: the
// fields niwa writes into .niwa/retired.json, with times in RFC 3339, UTC.
type VerdictMark struct {
	Schema          string          `json:"schema"`
	InstanceName    string          `json:"instance_name"`
	InstanceCreated string          `json:"instance_created"`
	MarkedAt        string          `json:"marked_at"`
	MarkedBy        VerdictMarkedBy `json:"marked_by"`
	Basis           VerdictBasis    `json:"basis"`
}

// VerdictMarkedBy names what wrote, or would write, the mark.
type VerdictMarkedBy struct {
	Niwa   string `json:"niwa"`
	Writer string `json:"writer"`
}

// VerdictBasis is what niwa read for the mark: the unit's sessions and its
// branches, each repo, name and head.
type VerdictBasis struct {
	Sessions []string        `json:"sessions"`
	Branches []VerdictBranch `json:"branches"`
}

// VerdictBranch is one branch in a mark's basis.
type VerdictBranch struct {
	Repo string `json:"repo"`
	Name string `json:"name"`
	Head string `json:"head"`
}
