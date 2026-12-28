// Package gaterecord keeps, for each session, a record of the guarded steps
// niwa's gate decided and of the answers niwa authority check gave about the
// session, and reads the two back together.
//
// The record is one file per session id under ~/.niwa/gate-record/, one JSON
// object per line. It is there to find mistakes and mismatches: nothing
// signs it, any process of the user can write it, and an entry that couldn't
// be written in time is missing (GapNote). It holds no command text, no
// argument and no path: a caller builds every value from niwa's own words,
// and the instance is a base name.
//
// It is kept apart from the gate's verdict log, which is one file for every
// session and rotates by size alone: here a busy session can't push another's
// entries out, and a session's files go by age. AppendWithin bounds the wait.
package gaterecord

import (
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/tsukumogami/niwa/internal/jobstate"
	"github.com/tsukumogami/niwa/internal/scrub"
)

// Version is the entry version this niwa writes.
const Version = 1

// GapNote is the sentence niwa gate record prints under every record. A
// write that fails or takes too long loses its entry, and a reader can't
// tell.
const GapNote = "The record can have gaps: an entry that couldn't be written in time is missing, so a step that isn't listed doesn't mean nothing happened."

// The kinds of entry (Entry.Kind). A reader keeps a kind it doesn't know.
const (
	KindStep   = "step"
	KindAnswer = "answer"
)

// StateUnknown is the state of an answer niwa authority check couldn't give.
// Every other state is an authority check's own.
const StateUnknown = "unknown"

// FailureBind is the Failure of a step whose session's grant couldn't be read.
const FailureBind = "bind"

// Bounds on what one entry holds.
const (
	// MaxSteps is how many distinct steps one entry lists; More counts the
	// rest. A command line rarely has more than a few.
	MaxSteps = 8
	// maxField bounds each name, and MaxReason each reason, in bytes. The
	// gate cuts a reason to its own MaxReason, which must not be larger, or
	// the end of a reason is lost here.
	maxField  = 128
	MaxReason = 300
)

// Entry is one line of the record. The caller sets every field but V.
type Entry struct {
	V int `json:"v"`
	// Time is when the session's grant was read, taken just before the
	// lookup, or for a step decided without the grant when it was decided.
	Time time.Time `json:"time"`
	// Session is the id the call came with, a lowercase UUID.
	Session string `json:"session"`
	// Dispatch is the dispatch the lookup tied the session to, which is what
	// brings the entries of a resumed session together.
	Dispatch string `json:"dispatch,omitempty"`
	// Instance is the instance's base name.
	Instance string `json:"instance,omitempty"`
	Kind     string `json:"entry"`

	// Verdict is a step's verdict for the whole call: none, ask or deny.
	Verdict string `json:"verdict,omitempty"`
	// Failure is FailureBind on a step whose session's grant couldn't be read.
	Failure string `json:"failure,omitempty"`
	// State is the authority check's own state, before the gate judges a
	// dispatch marker. It is empty on a step decided without the grant.
	State string `json:"state,omitempty"`
	// ReasonCode is an answer's reason for a state other than bound.
	ReasonCode string `json:"reason_code,omitempty"`
	// JudgedByMarker says the gate judged the session as record-unusable
	// because it carries a dispatch marker, whatever State says.
	JudgedByMarker bool   `json:"judged_by_marker,omitempty"`
	Level          string `json:"level,omitempty"`
	// Subagent says the hook call came from an agent inside the session.
	// A subagent's calls carry the session's own id, so without it a reader
	// can't tell a step the session took from one its subagent took.
	Subagent bool `json:"subagent,omitempty"`
	// Authorities are the ones an answer said the session holds.
	Authorities []string `json:"authorities,omitempty"`
	Steps       []Step   `json:"steps,omitempty"`
	// More counts the distinct steps past MaxSteps.
	More int `json:"more,omitempty"`
}

// Step is one guarded step of a call.
type Step struct {
	// Operation is the gate's name for the operation, or command-rule for a
	// step a command rule matched, the workspace's or niwa's own.
	Operation string `json:"operation"`
	Verdict   string `json:"verdict"`
	// Needs are the authorities the step needs and whether the grant held
	// each. It is empty when it needs none, when it could be anything, and
	// when the grant wasn't read.
	Needs []Need `json:"needs,omitempty"`
	// Possible says the step may be the operation, or may match the rule,
	// and niwa couldn't tell.
	Possible bool   `json:"possible,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// Need is one authority a step needs.
type Need struct {
	Authority string `json:"authority"`
	Held      bool   `json:"held"`
}

// equal reports whether two steps say the same.
func (s Step) equal(o Step) bool {
	return s.Operation == o.Operation && s.Verdict == o.Verdict && s.Possible == o.Possible &&
		s.Reason == o.Reason && slices.Equal(s.Needs, o.Needs)
}

// SetSteps sets e's steps: each distinct one once, at most MaxSteps, with
// More counting the rest. When some are left out the refused and asked ones
// stay before the ones that passed.
func (e *Entry) SetSteps(steps []Step) {
	var out []Step
	for _, s := range steps {
		if !slices.ContainsFunc(out, s.equal) {
			out = append(out, s)
		}
	}
	e.Steps, e.More = out, 0
	if len(out) > MaxSteps {
		slices.SortStableFunc(out, func(a, b Step) int { return verdictRank(b.Verdict) - verdictRank(a.Verdict) })
		e.Steps, e.More = out[:MaxSteps], len(out)-MaxSteps
	}
}

func verdictRank(v string) int {
	switch v {
	case "deny":
		return 2
	case "ask":
		return 1
	}
	return 0
}

// clean returns e as it is written: this version, UTC, and every string
// printable and short.
func (e Entry) clean() Entry {
	e = e.printable()
	e.V, e.Time = Version, e.Time.UTC()
	return e
}

// printable returns e with every string printable and short. A reader needs
// it too: any program of the user can write to a record.
func (e Entry) printable() Entry {
	for _, f := range []*string{&e.Dispatch, &e.Instance, &e.Kind, &e.Verdict, &e.Failure, &e.State, &e.ReasonCode, &e.Level} {
		*f = cleanField(*f)
	}
	e.Authorities = slices.Clone(e.Authorities)
	for i := range e.Authorities {
		e.Authorities[i] = cleanField(e.Authorities[i])
	}
	e.Steps = slices.Clone(e.Steps)
	for i := range e.Steps {
		s := &e.Steps[i]
		s.Operation, s.Verdict, s.Reason = cleanField(s.Operation), cleanField(s.Verdict), cleanTo(s.Reason, MaxReason)
		s.Needs = slices.Clone(s.Needs)
		for j := range s.Needs {
			s.Needs[j].Authority = cleanField(s.Needs[j].Authority)
		}
	}
	return e
}

// cleanField keeps a name printable and short: a rune that doesn't print or
// shows as nothing becomes '?'. The rule is the one internal/gate keeps
// gate.log by, written again because that package imports this one.
func cleanField(s string) string { return cleanTo(s, maxField) }

func cleanTo(s string, n int) string {
	s = scrub.CapMarks(strings.Map(func(r rune) rune {
		if scrub.Invisible(r) || !unicode.IsPrint(r) && !unicode.Is(unicode.Prepended_Concatenation_Mark, r) {
			return '?'
		}
		return r
	}, s))
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}

// dirName is the record's folder under ~/.niwa.
const dirName = "gate-record"

// Dir is .niwa/gate-record under home, or "" when home isn't an absolute
// path.
func Dir(home string) string {
	if !filepath.IsAbs(home) {
		return ""
	}
	return filepath.Join(home, ".niwa", dirName)
}

const (
	fileSuffix = ".jsonl"
	oldSuffix  = ".1"
)

// fileName is the one place a session id becomes a file name. It takes only
// a lowercase UUID, so no id can name another file.
func fileName(sessionID string) (string, bool) {
	if !jobstate.ValidSessionID(sessionID) {
		return "", false
	}
	return sessionID + fileSuffix, true
}

// recordName reports whether name is exactly one fileName gives, or its
// rotated generation, and the session id in it.
func recordName(name string) (sessionID string, ok bool) {
	id, ok := strings.CutSuffix(strings.TrimSuffix(name, oldSuffix), fileSuffix)
	if !ok {
		return "", false
	}
	_, ok = fileName(id)
	return id, ok
}
