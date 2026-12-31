package removal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/diskspace"
	"github.com/tsukumogami/niwa/internal/filelock"
	"golang.org/x/sys/unix"
)

// The kept set: ~/.niwa/w-<key>/kept-files/, one workspace's files that a
// reaped unit's keep record named, moved out of the instance before it went.
//
// Each move makes one entry, kept-files/<instance>/<UTC time of the move>/,
// holding files/<in-unit path> for each named file, the keep record with
// every path rewritten to its place in the entry, and entry.json. A later
// writer puts the paths a discard record released under discarded/, with a
// due date of their own. Every write to the kept set and every removal from
// it holds the workspace's kept-set lock.
//
// The kept set is bounded in time and in size. Every entry part has a due
// date: the pass marks it due on that date, records when it was first shown
// due, and removes it at the first pass at least a day later. A move that
// would take the store past its size limit moves nothing and keeps the
// unit. Entries are found by enumerating directories, never from a path a
// record names, and nothing read from entry.json reaches a removal.

// KeptEntrySchema is entry.json's schema name.
const KeptEntrySchema = "niwa.kept/v1"

const (
	keptEntryName     = "entry.json"
	keptFilesPart     = "files"
	keptDiscardedPart = "discarded"
	// keptTimeLayout names an entry by the UTC time of its move.
	keptTimeLayout = "20060102T150405Z"
	// keptNotice is the day's notice an entry part gets between the pass
	// that first shows it due and the pass that removes it.
	keptNotice = 24 * time.Hour
	// keptLockWait bounds the wait for the kept-set lock.
	keptLockWait = 10 * time.Second
	// maxKeptEntryBytes bounds the read of an entry.json.
	maxKeptEntryBytes = 2 * maxKeepBytes
)

// DefaultRestoreWindow is how long a kept file stays when nothing sets the
// restore window: Claude Code's own default for cleanupPeriodDays.
const DefaultRestoreWindow = 30 * 24 * time.Hour

// RestoreWindow is how long after a move an entry's parts are due when no
// review date says otherwise. It is the one place the window is read: a
// positive override (a later restore_window setting) wins; otherwise it is
// cleanupPeriodDays from settings.json in Claude Code's configuration
// directory claudeDir, the days a session's transcript is kept, so a kept
// file lasts as long as the session it could be restored to. A setting that
// is missing, unreadable or not a positive number of days gives
// DefaultRestoreWindow.
func RestoreWindow(claudeDir string, override time.Duration) time.Duration {
	if override > 0 {
		return override
	}
	if claudeDir == "" {
		return DefaultRestoreWindow
	}
	b, err := readCapped(filepath.Join(claudeDir, "settings.json"), maxKeepBytes)
	if err != nil {
		return DefaultRestoreWindow
	}
	var s struct {
		CleanupPeriodDays *float64 `json:"cleanupPeriodDays"`
	}
	if err := json.Unmarshal(b, &s); err != nil || s.CleanupPeriodDays == nil {
		return DefaultRestoreWindow
	}
	days := *s.CleanupPeriodDays
	if days < 1 || days > 36500 {
		return DefaultRestoreWindow
	}
	return time.Duration(days * float64(24*time.Hour))
}

// KeptEntryFile is one file in a kept-set entry: its path in the unit (as
// the keep record named it), its SHA-256 and its size.
type KeptEntryFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// KeptEntryRecord is entry.json.
type KeptEntryRecord struct {
	Schema   string `json:"schema"`
	Instance string `json:"instance"`
	// Created is when the instance was created, zero when unknown.
	Created time.Time `json:"created,omitzero"`
	Moved   time.Time `json:"moved"`
	// Due is when files/ is due; FirstShownDue is when a pass first showed
	// it due (RFC 3339), empty until then.
	Due           time.Time `json:"due"`
	FirstShownDue string    `json:"first_shown_due"`
	// Review is the keep record's review day when KeptReviewCeiling capped
	// it, so Due is the ceiling and the record keeps both dates. Zero when
	// no cap applied.
	Review time.Time       `json:"review,omitzero"`
	Files  []KeptEntryFile `json:"files"`
	// DiscardedDue is when discarded/ is due, and DiscardedFirstShownDue
	// when a pass first showed it due. Both are empty for an entry with
	// no discarded/.
	DiscardedDue           time.Time       `json:"discarded_due,omitzero"`
	DiscardedFirstShownDue string          `json:"discarded_first_shown_due,omitempty"`
	Discarded              []KeptEntryFile `json:"discarded,omitempty"`
}

// KeptSet is one workspace's kept set.
type KeptSet struct {
	// Dir is the store, ~/.niwa/w-<key>/kept-files.
	Dir string
	// LockPath is the kept-set lock, ~/.niwa/locks/k-<key>.lock.
	LockPath string
	// MaxBytes is the store's size limit.
	MaxBytes int64
	// Holder names the lock's holder.
	Holder string
	// LogPath is the removal log, ~/.niwa/w-<key>/kept-files.log; empty
	// writes none.
	LogPath string
	// FloorBytes is launch admission's free-disk floor, which a move must
	// leave the kept set's volume above whatever MaxBytes allows, and
	// whether or not admission's launch check is turned on; FloorFrom says
	// where the floor came from. Zero sets no floor, which only a caller
	// that builds the kept set without the pass (a test) does.
	FloorBytes int64
	FloorFrom  string
	// Keeps is why the files of the instance of that name and creation time stay
	// past their due date, or nil when they may go. The files of an instance that
	// is still there are here when its removal failed after they were moved. A nil
	// Keeps keeps none.
	Keeps func(instance string, created time.Time) error
}

// KeptRefusal is why a move into the kept set didn't happen. The unit is
// kept with Evidence, every source still in place.
type KeptRefusal struct {
	Evidence string
	Paths    []string
	// CouldNotCheck marks a refusal for a step that couldn't run (a lock, a
	// failed write) rather than for what was at a path.
	CouldNotCheck bool
}

func (r *KeptRefusal) Error() string { return r.Evidence }

func keptCouldNot(evidence string) *KeptRefusal {
	return &KeptRefusal{Evidence: evidence, CouldNotCheck: true}
}

// KeptMove is one unit's move into the kept set.
type KeptMove struct {
	// Base is where the named paths resolve.
	Base Base
	// Instance is the instance's name, the entry's directory under the
	// store.
	Instance string
	Created  time.Time
	// Keep is the keep record the files came from, rewritten into the
	// entry. The move reads the record again and refuses when it differs.
	// Files is what it names.
	Keep  *KeepRecord
	Files []KeepFile
	// Review is the record's review day, zero when it gives none.
	Review time.Time
	// Discarded are the files the unit's discard record released
	// (DiscardRelease.Files), placed under discarded/. One Files names too
	// goes to files/ alone.
	Discarded []string
	// Patch is the patch the discard record names, which must still have
	// the hash recorded for it. Nil when it names none.
	Patch *DiscardPatch
	Now   time.Time
	// Window is the restore window (RestoreWindow).
	Window time.Duration
}

// namedBy says, in a size or disk refusal, whose files the move takes.
func (m KeptMove) namedBy() string {
	switch {
	case len(m.Discarded) == 0:
		return "the keep record names"
	case len(m.Files) == 0:
		return "the discard record names"
	}
	return "the keep and discard records name"
}

// FilesDue is when an entry's files/ is due: the review day when the keep
// record gives one, else the move time plus the restore window.
func FilesDue(moved, review time.Time, window time.Duration) (due time.Time, capped bool) {
	if !review.IsZero() {
		if ceiling := moved.UTC().Add(KeptReviewCeiling); review.After(ceiling) {
			return ceiling, true
		}
		return review.UTC(), false
	}
	return moved.UTC().Add(window), false
}

// KeptReviewCeiling is the latest a keep record's review day can make
// files/ due: the move plus 365 days. A review day past it is capped there,
// and the entry records both dates. A person may want files kept for months,
// which the restore window would cut short, so a review day is honoured up
// to the ceiling; the ceiling keeps a far-future day, written by an agent or
// a person, from keeping an entry for ever. The size limit bounds the disk
// whatever the dates.
const KeptReviewCeiling = 365 * 24 * time.Hour

// DiscardedDue is when an entry's discarded/ is due: the move time plus the
// restore window, whatever the keep record says.
func DiscardedDue(moved time.Time, window time.Duration) time.Time {
	return moved.UTC().Add(window)
}

// keptRel is where a named path goes under an entry part: the in-unit
// path, with a "job:" path under a "job:" directory. A file in the instance
// can have a name that starts with "job:", but no record can name it: a
// recorded "job:" path is always the job directory's, so nothing else goes
// under that directory.
func keptRel(p string) string {
	if r, ok := strings.CutPrefix(p, jobPrefix); ok {
		return jobPrefix + "/" + r
	}
	return p
}

// keptCopyWriter wraps the writer a copy across volumes writes through. A
// variable so a test can fail a write.
var keptCopyWriter = func(w io.Writer) io.Writer { return w }

// keptForceCopy makes every move a copy, as across volumes. A variable so
// a test can take the copy path on one filesystem.
var keptForceCopy = false

// keptSource is one file the move takes.
type keptSource struct {
	n      *namedSource
	part   string
	sha    string
	bytes  int64
	copied bool
	dstFd  int
	leaf   string
	done   bool
}

// Move moves the files m names into a new entry of the kept set and returns
// the entry's directory. It holds the kept-set lock throughout. A path that
// names a file the unit still needs (refuseOwnFiles) refuses the whole move
// before any file is opened. Every file is opened again through the
// named-file open and its hash checked against the record's; the store's
// size, counted from disk, plus the files' must stay within the limit; then
// the entry is made, entry.json and the rewritten keep record written, and
// each file renamed into it from its opened parent, or, across volumes,
// copied from its descriptor, the copy's hash checked and the source deleted
// last. Any refusal or failure before those deletes undoes what it did and
// returns a *KeptRefusal with every source in place. A delete that fails is the one exception: the entry
// stays, sources deleted before it are gone, and the error names the file
// that was copied but not deleted, so the unit is kept and nothing in the
// instance is lost. A move with nothing to move makes no entry and returns "".
func (k KeptSet) Move(ctx context.Context, m KeptMove) (string, error) {
	// Done here rather than by the caller: a file taken twice would fail the
	// move, its source gone after the first.
	m.Discarded = withoutNamed(m.Discarded, m.Files)
	if len(m.Files) == 0 && len(m.Discarded) == 0 {
		return "", nil
	}
	if err := checkKeptName(m.Instance); err != nil {
		return "", keptCouldNot("the kept set can't hold this instance: " + err.Error())
	}
	unlock, err := k.lock(ctx)
	if err != nil {
		return "", keptCouldNot("the kept set's lock couldn't be taken: " + err.Error())
	}
	defer unlock()
	// The record on disk must still be the one these files were judged on,
	// so what is checked below is what it says now.
	if m.Keep != nil {
		if now := ReadKeep(m.Base); now.Err != nil || !reflect.DeepEqual(now.Record, m.Keep) {
			return "", &KeptRefusal{Evidence: "changed during the pass: " + KeepRecordPath, Paths: []string{KeepRecordPath}}
		}
	}
	if r := refuseOwnFiles(m); r != nil {
		return "", r
	}

	// A named file already gone from the unit that an entry of this
	// instance holds, with the recorded hash, was moved by an earlier pass
	// whose removal didn't finish: it isn't moved again. When that leaves
	// nothing to move, the move returns the entry that holds the files.
	if held, err := k.Holds(m.Instance, m.Created, m.Files); err == nil && len(held) > 0 {
		var rest []KeepFile
		heldIn := ""
		for _, f := range m.Files {
			if dir := held[f.Path]; dir != "" {
				if _, err := ResolveRecorded(m.Base, f.Path); errors.Is(err, fs.ErrNotExist) {
					heldIn = dir
					continue
				}
			}
			rest = append(rest, f)
		}
		if len(rest) == 0 && len(m.Discarded) == 0 {
			return heldIn, nil
		}
		m.Files = rest
	}

	srcs, refusal := openKeptSources(m)
	defer func() {
		for _, s := range srcs {
			s.n.close()
			if s.dstFd >= 0 {
				unix.Close(s.dstFd)
			}
		}
	}()
	if refusal != nil {
		return "", refusal
	}
	var add int64
	for _, s := range srcs {
		add += s.bytes
	}
	size, err := k.Size()
	if err != nil {
		return "", keptCouldNot("the kept set's size couldn't be read: " + err.Error())
	}
	if limit := k.MaxBytes; limit > 0 && size+add > limit {
		return "", &KeptRefusal{Evidence: fmt.Sprintf(
			"the kept set holds %s of its %s limit, and the %s %s would pass it, so nothing was moved: raise [session.removal] kept_set_max_gib, or clear entries that are due (niwa kept clear --due)",
			FormatBytes(size), FormatBytes(limit), FormatBytes(add), m.namedBy())}
	}

	if r := k.checkFloor(add, m.namedBy()); r != nil {
		return "", r
	}

	storeFd, err := k.openStore(true)
	if err != nil {
		return "", keptCouldNot("the kept set couldn't be opened: " + err.Error())
	}
	defer unix.Close(storeFd)
	instFd, err := mkdirOpenAt(storeFd, m.Instance)
	if err != nil {
		return "", keptCouldNot("the kept set's directory for the instance couldn't be made: " + err.Error())
	}
	defer unix.Close(instFd)
	moved := m.Now.UTC().Truncate(time.Second)
	name := moved.Format(keptTimeLayout)
	if err := unix.Mkdirat(instFd, name, 0o700); err != nil {
		return "", keptCouldNot("the kept-set entry " + name + " couldn't be made: " + err.Error())
	}
	entryDir := filepath.Join(k.Dir, m.Instance, name)
	entryFd, err := openOwnedDirAt(instFd, name, true)
	if err != nil {
		_ = unix.Unlinkat(instFd, name, unix.AT_REMOVEDIR)
		return "", keptCouldNot("the kept-set entry " + name + " couldn't be opened: " + err.Error())
	}
	defer unix.Close(entryFd)
	discard := func(r *KeptRefusal) (string, error) {
		_ = RemoveTreeAt(instFd, filepath.Join(k.Dir, m.Instance), name)
		return "", r
	}

	due, capped := FilesDue(moved, m.Review, m.Window)
	rec := KeptEntryRecord{Schema: KeptEntrySchema, Instance: m.Instance, Created: m.Created.UTC(), Moved: moved,
		Due: due, Files: []KeptEntryFile{}}
	if capped {
		rec.Review = m.Review.UTC()
	}
	for _, s := range srcs {
		f := KeptEntryFile{Path: s.n.Path, SHA256: s.sha, Bytes: s.bytes}
		if s.part == keptDiscardedPart {
			rec.Discarded = append(rec.Discarded, f)
		} else {
			rec.Files = append(rec.Files, f)
		}
	}
	if len(rec.Discarded) > 0 {
		rec.DiscardedDue = DiscardedDue(moved, m.Window)
	}
	if err := writeKeptRecord(entryFd, keptEntryName, rec); err != nil {
		return discard(keptCouldNot("the kept-set entry's entry.json couldn't be written: " + err.Error()))
	}
	if m.Keep != nil {
		kr := *m.Keep
		kr.Files = make([]KeepFile, 0, len(m.Keep.Files))
		for _, f := range m.Keep.Files {
			f.Path = path.Join(keptFilesPart, keptRel(f.Path))
			kr.Files = append(kr.Files, f)
		}
		if err := writeKeptRecord(entryFd, keepName, kr); err != nil {
			return discard(keptCouldNot("the kept-set entry's keep record couldn't be written: " + err.Error()))
		}
	}

	entryDev, err := fdDevice(entryFd)
	if err != nil {
		return discard(keptCouldNot("the kept-set entry's device couldn't be read: " + err.Error()))
	}
	undo := func(r *KeptRefusal) (string, error) {
		if undoKept(srcs) {
			return discard(r)
		}
		r.Evidence += "; some moved files couldn't be put back and stay in " + entryDir
		return "", r
	}
	for _, s := range srcs {
		if err := ctx.Err(); err != nil {
			return undo(keptCouldNot("the move was stopped: " + err.Error()))
		}
		if r := placeKept(entryFd, entryDev, s); r != nil {
			return undo(r)
		}
	}
	// Every copy is in place and checked. A copied source goes only now,
	// and only while it is still the file that was copied.
	for _, s := range srcs {
		if !s.copied {
			continue
		}
		if !sameEntry(s.n.parentFd, s.n.name, &s.n.st) {
			return undo(&KeptRefusal{Evidence: "changed during the pass: " + s.n.Path, Paths: []string{s.n.Path}})
		}
	}
	for _, s := range srcs {
		if !s.copied {
			continue
		}
		if err := unix.Unlinkat(s.n.parentFd, s.n.name, 0); err != nil {
			return "", keptCouldNot(fmt.Sprintf("%s was copied into %s but couldn't be deleted from the instance: %v", s.n.Path, entryDir, err))
		}
	}
	_ = unix.Fsync(entryFd)
	return entryDir, nil
}

// checkFloor refuses a move of add bytes that would leave the kept set's
// volume under the free-disk floor. The free space is read on the store, or
// on the nearest directory above it that exists. A reading that fails
// refuses the move too: the unit is kept rather than risk the disk. namedBy
// says whose files they are.
func (k KeptSet) checkFloor(add int64, namedBy string) *KeptRefusal {
	if k.FloorBytes <= 0 {
		return nil
	}
	at := k.Dir
	for {
		if _, err := os.Lstat(at); err == nil || filepath.Dir(at) == at {
			break
		}
		at = filepath.Dir(at)
	}
	free, err := diskspace.Free(at)
	if err != nil {
		return keptCouldNot("the free disk on the kept set's volume couldn't be read, so nothing was moved: " + err.Error())
	}
	if left := int64(free) - add; free > math.MaxInt64 || left >= k.FloorBytes {
		return nil
	}
	from := ""
	if k.FloorFrom != "" {
		from = ", " + k.FloorFrom
	}
	return &KeptRefusal{Evidence: fmt.Sprintf(
		"the kept set's volume has %s free, and the %s %s would leave it under the %s free-disk floor (launch admission's%s), so nothing was moved: free disk on that volume, or clear entries that are due (niwa kept clear --due)",
		FormatBytes(int64(free)), FormatBytes(add), namedBy, FormatBytes(k.FloorBytes), from)}
}

// withoutNamed is paths without the ones files names.
func withoutNamed(paths []string, files []KeepFile) []string {
	named := make(map[string]bool, len(files))
	for _, f := range files {
		named[f.Path] = true
	}
	var out []string
	for _, p := range paths {
		if !named[p] {
			out = append(out, p)
		}
	}
	return out
}

// MovedPathsBack returns each path in paths that is in the unit again after
// its move: a path that resolves, or one refused for anything but a missing
// component. A moved path is expected to be gone.
func MovedPathsBack(base Base, paths []string) []string {
	var back []string
	for _, p := range paths {
		if _, err := ResolveRecorded(base, p); err == nil || !errors.Is(err, fs.ErrNotExist) {
			back = append(back, p)
		}
	}
	return back
}

// Holds returns, for each of files the kept set already holds for this
// instance, the entry that holds it. An entry holds a file when its
// entry.json names the instance and the same non-zero creation time, so a
// re-made instance of the same name matches none; lists the file's path
// under files/ with the SHA-256 the keep record gives; and its copy there
// still has that SHA-256. It is how a pass whose move finished and whose
// removal didn't is finished by a later one. An entry that can't be read
// holds nothing, so the file keeps its unit.
func (k KeptSet) Holds(instance string, created time.Time, files []KeepFile) (map[string]string, error) {
	held := map[string]string{}
	if created.IsZero() || len(files) == 0 {
		return held, nil
	}
	want := make(map[string]string, len(files))
	for _, f := range files {
		if strings.TrimSpace(f.SHA256) != "" {
			want[f.Path] = f.SHA256
		}
	}
	err := k.enumerate(func(v keptVisit) error {
		if v.instance != instance {
			return nil
		}
		rec, err := readKeptEntry(v.entryFd)
		if err != nil || rec.Instance != instance || rec.Created.IsZero() || !rec.Created.Equal(created) {
			return nil
		}
		entryPath := filepath.Join(k.Dir, v.instance, v.name)
		partPath := filepath.Join(entryPath, keptFilesPart)
		base := Base{Instance: partPath, JobDir: filepath.Join(partPath, strings.TrimSuffix(jobPrefix, "/"))}
		for _, f := range rec.Files {
			sum, ok := want[f.Path]
			if !ok || f.SHA256 != sum || held[f.Path] != "" {
				continue
			}
			n, err := verifyNamed(base, f.Path, sum)
			if err != nil {
				continue
			}
			n.close()
			held[f.Path] = entryPath
		}
		return nil
	})
	return held, err
}

// HeldDiscard returns the entry of this instance, matched by name and
// creation time as Holds matches it, whose discarded/ holds a file match
// accepts with the SHA-256 entry.json gives it, and "" when none does.
func (k KeptSet) HeldDiscard(instance string, created time.Time, match func(KeptEntryFile) bool) (string, error) {
	if created.IsZero() {
		return "", nil
	}
	found := ""
	err := k.enumerate(func(v keptVisit) error {
		if found != "" || v.instance != instance {
			return nil
		}
		rec, err := readKeptEntry(v.entryFd)
		if err != nil || rec.Instance != instance || rec.Created.IsZero() || !rec.Created.Equal(created) {
			return nil
		}
		entryPath := filepath.Join(k.Dir, v.instance, v.name)
		partPath := filepath.Join(entryPath, keptDiscardedPart)
		base := Base{Instance: partPath, JobDir: filepath.Join(partPath, strings.TrimSuffix(jobPrefix, "/"))}
		for _, f := range rec.Discarded {
			if !match(f) {
				continue
			}
			n, err := verifyNamed(base, f.Path, f.SHA256)
			if err != nil {
				continue
			}
			n.close()
			found = entryPath
			return nil
		}
		return nil
	})
	return found, err
}

// refuseOwnFiles refuses a move that names niwa's own file, Claude Code's or
// one in a git directory. The readers refuse such a record too; this is the
// check no caller can go round.
func refuseOwnFiles(m KeptMove) *KeptRefusal {
	names := dirNames{}
	for _, f := range m.Files {
		if err := names.checkMovable(m.Base, f.Path); err != nil {
			ev, class := keepPathEvidence(err)
			return &KeptRefusal{Evidence: ev, Paths: []string{f.Path}, CouldNotCheck: class == KeepCouldNotCheck}
		}
	}
	for _, p := range m.Discarded {
		if err := names.checkMovable(m.Base, p); err != nil {
			var own *ownFileError
			return &KeptRefusal{Evidence: "the discard record names a file that can't be moved: " + err.Error(),
				Paths: []string{p}, CouldNotCheck: !errors.As(err, &own)}
		}
	}
	return nil
}

// openKeptSources opens every file m names and checks it, holding each
// open. Any file that can't be taken refuses the whole move, with the files
// named by what is wrong with them.
func openKeptSources(m KeptMove) ([]*keptSource, *KeptRefusal) {
	var srcs []*keptSource
	var order []string
	byEvidence := map[string][]string{}
	fail := func(by, p string, err error) {
		ev := namedEvidence(by, err)
		if _, ok := byEvidence[ev]; !ok {
			order = append(order, ev)
		}
		byEvidence[ev] = append(byEvidence[ev], p)
	}
	for _, f := range m.Files {
		n, err := verifyNamed(m.Base, f.Path, f.SHA256)
		if err != nil {
			fail(byKeepRecord, f.Path, err)
			continue
		}
		srcs = append(srcs, &keptSource{n: n, part: keptFilesPart, sha: strings.ToLower(strings.TrimSpace(f.SHA256)), bytes: n.size(), dstFd: -1})
	}
	for _, p := range m.Discarded {
		n, err := openNamed(m.Base, p)
		if err != nil {
			fail(byDiscardRecord, p, err)
			continue
		}
		sum, _, err := n.hash()
		if err != nil {
			n.close()
			fail(byDiscardRecord, p, &namedRefusal{what: "it can't be read: " + err.Error()})
			continue
		}
		if m.Patch != nil && p == m.Patch.Path && !sameHash(sum, m.Patch.SHA256) {
			n.close()
			fail(byDiscardPatch, p, errNamedChanged)
			continue
		}
		srcs = append(srcs, &keptSource{n: n, part: keptDiscardedPart, sha: sum, bytes: n.size(), dstFd: -1})
	}
	if len(order) == 0 {
		return srcs, nil
	}
	r := &KeptRefusal{}
	var evs []string
	for _, ev := range order {
		paths := byEvidence[ev]
		r.Paths = append(r.Paths, paths...)
		evs = append(evs, ev+": "+nameSome(paths))
	}
	r.Evidence = strings.Join(evs, "; ")
	return srcs, r
}

// placeKept puts one source into the entry open at entryFd: a rename from
// its opened parent when it is on the entry's device, else a copy from its
// descriptor whose written bytes are hashed again.
func placeKept(entryFd int, entryDev uint64, s *keptSource) *KeptRefusal {
	rel := path.Join(s.part, keptRel(s.n.Path))
	dir, leaf := path.Split(rel)
	dstFd, err := mkdirChainAt(entryFd, strings.Split(strings.TrimSuffix(dir, "/"), "/"))
	if err != nil {
		return keptCouldNot("the kept-set entry's directory for " + s.n.Path + " couldn't be made: " + err.Error())
	}
	s.dstFd, s.leaf = dstFd, leaf
	if !keptForceCopy && statDevice(&s.n.st) == entryDev {
		err := unix.Renameat(s.n.parentFd, s.n.name, dstFd, leaf)
		switch {
		case err == nil:
			s.done = true
			if !sameEntry(dstFd, leaf, &s.n.st) {
				return &KeptRefusal{Evidence: "changed during the pass: " + s.n.Path, Paths: []string{s.n.Path}}
			}
			if err := unix.Fchmod(s.n.fd, uint32(s.n.mode())); err != nil {
				return keptCouldNot("the mode of " + s.n.Path + " couldn't be set in the kept set: " + err.Error())
			}
			return nil
		case !errors.Is(err, unix.EXDEV):
			return keptCouldNot(s.n.Path + " couldn't be moved into the kept set: " + err.Error())
		}
	}
	return copyKept(dstFd, leaf, s)
}

// copyKept copies a source into the entry from its descriptor, then reads
// the copy back and checks its hash. A failure leaves no copy.
func copyKept(dstFd int, leaf string, s *keptSource) *KeptRefusal {
	fd, err := retryEINTR(func() (int, error) {
		return unix.Openat(dstFd, leaf, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	})
	if err != nil {
		return keptCouldNot(s.n.Path + " couldn't be copied into the kept set: " + err.Error())
	}
	s.copied, s.done = true, true
	out := os.NewFile(uintptr(fd), leaf)
	src := os.NewFile(uintptr(dupFd(s.n.fd)), s.n.name)
	if src == nil {
		out.Close()
		return keptCouldNot(s.n.Path + " couldn't be copied into the kept set: its descriptor can't be duplicated")
	}
	_, err = io.Copy(keptCopyWriter(out), io.NewSectionReader(src, 0, 1<<62))
	src.Close()
	if err == nil {
		err = out.Sync()
	}
	if err == nil {
		err = unix.Fchmod(fd, uint32(s.n.mode()))
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return keptCouldNot(s.n.Path + " couldn't be copied into the kept set: " + err.Error())
	}
	rfd, err := retryEINTR(func() (int, error) { return unix.Openat(dstFd, leaf, readOpenFlags, 0) })
	if err != nil {
		return keptCouldNot("the kept copy of " + s.n.Path + " couldn't be read back: " + err.Error())
	}
	back := &namedSource{Path: s.n.Path, parentFd: -1, fd: rfd}
	sum, _, err := back.hash()
	back.close()
	if err != nil {
		return keptCouldNot("the kept copy of " + s.n.Path + " couldn't be read back: " + err.Error())
	}
	if !sameHash(sum, s.sha) {
		return keptCouldNot("the kept copy of " + s.n.Path + " doesn't match its SHA-256, so it wasn't kept")
	}
	return nil
}

// undoKept puts every placed source back: a renamed file is renamed back to
// its own name when nothing has taken it, a copy is deleted. It reports
// whether everything was put back, so the entry can go.
func undoKept(srcs []*keptSource) bool {
	all := true
	for i := len(srcs) - 1; i >= 0; i-- {
		s := srcs[i]
		if !s.done {
			continue
		}
		if s.copied {
			if err := unix.Unlinkat(s.dstFd, s.leaf, 0); err != nil && !errors.Is(err, unix.ENOENT) {
				all = false
			}
			continue
		}
		var st unix.Stat_t
		if err := unix.Fstatat(s.n.parentFd, s.n.name, &st, unix.AT_SYMLINK_NOFOLLOW); !errors.Is(err, unix.ENOENT) {
			all = false
			continue
		}
		if err := unix.Renameat(s.dstFd, s.leaf, s.n.parentFd, s.n.name); err != nil {
			all = false
		}
	}
	return all
}

// sameEntry reports whether name under dirfd is, without following a link,
// the file st describes.
func sameEntry(dirfd int, name string, st *unix.Stat_t) bool {
	var now unix.Stat_t
	if err := unix.Fstatat(dirfd, name, &now, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return false
	}
	return now.Dev == st.Dev && now.Ino == st.Ino
}

// checkKeptName refuses an instance name that isn't one plain component.
func checkKeptName(name string) error {
	switch {
	case name == "" || name == "." || name == "..":
		return fmt.Errorf("%q is not a name", name)
	case strings.ContainsAny(name, "/\\\x00"):
		return fmt.Errorf("%q is not one path component", name)
	case strings.HasPrefix(name, "."):
		return fmt.Errorf("%q starts with a dot", name)
	}
	return nil
}

// lock takes the kept-set lock, waiting a bounded time for it.
func (k KeptSet) lock(ctx context.Context) (func(), error) {
	if k.LockPath == "" {
		return nil, errors.New("no lock path")
	}
	return filelock.WaitFileLock(ctx, k.LockPath, k.Holder, keptLockWait)
}

// openStore opens the store directory with O_DIRECTORY|O_NOFOLLOW, making
// it (and its parent) 0700 first when create is set. It must be a real
// directory the user owns. A missing store, not created, is fs.ErrNotExist.
func (k KeptSet) openStore(create bool) (int, error) {
	if k.Dir == "" {
		return -1, errors.New("no kept-set directory")
	}
	if create {
		if err := os.MkdirAll(filepath.Dir(k.Dir), 0o700); err != nil {
			return -1, err
		}
		if err := os.Mkdir(k.Dir, 0o700); err != nil && !os.IsExist(err) {
			return -1, err
		}
	}
	fd, err := retryEINTR(func() (int, error) { return unix.Open(k.Dir, dirOpenFlags, 0) })
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return -1, os.ErrNotExist
		}
		return -1, err
	}
	if err := ownedDirFd(fd); err != nil {
		unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

// ownedDirFd refuses the directory open at fd unless the user owns it.
func ownedDirFd(fd int) error {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return errors.New("not a directory")
	}
	if int(st.Uid) != currentUID() {
		return errors.New("another user's directory")
	}
	return nil
}

// openOwnedDirAt opens name under dirfd as a directory the user owns,
// without following a link. With fix set its mode is made 0700.
func openOwnedDirAt(dirfd int, name string, fix bool) (int, error) {
	fd, err := retryEINTR(func() (int, error) { return unix.Openat(dirfd, name, dirOpenFlags, 0) })
	if err != nil {
		return -1, err
	}
	if err := ownedDirFd(fd); err != nil {
		unix.Close(fd)
		return -1, err
	}
	if fix {
		if err := unix.Fchmod(fd, 0o700); err != nil {
			unix.Close(fd)
			return -1, err
		}
	}
	return fd, nil
}

// mkdirOpenAt makes name under dirfd 0700 when it is missing and opens it.
func mkdirOpenAt(dirfd int, name string) (int, error) {
	created := true
	if err := unix.Mkdirat(dirfd, name, 0o700); err != nil {
		if !errors.Is(err, unix.EEXIST) {
			return -1, err
		}
		created = false
	}
	return openOwnedDirAt(dirfd, name, created)
}

// mkdirChainAt makes and opens each of parts in turn under dirfd, and
// returns the last one open. dirfd stays open.
func mkdirChainAt(dirfd int, parts []string) (int, error) {
	cur := dirfd
	for _, part := range parts {
		if part == "" {
			continue
		}
		next, err := mkdirOpenAt(cur, part)
		if cur != dirfd {
			unix.Close(cur)
		}
		if err != nil {
			return -1, err
		}
		cur = next
	}
	if cur == dirfd {
		return unix.Dup(dirfd)
	}
	return cur, nil
}

// writeKeptRecord writes v as JSON to name under dirfd, 0600, through a
// temporary file renamed into place.
func writeKeptRecord(dirfd int, name string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp := "." + name + ".tmp"
	_ = unix.Unlinkat(dirfd, tmp, 0)
	fd, err := retryEINTR(func() (int, error) {
		return unix.Openat(dirfd, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	})
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), tmp)
	_, err = f.Write(b)
	if err == nil {
		err = unix.Fchmod(fd, 0o600)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = unix.Renameat(dirfd, tmp, dirfd, name)
	}
	if err != nil {
		_ = unix.Unlinkat(dirfd, tmp, 0)
	}
	return err
}

// keptChild reports whether name under dirfd is a real directory, read with
// Lstat semantics. A symlink or anything else is skipped and left alone.
func keptChild(dirfd int, name string) bool {
	if strings.HasPrefix(name, ".") {
		return false
	}
	var st unix.Stat_t
	if err := unix.Fstatat(dirfd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return false
	}
	return st.Mode&unix.S_IFMT == unix.S_IFDIR
}

// keptVisit is one entry the enumeration found.
type keptVisit struct {
	instance, name string
	instFd         int
	entryFd        int
}

// enumerate calls fn for every entry of the store: each real directory
// under each real directory of the store, found by reading the directories
// and checking each direct child without following a link. A store that
// doesn't exist has no entries.
func (k KeptSet) enumerate(fn func(v keptVisit) error) error {
	storeFd, err := k.openStore(false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer unix.Close(storeFd)
	insts, err := readDirNames(storeFd)
	if err != nil {
		return err
	}
	sort.Strings(insts)
	for _, inst := range insts {
		if !keptChild(storeFd, inst) {
			continue
		}
		instFd, err := openOwnedDirAt(storeFd, inst, false)
		if err != nil {
			continue
		}
		names, err := readDirNames(instFd)
		if err != nil {
			unix.Close(instFd)
			continue
		}
		sort.Strings(names)
		for _, name := range names {
			if !keptChild(instFd, name) {
				continue
			}
			entryFd, err := openOwnedDirAt(instFd, name, false)
			if err != nil {
				continue
			}
			err = fn(keptVisit{instance: inst, name: name, instFd: instFd, entryFd: entryFd})
			unix.Close(entryFd)
			if err != nil {
				unix.Close(instFd)
				return err
			}
		}
		unix.Close(instFd)
	}
	return nil
}

// readKeptEntry reads entry.json from the entry open at entryFd through the
// shared reader. A missing one wraps fs.ErrNotExist.
func readKeptEntry(entryFd int) (KeptEntryRecord, error) {
	var rec KeptEntryRecord
	fd, err := retryEINTR(func() (int, error) { return unix.Openat(entryFd, keptEntryName, readOpenFlags, 0) })
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return rec, os.ErrNotExist
		}
		return rec, err
	}
	b, err := readFD(fd, keptEntryName, maxKeptEntryBytes)
	if err != nil {
		return rec, err
	}
	if err := decodeRecord(b, KeptEntrySchema, &rec); err != nil {
		return rec, err
	}
	return rec, nil
}

// hasPart reports whether the entry open at entryFd holds part as a real
// directory.
func hasPart(entryFd int, part string) bool {
	return keptChild(entryFd, part)
}

// Size is the store's size in bytes: every regular file in every entry the
// enumeration finds, read without following a link. It is never taken from
// entry.json.
func (k KeptSet) Size() (int64, error) {
	var total int64
	err := k.enumerate(func(v keptVisit) error {
		n, err := treeBytes(v.entryFd)
		total += n
		return err
	})
	return total, err
}

// treeBytes sums the regular files under the directory open at fd, opening
// each directory below it relative to its parent without following a link.
func treeBytes(fd int) (int64, error) {
	names, err := readDirNames(fd)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, name := range names {
		var st unix.Stat_t
		if err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			continue
		}
		switch st.Mode & unix.S_IFMT {
		case unix.S_IFREG:
			total += st.Size
		case unix.S_IFDIR:
			cfd, err := retryEINTR(func() (int, error) { return unix.Openat(fd, name, dirOpenFlags, 0) })
			if err != nil {
				continue
			}
			n, err := treeBytes(cfd)
			unix.Close(cfd)
			total += n
			if err != nil {
				return total, err
			}
		}
	}
	return total, nil
}

// KeptPart is one part of an entry, files/ or discarded/, as the listing
// shows it.
type KeptPart struct {
	Present bool
	Due     time.Time
	// IsDue says the part is on disk and its due date has come.
	IsDue bool
	// FirstShownDue is when a pass first showed it due, zero until then.
	FirstShownDue time.Time
	// ReviewCapped is the keep record's review day when KeptReviewCeiling
	// capped files/'s due date at Due; zero otherwise and for discarded/.
	ReviewCapped time.Time
	Files        []KeptEntryFile
}

// Removable reports whether a pass at now would remove the part, once its
// files check: it is due and a pass showed it due at least a day before.
func (p KeptPart) Removable(now time.Time) bool {
	return p.IsDue && !p.FirstShownDue.IsZero() && now.Sub(p.FirstShownDue) >= keptNotice
}

// KeptEntry is one entry of the kept set as the listing shows it. Every
// string came from a record or a directory name and is shown scrubbed.
type KeptEntry struct {
	Instance string
	// Name is the entry's directory name, the UTC time of its move.
	Name string
	Dir  string
	// Created is when the instance was created, zero when unknown.
	Created   time.Time
	Moved     time.Time
	Files     KeptPart
	Discarded KeptPart
	// Err is why entry.json couldn't be read, empty when it could.
	Err string
}

// IsDue reports whether the entry counts as due: while either part is.
func (e KeptEntry) IsDue() bool { return e.Files.IsDue || e.Discarded.IsDue }

// KeptSummary is the kept set's line in the listing and the dispatch line.
type KeptSummary struct {
	Entries int
	Due     int
	Size    int64
	Max     int64
}

// AtLimit reports whether the store is at or past its size limit.
func (s KeptSummary) AtLimit() bool { return s.Max > 0 && s.Size >= s.Max }

// LimitWarning is the plain-words warning for a store at or past its
// limit, empty otherwise.
func (s KeptSummary) LimitWarning() string {
	if !s.AtLimit() {
		return ""
	}
	return fmt.Sprintf("the kept set holds %s, at or past its %s limit: a reaped unit whose keep record names files is kept until there is room (raise [session.removal] kept_set_max_gib, or clear entries that are due with niwa kept clear --due)",
		FormatBytes(s.Size), FormatBytes(s.Max))
}

// List reads every entry of the kept set as of now. It takes no lock and
// writes nothing.
func (k KeptSet) List(now time.Time) ([]KeptEntry, error) {
	var out []KeptEntry
	err := k.enumerate(func(v keptVisit) error {
		out = append(out, k.view(v, now))
		return nil
	})
	return out, err
}

// view is the listing's read of one entry.
func (k KeptSet) view(v keptVisit, now time.Time) KeptEntry {
	e := KeptEntry{Instance: v.instance, Name: v.name, Dir: filepath.Join(k.Dir, v.instance, v.name)}
	rec, err := readKeptEntry(v.entryFd)
	e.Files.Present = hasPart(v.entryFd, keptFilesPart)
	e.Discarded.Present = hasPart(v.entryFd, keptDiscardedPart)
	if err != nil {
		e.Err = errText(err)
		return e
	}
	e.Created, e.Moved = rec.Created, rec.Moved
	e.Files.Due, e.Files.Files = rec.Due, rec.Files
	e.Files.IsDue = e.Files.Present && !now.Before(rec.Due)
	e.Files.FirstShownDue = parseShown(rec.FirstShownDue)
	e.Files.ReviewCapped = rec.Review
	e.Discarded.Due, e.Discarded.Files = rec.discardedDue(), rec.Discarded
	e.Discarded.IsDue = e.Discarded.Present && !now.Before(e.Discarded.Due)
	e.Discarded.FirstShownDue = parseShown(rec.DiscardedFirstShownDue)
	return e
}

func parseShown(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// Summary counts the kept set's entries, the due ones and its size.
func (k KeptSet) Summary(now time.Time) (KeptSummary, error) {
	entries, err := k.List(now)
	if err != nil {
		return KeptSummary{Max: k.MaxBytes}, err
	}
	s := KeptSummary{Entries: len(entries), Max: k.MaxBytes}
	for _, e := range entries {
		if e.IsDue() {
			s.Due++
		}
	}
	s.Size, err = k.Size()
	return s, err
}

// KeptExpiry is what one sweep of the kept set did.
type KeptExpiry struct {
	// Shown counts the parts first shown due on this sweep, and Entries the
	// entry directories removed.
	Shown, Entries int
	// Removed is every part removed, in the order removed, as the removal
	// log records it.
	Removed []KeptRemoval
	// Held names each part that was due to go and was kept, because Keeps gave a
	// reason or because its files couldn't be checked against entry.json or didn't
	// match it.
	Held []string
	// Unknown names each entry a clear asked for that the kept set doesn't
	// hold.
	Unknown []string
	// Problems names each entry the sweep couldn't read, remove or record.
	Problems []string
}

// KeptRemoval is one line of the removal log, kept-files.log: one part of
// one entry removed.
type KeptRemoval struct {
	At    time.Time `json:"at"`
	Entry string    `json:"entry"`
	Part  string    `json:"part"`
	Due   time.Time `json:"due"`
	// FirstShownDue is when a pass first showed the part due, left out when
	// none did (a clear can remove a part before a pass shows it).
	FirstShownDue string `json:"first_shown_due,omitempty"`
	Bytes         int64  `json:"bytes"`
	// By is pass or clear.
	By string `json:"by"`
}

// The By values of a removal.
const (
	KeptByPass  = "pass"
	KeptByClear = "clear"
)

// KeptLogRotateSize is the size at which kept-files.log is renamed to
// kept-files.log.1, replacing any earlier one, so the two together hold at
// most twice this.
const KeptLogRotateSize = 1 << 20

// keptSweep is what one sweep removes.
type keptSweep struct {
	// notice requires the day's notice after a part is first shown due.
	notice bool
	// named, when set, limits the sweep to these entries (instance/name),
	// each removed whole whatever its due dates.
	named map[string]bool
	// confirmed is what a person confirmed for a named clear, keyed by
	// entry, as KeptEntry.Confirmation gives it. A named entry not yet due
	// whose confirmation isn't here refuses the whole clear.
	confirmed map[string]string
	by        string
}

// KeptUnconfirmed refuses a named clear: an entry it names isn't due, and
// isn't the entry a person confirmed removing early (none was confirmed, or
// it changed since). Nothing was removed.
type KeptUnconfirmed struct {
	Entries []string
}

func (e *KeptUnconfirmed) Error() string {
	return strings.Join(e.Entries, ", ") + " isn't due, and isn't the entry confirmed for removal before its due date"
}

// Early reports whether a part of the entry is on disk and not yet due, so
// removing the entry now needs a person's confirmation.
func (e KeptEntry) Early() bool {
	return (e.Files.Present && !e.Files.IsDue) || (e.Discarded.Present && !e.Discarded.IsDue)
}

// Confirmation is what a person confirms when removing the entry early: its
// moved time, its parts' due dates and every file with its SHA-256. A named
// clear re-reads it under the lock, and an entry whose confirmation changed
// since is not the one confirmed.
func (e KeptEntry) Confirmation() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s/%s moved %s", e.Instance, e.Name, e.Moved.UTC().Format(time.RFC3339Nano))
	for _, p := range []struct {
		name string
		part KeptPart
	}{{keptFilesPart, e.Files}, {keptDiscardedPart, e.Discarded}} {
		fmt.Fprintf(&b, "\n%s present=%t due=%s", p.name, p.part.Present, p.part.Due.UTC().Format(time.RFC3339Nano))
		for _, f := range p.part.Files {
			fmt.Fprintf(&b, "\n %q %s %d", f.Path, f.SHA256, f.Bytes)
		}
	}
	return b.String()
}

// Expire runs the day's-notice rule over the kept set as of now, holding the
// kept-set lock; every acting pass runs it. For each entry part on disk
// whose due date has come, the first sweep that shows it due records the
// time in entry.json, and the first sweep at least a day after that removes
// the part. files/ and discarded/ go apart, each on its own due date.
//
// A part is removed only once each of its files, opened without following a
// link, has the SHA-256 entry.json records for it; a part that can't be
// checked or doesn't match stays and is named in Held. An entry whose
// entry.json can't be read is never removed and is named in Problems. Each
// removal is written to the removal log. An entry directory goes once
// neither part is left, and an instance's directory once it holds no entry.
// An entry with no entry.json and no part is one whose write never finished,
// and goes too.
func (k KeptSet) Expire(ctx context.Context, now time.Time) (KeptExpiry, error) {
	return k.sweep(ctx, now, keptSweep{notice: true, by: KeptByPass})
}

// ClearDue removes every part whose due date has come, without the day's
// notice, under the same checks as Expire.
func (k KeptSet) ClearDue(ctx context.Context, now time.Time) (KeptExpiry, error) {
	return k.sweep(ctx, now, keptSweep{by: KeptByClear})
}

// ClearNamed removes the named entries (instance/name) whole, whatever their
// due dates, under the same checks as Expire. A name the kept set doesn't
// hold is listed in Unknown. confirmed holds the Confirmation of each entry a
// person confirmed removing before its due date: under the lock, before
// anything is removed, every named entry not yet due must match its
// confirmation, or the clear removes nothing and returns *KeptUnconfirmed.
func (k KeptSet) ClearNamed(ctx context.Context, now time.Time, names []string, confirmed map[string]string) (KeptExpiry, error) {
	sel := keptSweep{by: KeptByClear, named: map[string]bool{}, confirmed: confirmed}
	for _, n := range names {
		sel.named[n] = true
	}
	res, err := k.sweep(ctx, now, sel)
	for _, n := range names {
		if sel.named[n] {
			res.Unknown = append(res.Unknown, n)
		}
	}
	return res, err
}

// sweep is Expire and the clears.
func (k KeptSet) sweep(ctx context.Context, now time.Time, sel keptSweep) (KeptExpiry, error) {
	var res KeptExpiry
	if _, err := os.Lstat(k.Dir); errors.Is(err, os.ErrNotExist) {
		return res, nil
	}
	unlock, err := k.lock(ctx)
	if err != nil {
		return res, fmt.Errorf("the kept set's lock couldn't be taken: %w", err)
	}
	defer unlock()
	if sel.named != nil {
		var early []string
		err := k.enumerate(func(v keptVisit) error {
			id := v.instance + "/" + v.name
			if !sel.named[id] {
				return nil
			}
			if e := k.view(v, now); e.Err == "" && e.Early() && sel.confirmed[id] != e.Confirmation() {
				early = append(early, id)
			}
			return nil
		})
		if err != nil {
			return res, err
		}
		if len(early) > 0 {
			return res, &KeptUnconfirmed{Entries: early}
		}
	}
	instDirs := map[string]bool{}
	err = k.enumerate(func(v keptVisit) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		id := v.instance + "/" + v.name
		named := false
		if sel.named != nil {
			if !sel.named[id] {
				return nil
			}
			named = true
			delete(sel.named, id)
		}
		instDirs[v.instance] = true
		instPath := filepath.Join(k.Dir, v.instance)
		entryPath := filepath.Join(instPath, v.name)
		files := hasPart(v.entryFd, keptFilesPart)
		discarded := hasPart(v.entryFd, keptDiscardedPart)
		rec, err := readKeptEntry(v.entryFd)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) && !files && !discarded {
				if err := RemoveTreeAt(v.instFd, instPath, v.name); err == nil {
					res.Entries++
				} else {
					res.Problems = append(res.Problems, id+": "+err.Error())
				}
				return nil
			}
			res.Problems = append(res.Problems, id+": entry.json can't be read, so nothing in it is removed: "+errText(err))
			return nil
		}
		dirty := false
		step := func(present bool, due time.Time, shown *string, part string, recorded []KeptEntryFile) bool {
			if !present || (!named && now.Before(due)) {
				return present
			}
			if !named && parseShown(*shown).IsZero() {
				*shown = now.UTC().Format(time.RFC3339)
				dirty = true
				res.Shown++
				if sel.notice {
					return true
				}
			}
			if sel.notice && now.Sub(parseShown(*shown)) < keptNotice {
				return true
			}
			err := k.keeps(v.instance, rec.Created)
			var bytes int64
			if err == nil {
				bytes, err = checkPart(entryPath, part, recorded)
			}
			if err != nil {
				res.Held = append(res.Held, id+"/"+part+": "+err.Error())
				return true
			}
			if err := RemoveTreeAt(v.entryFd, entryPath, part); err != nil {
				res.Problems = append(res.Problems, id+"/"+part+": "+err.Error())
				return true
			}
			r := KeptRemoval{At: now.UTC(), Entry: id, Part: part, Due: due.UTC(), FirstShownDue: *shown, Bytes: bytes, By: sel.by}
			res.Removed = append(res.Removed, r)
			if err := k.logRemoval(r); err != nil {
				res.Problems = append(res.Problems, id+"/"+part+": removed, but the removal log couldn't be written: "+err.Error())
			}
			return false
		}
		files = step(files, rec.Due, &rec.FirstShownDue, keptFilesPart, rec.Files)
		discarded = step(discarded, rec.discardedDue(), &rec.DiscardedFirstShownDue, keptDiscardedPart, rec.Discarded)
		if !files && !discarded {
			if err := RemoveTreeAt(v.instFd, instPath, v.name); err != nil {
				res.Problems = append(res.Problems, id+": "+err.Error())
				return nil
			}
			res.Entries++
			return nil
		}
		if dirty {
			if err := writeKeptRecord(v.entryFd, keptEntryName, rec); err != nil {
				res.Problems = append(res.Problems, id+": entry.json couldn't be written: "+err.Error())
			}
		}
		return nil
	})
	// An instance's directory that holds nothing goes; rmdir refuses one
	// that still holds anything.
	if storeFd, oerr := k.openStore(false); oerr == nil {
		for inst := range instDirs {
			_ = unix.Unlinkat(storeFd, inst, unix.AT_REMOVEDIR)
		}
		unix.Close(storeFd)
	}
	return res, err
}

// discardedDue is discarded/'s due date: its own, or files/'s for a record
// that carries none.
func (r KeptEntryRecord) discardedDue() time.Time {
	if r.DiscardedDue.IsZero() {
		return r.Due
	}
	return r.DiscardedDue
}

// checkPart checks each file entry.json records for one part of the entry
// at entryPath: opened from the part without following a link, a regular
// file of the caller's with one link, and the recorded SHA-256. It returns
// the files' total size. Any file that can't be checked or doesn't match is
// an error naming it, and the part must stay. So is a part entry.json lists
// no file for, and a part holding anything but a directory that entry.json
// doesn't list: neither can be checked against the record, so neither goes.
func checkPart(entryPath, part string, recorded []KeptEntryFile) (int64, error) {
	if len(recorded) == 0 {
		return 0, errors.New("entry.json lists no file for " + part + "/, so it can't be checked")
	}
	partPath := filepath.Join(entryPath, part)
	base := Base{Instance: partPath, JobDir: filepath.Join(partPath, strings.TrimSuffix(jobPrefix, "/"))}
	var total int64
	listed := make(map[string]bool, len(recorded))
	for _, f := range recorded {
		n, err := verifyNamed(base, f.Path, f.SHA256)
		if err != nil {
			return 0, fmt.Errorf("%s doesn't match entry.json (%s)", f.Path, keptCheckText(err))
		}
		total += n.size()
		n.close()
		listed[keptRel(f.Path)] = true
	}
	held, err := partContents(partPath)
	if err != nil {
		return 0, fmt.Errorf("%s/ couldn't be read to its end, so it can't be checked: %v", part, err)
	}
	for _, rel := range held {
		if !listed[rel] {
			return 0, fmt.Errorf("%s/ holds %s, which entry.json doesn't list", part, rel)
		}
	}
	return total, nil
}

// partContents lists everything under the directory at dir that isn't a
// directory, as slash paths relative to it, opening each directory below it
// relative to its parent without following a link. A link is listed as
// itself, never followed. Anything that can't be read is an error.
func partContents(dir string) ([]string, error) {
	fd, err := retryEINTR(func() (int, error) { return unix.Open(dir, dirOpenFlags, 0) })
	if err != nil {
		return nil, err
	}
	defer unix.Close(fd)
	var out []string
	var walk func(fd int, prefix string) error
	walk = func(fd int, prefix string) error {
		names, err := readDirNames(fd)
		if err != nil {
			return err
		}
		sort.Strings(names)
		for _, name := range names {
			var st unix.Stat_t
			if err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
				return err
			}
			if st.Mode&unix.S_IFMT != unix.S_IFDIR {
				out = append(out, prefix+name)
				continue
			}
			cfd, err := retryEINTR(func() (int, error) { return unix.Openat(fd, name, dirOpenFlags, 0) })
			if err != nil {
				return err
			}
			err = walk(cfd, prefix+name+"/")
			unix.Close(cfd)
			if err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(fd, ""); err != nil {
		return nil, err
	}
	return out, nil
}

// keptCheckText says what a failed check of a kept file found.
func keptCheckText(err error) string {
	var r *namedRefusal
	switch {
	case isNamedMissing(err):
		return "it is missing"
	case errors.Is(err, errNamedChanged):
		return "its SHA-256 differs"
	case errors.Is(err, errNamedNoHash):
		return "entry.json records no SHA-256 for it"
	case errors.As(err, &r):
		return r.what
	}
	return err.Error()
}

// CheckPart checks one part of a listed entry as a removal would, for the
// listing to say whether a removal would keep it. Nil means it would go.
func (k KeptSet) CheckPart(e KeptEntry, part string) error {
	files := e.Files.Files
	if part == keptDiscardedPart {
		files = e.Discarded.Files
	}
	if err := k.keeps(e.Instance, e.Created); err != nil {
		return err
	}
	_, err := checkPart(filepath.Join(k.Dir, e.Instance, e.Name), part, files)
	return err
}

func (k KeptSet) keeps(instance string, created time.Time) error {
	if k.Keeps == nil {
		return nil
	}
	return k.Keeps(instance, created)
}

// logRemoval appends r to the removal log, renaming a log that has reached
// KeptLogRotateSize to its .1 first. It runs under the kept-set lock, so no
// two writers interleave or rotate twice.
func (k KeptSet) logRemoval(r KeptRemoval) error {
	if k.LogPath == "" {
		return nil
	}
	if st, err := os.Lstat(k.LogPath); err == nil && st.Mode().IsRegular() && st.Size() >= KeptLogRotateSize {
		if err := os.Rename(k.LogPath, k.LogPath+".1"); err != nil {
			return err
		}
	}
	line, err := json.Marshal(r)
	if err != nil {
		return err
	}
	fd, err := unix.Open(k.LogPath, unix.O_WRONLY|unix.O_APPEND|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), k.LogPath)
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return errors.New("the removal log isn't a regular file")
	}
	_, err = f.Write(append(line, '\n'))
	return err
}

// FormatBytes renders a size the way the listing does: B, KiB, MiB or GiB.
func FormatBytes(n int64) string {
	const unit = 1024
	switch {
	case n < unit:
		return fmt.Sprintf("%d B", n)
	case n < unit*unit:
		return fmt.Sprintf("%.1f KiB", float64(n)/unit)
	case n < unit*unit*unit:
		return fmt.Sprintf("%.1f MiB", float64(n)/(unit*unit))
	}
	return fmt.Sprintf("%.1f GiB", float64(n)/(unit*unit*unit))
}
