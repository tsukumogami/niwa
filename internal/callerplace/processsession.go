package callerplace

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// ProcessSession is the session id in the record Claude Code keeps for
// process pid, <sessionsDir>/<pid>.json, and "" when pid has no record or the
// record is an earlier process's that had the same pid. An error means a
// record is there and doesn't say.
//
// It asks whether a running process belongs to a session, for a caller that
// keeps something while one does, so a record whose process can't be compared
// (no procStart, one in a form niwa doesn't know, or a process that has just
// exited) is taken at its word. The other readers of this file ask something
// else: readSessionRecord asks who is calling, so it refuses such a record, and
// the session watcher's (internal/observe/sources) asks for the status of a
// session it already knows.
func ProcessSession(sessionsDir string, pid int) (string, error) {
	rec, err := ReadProcessRecord(sessionsDir, pid)
	return rec.SessionID, err
}

// ProcessRecord is what a process's record says it runs: the session, and the
// short id of the background job it runs it for, "" for a process of no job.
type ProcessRecord struct {
	SessionID string
	JobID     string
}

// ReadProcessRecord reads the record ProcessSession reads, by its rules, and
// gives the job's short id with the session. The zero record means pid has no
// record of its own.
func ReadProcessRecord(sessionsDir string, pid int) (ProcessRecord, error) {
	path := filepath.Join(sessionsDir, fmt.Sprintf("%d.json", pid))
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if errors.Is(err, os.ErrNotExist) {
		return ProcessRecord{}, nil
	}
	if err != nil {
		return ProcessRecord{}, err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil {
		return ProcessRecord{}, err
	} else if !fi.Mode().IsRegular() {
		return ProcessRecord{}, fmt.Errorf("%s is not a regular file", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxSessionRecordBytes+1))
	if err != nil {
		return ProcessRecord{}, err
	}
	var r struct {
		SessionID string `json:"sessionId"`
		JobID     string `json:"jobId"`
		ProcStart string `json:"procStart"`
	}
	if len(data) > MaxSessionRecordBytes || json.Unmarshal(data, &r) != nil || r.SessionID == "" {
		return ProcessRecord{}, fmt.Errorf("%s is not a valid session record", path)
	}
	rec := ProcessRecord{SessionID: r.SessionID, JobID: r.JobID}
	if !procStartKnown(r.ProcStart) {
		return rec, nil
	}
	if info, err := ReadProc(pid); err == nil && !procStartMatches(r.ProcStart, info.Start) {
		return ProcessRecord{}, nil
	}
	return rec, nil
}
