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
	if sessionsDir == "" {
		return StatusRecordUnreadable, errors.New("no Claude Code sessions directory")
	}
	if pid <= 0 {
		return StatusRecordUnreadable, errors.New("no process id")
	}
	path := filepath.Join(sessionsDir, fmt.Sprintf("%d.json", pid))
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if errors.Is(err, os.ErrNotExist) {
		return StatusRecordNone, nil
	}
	if err != nil {
		return StatusRecordUnreadable, fmt.Errorf("opening %s (only a regular file is read, never through a symlink): %w", path, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return StatusRecordUnreadable, fmt.Errorf("inspecting %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return StatusRecordUnreadable, fmt.Errorf("%s is not a regular file", path)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
		return StatusRecordUnreadable, fmt.Errorf("%s is not owned by the current user", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxStatusRecordBytes+1))
	if err != nil {
		return StatusRecordUnreadable, fmt.Errorf("reading %s: %w", path, err)
	}
	if len(data) > MaxStatusRecordBytes {
		return StatusRecordUnreadable, fmt.Errorf("%s is larger than %d bytes", path, MaxStatusRecordBytes)
	}
	return statusRecordOf(data, session, path)
}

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
