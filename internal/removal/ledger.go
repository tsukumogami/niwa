package removal

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// The ledger: niwa's own copy of what it wrote under an instance's .niwa.
//
// Every record that loosens what the rule keeps (the retire mark first, and
// later the discard record, pid records and unit.json) sits inside the
// instance, where the unit's agent can write too. The ledger lives outside
// it, at ~/.niwa/w-<key>/ledger/<instance>.json, and holds each record's
// hash, size, write time and writer. A record whose bytes don't match its
// entry is one niwa never wrote. The records stay where they are; the
// ledger only vouches for them.

// LedgerSchema is the ledger file's schema name.
const LedgerSchema = "niwa.ledger/v1"

// maxLedgerBytes bounds the read of one ledger file.
const maxLedgerBytes = 1 << 20

// maxInstanceStateBytes bounds the read of an instance's instance.json for
// its creation time.
const maxInstanceStateBytes = 8 << 20

// instanceStateName is the instance's state file under .niwa.
const instanceStateName = "instance.json"

// LedgerWriter names what wrote a record.
type LedgerWriter string

// The writers a ledger entry can name.
const (
	WriterOver    LedgerWriter = "over"
	WriterRetire  LedgerWriter = "retire"
	WriterPass    LedgerWriter = "pass"
	WriterHelper  LedgerWriter = "helper"
	WriterDiscard LedgerWriter = "discard"
)

func (w LedgerWriter) valid() bool {
	switch w {
	case WriterOver, WriterRetire, WriterPass, WriterHelper, WriterDiscard:
		return true
	}
	return false
}

// Disagreement is a removal step that refused a unit whose mark stays
// valid: the step and its message, and when it refused.
type Disagreement struct {
	Step    string    `json:"step"`
	Message string    `json:"message"`
	At      time.Time `json:"at"`
}

// LedgerEntry is what the ledger holds for one record.
type LedgerEntry struct {
	SHA256    string       `json:"sha256"`
	Bytes     int64        `json:"bytes"`
	WrittenAt time.Time    `json:"written_at"`
	Writer    LedgerWriter `json:"writer"`
	// Disagreement is set on a mark's entry when a removal step refused
	// the marked unit.
	Disagreement *Disagreement `json:"disagreement,omitempty"`
}

// matches reports whether data is the record the entry describes.
func (e LedgerEntry) matches(data []byte) bool {
	sum := sha256.Sum256(data)
	return int64(len(data)) == e.Bytes && hex.EncodeToString(sum[:]) == e.SHA256
}

// Ledger is one instance's ledger file. Records is keyed by the record's
// path under .niwa, slash-separated.
type Ledger struct {
	Schema          string                 `json:"schema"`
	Instance        string                 `json:"instance"`
	InstanceCreated time.Time              `json:"instance_created"`
	Records         map[string]LedgerEntry `json:"records"`
}

// Entry returns the entry for the record at name under .niwa.
func (l Ledger) Entry(name string) (LedgerEntry, bool) {
	e, ok := l.Records[name]
	return e, ok
}

// Verify checks data against the entry for name: it must exist and match
// by hash and size.
func (l Ledger) Verify(name string, data []byte) (LedgerEntry, error) {
	e, ok := l.Records[name]
	if !ok {
		return LedgerEntry{}, fmt.Errorf("the ledger has no entry for %s", name)
	}
	if !e.matches(data) {
		return e, fmt.Errorf("%s does not match its ledger entry", name)
	}
	return e, nil
}

// LedgerStore is a workspace's ledger directory.
type LedgerStore struct {
	// Dir is ~/.niwa/w-<key>/ledger.
	Dir string
}

// NewLedgerStore is the ledger store of the workspace at workspaceRoot. With
// no home directory there is no store: every write fails and nothing is
// vouched for.
func NewLedgerStore(home, workspaceRoot string) LedgerStore {
	if home == "" || !filepath.IsAbs(home) {
		return LedgerStore{}
	}
	return LedgerStore{Dir: hostdir.LedgerDir(home, workspaceRoot)}
}

// path is the ledger file of the instance named name.
func (s LedgerStore) path(name string) (string, error) {
	if s.Dir == "" {
		return "", errors.New("no ledger directory")
	}
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return "", fmt.Errorf("%q is not an instance name", name)
	}
	return filepath.Join(s.Dir, name+".json"), nil
}

// leftoversPath is the file beside the ledger that holds what a pass
// remembers of the instance's leftover commits.
func (s LedgerStore) leftoversPath(name string) (string, error) {
	p, err := s.path(name)
	return strings.TrimSuffix(p, ".json") + hostdir.LeftoversSuffix, err
}

// Remove removes the ledger of the instance named name and the leftovers
// file beside it. A missing file is no error.
func (s LedgerStore) Remove(name string) error {
	p, err := s.path(name)
	if err != nil {
		return err
	}
	left, err := s.leftoversPath(name)
	if err != nil {
		return err
	}
	var errs []error
	for _, p := range []string{p, left} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Load reads the ledger of the instance at instancePath. A missing ledger
// is an empty one. A ledger whose instance is gone, or whose instance name
// or creation time isn't the instance's now, belongs to an instance that no
// longer exists: it is removed, with the leftovers file beside it, and an empty
// ledger returned. A ledger that can't be read or doesn't parse is an error,
// and vouches for nothing.
func (s LedgerStore) Load(instancePath string) (Ledger, error) {
	l, stale, err := s.read(instancePath)
	if stale {
		_ = s.Remove(filepath.Base(instancePath))
	}
	return l, err
}

// peek is Load for a reader that must change nothing: a ledger that belongs
// to an instance that no longer exists reads as empty and stays on disk.
func (s LedgerStore) peek(instancePath string) (Ledger, error) {
	l, _, err := s.read(instancePath)
	return l, err
}

// read reads the ledger of the instance at instancePath and changes nothing.
// stale says the ledger on disk belongs to an instance that no longer exists;
// the ledger returned is then empty.
func (s LedgerStore) read(instancePath string) (l Ledger, stale bool, err error) {
	name := filepath.Base(instancePath)
	p, err := s.path(name)
	if err != nil {
		return Ledger{}, false, err
	}
	created, err := InstanceCreated(instancePath)
	if err != nil {
		if _, serr := os.Lstat(instancePath); errors.Is(serr, fs.ErrNotExist) {
			return emptyLedger(name, time.Time{}), true, nil
		}
		// An instance whose creation time can't be read can't be matched
		// with its ledger, so nothing is vouched for.
		return Ledger{}, false, err
	}
	b, err := readCapped(p, maxLedgerBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return emptyLedger(name, created), false, nil
	}
	if err != nil {
		return Ledger{}, false, fmt.Errorf("the ledger could not be read: %v", errText(err))
	}
	if err := decodeRecord(b, LedgerSchema, &l); err != nil {
		return Ledger{}, false, fmt.Errorf("the ledger: %v", err)
	}
	if l.Instance != name || !l.InstanceCreated.Equal(created) {
		// Another instance's ledger: one removed and made again under the
		// same name.
		return emptyLedger(name, created), true, nil
	}
	if l.Records == nil {
		l.Records = map[string]LedgerEntry{}
	}
	return l, false, nil
}

func emptyLedger(name string, created time.Time) Ledger {
	return Ledger{Schema: LedgerSchema, Instance: name, InstanceCreated: created, Records: map[string]LedgerEntry{}}
}

// save writes the ledger.
func (s LedgerStore) save(l Ledger) error {
	p, err := s.path(l.Instance)
	if err != nil {
		return err
	}
	l.Schema = LedgerSchema
	b, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	return s.writeFile(p, append(b, '\n'))
}

// writeFile writes the file at p, in the ledger directory, atomically: a
// temp file made exclusively beside it, mode 0600, then a rename. The
// directory is made 0700.
func (s LedgerStore) writeFile(p string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(s.Dir), 0o700); err != nil {
		return fmt.Errorf("creating the ledger directory: %w", err)
	}
	if err := hostdir.EnsurePrivateDir(s.Dir); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.Dir, "."+strings.TrimSuffix(filepath.Base(p), ".json")+".*.tmp")
	if err != nil {
		return fmt.Errorf("writing the ledger: %w", err)
	}
	name := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(name)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("writing the ledger: %w", err)
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return fmt.Errorf("writing the ledger: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("writing the ledger: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing the ledger: %w", err)
	}
	if err := os.Rename(name, p); err != nil {
		return fmt.Errorf("writing the ledger: %w", err)
	}
	ok = true
	return nil
}

// update loads the instance's ledger, applies change and saves it.
func (s LedgerStore) update(instancePath string, change func(*Ledger) error) error {
	l, err := s.Load(instancePath)
	if err != nil {
		return err
	}
	if err := change(&l); err != nil {
		return err
	}
	return s.save(l)
}

// recordName checks a record's path under .niwa: relative, slash-separated,
// clean, and inside .niwa.
func recordName(name string) error {
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, `\`) || path.Clean(name) != name ||
		name == "." || name == ".." || strings.HasPrefix(name, "../") {
		return fmt.Errorf("%q is not a record path under %s", name, niwaDirName)
	}
	return nil
}

// WriteRecord writes data to the record at name under the instance's .niwa
// and vouches for it in the ledger. The caller holds the instance's lock.
//
// The record is written to a temp file made exclusively beside its place,
// mode 0600, and synced; its ledger entry is then saved; only then is the
// temp file renamed into place, so no reader sees the record without its
// entry. Every step is made relative to a .niwa opened without following a
// link, and a directory on the way to a nested record (pids/) is made 0700
// when missing and opened the same way.
func (s LedgerStore) WriteRecord(instancePath, name string, data []byte, writer LedgerWriter, at time.Time) error {
	if err := recordName(name); err != nil {
		return err
	}
	if !writer.valid() {
		return fmt.Errorf("%q is not a ledger writer", writer)
	}
	d := openNiwaDir(instancePath)
	defer d.close()
	if err := d.usable(); err != nil {
		return err
	}
	dirfd, base, closeDir, err := d.openParent(name, true)
	if err != nil {
		return err
	}
	defer closeDir()

	tmp, err := writeTempAt(dirfd, base, data)
	if err != nil {
		return err
	}
	placed := false
	defer func() {
		if !placed {
			_ = unix.Unlinkat(dirfd, tmp, 0)
		}
	}()

	sum := sha256.Sum256(data)
	entry := LedgerEntry{SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(data)), WrittenAt: at.UTC(), Writer: writer}
	var prev *LedgerEntry
	if err := s.update(instancePath, func(l *Ledger) error {
		if e, ok := l.Records[name]; ok {
			prev = &e
		}
		l.Records[name] = entry
		return nil
	}); err != nil {
		return err
	}
	if err := unix.Renameat(dirfd, tmp, dirfd, base); err != nil {
		// The entry names bytes that never reached their place. Put the
		// earlier entry back, so the record already there still reads as
		// it did; if that fails too, the record simply doesn't match.
		_ = s.update(instancePath, func(l *Ledger) error {
			if prev != nil {
				l.Records[name] = *prev
			} else {
				delete(l.Records, name)
			}
			return nil
		})
		return fmt.Errorf("placing %s: %w", name, err)
	}
	placed = true
	return nil
}

// ForgetRecord drops the ledger entry for name, for a record niwa removed.
func (s LedgerStore) ForgetRecord(instancePath, name string) error {
	// A ledger with no entry for name is left as it is, unwritten: a
	// clean-up of a record niwa never vouched for changes nothing.
	if l, err := s.Load(instancePath); err == nil {
		if _, ok := l.Records[name]; !ok {
			return nil
		}
	}
	return s.update(instancePath, func(l *Ledger) error {
		delete(l.Records, name)
		return nil
	})
}

// Verify reads the instance's ledger and checks data against the entry for
// name.
func (s LedgerStore) Verify(instancePath, name string, data []byte) (LedgerEntry, error) {
	l, err := s.Load(instancePath)
	if err != nil {
		return LedgerEntry{}, err
	}
	return l.Verify(name, data)
}

// SetDisagreement records d on the entry for name, which must exist.
func (s LedgerStore) SetDisagreement(instancePath, name string, d Disagreement) error {
	return s.update(instancePath, func(l *Ledger) error {
		e, ok := l.Records[name]
		if !ok {
			return fmt.Errorf("the ledger has no entry for %s", name)
		}
		d.At = d.At.UTC()
		e.Disagreement = &d
		l.Records[name] = e
		return nil
	})
}

// ClearDisagreement removes any disagreement on the entry for name.
func (s LedgerStore) ClearDisagreement(instancePath, name string) error {
	return s.update(instancePath, func(l *Ledger) error {
		e, ok := l.Records[name]
		if !ok || e.Disagreement == nil {
			return nil
		}
		e.Disagreement = nil
		l.Records[name] = e
		return nil
	})
}

// openParent opens the directory the record name sits in, relative to .niwa
// and without following a link, and returns its descriptor, the record's
// base name and the close. With create, a missing directory on the way is
// made 0700.
func (d *niwaDir) openParent(name string, create bool) (int, string, func(), error) {
	parts := strings.Split(name, "/")
	fd := d.fd
	closeFD := func() {}
	for _, dir := range parts[:len(parts)-1] {
		if create {
			if err := unix.Mkdirat(fd, dir, 0o700); err != nil && !errors.Is(err, unix.EEXIST) {
				closeFD()
				return -1, "", nil, fmt.Errorf("creating %s: %w", dir, err)
			}
		}
		next, err := retryEINTR(func() (int, error) { return unix.Openat(fd, dir, dirOpenFlags, 0) })
		if err != nil {
			closeFD()
			return -1, "", nil, openError(dir, err)
		}
		var st unix.Stat_t
		if err := unix.Fstat(next, &st); err != nil {
			unix.Close(next)
			closeFD()
			return -1, "", nil, &fs.PathError{Op: "fstat", Path: dir, Err: err}
		}
		if err := ownedDir(dir, &st); err != nil {
			unix.Close(next)
			closeFD()
			return -1, "", nil, err
		}
		closeFD()
		fd = next
		closeFD = func() { unix.Close(next) }
	}
	return fd, parts[len(parts)-1], closeFD, nil
}

// writeTempAt writes data to a new file beside base in the directory open
// at dirfd, made exclusively with mode 0600 and synced, and returns its
// name.
func writeTempAt(dirfd int, base string, data []byte) (string, error) {
	var suffix [6]byte
	for range 8 {
		if _, err := rand.Read(suffix[:]); err != nil {
			return "", err
		}
		name := "." + base + "." + hex.EncodeToString(suffix[:]) + ".tmp"
		fd, err := retryEINTR(func() (int, error) {
			return unix.Openat(dirfd, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
		})
		if errors.Is(err, unix.EEXIST) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("writing %s: %w", base, err)
		}
		werr := writeAll(fd, data)
		if werr == nil {
			werr = unix.Fchmod(fd, 0o600)
		}
		if werr == nil {
			werr = unix.Fsync(fd)
		}
		unix.Close(fd)
		if werr != nil {
			_ = unix.Unlinkat(dirfd, name, 0)
			return "", fmt.Errorf("writing %s: %w", base, werr)
		}
		return name, nil
	}
	return "", fmt.Errorf("writing %s: no free temp name", base)
}

func writeAll(fd int, data []byte) error {
	for len(data) > 0 {
		n, err := unix.Write(fd, data)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

// InstanceCreated reads the creation time the instance's .niwa/instance.json
// records, through the shared reader. An instance with no .niwa, or no
// instance.json, is an error wrapping fs.ErrNotExist.
func InstanceCreated(instancePath string) (time.Time, error) {
	d := openNiwaDir(instancePath)
	defer d.close()
	b, err := d.read(instanceStateName, maxInstanceStateBytes)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return time.Time{}, fmt.Errorf("%s/%s: %w", niwaDirName, instanceStateName, fs.ErrNotExist)
		}
		return time.Time{}, fmt.Errorf("%s/%s could not be read: %v", niwaDirName, instanceStateName, errText(err))
	}
	var st struct {
		Created time.Time `json:"created"`
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return time.Time{}, fmt.Errorf("%s/%s does not parse: %v", niwaDirName, instanceStateName, err)
	}
	if st.Created.IsZero() {
		return time.Time{}, fmt.Errorf("%s/%s records no creation time", niwaDirName, instanceStateName)
	}
	return st.Created, nil
}
