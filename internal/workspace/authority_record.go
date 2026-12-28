package workspace

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/tsukumogami/niwa/internal/authority"
)

// AuthorityRecordFile is the authority record's name inside an instance's
// .niwa directory.
const AuthorityRecordFile = "authority.json"

// AuthorityRecordPath returns where an instance's authority record lives.
func AuthorityRecordPath(instancePath string) string {
	return filepath.Join(instancePath, StateDir, AuthorityRecordFile)
}

// ErrNewerVersionRecord refuses to write a record read from a later schema
// version: such a record is a read-side view holding nothing, and storing it
// would replace what a newer niwa wrote with less.
var ErrNewerVersionRecord = errors.New("refusing to write an authority record read from a newer schema version")

// WriteAuthorityRecord writes rec as the instance's authority record, mode
// 0600, through a temporary file opened O_EXCL|O_NOFOLLOW, synced, then
// renamed over the final path, so a reader sees either no record or the
// whole one. It refuses a record with NewerVersion set and writes nothing,
// since such a record is a read-side view that would replace what a newer
// niwa wrote with less. Instances are only built on Linux and macOS, where
// O_NOFOLLOW is available.
func WriteAuthorityRecord(instancePath string, rec authority.Record) error {
	return writeRecordAt(filepath.Join(instancePath, StateDir), AuthorityRecordPath(instancePath), rec)
}

// writeRecordAt writes rec to path, in dir, the way WriteAuthorityRecord
// describes. It is a launch writer: it goes through the rewrite helper's
// merge and write (mergeRecordBytes, writeRecordBytes) over an empty object,
// never over a file already at the path, so a fresh record carries nothing a
// stale file there held (a change member above all), and its bytes are
// exactly rec.MarshalJSON() and a newline, as they always were.
func writeRecordAt(dir, path string, rec authority.Record) error {
	if rec.NewerVersion != "" {
		return ErrNewerVersionRecord
	}
	data, err := mergeRecordBytes(nil, rec)
	if err != nil {
		return fmt.Errorf("encoding the authority record: %w", err)
	}
	return writeRecordBytes(dir, path, data)
}

// AuthorityRecordError is a record that exists but can't be used. Its message
// names only the failure class: never the record's path, which a caller
// prints beside it when it wants to, and never anything read from the file,
// which any same-user process can write. Err keeps the underlying cause for
// errors.As (a *authority.MalformedRecordError among them) without printing
// it.
type AuthorityRecordError struct {
	Class string
	Err   error
}

func (e *AuthorityRecordError) Error() string { return "authority record " + e.Class }
func (e *AuthorityRecordError) Unwrap() error { return e.Err }

// The failure classes ReadAuthorityRecord reports.
const (
	RecordClassSymlink    = "is a symbolic link"
	RecordClassNotRegular = "is not a regular file"
	RecordClassUnreadable = "cannot be read"
	RecordClassMalformed  = "is malformed"
)

// RecordClassTooLarge is the class for a record over the cap; it is a
// variable only because Go can't format a constant into a constant string.
var RecordClassTooLarge = "is larger than " + strconv.Itoa(authority.MaxRecordBytes) + " bytes"

// ReadAuthorityRecord reads an instance's authority record. found is false,
// with no error, when there is no record file, so a caller can tell an
// instance with no record (one dispatched before records existed, or never
// dispatched) from one whose record is invalid, which is an
// *AuthorityRecordError.
//
// The open uses O_NOFOLLOW, so a symlink at the record path is refused rather
// than followed, and O_NONBLOCK, so a FIFO planted there returns at once
// instead of blocking the caller until something writes to it; the handle is
// then checked to be a regular file. At most authority.MaxRecordBytes are
// read, which is the cap Resolve sizes every written record against, and the
// bytes go through authority.ParseRecord.
func ReadAuthorityRecord(instancePath string) (rec authority.Record, found bool, err error) {
	return readRecordAt(AuthorityRecordPath(instancePath))
}

// readRecordAt reads the record at path the way ReadAuthorityRecord
// describes.
func readRecordAt(path string) (rec authority.Record, found bool, err error) {
	data, found, err := readRecordBytes(path)
	if err != nil || !found {
		return authority.Record{}, found, err
	}
	rec, err = authority.ParseRecord(data)
	if err != nil {
		return authority.Record{}, true, &AuthorityRecordError{Class: RecordClassMalformed, Err: err}
	}
	return rec, true, nil
}

// readRecordBytes reads the bytes of the record at path with
// ReadAuthorityRecord's checks: no symlink followed, no FIFO blocked on, a
// regular file of at most authority.MaxRecordBytes. found is false, with no
// error, when there is no file.
func readRecordBytes(path string) (data []byte, found bool, err error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		switch {
		case errors.Is(err, os.ErrNotExist):
			return nil, false, nil
		case errors.Is(err, syscall.ELOOP), errors.Is(err, syscall.EMLINK):
			// ELOOP on Linux and macOS; FreeBSD reports EMLINK.
			return nil, true, &AuthorityRecordError{Class: RecordClassSymlink, Err: err}
		}
		return nil, true, &AuthorityRecordError{Class: RecordClassUnreadable, Err: err}
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, true, &AuthorityRecordError{Class: RecordClassUnreadable, Err: err}
	}
	if !info.Mode().IsRegular() {
		return nil, true, &AuthorityRecordError{Class: RecordClassNotRegular}
	}
	data, err = io.ReadAll(io.LimitReader(f, authority.MaxRecordBytes+1))
	if err != nil {
		return nil, true, &AuthorityRecordError{Class: RecordClassUnreadable, Err: err}
	}
	if len(data) > authority.MaxRecordBytes {
		return nil, true, &AuthorityRecordError{Class: RecordClassTooLarge}
	}
	return data, true, nil
}

// KeepAuthorityRecord reads the record at path, an instance's or the root's
// copy, and gives the function that puts it back byte for byte, with any member
// this build doesn't know. No record there is an error.
func KeepAuthorityRecord(path string) (putBack func() error, err error) {
	data, found, err := readRecordBytes(path)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, &AuthorityRecordError{Class: RecordClassMissing}
	}
	return func() error { return writeRecordBytes(filepath.Dir(path), path, data) }, nil
}

// AuthorityCopyDirName is the directory under the workspace root that keeps
// a copy of each dispatch's authority record. It sits beside the lineage
// store and, like it, outlives the instances: a record goes with its
// instance, and the copy is what still says what a dispatch whose instance
// is gone was granted.
const AuthorityCopyDirName = ".niwa-lineage-authority"

// AuthorityCopyPath returns where the copy of dispatchID's record lives. The
// id must already have passed authority.ValidDispatchID.
func AuthorityCopyPath(root, dispatchID string) string {
	return filepath.Join(root, AuthorityCopyDirName, dispatchID+".json")
}

// WriteAuthorityCopy writes the copy of rec, a record dispatch has stamped,
// the way WriteAuthorityRecord writes the record, creating the directory
// (mode 0700) when it is missing. Like WriteAuthorityRecord it is a launch
// writer; every later change goes through RewriteAuthorityRecord. A launch
// composed for a second session in an instance holds AuthorityLockPath while it
// writes over the first one's.
func WriteAuthorityCopy(root string, rec authority.Record) error {
	if !authority.ValidDispatchID(rec.DispatchID) {
		return fmt.Errorf("copying the authority record: invalid dispatch id")
	}
	dir := filepath.Join(root, AuthorityCopyDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating %s: %w", dir, err)
	}
	return writeRecordAt(dir, AuthorityCopyPath(root, rec.DispatchID), rec)
}

// ReadAuthorityCopy reads the copy of dispatchID's record, with
// ReadAuthorityRecord's results: found is false only when there is no copy.
func ReadAuthorityCopy(root, dispatchID string) (rec authority.Record, found bool, err error) {
	if !authority.ValidDispatchID(dispatchID) {
		return authority.Record{}, true, &AuthorityRecordError{Class: RecordClassMalformed}
	}
	return readRecordAt(AuthorityCopyPath(root, dispatchID))
}

// RemoveAuthorityCopy removes the copy of dispatchID's record, and the
// rewrite helper's lock file beside it. A copy that is already gone is not
// an error. Only a rollback calls it: dispatch's, before any rewrite of the
// record can run, and that of a composed launch, moments after it wrote the
// copy and before the program has the launch. So removing the lock file doesn't
// split two lock takers onto different inodes.
func RemoveAuthorityCopy(root, dispatchID string) error {
	if !authority.ValidDispatchID(dispatchID) {
		return nil
	}
	_ = os.Remove(AuthorityLockPath(root, dispatchID))
	err := os.Remove(AuthorityCopyPath(root, dispatchID))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
