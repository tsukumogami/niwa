package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/filelock"
)

// RunningModeSchema is the schema a running mode record carries.
const RunningModeSchema = "niwa.running-mode/v1"

// RunningModeDirName is the directory under the launch store that holds the
// running mode records, one per session.
const RunningModeDirName = "running-mode"

// RunningModeUnrecognized is the Mode of a record for a session last seen in
// a mode niwa doesn't know. The mode's own text isn't kept.
const RunningModeUnrecognized = "unrecognized"

// RunningModeKeep is how long SweepRunningModes keeps a record of a session that
// no launch record names and no program holds, such as one resumed under a new
// id. Such a session may still be running, and nothing here can tell, so its
// record goes by age only. A record is as old as the last change of mode, not
// the last tool call, since a call in the same mode writes nothing.
const RunningModeKeep = 30 * 24 * time.Hour

const (
	maxRunningModeBytes = 4 << 10
	runningModeLockName = ".lock"

	// A session's record is <session id>.json, and only a finished write
	// replaces it. The two others say it may be out of date. .tmp is a write
	// in progress, or one that failed or was cut off; the rename that
	// finishes a write takes it away. .missed is a change seen by a call that
	// didn't get the lock, and counts until a call that began after it writes.
	runningModeRecordExt = ".json"
	runningModeTempExt   = ".tmp"
	runningModeMissedExt = ".missed"
)

// runningModeLockWait is how long a call waits for another's write: one poll of
// the file lock (waitPoll in the filelock package, 50 ms), so it tries twice.
// Any longer wait lasts two polls, which is all the time the gate hook has for
// the write (100 ms, afterVerdictLimit in the cli package), and a call that
// doesn't get the lock is cut off before it can mark the change it missed.
var runningModeLockWait = 50 * time.Millisecond

var runningModeExts = []string{runningModeRecordExt, runningModeTempExt, runningModeMissedExt}

// runningModeWritten runs between a finished write and the lock's release. A
// variable so a test can put another call there.
var runningModeWritten = func() {}

// RunningMode is the permission mode niwa last saw a session in.
type RunningMode struct {
	Schema    string `json:"schema"`
	SessionID string `json:"session_id"`
	// Mode is one of the agent's permission modes, or
	// RunningModeUnrecognized.
	Mode string `json:"mode"`
	// SeenAt is when the call that wrote the record began. A later call in
	// the same mode writes nothing, unless a change was missed in between.
	SeenAt time.Time `json:"seen_at"`
	// Unsettled says a later change couldn't be recorded, so the session may
	// be in another mode by now.
	Unsettled bool `json:"-"`
}

// RunningModeDir is the running mode directory under root.
func RunningModeDir(root string) string {
	return filepath.Join(LaunchDir(root), RunningModeDirName)
}

// runningModeBase is the path of sessionID's files without their ending.
func runningModeBase(root, sessionID string) (string, error) {
	if !ValidSessionID(sessionID) {
		return "", errors.New("not a session id")
	}
	return filepath.Join(RunningModeDir(root), sessionID), nil
}

// RecordRunningMode records that sessionID was seen in mode by a call that
// began at seenAt. A mode already on record is read and not written again,
// unless the record is unsettled. A record written by a call that began later
// is kept. One that only confirmed the mode on record left no time of its own,
// so a slower, older call can still put its own mode back. The next call puts
// that right.
//
// When the change can't be written, the mode on record stays. It reads as
// unsettled when the failed write left its file, or when a call that didn't get
// the lock in time could mark the change it missed. With neither, as when the
// store is refused or can't be written, or the hook is stopped first, nothing
// says that the record is out of date.
func RecordRunningMode(root, sessionID, mode string, seenAt time.Time) error {
	base, err := runningModeBase(root, sessionID)
	if err != nil {
		return err
	}
	if mode == "" {
		return errors.New("no mode to record")
	}
	if runningModeHolds(root, sessionID, mode, seenAt) {
		return nil
	}
	// A store other users can reach makes dispatch distrust the launch
	// records in it. Making it private again isn't this write's to do.
	if err := CheckLaunchStore(root); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := prepareLaunchStore(root, RunningModeDirName); err != nil {
		return err
	}
	release, err := filelock.WaitFileLock(context.Background(), filepath.Join(RunningModeDir(root), runningModeLockName), "niwa gate hook", runningModeLockWait)
	if err != nil {
		return errors.Join(fmt.Errorf("recording the running mode: %w", err), markRunningModeMissed(base+runningModeMissedExt))
	}
	defer release()
	// Another call may have written while this one waited.
	if runningModeHolds(root, sessionID, mode, seenAt) {
		return nil
	}
	data, err := json.Marshal(RunningMode{Schema: RunningModeSchema, SessionID: sessionID, Mode: mode, SeenAt: seenAt.UTC()})
	if err != nil {
		return fmt.Errorf("encoding the running mode: %w", err)
	}
	// This write takes away the .tmp of one that failed. When that one's call
	// may have been the later of the two, its change is still missing.
	if tmp, err := os.Lstat(base + runningModeTempExt); err == nil && tmp.ModTime().After(seenAt) {
		if err := markRunningModeMissed(base + runningModeMissedExt); err != nil {
			return fmt.Errorf("recording the running mode: %w", err)
		}
	}
	if err := writeRunningModeFile(base+runningModeTempExt, base+runningModeRecordExt, data); err != nil {
		return fmt.Errorf("writing the running mode: %w", err)
	}
	runningModeWritten()
	return nil
}

// runningModeHolds reports whether the record makes a write of mode, seen at
// seenAt, unneeded: it is of a later call, or it is settled and has the mode.
// One from the future, which a clock set back leaves, isn't of a later call.
func runningModeHolds(root, sessionID, mode string, seenAt time.Time) bool {
	rec, err := ReadRunningMode(root, sessionID)
	if err != nil {
		return false
	}
	return rec.SeenAt.After(seenAt) && !rec.SeenAt.After(time.Now()) || rec.Mode == mode && !rec.Unsettled
}

// markRunningModeMissed says that a change seen up to now isn't on record. It
// needs no lock: the file is never removed by a writer, only outdated.
func markRunningModeMissed(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return err
	}
	f.Close()
	now := time.Now()
	return os.Chtimes(path, now, now)
}

// writeRunningModeFile writes data to tmp and renames it to target. The
// caller holds the lock, so tmp is nobody else's. A write that fails leaves
// tmp, which says that target is out of date.
func writeRunningModeFile(tmp, target string, data []byte) error {
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, target)
}

// ReadRunningMode reads the mode sessionID was last seen in. A session with
// no record wraps fs.ErrNotExist; a record that fails its checks is another
// error.
func ReadRunningMode(root, sessionID string) (RunningMode, error) {
	base, err := runningModeBase(root, sessionID)
	if err != nil {
		return RunningMode{}, err
	}
	if err := checkLaunchStore(root, RunningModeDirName); err != nil {
		return RunningMode{}, err
	}
	// The marks are read first: a write that finishes in between then shows
	// its own record as unsettled, never the one before it as settled.
	_, tmpErr := os.Lstat(base + runningModeTempExt)
	missed, missedErr := os.Lstat(base + runningModeMissedExt)
	rec, err := readRunningModeFile(base+runningModeRecordExt, sessionID)
	if errors.Is(err, fs.ErrNotExist) {
		return RunningMode{}, fmt.Errorf("no running mode on record: %w", fs.ErrNotExist)
	}
	if err != nil {
		return RunningMode{}, err
	}
	switch {
	case !errors.Is(tmpErr, fs.ErrNotExist):
		rec.Unsettled = true
	case missedErr == nil:
		rec.Unsettled = !rec.SeenAt.After(missed.ModTime()) || rec.SeenAt.After(time.Now())
	case !errors.Is(missedErr, fs.ErrNotExist):
		rec.Unsettled = true
	}
	return rec, nil
}

func readRunningModeFile(path, sessionID string) (RunningMode, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return RunningMode{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return RunningMode{}, err
	}
	if !info.Mode().IsRegular() {
		return RunningMode{}, errors.New("the running mode record is not a regular file")
	}
	if err := checkOwnerMode(info, 0o600); err != nil {
		return RunningMode{}, fmt.Errorf("the running mode record: %w", err)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxRunningModeBytes+1))
	if err != nil {
		return RunningMode{}, err
	}
	if len(data) > maxRunningModeBytes {
		return RunningMode{}, fmt.Errorf("the running mode record is larger than %d bytes", maxRunningModeBytes)
	}
	var rec RunningMode
	if err := json.Unmarshal(data, &rec); err != nil {
		return RunningMode{}, fmt.Errorf("the running mode record does not parse: %w", err)
	}
	if rec.Schema != RunningModeSchema || rec.SessionID != sessionID || rec.Mode == "" {
		return RunningMode{}, fmt.Errorf("the running mode record isn't a %s record of its session", RunningModeSchema)
	}
	return rec, nil
}

// RemoveRunningMode removes what niwa recorded of sessionID's running mode.
// Files already gone are no error, and a symlink is removed, never followed.
// It takes no lock, so that a removal never waits for the gate hook. What a
// write going on beside it leaves can count for a resume until the hook records
// a mode again. SweepRunningModes removes it once it is old and no launch
// record names the session.
func RemoveRunningMode(root, sessionID string) error {
	base, err := runningModeBase(root, sessionID)
	if err != nil {
		return err
	}
	if err := checkLaunchStore(root, RunningModeDirName); err != nil {
		return err
	}
	var errs []error
	for _, ext := range runningModeExts {
		if err := os.Remove(base + ext); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// SweepRunningModes removes the running mode files that are older than
// RunningModeKeep and belong to no session in owned. It takes only regular
// files directly in the directory whose name is a session id and one of the
// record's endings, and leaves everything else.
func SweepRunningModes(root string, owned map[string]bool, now time.Time) error {
	if err := checkLaunchStore(root, RunningModeDirName); err != nil {
		return err
	}
	entries, err := os.ReadDir(RunningModeDir(root))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		ext := filepath.Ext(e.Name())
		id := strings.TrimSuffix(e.Name(), ext)
		if !e.Type().IsRegular() || !slices.Contains(runningModeExts, ext) || !ValidSessionID(id) || owned[id] {
			continue
		}
		info, err := e.Info()
		if err != nil || now.Sub(info.ModTime()) < RunningModeKeep {
			continue
		}
		if err := os.Remove(filepath.Join(RunningModeDir(root), e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
