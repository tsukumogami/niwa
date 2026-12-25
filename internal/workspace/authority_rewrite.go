package workspace

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/filelock"
)

// ErrAuthorityRecordBusy is a rewrite that couldn't take the record's lock:
// another writer held it past the wait, or the platform has no file locking.
// Nothing was written.
var ErrAuthorityRecordBusy = errors.New("the authority record is locked by another writer")

// ErrAuthorityRecordTooLarge is a rewrite whose merged record would be
// larger than authority.MaxRecordBytes, which every reader refuses. Nothing
// was written.
var ErrAuthorityRecordTooLarge = errors.New("the authority record would be larger than the limit every reader takes")

// InstanceCopyError is a rewrite that wrote the workspace root's copy and
// then couldn't write the instance's. The change stands: the root copy is
// the one every later rewrite reads and resume restores from. Only the
// instance's copy is behind, until RepairAuthorityInstanceCopy or a later
// rewrite writes it again. A caller must not report such a rewrite as
// having changed nothing.
type InstanceCopyError struct{ Err error }

func (e *InstanceCopyError) Error() string {
	return "the instance's copy of the authority record wasn't written: " + e.Err.Error()
}

func (e *InstanceCopyError) Unwrap() error { return e.Err }

// RecordClassMissing is the class of a rewrite whose root copy isn't there.
const RecordClassMissing = "is missing"

// authorityRecordLockTimeout is how long a rewrite waits for the record's
// lock.
const authorityRecordLockTimeout = 5 * time.Second

// authorityRecordLockWait is the wait a rewrite uses, a variable so a test
// can shorten it.
var authorityRecordLockWait = authorityRecordLockTimeout

// AuthorityLockPath returns the lock every rewrite of dispatchID's record
// holds across both writes. It sits beside the root copy, under the root
// agents are denied. The id must already have passed
// authority.ValidDispatchID.
func AuthorityLockPath(root, dispatchID string) string {
	return filepath.Join(root, AuthorityCopyDirName, dispatchID+".lock")
}

// RewriteAuthorityRecord is the only way to change an authority record after
// launch. Under the record's lock it reads the root copy, refuses a record of
// a later schema version (ErrNewerVersionRecord) or one naming another
// dispatch, hands the typed record to change, and merges the members the
// typed record owns over the stored object, so every member this build has
// no typed field for keeps its bytes. It then writes the same bytes to the
// root copy and, when instancePath is set, to the instance copy, each
// atomically on its own.
//
// The root copy is written first: it is the one that outlives the instance
// and that resume restores from, so a rewrite that stops between the two
// writes leaves the copy a restore reads up to date, and the instance's own
// copy at worst one change behind until the next rewrite.
//
// A failed write of the instance copy, after the root copy was written, is
// an *InstanceCopyError: the change stands and only that copy is behind.
//
// An error from change is returned unchanged and nothing is written. A lock
// not taken within five seconds is ErrAuthorityRecordBusy, a missing copy an
// *AuthorityRecordError of RecordClassMissing, an unreadable or malformed one
// an *AuthorityRecordError, and a merged record past the size limit
// ErrAuthorityRecordTooLarge.
func RewriteAuthorityRecord(root, instancePath, dispatchID string, change func(*authority.Record) error) error {
	if !authority.ValidDispatchID(dispatchID) {
		return fmt.Errorf("rewriting the authority record: invalid dispatch id")
	}
	dir := filepath.Join(root, AuthorityCopyDirName)
	release, err := filelock.WaitFileLock(context.Background(), AuthorityLockPath(root, dispatchID), "niwa authority record rewrite", authorityRecordLockWait)
	if err != nil {
		if errors.Is(err, filelock.ErrLockHeld) || errors.Is(err, filelock.ErrLockUnsupported) {
			return fmt.Errorf("%w: %v", ErrAuthorityRecordBusy, err)
		}
		return fmt.Errorf("locking the authority record: %w", err)
	}
	defer release()

	copyPath := AuthorityCopyPath(root, dispatchID)
	raw, found, err := readRecordBytes(copyPath)
	if err != nil {
		return err
	}
	if !found {
		return &AuthorityRecordError{Class: RecordClassMissing}
	}
	rec, err := authority.ParseRecord(raw)
	if err != nil {
		return &AuthorityRecordError{Class: RecordClassMalformed, Err: err}
	}
	if rec.NewerVersion != "" {
		return ErrNewerVersionRecord
	}
	if rec.DispatchID != dispatchID {
		return &AuthorityRecordError{Class: RecordClassMalformed, Err: errors.New("the copy names another dispatch")}
	}
	if err := change(&rec); err != nil {
		return err
	}
	if rec.NewerVersion != "" || rec.DispatchID != dispatchID {
		return fmt.Errorf("rewriting the authority record: the change replaced the record's version or dispatch id")
	}
	data, err := mergeRecordBytes(raw, rec)
	if err != nil {
		return fmt.Errorf("encoding the authority record: %w", err)
	}
	if len(data) > authority.MaxRecordBytes {
		return ErrAuthorityRecordTooLarge
	}
	if err := writeRecordBytes(dir, copyPath, data); err != nil {
		return err
	}
	if instancePath == "" {
		return nil
	}
	if err := writeRecordBytes(filepath.Join(instancePath, StateDir), AuthorityRecordPath(instancePath), data); err != nil {
		return &InstanceCopyError{Err: err}
	}
	return nil
}

// RestoreAuthorityRecord writes an instance's authority record back from the
// workspace root's copy: niwa resume calls it for an instance it restored
// after a destroy, and niwa reset for the instance it recreated. Under the
// record's lock it reads the root copy, checks it the way
// RewriteAuthorityRecord does (a record that parses, of this schema version,
// naming dispatchID), and writes the copy's bytes unchanged to the instance
// copy. The bytes are copied rather than merged, so the instance copy is
// identical to the root copy, every change, its history, its noticed count
// and any member this build doesn't know included.
//
// restored is false with no error when there is no root copy: a dispatch
// from before records existed has none, and its session runs without a
// record. A copy that can't be used is an error and nothing is written: an
// *AuthorityRecordError for a malformed, unreadable or foreign copy, and
// ErrNewerVersionRecord for a later schema version, which this build can't
// tell is any narrower than what it would restore. A lock not taken within
// five seconds is ErrAuthorityRecordBusy. The root copy is never written.
func RestoreAuthorityRecord(root, instancePath, dispatchID string) (restored bool, err error) {
	return copyRootToInstance(root, instancePath, dispatchID, "niwa authority record restore", false)
}

// RepairAuthorityInstanceCopy writes the root copy's bytes to the instance
// copy when the two differ, as after a rewrite that returned an
// *InstanceCopyError. It checks the root copy and takes the lock the way
// RestoreAuthorityRecord does, and writes nothing when the instance copy
// already holds the same bytes or there is no root copy. repaired reports
// whether it wrote. A failed write of the instance copy is an
// *InstanceCopyError. The root copy is never written.
func RepairAuthorityInstanceCopy(root, instancePath, dispatchID string) (repaired bool, err error) {
	return copyRootToInstance(root, instancePath, dispatchID, "niwa authority record repair", true)
}

// copyRootToInstance is RestoreAuthorityRecord and
// RepairAuthorityInstanceCopy: onlyIfDiffers skips the write when the
// instance copy already holds the root copy's bytes.
func copyRootToInstance(root, instancePath, dispatchID, lockHolder string, onlyIfDiffers bool) (wrote bool, err error) {
	if !authority.ValidDispatchID(dispatchID) {
		return false, &AuthorityRecordError{Class: RecordClassMalformed, Err: errors.New("invalid dispatch id")}
	}
	copyPath := AuthorityCopyPath(root, dispatchID)
	// A dispatch with no copy takes no lock: taking it would create the
	// copy directory and a lock file for a record that was never written.
	if _, err := os.Lstat(copyPath); errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	release, err := filelock.WaitFileLock(context.Background(), AuthorityLockPath(root, dispatchID), lockHolder, authorityRecordLockWait)
	if err != nil {
		if errors.Is(err, filelock.ErrLockHeld) || errors.Is(err, filelock.ErrLockUnsupported) {
			return false, fmt.Errorf("%w: %v", ErrAuthorityRecordBusy, err)
		}
		return false, fmt.Errorf("locking the authority record: %w", err)
	}
	defer release()

	raw, found, err := readRecordBytes(copyPath)
	if err != nil {
		return false, err
	}
	if !found {
		return false, nil
	}
	rec, err := authority.ParseRecord(raw)
	if err != nil {
		return false, &AuthorityRecordError{Class: RecordClassMalformed, Err: err}
	}
	if rec.NewerVersion != "" {
		return false, ErrNewerVersionRecord
	}
	if rec.DispatchID != dispatchID {
		return false, &AuthorityRecordError{Class: RecordClassMalformed, Err: errors.New("the copy names another dispatch")}
	}
	if onlyIfDiffers {
		current, present, rerr := readRecordBytes(AuthorityRecordPath(instancePath))
		if rerr == nil && present && bytes.Equal(current, raw) {
			return false, nil
		}
	}
	if err := writeRecordBytes(filepath.Join(instancePath, StateDir), AuthorityRecordPath(instancePath), raw); err != nil {
		if onlyIfDiffers {
			return false, &InstanceCopyError{Err: err}
		}
		return false, err
	}
	return true, nil
}

// jsonMember is one member of a JSON object, its value compacted.
type jsonMember struct {
	key   string
	value []byte
}

// mergeRecordBytes is the record's bytes after a rewrite: the stored object
// raw with every member rec's marshal writes replaced in place, the members
// raw lacks appended in the marshal's order, and every other member of raw
// kept as stored. A member the marshal leaves out (an omitted optional one,
// or a change member this build couldn't read) stays as stored, so a
// rewrite never drops what it can't read. The whole object is then indented
// as the record has always been, with a closing newline.
//
// With raw nil, the result is exactly rec.MarshalJSON() and a newline: the
// marshal's output is compact once its indentation is stripped, and indenting
// it again gives the same bytes. That is how the launch writers keep writing
// today's files.
func mergeRecordBytes(raw []byte, rec authority.Record) ([]byte, error) {
	typed, err := rec.MarshalJSON()
	if err != nil {
		return nil, err
	}
	return mergeMarshaled(raw, typed)
}

// mergeMarshaled is mergeRecordBytes over a typed record already marshalled.
// It takes the bytes rather than the record so the compatibility test can
// run the merge over what an older build's marshal writes, and show that
// such a build's rewrite keeps the members it has no typed field for.
func mergeMarshaled(raw, typed []byte) ([]byte, error) {
	owned, err := objectMembers(typed)
	if err != nil {
		return nil, err
	}
	var stored []jsonMember
	if raw != nil {
		if stored, err = objectMembers(raw); err != nil {
			return nil, err
		}
	}
	byKey := map[string][]byte{}
	for _, m := range owned {
		byKey[m.key] = m.value
	}
	written := map[string]bool{}
	var out []jsonMember
	for _, m := range stored {
		if v, ok := byKey[m.key]; ok {
			// A key stored twice is written once, at its first place.
			if !written[m.key] {
				out = append(out, jsonMember{key: m.key, value: v})
				written[m.key] = true
			}
			continue
		}
		out = append(out, m)
	}
	for _, m := range owned {
		if !written[m.key] {
			out = append(out, m)
			written[m.key] = true
		}
	}

	var compact bytes.Buffer
	compact.WriteByte('{')
	for i, m := range out {
		if i > 0 {
			compact.WriteByte(',')
		}
		k, err := marshalKey(m.key)
		if err != nil {
			return nil, err
		}
		compact.Write(k)
		compact.WriteByte(':')
		compact.Write(m.value)
	}
	compact.WriteByte('}')
	var indented bytes.Buffer
	if err := json.Indent(&indented, compact.Bytes(), "", "  "); err != nil {
		return nil, err
	}
	indented.WriteByte('\n')
	return indented.Bytes(), nil
}

// marshalKey writes an object key as the record's marshal does, without
// HTML escaping.
func marshalKey(key string) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(key); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// objectMembers decodes a JSON object into its members in stored order, each
// value compacted with its escapes as stored.
func objectMembers(data []byte) ([]jsonMember, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, errors.New("the record is not a JSON object")
	}
	var out []jsonMember
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := tok.(string)
		if !ok {
			return nil, errors.New("the record holds a key that isn't a string")
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		var c bytes.Buffer
		if err := json.Compact(&c, v); err != nil {
			return nil, err
		}
		out = append(out, jsonMember{key: key, value: c.Bytes()})
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	return out, nil
}

// writeRecordBytes writes data to path, in dir, mode 0600, through a
// temporary file opened O_EXCL|O_NOFOLLOW, synced, then renamed over the
// final path, so a reader sees either the old record or the whole new one.
// Instances are only built on Linux and macOS, where O_NOFOLLOW is
// available. It is the one function that puts an authority record on disk;
// the guard test in authority_writer_guard_test.go keeps it so.
func writeRecordBytes(dir, path string, data []byte) error {
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return fmt.Errorf("naming the authority record's temporary file: %w", err)
	}
	tmpPath := filepath.Join(dir, "."+filepath.Base(path)+"."+hex.EncodeToString(suffix[:]))
	f, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("creating the authority record: %w", err)
	}
	// Runs on every path; after a successful rename the temp name is gone
	// and both calls are no-ops.
	defer func() {
		f.Close()
		os.Remove(tmpPath)
	}()
	if _, err := f.Write(data); err != nil {
		return fmt.Errorf("writing the authority record: %w", err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("flushing the authority record: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("closing the authority record: %w", err)
	}
	BeforeRecordRename(tmpPath)
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("placing the authority record: %w", err)
	}
	return nil
}

// BeforeRecordRename runs in writeRecordBytes once the temp file at tmpPath is
// written and before it is renamed into place. A variable so a test can stop
// there.
var BeforeRecordRename = func(tmpPath string) {}
