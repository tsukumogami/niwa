package callerplace

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// ProcessSession is the session id in the record Claude Code keeps for
// process pid, <sessionsDir>/<pid>.json, and "" when pid has no record or the
// record is an earlier process's that had the same pid. An error means a
// record is there and doesn't say.
//
// It asks whether a running process belongs to a session, for a caller that
// keeps something while one does. readSessionRecord asks who is calling, and
// so also distrusts where the record lies and refuses one with no procStart;
// here a record with none is taken at its word, since the process may be the
// session's.
func ProcessSession(sessionsDir string, pid int) (string, error) {
	path := filepath.Join(sessionsDir, fmt.Sprintf("%d.json", pid))
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil {
		return "", err
	} else if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxSessionRecordBytes+1))
	if err != nil {
		return "", err
	}
	var r struct {
		SessionID string `json:"sessionId"`
		ProcStart string `json:"procStart"`
	}
	if len(data) > MaxSessionRecordBytes || json.Unmarshal(data, &r) != nil || r.SessionID == "" {
		return "", fmt.Errorf("%s is not a valid session record", path)
	}
	if strings.TrimSpace(r.ProcStart) == "" {
		return r.SessionID, nil
	}
	info, err := ReadProc(pid)
	if err != nil {
		return "", fmt.Errorf("process %d couldn't be read (%w)", pid, err)
	}
	if !procStartMatches(r.ProcStart, info.Start) {
		return "", nil
	}
	return r.SessionID, nil
}
