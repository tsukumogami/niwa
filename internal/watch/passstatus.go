package watch

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// PassOutcome is how a pass that held the pass lock ended.
type PassOutcome string

const (
	// OutcomeOK is a pass that completed, including one that was capped or
	// deferred some reviews under the launch floor.
	OutcomeOK PassOutcome = "ok"
	// OutcomeFailed is a pass that returned an error.
	OutcomeFailed PassOutcome = "failed"
	// OutcomeWaiting is a scheduled pass that found no Claude daemon to stage
	// into. It neither raises nor resets the failure streak.
	OutcomeWaiting PassOutcome = "waiting"
)

// passStatusName is the outcome record's file name in the workspace's host
// directory.
const passStatusName = "watch-status.json"

// PassStatus is the outcome record, ~/.niwa/w-<key>/watch-status.json. Only the
// pass holding the pass lock writes it, so a skipped pass leaves it alone.
type PassStatus struct {
	LastStart           time.Time   `json:"last_start"`
	LastEnd             time.Time   `json:"last_end"`
	Outcome             PassOutcome `json:"outcome"`
	Error               string      `json:"error,omitempty"`
	ConsecutiveFailures int         `json:"consecutive_failures"`
	FailingSince        *time.Time  `json:"failing_since,omitempty"`
	Staged              int         `json:"staged"`
	Deferred            int         `json:"deferred"`
	WaitingSince        *time.Time  `json:"waiting_since,omitempty"`
	Scheduled           bool        `json:"scheduled"`
}

// PassResult is what one pass reports for its record.
type PassResult struct {
	Start, End time.Time
	Outcome    PassOutcome
	// Err is the pass's error for a failed or waiting pass; only its first line,
	// with control characters stripped, is kept.
	Err       error
	Staged    int
	Deferred  int
	Scheduled bool
}

// PassStatusPath is the workspace's outcome record path.
func PassStatusPath(home, workspaceRoot string) string {
	return filepath.Join(hostdir.WorkspaceDir(home, workspaceRoot), passStatusName)
}

// NextPassStatus folds one pass into the previous record (nil when there is
// none). failed raises consecutive_failures and starts failing_since on a
// streak's first failure; ok resets both; waiting leaves them as they were and
// starts waiting_since when the waiting begins. Any outcome other than waiting
// ends a waiting spell.
func NextPassStatus(prev *PassStatus, r PassResult) PassStatus {
	next := PassStatus{
		LastStart: r.Start.UTC(),
		LastEnd:   r.End.UTC(),
		Outcome:   r.Outcome,
		Staged:    r.Staged,
		Deferred:  r.Deferred,
		Scheduled: r.Scheduled,
	}
	if r.Err != nil {
		next.Error = SanitizeErrorLine(r.Err.Error())
	}
	if prev != nil {
		next.ConsecutiveFailures = prev.ConsecutiveFailures
		next.FailingSince = prev.FailingSince
	}
	switch r.Outcome {
	case OutcomeFailed:
		next.ConsecutiveFailures++
		if next.ConsecutiveFailures == 1 || next.FailingSince == nil {
			t := next.LastStart
			next.FailingSince = &t
		}
	case OutcomeOK:
		next.ConsecutiveFailures = 0
		next.FailingSince = nil
	case OutcomeWaiting:
		if prev != nil && prev.Outcome == OutcomeWaiting && prev.WaitingSince != nil {
			next.WaitingSince = prev.WaitingSince
		} else {
			t := next.LastStart
			next.WaitingSince = &t
		}
	}
	return next
}

// SanitizeErrorLine keeps the first line of s and removes every control
// character from it, so text that came from outside (a GitHub error body)
// can't put terminal escapes in front of whoever reads the record.
func SanitizeErrorLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	var b strings.Builder
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// LoadPassStatus reads the workspace's outcome record. A missing record is
// (nil, nil): no pass has written one yet, which isn't an error.
func LoadPassStatus(home, workspaceRoot string) (*PassStatus, error) {
	data, err := os.ReadFile(PassStatusPath(home, workspaceRoot))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading the pass outcome record: %w", err)
	}
	var st PassStatus
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("parsing the pass outcome record: %w", err)
	}
	return &st, nil
}

// SavePassStatus writes the outcome record atomically: a 0600 temp file in the
// workspace's host directory (created, or tightened, to a 0700 directory the
// user owns), renamed over the record.
func SavePassStatus(home, workspaceRoot string, st PassStatus) error {
	if err := os.MkdirAll(filepath.Join(home, ".niwa"), 0o700); err != nil {
		return fmt.Errorf("writing the pass outcome record: %w", err)
	}
	dir := hostdir.WorkspaceDir(home, workspaceRoot)
	if err := hostdir.EnsurePrivateDir(dir); err != nil {
		return fmt.Errorf("writing the pass outcome record: %w", err)
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding the pass outcome record: %w", err)
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".watch-status-*")
	if err != nil {
		return fmt.Errorf("writing the pass outcome record: %w", err)
	}
	tmpName := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpName)
		}
	}()
	// CreateTemp opens 0600 already; Chmod states it rather than relying on it.
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing the pass outcome record: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing the pass outcome record: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing the pass outcome record: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing the pass outcome record: %w", err)
	}
	if err := os.Rename(tmpName, filepath.Join(dir, passStatusName)); err != nil {
		return fmt.Errorf("writing the pass outcome record: %w", err)
	}
	committed = true
	return nil
}

// RecordPass folds r into the workspace's outcome record and writes it. The
// caller holds the pass lock, so nothing else writes between the read and the
// write. A previous record that can't be read is replaced rather than letting
// it block every later record; the streak then starts again from this pass.
func RecordPass(home, workspaceRoot string, r PassResult) error {
	prev, _ := LoadPassStatus(home, workspaceRoot)
	return SavePassStatus(home, workspaceRoot, NextPassStatus(prev, r))
}
