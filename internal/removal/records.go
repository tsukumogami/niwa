package removal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Every file the rule reads under a unit goes through one reader: opened
// without following a link and without blocking on a FIFO, checked on its
// descriptor to be a regular file owned by the current user and no larger
// than its cap, and read no further than the cap. Anything else in a
// record's place is refused, and a refused record keeps the unit.

// currentUID is the user every file the rule reads must belong to. A
// variable so a test can make a file another owner's without root.
var currentUID = os.Getuid

// The caps on the records the rule reads.
const (
	// maxRecordBytes bounds a small record: the mark, discard.json,
	// pids/*.json and unit.json.
	maxRecordBytes = 64 << 10
	// maxKeepBytes bounds keep.json, which carries a handoff brief.
	maxKeepBytes = 1 << 20
	// maxCacheTagBytes bounds the read of a CACHEDIR.TAG.
	maxCacheTagBytes = 4096
)

// readOpenFlags opens a record for reading: never through a link at its
// last component, never waiting on a FIFO or a device.
const readOpenFlags = unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC

// dirOpenFlags opens a directory the rule reads records relative to.
const dirOpenFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC

// readCapped reads the file at path through the shared reader.
func readCapped(path string, max int64) ([]byte, error) {
	fd, err := retryEINTR(func() (int, error) { return unix.Open(path, readOpenFlags, 0) })
	if err != nil {
		return nil, openError(filepath.Base(path), err)
	}
	return readFD(fd, filepath.Base(path), max)
}

// ReadGitFileTarget reads the git pointer file at path, a .git file or a
// linked worktree's gitdir file, as the walk reads one: through the shared
// reader (never through a link at its last component, never waiting on a
// FIFO or a device, only a regular file the user owns, at most
// maxGitFileBytes), as one line that starts with prefix. It returns the path
// that line names, resolved as text against the file's directory when it is
// relative. Nothing the path names is checked or followed.
func ReadGitFileTarget(path, prefix string) (string, error) {
	b, err := readCapped(path, maxGitFileBytes)
	if err != nil {
		return "", err
	}
	line, ok := oneLine(b)
	target, ok2 := strings.CutPrefix(line, prefix)
	if !ok || !ok2 || target == "" {
		return "", fmt.Errorf("%s is not a git file", filepath.Base(path))
	}
	return resolveFrom(filepath.Dir(path), target), nil
}

// readCappedAt reads the file name, relative to the directory open at
// dirfd, through the shared reader.
func readCappedAt(dirfd int, name string, max int64) ([]byte, error) {
	fd, err := retryEINTR(func() (int, error) { return unix.Openat(dirfd, name, readOpenFlags, 0) })
	if err != nil {
		return nil, openError(filepath.Base(name), err)
	}
	return readFD(fd, filepath.Base(name), max)
}

// findingError is a read refusal that is itself something found: a link, a
// file of another owner, a file that isn't a regular one, one over its cap,
// or a path that changed while it was opened. A read that failed (an open,
// stat or read that returned an error) is not one.
type findingError struct{ msg string }

func (e *findingError) Error() string { return e.msg }

func findingf(format string, args ...any) error {
	return &findingError{msg: fmt.Sprintf(format, args...)}
}

// isFinding reports whether err says something was found, as opposed to a
// read that couldn't be made.
func isFinding(err error) bool {
	var f *findingError
	return errors.As(err, &f)
}

// readClass is the class of a keep made from a failed read: held when the
// error names something found, could-not-check when the read itself failed.
func readClass(err error) KeepClass {
	if isFinding(err) {
		return KeepHeld
	}
	return KeepCouldNotCheck
}

// openError names why a record couldn't be opened. O_NOFOLLOW fails with
// ELOOP on a link, which is named as one.
func openError(label string, err error) error {
	if errors.Is(err, unix.ELOOP) {
		return findingf("%s is a symlink", label)
	}
	return &fs.PathError{Op: "open", Path: label, Err: err}
}

// readFD checks the open file fd and reads at most max bytes of it, then
// closes it. label names the file in errors.
func readFD(fd int, label string, max int64) ([]byte, error) {
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return nil, &fs.PathError{Op: "fstat", Path: label, Err: err}
	}
	if err := ownedRegular(label, &st); err != nil {
		return nil, err
	}
	if st.Size > max {
		return nil, findingf("%s is larger than %d bytes", label, max)
	}
	var out bytes.Buffer
	buf := make([]byte, 32<<10)
	for {
		n, err := unix.Read(fd, buf)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return nil, &fs.PathError{Op: "read", Path: label, Err: err}
		}
		if n == 0 {
			break
		}
		out.Write(buf[:n])
		if int64(out.Len()) > max {
			return nil, findingf("%s is larger than %d bytes", label, max)
		}
	}
	return out.Bytes(), nil
}

// ownedRegular refuses anything but a regular file owned by the current
// user.
func ownedRegular(label string, st *unix.Stat_t) error {
	if uint32(st.Mode)&unix.S_IFMT != unix.S_IFREG {
		return findingf("%s is not a regular file", label)
	}
	if int64(st.Uid) != int64(currentUID()) {
		return findingf("%s is not owned by the current user", label)
	}
	return nil
}

// ownedDir refuses anything but a directory owned by the current user, and
// names a link as one.
func ownedDir(label string, st *unix.Stat_t) error {
	switch uint32(st.Mode) & unix.S_IFMT {
	case unix.S_IFDIR:
	case unix.S_IFLNK:
		return findingf("%s is a symlink", label)
	default:
		return findingf("%s is not a directory", label)
	}
	if int64(st.Uid) != int64(currentUID()) {
		return findingf("%s is not owned by the current user", label)
	}
	return nil
}

// sameFile reports whether two stats name the same file.
func sameFile(a, b *unix.Stat_t) bool {
	return uint64(a.Dev) == uint64(b.Dev) && uint64(a.Ino) == uint64(b.Ino)
}

func retryEINTR(open func() (int, error)) (int, error) {
	for {
		fd, err := open()
		if !errors.Is(err, unix.EINTR) {
			return fd, err
		}
	}
}

// niwaDirName is the instance's own record directory.
const niwaDirName = ".niwa"

// errNiwaNotOpen is what a niwaDir that was never opened answers.
var errNiwaNotOpen = errors.New(".niwa was not opened")

// niwaDir is an instance's .niwa directory, held open so every read the
// rule makes under it is made relative to the directory it checked and not
// to whatever the path names by the time of the read.
type niwaDir struct {
	fd     int
	opened bool
	// absent is true when the instance has no .niwa at all.
	absent bool
	// err is why .niwa can't be used: it is a link, not a directory,
	// another user's, or changed between the check and the open.
	err error
}

// openNiwaDir checks <instance>/.niwa with Lstat as a real directory owned
// by the user, opens it with O_DIRECTORY|O_NOFOLLOW, and checks the
// descriptor names the directory the Lstat saw.
func openNiwaDir(instance string) niwaDir {
	p := filepath.Join(instance, niwaDirName)
	var lst unix.Stat_t
	if err := unix.Lstat(p, &lst); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return niwaDir{absent: true}
		}
		return niwaDir{err: fmt.Errorf("%s: %v", niwaDirName, err)}
	}
	if err := ownedDir(niwaDirName, &lst); err != nil {
		return niwaDir{err: err}
	}
	fd, err := retryEINTR(func() (int, error) { return unix.Open(p, dirOpenFlags, 0) })
	if err != nil {
		return niwaDir{err: openError(niwaDirName, err)}
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return niwaDir{err: &fs.PathError{Op: "fstat", Path: niwaDirName, Err: err}}
	}
	if !sameFile(&lst, &st) {
		unix.Close(fd)
		return niwaDir{err: findingf("%s changed while it was opened", niwaDirName)}
	}
	return niwaDir{fd: fd, opened: true}
}

// usable is nil when reads can be made under the directory, and otherwise
// why they can't.
func (d *niwaDir) usable() error {
	switch {
	case d.err != nil:
		return d.err
	case d.absent:
		return fmt.Errorf("%s: %w", niwaDirName, fs.ErrNotExist)
	case !d.opened:
		return errNiwaNotOpen
	}
	return nil
}

// read reads the record name under .niwa through the shared reader.
func (d *niwaDir) read(name string, max int64) ([]byte, error) {
	if err := d.usable(); err != nil {
		return nil, err
	}
	return readCappedAt(d.fd, name, max)
}

// present reports whether anything is at name under .niwa, without
// following a link. An error means the rule can't tell, and comes with
// present true.
func (d *niwaDir) present(name string) (bool, error) {
	if err := d.usable(); err != nil {
		return true, err
	}
	var st unix.Stat_t
	err := unix.Fstatat(d.fd, name, &st, unix.AT_SYMLINK_NOFOLLOW)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	}
	return true, &fs.PathError{Op: "stat", Path: name, Err: err}
}

// checkDir checks name under .niwa, when it exists, is a real directory
// owned by the user, and that opening it without following a link reaches
// the directory the check saw. A name that doesn't exist passes. Nothing
// under the directory is read.
func (d *niwaDir) checkDir(name string) error {
	if err := d.usable(); err != nil {
		return err
	}
	label := niwaDirName + "/" + name
	var lst unix.Stat_t
	if err := unix.Fstatat(d.fd, name, &lst, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("%s: %v", label, err)
	}
	if err := ownedDir(label, &lst); err != nil {
		return err
	}
	fd, err := retryEINTR(func() (int, error) { return unix.Openat(d.fd, name, dirOpenFlags, 0) })
	if err != nil {
		return openError(label, err)
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return fmt.Errorf("%s: %v", label, err)
	}
	if !sameFile(&lst, &st) {
		return findingf("%s changed while it was opened", label)
	}
	return nil
}

// close releases the descriptor.
func (d *niwaDir) close() {
	if d.opened {
		unix.Close(d.fd)
		d.opened = false
	}
}

// decodeRecord decodes a record strictly into v: its schema field must be
// schema, every field must be one v declares, and nothing may follow the
// value.
func decodeRecord(b []byte, schema string, v any) error {
	// The schema is read first, leniently and from the first value only,
	// so a record of another schema is named as one rather than as a
	// field this schema doesn't know.
	var head struct {
		Schema string `json:"schema"`
	}
	if err := json.NewDecoder(bytes.NewReader(b)).Decode(&head); err != nil {
		return fmt.Errorf("the record does not parse: %v", err)
	}
	if head.Schema != schema {
		return fmt.Errorf("unknown schema name %q", head.Schema)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("the record does not parse: %v", err)
	}
	if err := dec.Decode(&json.RawMessage{}); !errors.Is(err, io.EOF) {
		return errors.New("trailing data after the record")
	}
	return nil
}

// readRecordAt reads the record name under .niwa through the shared reader
// with its cap and decodes it strictly.
func readRecordAt(d *niwaDir, name string, max int64, schema string, v any) error {
	b, err := d.read(name, max)
	if err != nil {
		return err
	}
	return decodeRecord(b, schema, v)
}

// checkRecords is the records check. The records later checks read live
// under .niwa, so a .niwa the rule can't use keeps the unit with it named,
// and so does a .niwa/pids that is a link, not a directory, or another
// user's. Nothing under .niwa/pids is read here.
//
// A unit up for removal on a mark also needs its launch record, the record a
// later restore starts from: a marked unit with none keeps with "no launch
// record", and one whose record exists but can't be read strictly keeps with
// the record named. A unit whose session was deleted needs no record.
//
// A keep or discard record that names a path through a link or with ".."
// keeps the unit with that path named.
func checkRecords(_ context.Context, u Unit, p Policy, s *evalState) []Check {
	var keeps []Check
	if u.Marked {
		if c, ok := checkLaunchRecord(u.LaunchRecord); ok {
			keeps = append(keeps, c)
		}
	}
	if s.niwa.absent {
		return keeps
	}
	if err := s.niwa.usable(); err != nil {
		return append(keeps, Check{Paths: []string{niwaDirName}, Class: readClass(err), Evidence: "records could not be read: " + errText(err)})
	}
	if err := s.niwa.checkDir("pids"); err != nil {
		return append(keeps, Check{Paths: []string{niwaDirName + "/pids"}, Class: readClass(err), Evidence: "records could not be read: " + errText(err)})
	}
	keeps = append(keeps, keepRecordChecks(s.keepRead(u))...)
	return append(keeps, discardRecordChecks(s.discardRead(u, p))...)
}

// EvidenceNoLaunchRecord is the evidence a marked unit with no launch record
// keeps with.
const EvidenceNoLaunchRecord = "no launch record"

// checkLaunchRecord is the keeping result for a marked unit's launch record,
// and false when the record lets the unit go.
func checkLaunchRecord(r LaunchRecordState) (Check, bool) {
	switch {
	case !r.Checked:
		return Check{Class: KeepCouldNotCheck, Evidence: "the launch record was not looked up"}, true
	case r.Unreadable != "":
		// The kept line names the record, so the person can find it.
		if r.Path == "" {
			return Check{Class: KeepCouldNotCheck, Evidence: "launch record could not be read: " + r.Unreadable}, true
		}
		return Check{Paths: []string{r.Path}, Class: KeepCouldNotCheck, Evidence: "launch record " + r.Path + " could not be read: " + r.Unreadable}, true
	case !r.Present:
		return Check{Class: KeepHeld, Evidence: EvidenceNoLaunchRecord}, true
	}
	return Check{}, false
}

// PidSchema is a pid record's schema name.
const PidSchema = "niwa.pid/v1"

// pidsDirName is the directory under .niwa the pid records sit in.
const pidsDirName = "pids"

// PidRecord is <instance>/.niwa/pids/<pid>.json, written by niwa helper for
// a background process the unit's own program started: its pid, start time
// and command as the operating system reported them, the purpose its
// starter gave, and when niwa wrote it. It counts only when its ledger entry
// vouches for it, and only for the live process whose pid and start time
// both match, so a reused pid never matches.
type PidRecord struct {
	Schema    string    `json:"schema"`
	PID       int       `json:"pid"`
	Started   time.Time `json:"started"`
	Command   string    `json:"command"`
	Purpose   string    `json:"purpose"`
	WrittenAt time.Time `json:"written_at"`
}

// PidRecordName is the record's path under .niwa for pid.
func PidRecordName(pid int) string {
	return pidsDirName + "/" + strconv.Itoa(pid) + ".json"
}

// WritePidRecord writes r to the instance's .niwa/pids/<pid>.json through
// the ledger with writer helper: a temp file beside its place, then the
// ledger entry, then the rename. .niwa and pids are opened
// O_DIRECTORY|O_NOFOLLOW, pids made 0700 when missing, and a link or
// anything but a directory in either place refuses the write. The caller
// holds the instance's lock. A ledger write that fails leaves no record.
func WritePidRecord(ledger LedgerStore, instancePath string, r PidRecord) error {
	if r.PID <= 0 {
		return fmt.Errorf("%d is not a process id", r.PID)
	}
	if r.Started.IsZero() {
		return errors.New("the record carries no start time")
	}
	r.Schema = PidSchema
	r.WrittenAt = r.WrittenAt.UTC()
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return ledger.WriteRecord(instancePath, PidRecordName(r.PID), b, WriterHelper, r.WrittenAt)
}

// ReadPidRecords reads the instance's registered helpers: every pid record
// under .niwa/pids that the ledger vouches for as written by niwa helper.
//
// Each record goes through the shared reader, relative to a .niwa and a
// pids opened O_DIRECTORY|O_NOFOLLOW: opened O_NOFOLLOW|O_NONBLOCK, fstat'ed
// as a regular file the user owns, at most 64 KiB, and decoded strictly
// with schema niwa.pid/v1. A record named for another pid, with no start
// time, or whose bytes don't match a helper ledger entry is absent, and so
// is every record when .niwa, pids or the ledger can't be read. An absent
// record releases nothing: its process keeps the unit.
func ReadPidRecords(ledger LedgerStore, instancePath string) []PidRecord {
	d := openNiwaDir(instancePath)
	defer d.close()
	if d.usable() != nil {
		return nil
	}
	if d.checkDir(pidsDirName) != nil {
		return nil
	}
	fd, err := retryEINTR(func() (int, error) { return unix.Openat(d.fd, pidsDirName, dirOpenFlags, 0) })
	if err != nil {
		return nil
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || ownedDir(pidsDirName, &st) != nil {
		return nil
	}
	names, err := readDirNames(fd)
	if err != nil || len(names) > maxRecordEntries {
		return nil
	}
	var l *Ledger
	var out []PidRecord
	for _, name := range names {
		pid, ok := pidOfRecordName(name)
		if !ok {
			continue
		}
		if l == nil {
			loaded, err := ledger.Load(instancePath)
			if err != nil {
				return nil
			}
			l = &loaded
		}
		if r, err := readPidRecordAt(fd, name, pid, *l); err == nil {
			out = append(out, r)
		}
	}
	return out
}

// readPidRecordAt reads one pid record, named name in the pids directory
// open at dirfd, and checks it against l.
func readPidRecordAt(dirfd int, name string, pid int, l Ledger) (PidRecord, error) {
	b, err := readCappedAt(dirfd, name, maxRecordBytes)
	if err != nil {
		return PidRecord{}, err
	}
	var r PidRecord
	if err := decodeRecord(b, PidSchema, &r); err != nil {
		return PidRecord{}, err
	}
	if r.PID != pid {
		return PidRecord{}, fmt.Errorf("%s names pid %d", name, r.PID)
	}
	if r.Started.IsZero() {
		return PidRecord{}, fmt.Errorf("%s records no start time", name)
	}
	e, err := l.Verify(pidsDirName+"/"+name, b)
	if err != nil {
		return PidRecord{}, err
	}
	if e.Writer != WriterHelper {
		return PidRecord{}, fmt.Errorf("%s was not written by niwa helper", name)
	}
	return r, nil
}

// pidOfRecordName is the pid a record file named name is for: name is
// <pid>.json with pid a positive decimal.
func pidOfRecordName(name string) (int, bool) {
	stem, ok := strings.CutSuffix(name, ".json")
	if !ok || !isDecimal(stem) || len(stem) > 10 {
		return 0, false
	}
	pid, err := strconv.Atoi(stem)
	if err != nil || pid <= 0 {
		return 0, false
	}
	return pid, true
}

// pidRecordFile reports whether name, an entry directly in pids, is named
// as a pid record is.
func pidRecordFile(name string) bool {
	_, ok := pidOfRecordName(name)
	return ok
}

// isHelper reports whether p is one of helpers: the same pid and the same
// start time, so a later process that reused the pid isn't.
func isHelper(p Process, helpers []PidRecord) bool {
	for _, h := range helpers {
		if h.PID == p.PID && h.Started.Equal(p.Start) {
			return true
		}
	}
	return false
}

// WithoutHelpers returns procs less every process a registered helper
// record matches by pid and start time.
func WithoutHelpers(procs []Process, helpers []PidRecord) []Process {
	if len(helpers) == 0 {
		return procs
	}
	var out []Process
	for _, p := range procs {
		if !isHelper(p, helpers) {
			out = append(out, p)
		}
	}
	return out
}

// WithoutHelpers is the listing less every process one of helpers matches
// by pid and start time. A nil listing stays nil and a failed one keeps its
// error, so neither decides anything it didn't before; l itself is never
// changed.
func (l *Listing) WithoutHelpers(helpers []PidRecord) *Listing {
	if l == nil || l.Err != nil || len(helpers) == 0 {
		return l
	}
	return &Listing{Procs: WithoutHelpers(l.Procs, helpers)}
}
