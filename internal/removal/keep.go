package removal

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"time"
)

// The keep record: <instance>/.niwa/keep.json, written by a person or by the
// unit's own workflow, never by niwa. It holds a unit (protects "instance",
// or the earlier form with neither protects nor files), protects its build
// trees from the trim (protects "build_tree"), names files the unit keeps
// for (files), and carries the time a handoff brief was written (brief).
//
// The record sits where the unit's agent can write, so it can only keep: a
// record that can't be read strictly keeps the unit as a record the rule
// needs, every path it names goes through ResolveRecorded on every read, and
// nothing it says lets a file go that the rule would otherwise keep.

// KeepSchema is the keep record's schema name.
const KeepSchema = "niwa.keep/v1"

// keepName is the keep record's name under .niwa.
const keepName = "keep.json"

// The values a keep record's protects list may hold.
const (
	// ProtectsInstance holds the whole unit.
	ProtectsInstance = "instance"
	// ProtectsBuildTree makes the trim leave the unit's build trees.
	ProtectsBuildTree = "build_tree"
	// ProtectsFiles keeps the unit for the files the record names.
	ProtectsFiles = "files"
)

// keepReviewLayout is the form of a keep record's review date.
const keepReviewLayout = "2006-01-02"

// KeepRecord is keep.json as niwa reads it. Every string came from the unit
// and is scrubbed before it is shown.
type KeepRecord struct {
	Schema   string `json:"schema"`
	Instance string `json:"instance"`
	Owner    string `json:"owner"`
	Reason   string `json:"reason"`
	// Written is the day the record was written, as the person gave it;
	// WrittenAt is when, which a later session's work is compared with.
	Written   string    `json:"written"`
	WrittenAt time.Time `json:"written_at"`
	// Review is the day a person should look at the hold again, in
	// YYYY-MM-DD form, empty when none was given.
	Review   string     `json:"review"`
	Protects []string   `json:"protects"`
	Files    []KeepFile `json:"files"`
	Brief    *KeepBrief `json:"brief"`
}

// KeepFile is one file a keep record names: its path relative to the
// instance (or, with a "job:" prefix, to the unit's job directory), the
// SHA-256 and size it had when the record was written.
type KeepFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// KeepBrief is the handoff brief's member of a keep record: when the brief
// was written.
type KeepBrief struct {
	WrittenAt time.Time `json:"written_at"`
}

// KeepRead is what reading a unit's keep record found, as the rule judged
// it. It is exposed on the verdict so a later step (the kept-set move) works
// from the same read the rule decided on.
type KeepRead struct {
	// Present says something is at .niwa/keep.json, readable or not.
	Present bool
	// Err, when set, is why the record doesn't count. The unit then keeps.
	Err error
	// Record is the decoded record, nil when there is none or Err is set.
	Record *KeepRecord
	// Files is every file the record names, in the record's order, each
	// with the path it resolved to on this read.
	Files []KeepFileRead
	// Review is the start of the record's review day in UTC, zero when it
	// gives none.
	Review time.Time
}

// KeepFileRead is one named file as this read resolved it.
type KeepFileRead struct {
	KeepFile
	// Resolved is the file's path on disk, empty when Err is set.
	Resolved string
	// Err is why the path didn't resolve. A missing file wraps
	// fs.ErrNotExist.
	Err error
}

// Missing reports whether the file's path resolved up to a component that
// doesn't exist.
func (f KeepFileRead) Missing() bool { return f.Err != nil && errors.Is(f.Err, fs.ErrNotExist) }

// Holds reports whether the record is a hold: it protects the instance, or
// names neither protects nor files, which is the earlier form.
func (r *KeepRecord) Holds() bool {
	if r == nil {
		return false
	}
	if len(r.Protects) == 0 && len(r.Files) == 0 {
		return true
	}
	return r.protects(ProtectsInstance)
}

// ProtectsBuildTrees reports whether the record keeps the trim out of the
// unit's build trees.
func (r *KeepRecord) ProtectsBuildTrees() bool { return r != nil && r.protects(ProtectsBuildTree) }

func (r *KeepRecord) protects(what string) bool {
	for _, p := range r.Protects {
		if p == what {
			return true
		}
	}
	return false
}

// HoldEnded reports whether one of sessions has worked after the record was
// written, which ends its hold. The work counted is the activity that voids
// a mark (SessionFacts.LatestActivity).
func (r *KeepRecord) HoldEnded(sessions []SessionFacts) bool {
	if r == nil || r.WrittenAt.IsZero() {
		return false
	}
	for _, s := range sessions {
		if s.LatestActivity().After(r.WrittenAt) {
			return true
		}
	}
	return false
}

// ReadKeep reads the keep record of the unit whose instance and job
// directory base names, relative to a .niwa opened O_DIRECTORY|O_NOFOLLOW,
// through the shared reader: opened O_NOFOLLOW|O_NONBLOCK, fstat'ed as a
// regular file the user owns, at most maxKeepBytes, decoded strictly with
// KeepSchema. Every path the record names is resolved with ResolveRecorded
// on this read. It reads only local files.
func ReadKeep(base Base) KeepRead {
	d := openNiwaDir(base.Instance)
	defer d.close()
	return readKeepAt(&d, base)
}

// readKeepAt is ReadKeep relative to the .niwa the caller opened.
func readKeepAt(d *niwaDir, base Base) KeepRead {
	if d.absent {
		return KeepRead{}
	}
	if err := d.usable(); err != nil {
		return KeepRead{Present: true, Err: err}
	}
	present, err := d.present(keepName)
	if !present {
		return KeepRead{}
	}
	if err != nil {
		return KeepRead{Present: true, Err: err}
	}
	b, err := d.read(keepName, maxKeepBytes)
	if err != nil {
		return KeepRead{Present: true, Err: err}
	}
	var r KeepRecord
	if err := decodeRecord(b, KeepSchema, &r); err != nil {
		return KeepRead{Present: true, Err: err}
	}
	review, err := r.check(filepath.Base(base.Instance))
	if err != nil {
		return KeepRead{Present: true, Err: err}
	}
	out := KeepRead{Present: true, Record: &r, Review: review}
	for _, f := range r.Files {
		fr := KeepFileRead{KeepFile: f}
		fr.Resolved, fr.Err = ResolveRecorded(base, f.Path)
		out.Files = append(out.Files, fr)
	}
	return out
}

// check refuses a decoded record niwa can't act on for the instance named
// name, and returns the start of its review day.
func (r *KeepRecord) check(name string) (time.Time, error) {
	if r.Instance != name {
		return time.Time{}, errors.New("it names another instance")
	}
	if r.WrittenAt.IsZero() {
		return time.Time{}, errors.New("it carries no written_at")
	}
	for _, p := range r.Protects {
		switch p {
		case ProtectsInstance, ProtectsBuildTree, ProtectsFiles:
		default:
			return time.Time{}, fmt.Errorf("unknown protects value %q", p)
		}
	}
	for _, f := range r.Files {
		if f.Path == "" {
			return time.Time{}, errors.New("a file carries no path")
		}
	}
	if r.Brief != nil && r.Brief.WrittenAt.IsZero() {
		return time.Time{}, errors.New("its brief carries no written_at")
	}
	if r.Review == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(keepReviewLayout, r.Review)
	if err != nil {
		return time.Time{}, fmt.Errorf("review %q is not a YYYY-MM-DD date", r.Review)
	}
	return t.UTC(), nil
}

// KeepRecordPath is the keep record's path relative to the instance.
const KeepRecordPath = niwaDirName + "/" + keepName

// keepEvidenceMax bounds the owner and reason a keep's evidence carries.
const keepEvidenceMax = 200

// EvidenceKeepHold is the start of a keep record hold's evidence.
const EvidenceKeepHold = "held by keep record"

// keepHoldEvidence is the evidence a keep record's hold keeps with:
// "held by keep record (owner <o>): <reason>", every string scrubbed.
func keepHoldEvidence(r *KeepRecord) string {
	ev := EvidenceKeepHold
	if owner := ScrubEvidence(r.Owner, keepEvidenceMax); owner != "" {
		ev += " (owner " + owner + ")"
	}
	if reason := ScrubEvidence(r.Reason, keepEvidenceMax); reason != "" {
		ev += ": " + reason
	}
	return ev
}

// KeepHold is a keep record's hold on a unit, as the listing shows it.
type KeepHold struct {
	Owner  string
	Reason string
	// Review is the start of the review day, zero when none was given.
	Review time.Time
}

// Hold returns the hold the record puts on the unit given sessions, and
// false when it holds nothing: there is no record that counts, it isn't a
// hold, or a session worked after it was written.
func (k KeepRead) Hold(sessions []SessionFacts) (KeepHold, bool) {
	if k.Err != nil || !k.Record.Holds() || k.Record.HoldEnded(sessions) {
		return KeepHold{}, false
	}
	return KeepHold{
		Owner:  ScrubEvidence(k.Record.Owner, keepEvidenceMax),
		Reason: ScrubEvidence(k.Record.Reason, keepEvidenceMax),
		Review: k.Review,
	}, true
}

// KeepRecordHold reads the instance's keep record and returns the hold it
// puts on the unit given its sessions, the evidence it holds with, and false
// when it holds nothing. A record that can't be read holds nothing here: the
// rule keeps such a unit on its own.
func KeepRecordHold(instancePath, jobDir string, sessions []SessionFacts) (KeepHold, string, bool) {
	k := ReadKeep(Base{Instance: instancePath, JobDir: jobDir})
	h, ok := k.Hold(sessions)
	if !ok {
		return KeepHold{}, "", false
	}
	return h, keepHoldEvidence(k.Record), true
}

// keep is the evaluation's one read of the keep record, made on first use.
func (s *evalState) keepRead(u Unit) *KeepRead {
	if s.keep == nil {
		k := readKeepAt(&s.niwa, Base{Instance: u.InstancePath, JobDir: u.JobDir})
		s.keep = &k
	}
	return s.keep
}

// keepRecordChecks are the records check's keeps for the keep record: one
// that can't be read keeps the unit with the record named, and each path it
// names that fails to resolve, for any reason but a missing file, keeps it
// as unreadable with the path named.
func keepRecordChecks(k *KeepRead) []Check {
	if !k.Present {
		return nil
	}
	if k.Err != nil {
		return []Check{{Paths: []string{KeepRecordPath}, Class: readClass(k.Err),
			Evidence: "keep record could not be read: " + errText(k.Err)}}
	}
	var keeps []Check
	for _, f := range k.Files {
		if f.Err == nil || f.Missing() {
			continue
		}
		keeps = append(keeps, Check{Paths: []string{f.Path}, Class: KeepCouldNotCheck,
			Evidence: "keep record path could not be read: " + f.Err.Error()})
	}
	return keeps
}

// keepHoldChecks is the hold check's keep for the keep record: a record
// that holds keeps the unit, named with its owner and reason and dated by
// its review day, until a session works after the record was written.
func keepHoldChecks(u Unit, p Policy, k *KeepRead) []Check {
	if _, ok := k.Hold(u.Sessions); !ok {
		return nil
	}
	h, _ := k.Hold(u.Sessions)
	c := Check{Paths: []string{KeepRecordPath}, Class: KeepHeld, Evidence: keepHoldEvidence(k.Record), Review: k.Review, Hold: &h}
	if !k.Review.IsZero() && !p.Now.IsZero() && p.Now.After(k.Review) {
		c.Due = true
	}
	return []Check{c}
}

// checkNamedFiles keeps a unit whose keep record names files: each file
// that exists keeps it, named, until the kept-set move can take it, and so
// does one that is missing. A path that fails to resolve for any other
// reason is the records check's. No named file is ever let go here.
func checkNamedFiles(_ context.Context, u Unit, _ Policy, s *evalState) []Check {
	k := s.keepRead(u)
	if k.Err != nil {
		return nil
	}
	var present, missing []string
	for _, f := range k.Files {
		switch {
		case f.Err == nil:
			present = append(present, f.Path)
			s.classes.add(f.Path, ClassUnique, "")
		case f.Missing():
			missing = append(missing, f.Path)
		}
	}
	var keeps []Check
	if len(present) > 0 {
		keeps = append(keeps, Check{Paths: present, Class: KeepHeld, Evidence: "named by the keep record: " + nameSome(present)})
	}
	if len(missing) > 0 {
		keeps = append(keeps, Check{Paths: missing, Class: KeepHeld, Evidence: "named by the keep record and missing: " + nameSome(missing)})
	}
	return keeps
}
