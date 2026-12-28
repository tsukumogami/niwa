package sources

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// StatusRecord is what Claude Code's per-process status record says about a
// session's live process: <harness home>/sessions/<pid>.json, the record the
// harness rewrites as the process changes state. Of it only sessionId, status
// and waitingFor are decoded, and only for whether they read waiting on a
// permission prompt; no other value is kept.
type StatusRecord string

const (
	// StatusRecordUnread is the zero value: nobody read the record.
	StatusRecordUnread StatusRecord = ""
	// StatusRecordPermission: the record names the session and reads status
	// waiting with waitingFor permission prompt, both from the one read.
	StatusRecordPermission StatusRecord = "waiting-permission"
	// StatusRecordOther: the record names the session and reads anything
	// else, another wait or no wait.
	StatusRecordOther StatusRecord = "other"
	// StatusRecordNone: the process has no record.
	StatusRecordNone StatusRecord = "none"
	// StatusRecordUnreadable: the record failed the checked read, doesn't
	// decode, names no session or another session, or has a field of the
	// wrong type.
	StatusRecordUnreadable StatusRecord = "unreadable"
)

// MaxStatusRecordBytes bounds the read. Real records are a few hundred bytes.
const MaxStatusRecordBytes = 64 << 10

// statusFields are the fields of the status record this reader decodes.
type statusFields struct {
	SessionID  json.RawMessage `json:"sessionId"`
	Status     json.RawMessage `json:"status"`
	WaitingFor json.RawMessage `json:"waitingFor"`
}

// ReadStatusRecord reads the status record of process pid under sessionsDir,
// <harness home>/sessions, for session, and says whether it reads waiting on
// a permission prompt. The file is opened without following a symlink and
// without blocking on a FIFO, and must be a regular file owned by the current
// user and no larger than MaxStatusRecordBytes. Its sessionId must equal
// session, so a pid the system gave to another process since the listing was
// read can't speak for this session. waitingFor counts only beside status
// waiting from the same read, since it can be left over from an earlier wait.
//
// The file is opened close-on-exec, so no child the watcher starts inherits it.
//
// The error says why a record was read as unreadable, for the watcher's own
// log; it never quotes the file.
func ReadStatusRecord(sessionsDir string, pid int, session string) (StatusRecord, error) {
	data, path, err := readStatusFile(sessionsDir, pid)
	if errors.Is(err, os.ErrNotExist) {
		return StatusRecordNone, nil
	}
	if err != nil {
		return StatusRecordUnreadable, err
	}
	return statusRecordOf(data, session, path)
}

// readStatusFile reads the status record of process pid under sessionsDir
// with ReadStatusRecord's checks. An error wrapping os.ErrNotExist means the
// process has no record.
func readStatusFile(sessionsDir string, pid int) (data []byte, path string, err error) {
	if sessionsDir == "" {
		return nil, "", errors.New("no Claude Code sessions directory")
	}
	if pid <= 0 {
		return nil, "", errors.New("no process id")
	}
	path = filepath.Join(sessionsDir, fmt.Sprintf("%d.json", pid))
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, path, fmt.Errorf("%s doesn't exist: %w", path, err)
	}
	if err != nil {
		return nil, path, fmt.Errorf("opening %s (only a regular file is read, never through a symlink): %w", path, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, path, fmt.Errorf("inspecting %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, path, fmt.Errorf("%s is not a regular file", path)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
		return nil, path, fmt.Errorf("%s is not owned by the current user", path)
	}
	data, err = io.ReadAll(io.LimitReader(f, MaxStatusRecordBytes+1))
	if err != nil {
		return nil, path, fmt.Errorf("reading %s: %w", path, err)
	}
	if len(data) > MaxStatusRecordBytes {
		return nil, path, fmt.Errorf("%s is larger than %d bytes", path, MaxStatusRecordBytes)
	}
	return data, path, nil
}

// ReadUnwatched reports whether the status record of process pid under
// sessionsDir says, for session, that no terminal is attached: Claude Code
// writes "unwatched": true while no viewer is attached and drops the field
// while one is. It returns nil only when the record reads with
// ReadStatusRecord's checks, names session, and holds "unwatched" as exactly
// the JSON value true. Every other case, a missing record or pid, a record
// of another session, an absent field, false or any other value, returns an
// error saying which. The error's text is fixed wording that names no path
// and quotes nothing from the file, so a caller may show it to a person.
func ReadUnwatched(sessionsDir string, pid int, session string) error {
	if pid <= 0 {
		return errors.New("the session is listed with no process id")
	}
	data, _, err := readStatusFile(sessionsDir, pid)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return errors.New("Claude Code has no status record for the session's process")
	case err != nil:
		return errors.New("Claude Code's status record for the session's process can't be read")
	}
	var s struct {
		SessionID json.RawMessage `json:"sessionId"`
		Unwatched json.RawMessage `json:"unwatched"`
	}
	if json.Unmarshal(data, &s) != nil {
		return errors.New("Claude Code's status record isn't valid JSON")
	}
	id, ok := stringValue(s.SessionID)
	switch {
	case !ok || id == "":
		return errors.New("Claude Code's status record names no session")
	case id != session:
		return errors.New("Claude Code's status record names another session")
	case s.Unwatched == nil:
		return errors.New("Claude Code's status record has no unwatched field")
	case string(s.Unwatched) == "false":
		return errors.New("Claude Code's status record reads unwatched false")
	case !saysUnwatched(s.Unwatched):
		return errors.New("Claude Code's status record holds an unwatched value other than true")
	}
	return nil
}

// saysUnwatched reports whether a record's unwatched field says that no terminal
// is attached: only the JSON value true does.
func saysUnwatched(field json.RawMessage) bool { return string(field) == "true" }

// statusRecordOf judges a status record's bytes: see ReadStatusRecord.
func statusRecordOf(data []byte, session, path string) (StatusRecord, error) {
	var s statusFields
	if json.Unmarshal(data, &s) != nil {
		return StatusRecordUnreadable, fmt.Errorf("%s is not a valid status record", path)
	}
	id, ok := stringValue(s.SessionID)
	switch {
	case !ok || id == "":
		return StatusRecordUnreadable, fmt.Errorf("%s records no session id", path)
	case id != session:
		return StatusRecordUnreadable, fmt.Errorf("%s belongs to another session", path)
	}
	status, ok := stringValue(s.Status)
	if !ok {
		return StatusRecordUnreadable, fmt.Errorf("%s has a status that isn't a string", path)
	}
	if status != "waiting" {
		return StatusRecordOther, nil
	}
	waitingFor, ok := stringValue(s.WaitingFor)
	if ok && waitingFor == "permission prompt" {
		return StatusRecordPermission, nil
	}
	// Any other wait, or a waitingFor that isn't a string, isn't a
	// permission prompt; the listing's row already names the wait.
	return StatusRecordOther, nil
}

// PromptRecord is what one read of a status record says about the dialog its
// session stands on. Of the whole record it keeps the verdict of
// ReadStatusRecord, one word, one time and one flag.
type PromptRecord struct {
	Status StatusRecord
	// WaitingFor is the record's waitingFor while its status is waiting, ""
	// otherwise and when it isn't a string.
	WaitingFor string
	// UpdatedAt is statusUpdatedAt as the record gives it, in milliseconds:
	// Claude Code moves it when the session goes from one dialog to the
	// next. Zero when the record gives no whole number above zero.
	UpdatedAt int64
	// Unwatched is ReadUnwatched's answer from the same read: true only for
	// a record that says no terminal is attached.
	Unwatched bool
}

// ReadPromptRecord reads the status record of process pid under sessionsDir
// for session, with ReadStatusRecord's checks and its error.
func ReadPromptRecord(sessionsDir string, pid int, session string) (PromptRecord, error) {
	data, path, err := readStatusFile(sessionsDir, pid)
	if errors.Is(err, os.ErrNotExist) {
		return PromptRecord{Status: StatusRecordNone}, nil
	}
	if err != nil {
		return PromptRecord{Status: StatusRecordUnreadable}, err
	}
	status, err := statusRecordOf(data, session, path)
	if err != nil {
		return PromptRecord{Status: status}, err
	}
	var s struct {
		statusFields
		UpdatedAt json.RawMessage `json:"statusUpdatedAt"`
		Unwatched json.RawMessage `json:"unwatched"`
	}
	if json.Unmarshal(data, &s) != nil {
		return PromptRecord{Status: StatusRecordUnreadable}, fmt.Errorf("%s is not a valid status record", path)
	}
	rec := PromptRecord{Status: status, Unwatched: saysUnwatched(s.Unwatched)}
	if word, ok := stringValue(s.Status); ok && word == "waiting" {
		rec.WaitingFor, _ = stringValue(s.WaitingFor)
	}
	var at int64
	if json.Unmarshal(s.UpdatedAt, &at) == nil && at > 0 {
		rec.UpdatedAt = at
	}
	return rec, nil
}
