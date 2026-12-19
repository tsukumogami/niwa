package removal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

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
	Due           time.Time       `json:"due"`
	FirstShownDue string          `json:"first_shown_due"`
	Files         []KeptEntryFile `json:"files"`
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
	// entry. Files is what it names.
	Keep  *KeepRecord
	Files []KeepFile
	// Review is the record's review day, zero when it gives none.
	Review time.Time
	// Discarded is the released paths a discard record names, placed under
	// discarded/. The discard issue fills it; the reap leaves it empty.
	Discarded []string
	Now       time.Time
	// Window is the restore window (RestoreWindow).
	Window time.Duration
}

// FilesDue is when an entry's files/ is due: the review day when the keep
// record gives one, else the move time plus the restore window.
func FilesDue(moved, review time.Time, window time.Duration) time.Time {
	if !review.IsZero() {
		return review.UTC()
	}
	return moved.UTC().Add(window)
}

// DiscardedDue is when an entry's discarded/ is due: the move time plus the
// restore window, whatever the keep record says.
func DiscardedDue(moved time.Time, window time.Duration) time.Time {
	return moved.UTC().Add(window)
}

// keptRel is where a named path goes under an entry part: the in-unit
// path, with a "job:" path under a "job:" directory, which no instance path
// can start with.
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
// the entry's directory. It holds the kept-set lock throughout. Every file
// is opened again through the named-file open and its hash checked against
// the record's; the store's size, counted from disk, plus the files' must
// stay within the limit; then the entry is made, entry.json and the
// rewritten keep record written, and each file renamed into it from its
// opened parent, or, across volumes, copied from its descriptor, the copy's
// hash checked and the source deleted last. Any refusal or failure undoes
// what it did and returns a *KeptRefusal with every source in place. A move
// with nothing to move makes no entry and returns "".
func (k KeptSet) Move(ctx context.Context, m KeptMove) (string, error) {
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
			"the kept set holds %s of its %s limit, and the %s the keep record names would pass it, so nothing was moved: raise [session.removal] kept_set_max_gib, or clear entries that are due (niwa list --kept)",
			FormatBytes(size), FormatBytes(limit), FormatBytes(add))}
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

	rec := KeptEntryRecord{Schema: KeptEntrySchema, Instance: m.Instance, Created: m.Created.UTC(), Moved: moved,
		Due: FilesDue(moved, m.Review, m.Window), Files: []KeptEntryFile{}}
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

// MovedPathsBack returns each path in files that is in the unit again after
// its move: a path that resolves, or one refused for anything but a missing
// component. A moved path is expected to be gone.
func MovedPathsBack(base Base, files []KeepFile) []string {
	var back []string
	for _, f := range files {
		if _, err := ResolveRecorded(base, f.Path); err == nil || !errors.Is(err, fs.ErrNotExist) {
			back = append(back, f.Path)
		}
	}
	return back
}

// openKeptSources opens every file m names and checks it, holding each
// open. Any file that can't be taken refuses the whole move, with the files
// named by what is wrong with them.
func openKeptSources(m KeptMove) ([]*keptSource, *KeptRefusal) {
	var srcs []*keptSource
	var order []string
	byEvidence := map[string][]string{}
	fail := func(p string, err error) {
		ev := namedEvidence(err)
		if _, ok := byEvidence[ev]; !ok {
			order = append(order, ev)
		}
		byEvidence[ev] = append(byEvidence[ev], p)
	}
	for _, f := range m.Files {
		n, err := verifyNamed(m.Base, f.Path, f.SHA256)
		if err != nil {
			fail(f.Path, err)
			continue
		}
		srcs = append(srcs, &keptSource{n: n, part: keptFilesPart, sha: strings.ToLower(strings.TrimSpace(f.SHA256)), bytes: n.size(), dstFd: -1})
	}
	for _, p := range m.Discarded {
		n, err := openNamed(m.Base, p)
		if err != nil {
			fail(p, err)
			continue
		}
		sum, _, err := n.hash()
		if err != nil {
			n.close()
			fail(p, &namedRefusal{what: "it can't be read: " + err.Error()})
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
	Files         []KeptEntryFile
}

// KeptEntry is one entry of the kept set as the listing shows it. Every
// string came from a record or a directory name and is shown scrubbed.
type KeptEntry struct {
	Instance string
	// Name is the entry's directory name, the UTC time of its move.
	Name      string
	Dir       string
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
	return fmt.Sprintf("the kept set holds %s, at or past its %s limit: a reaped unit whose keep record names files is kept until there is room (raise [session.removal] kept_set_max_gib, or clear entries that are due)",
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
	e.Moved = rec.Moved
	e.Files.Due, e.Files.Files = rec.Due, rec.Files
	e.Files.IsDue = e.Files.Present && !now.Before(rec.Due)
	e.Files.FirstShownDue = parseShown(rec.FirstShownDue)
	e.Discarded.Due, e.Discarded.Files = rec.DiscardedDue, rec.Discarded
	if e.Discarded.Present && rec.DiscardedDue.IsZero() {
		e.Discarded.Due = rec.Due
	}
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

// KeptExpiry is what one pass's expiry did.
type KeptExpiry struct {
	// Shown counts the parts first shown due on this pass, Removed the
	// parts removed, and Entries the entry directories removed.
	Shown, Removed, Entries int
	// Problems names each entry the expiry couldn't read or remove.
	Problems []string
}

// Expire runs the day's-notice rule over the kept set as of now, holding the
// kept-set lock. For each entry part on disk whose due date has come, the
// first pass that shows it due records the time in entry.json, and the first
// pass at least a day after that removes the part, through the no-follow
// removal from the entry's descriptor. files/ and discarded/ expire apart.
// An entry directory goes once neither part is left, and an instance's
// directory once it holds no entry. An entry with no entry.json and no part
// is one whose write never finished, and goes too. An entry whose
// entry.json can't be read is left in place and named.
func (k KeptSet) Expire(ctx context.Context, now time.Time) (KeptExpiry, error) {
	var res KeptExpiry
	if _, err := os.Lstat(k.Dir); errors.Is(err, os.ErrNotExist) {
		return res, nil
	}
	unlock, err := k.lock(ctx)
	if err != nil {
		return res, fmt.Errorf("the kept set's lock couldn't be taken: %w", err)
	}
	defer unlock()
	instDirs := map[string]bool{}
	err = k.enumerate(func(v keptVisit) error {
		if err := ctx.Err(); err != nil {
			return err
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
					res.Problems = append(res.Problems, v.instance+"/"+v.name+": "+err.Error())
				}
				return nil
			}
			res.Problems = append(res.Problems, v.instance+"/"+v.name+": entry.json can't be read: "+errText(err))
			return nil
		}
		dirty := false
		step := func(present bool, due time.Time, shown *string, part string) bool {
			if !present || now.Before(due) {
				return present
			}
			first := parseShown(*shown)
			if first.IsZero() {
				*shown = now.UTC().Format(time.RFC3339)
				dirty = true
				res.Shown++
				return true
			}
			if now.Sub(first) < keptNotice {
				return true
			}
			if err := RemoveTreeAt(v.entryFd, entryPath, part); err != nil {
				res.Problems = append(res.Problems, v.instance+"/"+v.name+"/"+part+": "+err.Error())
				return true
			}
			res.Removed++
			return false
		}
		files = step(files, rec.Due, &rec.FirstShownDue, keptFilesPart)
		discardedDue := rec.DiscardedDue
		if discardedDue.IsZero() {
			discardedDue = rec.Due
		}
		discarded = step(discarded, discardedDue, &rec.DiscardedFirstShownDue, keptDiscardedPart)
		if !files && !discarded {
			if err := RemoveTreeAt(v.instFd, instPath, v.name); err != nil {
				res.Problems = append(res.Problems, v.instance+"/"+v.name+": "+err.Error())
				return nil
			}
			res.Entries++
			return nil
		}
		if dirty {
			if err := writeKeptRecord(v.entryFd, keptEntryName, rec); err != nil {
				res.Problems = append(res.Problems, v.instance+"/"+v.name+": entry.json couldn't be written: "+err.Error())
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
