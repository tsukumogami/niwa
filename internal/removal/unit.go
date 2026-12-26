package removal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The unit record: <instance>/.niwa/unit.json, what the last pass that
// reached the unit found. The pass writes it through the ledger, like the
// mark, and niwa list, the dispatch line and the pass's own order read it.
// It loosens nothing: no check reads it, and a record that doesn't count
// only makes the unit read as never reached.

// UnitSchema is the unit record's schema name.
const UnitSchema = "niwa.unit/v1"

// UnitName is the unit record's path under .niwa.
const UnitName = "unit.json"

// UnitPath is the unit record's path relative to the instance.
const UnitPath = niwaDirName + "/" + UnitName

// The states a unit record carries: what the last pass that reached the
// unit made of it.
const (
	// UnitNotOver is a stopped unit the over command answered not over.
	UnitNotOver = "not-over"
	// UnitUnknown is a stopped unit whose over answer is unknown, or that
	// answered over and couldn't be marked.
	UnitUnknown = "unknown"
	// UnitNoCommand is a stopped unit in a workspace with no over command.
	UnitNoCommand = "no-command"
	// UnitNotAsked is a stopped unit the over question skipped, with why.
	UnitNotAsked = "not-asked"
	// UnitRetired is a unit carrying a valid mark that is still in place.
	UnitRetired = "retired"
	// UnitKept is a unit whose session is gone, or an unmapped one, that
	// the rule or an acting step kept.
	UnitKept = "kept"
	// UnitNotReached is a unit the pass's deadline cut short, with no
	// earlier state to carry.
	UnitNotReached = "not-reached"
)

// UnitStates returns every state a unit record can carry.
func UnitStates() []string {
	return []string{UnitNotOver, UnitUnknown, UnitNoCommand, UnitNotAsked, UnitRetired, UnitKept, UnitNotReached}
}

// The answers a unit record carries: the over command's, or no_command when
// the workspace has none. Empty when the unit was never asked.
const (
	UnitAnswerOver      = "over"
	UnitAnswerNotOver   = "not_over"
	UnitAnswerUnknown   = "unknown"
	UnitAnswerNoCommand = "no_command"
)

// UnitKeep is one keeping check as the unit record stores it. Review is when
// a person should look at the keep again, nil when it has none; Undated is
// set for a keep with no date niwa can trust, which is always due. Whether a
// dated keep is due is worked out when the record is read (Due), never
// stored.
type UnitKeep struct {
	Check    CheckName  `json:"check"`
	Paths    []string   `json:"paths"`
	Evidence string     `json:"evidence"`
	Review   *time.Time `json:"review"`
	Undated  bool       `json:"undated"`
	// Class is UnitClassCouldNotCheck for a keep that is a check that
	// couldn't run, and empty for an item found, so a record of a held keep
	// reads as it always did.
	Class string `json:"class,omitempty"`
}

// UnitClassCouldNotCheck is the Class of a stored keep that is a check that
// couldn't run.
const UnitClassCouldNotCheck = "could-not-check"

// Held reports whether the stored keep is an item found: any class but
// could-not-check.
func (k UnitKeep) Held() bool { return k.Class != UnitClassCouldNotCheck }

// Due reports whether the keep is due at now: an undated keep always is, a
// dated one once its review time has passed.
func (k UnitKeep) Due(now time.Time) bool {
	if k.Undated {
		return true
	}
	return k.Review != nil && now.After(*k.Review)
}

// UnitKeepOf is the stored form of c. A check that was due with no review
// date had no date to trust, so it is stored undated.
func UnitKeepOf(c Check) UnitKeep {
	k := UnitKeep{Check: c.Name, Paths: append([]string{}, c.Paths...), Evidence: c.Evidence}
	if !c.Held() {
		k.Class = UnitClassCouldNotCheck
	}
	if !c.Review.IsZero() {
		r := c.Review.UTC()
		k.Review = &r
	} else if c.Due {
		k.Undated = true
	}
	return k
}

// UnitRecord is the unit record. Every time is UTC; a nil time or count is
// one the pass didn't learn. Every string came from the unit or a command
// and is scrubbed when it is written and again when it is read.
type UnitRecord struct {
	Schema   string `json:"schema"`
	Instance string `json:"instance"`
	State    string `json:"state"`
	// ReachedAt is when a pass last reached the unit; nil when none has.
	ReachedAt *time.Time `json:"reached_at"`
	// NotReached says the last pass didn't reach the unit, or was cut short
	// in it.
	NotReached bool `json:"not_reached"`
	// Answer, Exit, Reason, Note and AskedAt are the last over answer: the
	// answer word, the command's exit status, its own reason line, niwa's
	// note on an unknown answer or on an over answer that wrote no mark, and
	// when it was asked.
	Answer  string     `json:"answer"`
	Exit    *int       `json:"exit"`
	Reason  string     `json:"reason"`
	Note    string     `json:"note"`
	AskedAt *time.Time `json:"asked_at"`
	// Skipped says why the last pass didn't ask the over question.
	Skipped string `json:"skipped"`
	// StoppedSince is the later of the session's transcript and job entry
	// modification times.
	StoppedSince   *time.Time `json:"stopped_since"`
	SizeBytes      *int64     `json:"size_bytes"`
	SizeMeasuredAt *time.Time `json:"size_measured_at"`
	// Mark is the mark's kind word (none, valid, voided); MarkNote why a
	// mark there doesn't count, and MarkVoided why one was voided.
	Mark       string  `json:"mark"`
	MarkNote   string  `json:"mark_note"`
	MarkVoided *string `json:"mark_voided"`
	// Verdict is the rule's last verdict, keep or reap, empty when the rule
	// didn't judge the unit. KeptBy is every keeping check of it, in rule
	// order. KeptReason is an acting step's refusal after the rule let the
	// unit go.
	Verdict    string     `json:"verdict"`
	KeptBy     []UnitKeep `json:"kept_by"`
	KeptReason string     `json:"kept_reason"`
	// KeptReasonClass is the class of KeptReason: UnitClassCouldNotCheck for
	// a step that couldn't decide, and empty for held. A record written
	// before the class existed has none and reads as held.
	KeptReasonClass string        `json:"kept_reason_class,omitempty"`
	Disagreement    *Disagreement `json:"disagreement"`
	RestoredAt      *time.Time    `json:"restored_at"`
	// Held is the keep record's hold as the last pass found it in effect,
	// nil when the record held nothing then.
	Held *UnitHeld `json:"held,omitempty"`
}

// UnitHeld is a keep record's hold as the unit record stores it: the
// record's owner and reason, scrubbed, and the start of its review day, nil
// when it gives none. Whether the review is due is worked out when the
// record is read (Due), never stored.
type UnitHeld struct {
	Owner  string     `json:"owner"`
	Reason string     `json:"reason"`
	Review *time.Time `json:"review"`
}

// Due reports whether the hold's review day has passed at now. A hold with
// no review day is never due.
func (h UnitHeld) Due(now time.Time) bool {
	return h.Review != nil && now.After(*h.Review)
}

// UnitHeldOf is the stored form of h.
func UnitHeldOf(h KeepHold) *UnitHeld {
	out := &UnitHeld{Owner: h.Owner, Reason: h.Reason}
	if !h.Review.IsZero() {
		r := h.Review.UTC()
		out.Review = &r
	}
	return out
}

// UnitReadKind is what reading a unit record found.
type UnitReadKind uint8

const (
	// UnitNone is no record: the unit was never reached.
	UnitNone UnitReadKind = iota
	// UnitValid is a record niwa wrote for this instance.
	UnitValid
	// UnitUnreadable is a record that is there and doesn't count: it can't
	// be read, doesn't decode, or isn't one niwa wrote. The unit reads as
	// never reached.
	UnitUnreadable
)

// UnitRead is what ReadUnit found: the record when it counts, and why it
// doesn't otherwise.
type UnitRead struct {
	Kind   UnitReadKind
	Record *UnitRecord
	Reason string
	// WrittenAt is when niwa wrote the record, from its ledger entry.
	WrittenAt time.Time
}

// Reached returns when a pass last reached the unit, and false when the
// record doesn't count or no pass has: such a unit is taken first.
func (r UnitRead) Reached() (time.Time, bool) {
	if r.Kind != UnitValid || r.Record.ReachedAt == nil {
		return time.Time{}, false
	}
	return *r.Record.ReachedAt, true
}

// CutOffReason is the stored reason of the first check a time limit ended in
// the last pass, when that pass started on the unit and didn't finish it, and
// "" when it never started on it or the record doesn't say for certain.
//
// A pass that starts on a unit stores one clock reading as both reached_at and
// the ledger's written_at, with the checks it made; one that never starts
// writes the earlier record again, with its earlier reached_at. Both times are
// whole seconds and nothing keeps two passes apart, so a pass that never
// started on the unit can write in the second another one reached it. The
// times are then equal too, which is why a stored reason has to name a time
// limit as well: the check it names was cut off, in that same second.
func (r UnitRead) CutOffReason() string {
	at, ok := r.Reached()
	if !ok || !r.Record.NotReached || !at.Equal(r.WrittenAt) {
		return ""
	}
	for _, k := range r.Record.KeptBy {
		if k.Class == UnitClassCouldNotCheck && limitWords.MatchString(k.Evidence) {
			return k.Evidence
		}
	}
	return ""
}

// FetchCutOff reports whether a reason CutOffReason gave names the removal
// check's own fetch of a clone's history or default branch. Only a fetch gets
// shorter when the workspace's mirrors are up to date: a listing of refs and a
// walk of files read nothing from one. The scan's "fetching from <remote>"
// isn't matched, and its line does without the advice.
func FetchCutOff(reason string) bool {
	return strings.Contains(reason, fetchingHistory) || strings.Contains(reason, fetchingDefault)
}

// ReadUnit reads the instance's unit record through the shared reader:
// relative to a .niwa opened O_DIRECTORY|O_NOFOLLOW, the file opened
// O_NOFOLLOW|O_NONBLOCK and fstat'ed as a regular file the user owns, at most
// 64 KiB, decoded strictly with UnitSchema. It counts only when it names this
// instance, carries a state, answer and checks niwa writes, and matches its
// ledger entry. Anything else reads unreadable, with the reason; it is never
// read as a state.
func ReadUnit(ledger LedgerStore, instancePath string) UnitRead {
	d := openNiwaDir(instancePath)
	defer d.close()
	if d.absent {
		return UnitRead{}
	}
	if err := d.usable(); err != nil {
		return UnitRead{Kind: UnitUnreadable, Reason: "unit record could not be read: " + errText(err)}
	}
	present, err := d.present(UnitName)
	if !present {
		return UnitRead{}
	}
	if err != nil {
		return UnitRead{Kind: UnitUnreadable, Reason: "unit record could not be read: " + errText(err)}
	}
	b, err := d.read(UnitName, maxRecordBytes)
	if err != nil {
		return UnitRead{Kind: UnitUnreadable, Reason: "unit record could not be read: " + errText(err)}
	}
	var u UnitRecord
	if err := decodeRecord(b, UnitSchema, &u); err != nil {
		return UnitRead{Kind: UnitUnreadable, Reason: "unit record does not count: " + err.Error()}
	}
	if err := u.check(filepath.Base(instancePath)); err != nil {
		return UnitRead{Kind: UnitUnreadable, Reason: "unit record does not count: " + err.Error()}
	}
	l, err := ledger.Load(instancePath)
	if err != nil {
		return UnitRead{Kind: UnitUnreadable, Reason: "unit record not written by niwa: " + err.Error()}
	}
	e, err := l.Verify(UnitName, b)
	if err != nil {
		return UnitRead{Kind: UnitUnreadable, Reason: "unit record not written by niwa"}
	}
	return UnitRead{Kind: UnitValid, Record: &u, WrittenAt: e.WrittenAt}
}

// check refuses a decoded record that isn't one niwa writes for the
// instance named name.
func (u UnitRecord) check(name string) error {
	if u.Instance != name {
		return errors.New("it names another instance")
	}
	known := false
	for _, s := range UnitStates() {
		if u.State == s {
			known = true
		}
	}
	if !known {
		return fmt.Errorf("unknown state %q", u.State)
	}
	switch u.Answer {
	case "", UnitAnswerOver, UnitAnswerNotOver, UnitAnswerUnknown, UnitAnswerNoCommand:
	default:
		return fmt.Errorf("unknown answer %q", u.Answer)
	}
	switch u.Verdict {
	case "", Keep.String(), Reap.String():
	default:
		return fmt.Errorf("unknown verdict %q", u.Verdict)
	}
	for _, k := range u.KeptBy {
		known := false
		for _, c := range checkOrder {
			if k.Check == c {
				known = true
			}
		}
		if !known {
			return fmt.Errorf("unknown check %q", k.Check)
		}
	}
	return nil
}

// WriteUnit writes u to the instance's .niwa/unit.json through the ledger,
// writer pass, with mode 0600, so its entry is saved before the record is in
// place. The schema and instance name are set here. The caller holds the
// instance's lock and has scrubbed every string in u.
func WriteUnit(ledger LedgerStore, instancePath string, u UnitRecord, at time.Time) error {
	u.Schema = UnitSchema
	u.Instance = filepath.Base(instancePath)
	if u.KeptBy == nil {
		u.KeptBy = []UnitKeep{}
	}
	for i := range u.KeptBy {
		if u.KeptBy[i].Paths == nil {
			u.KeptBy[i].Paths = []string{}
		}
	}
	b, err := json.MarshalIndent(u, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if len(b) > maxRecordBytes {
		return fmt.Errorf("the unit record is larger than %d bytes", maxRecordBytes)
	}
	return ledger.WriteRecord(instancePath, UnitName, b, WriterPass, at)
}

// MeasureSize is the size of the instance's tree: the apparent size of every
// regular file in it, read with Lstat, no link followed, and no directory on
// another device than the instance's entered, as the rule's own walk does.
// An entry that can't be read is left out. It stops with ctx's error when
// ctx ends, and then the size isn't known.
func MeasureSize(ctx context.Context, instancePath string) (int64, error) {
	info, err := os.Lstat(instancePath)
	if err != nil {
		return 0, err
	}
	if !info.IsDir() {
		return 0, fmt.Errorf("%s is not a directory", filepath.Base(instancePath))
	}
	dev, ok := walkDevice(instancePath, info)
	if !ok {
		return 0, errors.New("the instance's device can't be read")
	}
	var total int64
	err = filepath.WalkDir(instancePath, func(path string, d fs.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			if d != nil && d.IsDir() && path != instancePath {
				return filepath.SkipDir
			}
			return nil
		}
		if path == instancePath {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if got, ok := walkDevice(path, fi); !ok || got != dev {
				return filepath.SkipDir
			}
			return nil
		}
		if fi.Mode().IsRegular() {
			total += fi.Size()
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}
