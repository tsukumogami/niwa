package removal

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// The discard record: <instance>/.niwa/discard.json, written only by niwa
// discard after a person typed a code at their terminal. It names paths the
// person is done with, and is the one record that turns unique files into
// ones the rule lets go.
//
// The record sits where the unit's agent can write, so it counts only when
// its bytes match the ledger entry niwa saved for them. One that doesn't, or
// that fails any other reader check, is read as absent: it releases nothing
// and keeps nothing. One that names a path through a link, or with "..",
// keeps the unit with that path named, whoever wrote it.
//
// A released file is never deleted by the reap. It goes into the unit's
// kept-set entry under discarded/ before the instance is removed, and a
// caller that makes no such move (Policy.Discards nil) releases nothing.

// DiscardSchema is the discard record's schema name.
const DiscardSchema = "niwa.discard/v1"

// DiscardName is the discard record's name under .niwa.
const DiscardName = "discard.json"

// DiscardRecordPath is the discard record's path relative to the instance.
const DiscardRecordPath = niwaDirName + "/" + DiscardName

// DiscardRecord is discard.json.
type DiscardRecord struct {
	Schema   string        `json:"schema"`
	Instance string        `json:"instance"`
	Paths    []DiscardPath `json:"paths"`
	Patch    *DiscardPatch `json:"patch,omitempty"`
	// Commits are the lost commits (leftover.go) the person is done with. A
	// niwa from before them refuses the whole record, which keeps.
	Commits []DiscardCommit `json:"commits,omitempty"`
}

// DiscardCommit is one discarded commit: the repository's path relative to
// the instance, the commit's full id, who confirmed it and when. It lets go
// that commit alone: niwa discard writes one for every commit it showed.
type DiscardCommit struct {
	Repo      string    `json:"repo"`
	Commit    string    `json:"commit"`
	Owner     string    `json:"owner"`
	WrittenAt time.Time `json:"written_at"`
}

// DiscardPath is one discarded path: a file or a directory, relative to the
// instance or, with a "job:" prefix, to the unit's job directory, with the
// name of the person who confirmed it and when.
type DiscardPath struct {
	Path      string    `json:"path"`
	Owner     string    `json:"owner"`
	WrittenAt time.Time `json:"written_at"`
	// SessionID is the session whose job directory a "job:" path was
	// confirmed for, empty on any other path. A resume can give the unit
	// another session, whose job directory nobody confirmed anything in.
	SessionID string `json:"session_id,omitempty"`
}

// inSession reports whether the path means what it did when it was confirmed
// for a unit whose session is sessionID. Only a "job:" path depends on it.
func (d DiscardPath) inSession(sessionID string) bool {
	return !strings.HasPrefix(d.Path, jobPrefix) || (sessionID != "" && d.SessionID == sessionID)
}

// ofAnotherSession reports whether the path is a "job:" path confirmed for a
// session other than sessionID. It is false when either isn't known, so a
// path niwa can't place still keeps the unit.
func (d DiscardPath) ofAnotherSession(sessionID string) bool {
	return cleanJobPath(d.Path) && d.SessionID != "" && sessionID != "" && d.SessionID != sessionID
}

// DiscardPatch is the patch file given with a discard: a regular file in the
// instance and the SHA-256 it had then.
type DiscardPatch struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// Covers reports whether p, a path as a record writes it, is one of the
// record's paths, sits under one, or is the patch given with them, for a unit
// whose session is sessionID: a "job:" path confirmed for another session
// covers nothing. A path a walk found isn't one: a file in the instance can
// be called "job:x", so ask about it through discardsIn.
func (r *DiscardRecord) Covers(p, sessionID string) bool {
	if r == nil {
		return false
	}
	p = strings.TrimSuffix(p, "/")
	if r.Patch != nil && p == r.Patch.Path {
		return true
	}
	for _, d := range r.Paths {
		if !d.inSession(sessionID) {
			continue
		}
		at := strings.TrimSuffix(d.Path, "/")
		if p == at || strings.HasPrefix(p, at+"/") {
			return true
		}
	}
	return false
}

// DiscardRead is what reading a unit's discard record found.
type DiscardRead struct {
	// Record is the record when it counts: it passed every reader check and
	// matches its ledger entry. Nil otherwise: one that doesn't count reads
	// as absent.
	Record *DiscardRecord
	// Reason says why a record that is there doesn't count. No verdict
	// carries it, since an absent record releases and keeps nothing; it is
	// here for tests and debugging.
	Reason string
	// BadPaths are the paths of a record that decodes but names one
	// ResolveRecorded refuses for anything but a missing file. The unit
	// keeps for each.
	BadPaths []DiscardBadPath
}

// DiscardBadPath is a path in a discard record that was refused, and why.
type DiscardBadPath struct {
	Path string
	Err  error
}

// DiscardPolicy is what the rule needs to release discarded paths. Only a
// caller that moves them into the kept set before it removes anything sets
// it.
type DiscardPolicy struct {
	// Ledger vouches for the record.
	Ledger LedgerStore
	// PatchHeld reports whether the workspace's kept set already holds the
	// unit's patch: moved there by an earlier pass whose removal didn't
	// finish. Nil holds none, and a missing patch keeps the unit.
	PatchHeld func(u Unit, patch DiscardPatch) bool
}

// DiscardRelease is what a verdict released on the unit's discard record.
type DiscardRelease struct {
	// Record is the record that counted, nil when none did.
	Record *DiscardRecord
	// Files are the regular files to move under discarded/, in path order:
	// every unique file the record covers, every file it names exactly, and
	// its patch.
	Files []string
	// Deleted are the tracked files the record covers that are already gone
	// from their work tree. There is nothing to move: their content is in
	// the repository.
	Deleted []string
	// dirs are the directories released whole. Their files are in Files.
	dirs []string
}

// covers reports whether the rule released what a git status entry names in
// the instance at instancePath, as it is there now: a file the move takes, a
// deletion that is still one, or an untracked directory git lists as one
// entry that holds nothing but files the move takes. A path in the instance
// that starts with "job:" was never released: the release's "job:x" is the
// job directory's x.
func (d DiscardRelease) covers(instancePath, p string) bool {
	p = strings.TrimSuffix(p, "/")
	if strings.HasPrefix(p, jobPrefix) {
		return false
	}
	if slices.Contains(d.Files, p) {
		return true
	}
	at := filepath.Join(instancePath, filepath.FromSlash(p))
	if slices.Contains(d.Deleted, p) {
		_, err := os.Lstat(at)
		return errors.Is(err, fs.ErrNotExist)
	}
	if !slices.Contains(d.dirs, p) {
		return false
	}
	err := filepath.WalkDir(at, func(f string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(at, f)
		if err != nil {
			return err
		}
		if !slices.Contains(d.Files, path.Join(p, filepath.ToSlash(rel))) {
			return errors.New("not released")
		}
		return nil
	})
	return err == nil
}

// undiscarded returns the entries of status, git status's "<kind> <path>"
// lines in the worktree at rel of the instance at instancePath, that the
// rule didn't release. Only a change in the work tree alone and an untracked
// path are ever released, so an entry of another kind, a file staged since
// the rule's read among them, always stays.
func (d DiscardRelease) undiscarded(instancePath, rel string, status []string) []string {
	if d.Record == nil {
		return status
	}
	var out []string
	for _, key := range status {
		kind, p, _ := strings.Cut(key, " ")
		if (kind == "changed" || kind == "untracked") && d.covers(instancePath, path.Join(filepath.ToSlash(rel), p)) {
			continue
		}
		out = append(out, key)
	}
	return out
}

// ReadDiscard reads the instance's discard record through the shared reader:
// opened without following a link, a regular file the user owns, at most 64
// KiB, decoded strictly with DiscardSchema, naming this instance, every path
// resolved with ResolveRecorded, and its bytes matched with the ledger
// entry.
func ReadDiscard(ledger LedgerStore, base Base) DiscardRead {
	d := openNiwaDir(base.Instance)
	defer d.close()
	return readDiscardAt(&d, base, &ledger)
}

// readDiscardAt is ReadDiscard relative to the .niwa the caller opened. With
// no ledger nothing vouches for the record, so it never counts; its paths
// are checked all the same, except that a job: path with no job directory to
// look in keeps nothing: the caller, destroy or cleanup, judges the session's
// directory itself and may have none to give.
func readDiscardAt(d *niwaDir, base Base, ledger *LedgerStore) DiscardRead {
	if ledger == nil && base.JobDir == "" {
		base.JobDirGone = true
	}
	if d.absent || d.usable() != nil {
		// A .niwa the rule can't use keeps through the records check.
		return DiscardRead{}
	}
	present, err := d.present(DiscardName)
	if !present {
		return DiscardRead{}
	}
	var out DiscardRead
	if err != nil {
		out.Reason = errText(err)
		return out
	}
	b, err := d.read(DiscardName, maxRecordBytes)
	if err != nil {
		out.Reason = errText(err)
		return out
	}
	var r DiscardRecord
	if err := decodeRecord(b, DiscardSchema, &r); err != nil {
		out.Reason = err.Error()
		return out
	}
	paths := make([]string, 0, len(r.Paths)+1)
	for _, p := range r.Paths {
		// Another session's path isn't looked for in this one's directory.
		if !p.ofAnotherSession(base.SessionID) {
			paths = append(paths, p.Path)
		}
	}
	if r.Patch != nil {
		paths = append(paths, r.Patch.Path)
	}
	// An earlier niwa could record its own file under another spelling.
	var refused error
	for _, p := range paths {
		_, err := ResolveRecorded(base, p)
		switch {
		case err == nil:
			if refused == nil {
				refused = CheckRecordedPath(base, p)
			}
		case !errors.Is(err, fs.ErrNotExist) && !jobDirGone(base, p):
			out.BadPaths = append(out.BadPaths, DiscardBadPath{Path: p, Err: err})
		}
	}
	if len(out.BadPaths) > 0 {
		out.Reason = "it names a path that could not be read"
		return out
	}
	if err := r.check(filepath.Base(base.Instance)); err != nil {
		out.Reason = err.Error()
		return out
	}
	if refused != nil {
		out.Reason = refused.Error()
		return out
	}
	if ledger == nil {
		out.Reason = ReasonNotWrittenByNiwa
		return out
	}
	if _, err := ledger.Verify(base.Instance, DiscardName, b); err != nil {
		out.Reason = ReasonNotWrittenByNiwa
		return out
	}
	out.Record = &r
	return out
}

// jobDirGone reports whether p names a file in a job directory that no
// longer exists, as after the session was deleted: the file is gone with it,
// like any other missing path. An empty JobDir alone doesn't say so, since
// niwa may not have been able to look. A path that isn't clean is never gone.
func jobDirGone(base Base, p string) bool {
	if !cleanJobPath(p) {
		return false
	}
	if base.JobDir == "" {
		return base.JobDirGone
	}
	_, err := os.Lstat(base.JobDir)
	return errors.Is(err, fs.ErrNotExist)
}

// cleanJobPath reports whether p is a "job:" path ResolveRecorded would look
// for, rather than refuse for how it is written.
func cleanJobPath(p string) bool {
	rel, ok := strings.CutPrefix(p, jobPrefix)
	rel = strings.TrimSuffix(rel, "/")
	return ok && rel != "." && fs.ValidPath(rel) && !strings.ContainsAny(rel, "\x00\\")
}

// check refuses a decoded record niwa wouldn't have written for the instance
// named name.
func (r *DiscardRecord) check(name string) error {
	if r.Instance != name {
		return errors.New("it names another instance")
	}
	if len(r.Paths) == 0 && len(r.Commits) == 0 {
		return errors.New("it names no path and no commit")
	}
	for _, c := range r.Commits {
		if c.WrittenAt.IsZero() {
			return errors.New("a commit carries no written_at")
		}
		if !isObjectID(c.Commit) || !fs.ValidPath(c.Repo) {
			return errors.New("a commit doesn't name a repository and a full commit id")
		}
	}
	for _, p := range r.Paths {
		if p.WrittenAt.IsZero() {
			return errors.New("a path carries no written_at")
		}
		if p.SessionID == "" && strings.HasPrefix(p.Path, jobPrefix) {
			return errors.New("a job: path carries no session_id")
		}
		if err := CheckDiscardPath(p.Path); err != nil {
			return err
		}
	}
	if r.Patch != nil {
		if strings.HasPrefix(r.Patch.Path, jobPrefix) {
			return errors.New("its patch is not in the instance")
		}
		if sum, err := hex.DecodeString(r.Patch.SHA256); err != nil || len(sum) != 32 {
			return errors.New("its patch carries no SHA-256")
		}
		return CheckDiscardPath(r.Patch.Path)
	}
	return nil
}

// ownFileError refuses a path no record may name: a removal, or the next one
// after it stops, still needs the file where it is.
type ownFileError struct{ path, what string }

func (e *ownFileError) Error() string { return fmt.Sprintf("%q is %s", e.path, e.what) }

// CheckDiscardPath refuses a path no discard may name whatever is there: a
// git directory or anything in one, and the files niwa and Claude Code keep
// for the unit, which a removal still reads. Letter case makes no difference.
// It doesn't look at the disk: CheckRecordedPath does.
func CheckDiscardPath(p string) error {
	rel, isJob := strings.CutPrefix(strings.TrimSuffix(p, "/"), jobPrefix)
	// Every name below is in lower case. Upper-casing first also folds a
	// letter like the long s, which has no lower case of its own.
	rel = strings.ToLower(strings.ToUpper(rel))
	for _, part := range strings.Split(rel, "/") {
		if isGitEntry(part) {
			return &ownFileError{p, "in a git directory"}
		}
	}
	top, rest, _ := strings.Cut(rel, "/")
	if isJob {
		if rest == "" && jobGenerated[top] {
			return &ownFileError{p, "Claude Code's own file"}
		}
		return nil
	}
	if top != niwaDirName {
		return nil
	}
	name, _, _ := strings.Cut(rest, "/")
	if name == "" || name == keepName || name == pidsDirName || niwaGeneratedName(name) || dispatchCapture(name) {
		return &ownFileError{p, "niwa's own"}
	}
	return nil
}

// CheckRecordedPath refuses what ResolveRecorded and CheckDiscardPath
// refuse, p's other spellings included. A file system can open one file by
// many names: in another letter case, or with one character standing for two.
// So the names checked are the ones the directories list, not the ones p is
// written with.
func CheckRecordedPath(base Base, p string) error {
	if _, err := ResolveRecorded(base, p); err != nil {
		return err
	}
	return dirNames{}.check(base, p)
}

// checkMovable says why the kept-set move may not take the file a record
// names at p: its text is checked first, whatever is there (check runs the
// same check again, as CheckRecordedPath needs it on its own). A path that
// isn't there is judged by that alone, so a file an earlier pass already
// moved is refused only when its name is. A path ResolveRecorded refuses for
// another reason passes: the named-file open refuses it too, and says what is
// there.
func (d dirNames) checkMovable(base Base, p string) error {
	if err := CheckDiscardPath(p); err != nil {
		return err
	}
	if _, err := ResolveRecorded(base, p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err := d.check(base, p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// dirNames holds the entries of each directory a run of checks has listed,
// by name, so a record naming many files in one directory lists it once.
type dirNames map[string]map[string]os.DirEntry

// check is CheckRecordedPath's, for a path ResolveRecorded takes or finds
// missing: p's text first, then the names the disk has for it.
func (d dirNames) check(base Base, p string) error {
	if err := CheckDiscardPath(p); err != nil {
		return err
	}
	dir, prefix := base.Instance, ""
	rel, isJob := strings.CutPrefix(strings.TrimSuffix(p, "/"), jobPrefix)
	if isJob {
		dir, prefix = base.JobDir, jobPrefix
	}
	parts := strings.Split(rel, "/")
	for i, part := range parts {
		listed, err := d.listed(dir, part)
		if err != nil {
			return fmt.Errorf("%q: %w", p, err)
		}
		parts[i], dir = listed, filepath.Join(dir, part)
	}
	if err := CheckDiscardPath(prefix + strings.Join(parts, "/")); err != nil {
		return fmt.Errorf("%q names another path on disk: %w", p, err)
	}
	return nil
}

// listed opens nothing: it finds which entry of dir a file system reaches
// through name, and returns that entry's name as dir lists it. A name that
// reaches nothing gives an error that wraps fs.ErrNotExist.
func (d dirNames) listed(dir, name string) (string, error) {
	entries, ok := d[dir]
	if !ok {
		list, err := os.ReadDir(dir)
		if err != nil {
			var pe *fs.PathError
			if errors.As(err, &pe) {
				err = pe.Err
			}
			return "", fmt.Errorf("the directory holding %q can't be listed: %w", name, err)
		}
		entries = make(map[string]os.DirEntry, len(list))
		for _, e := range list {
			entries[e.Name()] = e
		}
		d[dir] = entries
	}
	if _, ok := entries[name]; ok {
		return name, nil
	}
	at, err := os.Lstat(filepath.Join(dir, name))
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && os.SameFile(info, at) {
			return e.Name(), nil
		}
	}
	return "", fmt.Errorf("its directory doesn't list %q", name)
}

// NewDiscardPaths adds paths, confirmed by owner at at for a unit whose
// session is sessionID, to the ones have holds. A path already there takes
// the newer name and time; a "job:" path is already there only for the same
// session.
func NewDiscardPaths(have []DiscardPath, paths []string, sessionID, owner string, at time.Time) []DiscardPath {
	out := append([]DiscardPath(nil), have...)
	for _, p := range paths {
		entry := DiscardPath{Path: p, Owner: owner, WrittenAt: at.UTC()}
		if strings.HasPrefix(p, jobPrefix) {
			entry.SessionID = sessionID
		}
		found := false
		for i := range out {
			if out[i].Path == p && out[i].SessionID == entry.SessionID {
				out[i], found = entry, true
				break
			}
		}
		if !found {
			out = append(out, entry)
		}
	}
	return out
}

// WriteDiscard writes r to the instance's .niwa/discard.json through the
// ledger, so its entry is saved before the record is in place. A record its
// own reader wouldn't take is refused before anything is written. The caller
// holds the instance's lock.
func WriteDiscard(ledger LedgerStore, instancePath string, r DiscardRecord, at time.Time) error {
	b, err := r.encode(instancePath)
	if err != nil {
		return err
	}
	return ledger.WriteRecord(instancePath, DiscardName, b, WriterDiscard, at)
}

// CheckDiscard is the error WriteDiscard would refuse r with, for a caller
// that asks a person first.
func CheckDiscard(instancePath string, r DiscardRecord) error {
	_, err := r.encode(instancePath)
	return err
}

func (r DiscardRecord) encode(instancePath string) ([]byte, error) {
	r.Schema, r.Instance = DiscardSchema, filepath.Base(instancePath)
	if err := r.check(r.Instance); err != nil {
		return nil, fmt.Errorf("the discard record: %w", err)
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return nil, err
	}
	b = append(b, '\n')
	if int64(len(b)) > maxRecordBytes {
		instead := "name a directory instead of its files"
		if len(r.Commits) > len(r.Paths) {
			instead = "push the commits to a remote instead"
		}
		return nil, fmt.Errorf("the discard record would be %s, over the %s niwa reads back; %s",
			FormatBytes(int64(len(b))), FormatBytes(maxRecordBytes), instead)
	}
	return b, nil
}

// AddDiscardCommit adds commit, in the repository at repo, to have. One
// already there takes the newer name and time.
func AddDiscardCommit(have []DiscardCommit, repo, commit, owner string, at time.Time) []DiscardCommit {
	out := slices.DeleteFunc(slices.Clone(have), func(c DiscardCommit) bool { return c.Repo == repo && c.Commit == commit })
	return append(out, DiscardCommit{Repo: repo, Commit: commit, Owner: owner, WrittenAt: at.UTC()})
}

// commitsIn are the commits the record names in the repository at repo, a
// slash-separated path relative to the instance.
func (r *discardReleaser) commitsIn(repo string) []string {
	if r == nil {
		return nil
	}
	var out []string
	for _, c := range r.rec.Commits {
		if c.Repo == repo {
			out = append(out, c.Commit)
		}
	}
	return out
}

// DiscardFile is one file a discard path covers on disk.
type DiscardFile struct {
	Path  string
	Bytes int64
}

// ListDiscard returns what is at p: the file itself, or every file under the
// directory, in path order, links and special files included with their own
// size. It follows no link and doesn't look inside a git directory.
func ListDiscard(base Base, p string) ([]DiscardFile, error) {
	resolved, err := ResolveRecorded(base, p)
	if err != nil {
		return nil, err
	}
	p = strings.TrimSuffix(p, "/")
	var out []DiscardFile
	err = filepath.WalkDir(resolved, func(at string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if isGitEntry(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(resolved, at)
		if err != nil {
			return err
		}
		name := p
		if rel != "." {
			name += "/" + filepath.ToSlash(rel)
		}
		out = append(out, DiscardFile{Path: name, Bytes: info.Size()})
		return nil
	})
	return out, err
}

// HashDiscardPatch opens the patch at p in the instance through the
// named-file open, so anything but a regular file with one link is refused,
// and returns its SHA-256 and size.
func HashDiscardPatch(instance, p string) (string, int64, error) {
	if strings.HasPrefix(p, jobPrefix) {
		return "", 0, fmt.Errorf("%q: the patch must be a file in the instance", p)
	}
	base := Base{Instance: instance}
	if _, err := ResolveRecorded(base, p); err != nil {
		return "", 0, err
	}
	n, err := openNamed(base, p)
	if err != nil {
		return "", 0, fmt.Errorf("%q: %w", p, err)
	}
	defer n.close()
	sum, size, err := n.hash()
	if err != nil {
		return "", 0, fmt.Errorf("%q: %w", p, err)
	}
	return sum, size, nil
}

// discardReleaser keeps what the checks released on a unit's discard record.
// The checks ask it through inInstance and inJobDir, by where they found a
// path. The repository reads run a few at a time, so it is safe for
// concurrent use. A nil one releases nothing.
type discardReleaser struct {
	base Base
	rec  *DiscardRecord

	mu      sync.Mutex
	files   map[string]bool
	deleted map[string]bool
	dirs    map[string]bool
	// variantDirs caches holdsGitVariant's answer for each directory.
	variantDirs map[string]bool
}

// discardRead is the evaluation's one read of the discard record, made on
// first use.
func (s *evalState) discardRead(u Unit, p Policy) *DiscardRead {
	if s.discard == nil {
		base := Base{Instance: u.InstancePath, JobDir: u.JobDir, JobDirGone: u.JobDirGone, SessionID: u.SessionID}
		var ledger *LedgerStore
		if p.Discards != nil {
			ledger = &p.Discards.Ledger
		}
		r := readDiscardAt(&s.niwa, base, ledger)
		s.discard = &r
		if r.Record != nil {
			s.releaser = &discardReleaser{base: base, rec: r.Record,
				files: map[string]bool{}, deleted: map[string]bool{}, dirs: map[string]bool{}, variantDirs: map[string]bool{}}
		}
	}
	return s.discard
}

// discards returns the evaluation's releaser, nil when no discard record
// counts.
func (s *evalState) discards(u Unit, p Policy) *discardReleaser {
	s.discardRead(u, p)
	return s.releaser
}

// movable reports whether the move could take the file at p.
func (r *discardReleaser) movable(p string) bool {
	n, err := openNamed(r.base, p)
	if err != nil {
		return false
	}
	n.close()
	return true
}

func (r *discardReleaser) add(set map[string]bool, paths ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range paths {
		set[p] = true
	}
}

// discardsIn releases the paths the record covers among those found in one
// place: the instance, or the unit's job directory. Its paths are the rule's
// names: relative to the instance, or "job:"-prefixed in the job directory.
// A file in the instance can be called "job:x", and the record's "job:x" is
// the job directory's x, not that file, so a path is never asked about by its
// text alone. The zero value releases nothing.
type discardsIn struct {
	r      *discardReleaser
	jobDir bool
}

// inInstance releases paths found in the instance. One that starts with
// "job:" is never covered: the record has no way to name it.
func (r *discardReleaser) inInstance() discardsIn { return discardsIn{r: r} }

// inJobDir releases paths found in the unit's job directory.
func (r *discardReleaser) inJobDir() discardsIn { return discardsIn{r: r, jobDir: true} }

// covers reports whether the record covers the path found here as p.
func (in discardsIn) covers(p string) bool {
	return in.r != nil && strings.HasPrefix(p, jobPrefix) == in.jobDir && in.r.rec.Covers(p, in.r.base.SessionID)
}

// loose releases the unique file or directory at p.
func (in discardsIn) loose(p string, isDir bool) bool {
	if isDir {
		return in.dir(p)
	}
	return in.file(p)
}

// file releases the unique file at p when the record covers it and the move
// can take it. Anything else there (a link, a file with a second link, a
// device) stays unique.
func (in discardsIn) file(p string) bool {
	if !in.covers(p) || in.r.besideGitVariant(p) || !in.r.movable(p) {
		return false
	}
	in.r.add(in.r.files, p)
	return true
}

// besideGitVariant reports whether p is a .git entry in another letter case,
// or a directory on the way to it holds one (gitentry.go). Such a path is
// never released: with .git there the walk would judge the directory as a
// repository of its own, and git, which on Linux doesn't see the variant,
// lists the files under it one by one. A directory that can't be listed
// counts as holding one. Only p's ancestors are listed here: when p is a
// directory, what is inside it is checked by dir()'s own walk.
func (r *discardReleaser) besideGitVariant(p string) bool {
	// A job path keeps its prefix on every ancestor, so each one resolves
	// to the job directory as the recorded path did; the prefix itself is
	// not a directory to list.
	rel, isJob := strings.CutPrefix(p, jobPrefix)
	prefix := ""
	if isJob {
		prefix = jobPrefix
	}
	parts := strings.Split(rel, "/")
	if gitEntryOf(parts[len(parts)-1]) == gitEntryVariant {
		return true
	}
	for i := 1; i < len(parts); i++ {
		if r.holdsGitVariant(prefix + strings.Join(parts[:i], "/")) {
			return true
		}
	}
	return false
}

// holdsGitVariant reports whether the directory at dir, a rule's name, holds
// a .git entry in another letter case by its listing, or can't be listed.
func (r *discardReleaser) holdsGitVariant(dir string) bool {
	r.mu.Lock()
	held, ok := r.variantDirs[dir]
	r.mu.Unlock()
	if ok {
		return held
	}
	held = true
	if at, err := ResolveRecorded(r.base, dir); err == nil {
		if entries, err := os.ReadDir(at); err == nil {
			held = slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return gitEntryOf(e.Name()) == gitEntryVariant })
		}
	}
	r.mu.Lock()
	r.variantDirs[dir] = held
	r.mu.Unlock()
	return held
}

// dir releases the unique directory at p, whole or not at all: the record
// covers the directory itself, and everything in it is a directory or a file
// the move can take. One holding a git directory stays unique.
func (in discardsIn) dir(p string) bool {
	p = strings.TrimSuffix(p, "/")
	if !in.covers(p) || in.r.besideGitVariant(p) {
		return false
	}
	r := in.r
	root, err := ResolveRecorded(r.base, p)
	if err != nil {
		return false
	}
	var files []string
	err = filepath.WalkDir(root, func(at string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if isGitEntry(d.Name()) {
			return errors.New("a git directory")
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, at)
		if err != nil {
			return err
		}
		name := path.Join(p, filepath.ToSlash(rel))
		if !r.movable(name) {
			return errors.New("not a file the move can take")
		}
		files = append(files, name)
		return nil
	})
	if err != nil {
		return false
	}
	r.add(r.files, files...)
	r.add(r.dirs, p)
	return true
}

// tracked releases a modified tracked file when the change is only in the
// work tree. A staged change stays unique: the move takes the file, not the
// version in the index. A deletion has nothing to move and loses nothing the
// repository doesn't hold; it is also how a file an earlier pass moved reads
// when that pass's removal didn't finish.
func (in discardsIn) tracked(p string, en statusEntry) bool {
	if en.Kind != "changed" || !in.covers(p) {
		return false
	}
	switch en.XY {
	case ".M":
		return in.file(p)
	case ".D":
		if _, err := ResolveRecorded(in.r.base, p); !errors.Is(err, fs.ErrNotExist) {
			return false
		}
		in.r.add(in.r.deleted, p)
		return true
	}
	return false
}

// release is what the evaluation released, for the verdict.
func (r *discardReleaser) release() DiscardRelease {
	if r == nil {
		return DiscardRelease{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return DiscardRelease{Record: r.rec, Files: sortedSet(r.files), Deleted: sortedSet(r.deleted), dirs: sortedSet(r.dirs)}
}

func sortedSet(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// discardRecordChecks are the records check's keeps for the discard record:
// each path it names that ResolveRecorded refuses for any reason but a
// missing file keeps the unit, with the path named.
func discardRecordChecks(d *DiscardRead) []Check {
	var keeps []Check
	for _, b := range d.BadPaths {
		keeps = append(keeps, Check{Paths: []string{b.Path}, Class: KeepCouldNotCheck,
			Evidence: "discard record could not be read: " + b.Err.Error()})
	}
	return keeps
}

// checkDiscardedFiles judges what a discard record that counts names
// exactly. A file it names is moved whatever class the rule gave it, since
// the person was told it would be; one the move can't take keeps the unit.
// The patch must still have the hash recorded for it, or be in the kept set
// already. A path that is gone or is a directory is nothing here: what is
// under a directory was released file by file. A file the keep record names
// too goes with the keep record's.
func checkDiscardedFiles(u Unit, p Policy, s *evalState) []Check {
	r := s.discards(u, p)
	if r == nil {
		return nil
	}
	// Both records write their paths the same way, so one's path is looked up
	// in the other as it stands.
	kept := s.namedFiles(u)
	var keeps []Check
	keep := func(path, evidence string) {
		keeps = append(keeps, Check{Paths: []string{path}, Class: KeepHeld, Evidence: evidence + ": " + path})
	}
	if patch := r.rec.Patch; patch != nil && !kept[patch.Path] {
		n, err := verifyNamed(r.base, patch.Path, patch.SHA256)
		switch {
		case err == nil:
			n.close()
			r.add(r.files, patch.Path)
		case isNamedMissing(err) && p.Discards.PatchHeld != nil && p.Discards.PatchHeld(u, *patch):
		default:
			keep(patch.Path, namedEvidence(byDiscardPatch, err))
		}
	}
	for _, d := range r.rec.Paths {
		at := strings.TrimSuffix(d.Path, "/")
		if !d.inSession(r.base.SessionID) || kept[at] || (r.rec.Patch != nil && at == r.rec.Patch.Path) {
			continue
		}
		resolved, err := ResolveRecorded(r.base, at)
		if err != nil {
			continue
		}
		if info, err := os.Lstat(resolved); err != nil || info.IsDir() {
			continue
		}
		n, err := openNamed(r.base, at)
		switch {
		case err == nil:
			n.close()
			r.add(r.files, at)
		case isNamedMissing(err):
		default:
			keep(at, namedEvidence(byDiscardRecord, err))
		}
	}
	return keeps
}
