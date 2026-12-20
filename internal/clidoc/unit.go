package clidoc

// The words a unit's state takes, in niwa list --json's unit object. The
// removal pass writes one of them into each unit's record; the reference
// page's "Unit states" section lists the same set.
const (
	UnitStateNotOver    = "not-over"
	UnitStateUnknown    = "unknown"
	UnitStateNoCommand  = "no-command"
	UnitStateNotAsked   = "not-asked"
	UnitStateRetired    = "retired"
	UnitStateKept       = "kept"
	UnitStateNotReached = "not-reached"
)

// UnitStates returns every unit state word, in the order the reference page
// lists them.
func UnitStates() []string {
	return []string{
		UnitStateNotOver,
		UnitStateUnknown,
		UnitStateNoCommand,
		UnitStateNotAsked,
		UnitStateRetired,
		UnitStateKept,
		UnitStateNotReached,
	}
}

// Unit is the unit object on an instance in niwa list --json, read from the
// unit record the last removal pass wrote. A field niwa doesn't know is left
// out. Every string came from the unit or a command and is scrubbed before
// it is set; show it to a person, never parse it.
//
// A record that can't be used carries Unreadable, with NotReached true,
// Retired false and an empty KeptBy, and no state.
type Unit struct {
	State      string `json:"state,omitempty"`
	Unreadable string `json:"unreadable,omitempty"`
	// ReachedAt is when a pass last reached the unit (RFC 3339, UTC), and
	// NotReached says the last pass didn't, or was cut short in it.
	ReachedAt  string `json:"reached_at,omitempty"`
	NotReached bool   `json:"not_reached"`
	// StoppedSince is when the unit's session was last active; StoppedSeconds
	// is how long ago that was, worked out when the listing is read.
	StoppedSince   string `json:"stopped_since,omitempty"`
	StoppedSeconds *int64 `json:"stopped_seconds,omitempty"`
	SizeBytes      *int64 `json:"size_bytes,omitempty"`
	SizeMeasuredAt string `json:"size_measured_at,omitempty"`
	// Answer, Exit, Reason and Note are the over question's last answer.
	Answer string `json:"answer,omitempty"`
	// RemovalAnswer is what the rule's last verdict says of removing the
	// unit: removed, held or could-not-check. It is the member niwa reap
	// --verdict-only --json prints for the same unit, and sits beside Answer
	// without changing what Answer means.
	RemovalAnswer string `json:"removal_answer,omitempty"`
	Exit          *int   `json:"exit,omitempty"`
	Reason        string `json:"reason,omitempty"`
	Note          string `json:"note,omitempty"`
	AskedAt       string `json:"asked_at,omitempty"`
	Skipped       string `json:"skipped,omitempty"`
	// Retired says a valid mark retires the unit. MarkVoided says why a mark
	// was voided, MarkNote why one there doesn't count.
	Retired    bool   `json:"retired"`
	MarkVoided string `json:"mark_voided,omitempty"`
	MarkNote   string `json:"mark_note,omitempty"`
	// Verdict is the rule's last verdict, keep or reap, left out when the
	// rule didn't judge the unit. KeptBy lists every check that kept it,
	// in rule order, never null.
	Verdict      string            `json:"verdict,omitempty"`
	KeptBy       []UnitKeep        `json:"kept_by"`
	KeptReason   string            `json:"kept_reason,omitempty"`
	Disagreement *UnitDisagreement `json:"disagreement,omitempty"`
	// Held is the keep record's hold as the last pass found it in effect,
	// left out when the record held nothing then.
	Held *UnitHeld `json:"held,omitempty"`
}

// UnitKeep is one check that kept a unit. Due is worked out when the listing
// is read: true once Review has passed, or when the keep has no date niwa
// can trust.
type UnitKeep struct {
	Check    string   `json:"check"`
	Paths    []string `json:"paths"`
	Evidence string   `json:"evidence"`
	Review   string   `json:"review,omitempty"`
	Due      bool     `json:"due"`
}

// UnitDisagreement is an acting step's refusal recorded against a valid
// mark.
type UnitDisagreement struct {
	Step    string `json:"step"`
	Message string `json:"message"`
	At      string `json:"at,omitempty"`
}

// UnitHeld is a keep record's hold on a unit: its owner and reason, the day
// its review falls due (YYYY-MM-DD, left out when the record gives none),
// and whether that day has come, worked out when the listing is read.
type UnitHeld struct {
	Owner     string `json:"owner"`
	Reason    string `json:"reason"`
	ReviewDue string `json:"review_due,omitempty"`
	Due       bool   `json:"due"`
}
