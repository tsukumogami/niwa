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
	"unicode"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/scrub"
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
	// HeldByLimit is how many new requests the daily staging limit held this
	// pass; left out when zero, so a record with no limit set reads as before.
	HeldByLimit int `json:"held_by_limit,omitempty"`
	// LaunchRefused is how many review launches Claude Code refused this
	// pass, and LaunchRetryWaiting how many PRs the pass left alone while an
	// earlier refusal's backoff runs; both left out when zero.
	LaunchRefused      int        `json:"launch_refused,omitempty"`
	LaunchRetryWaiting int        `json:"launch_retry_waiting,omitempty"`
	WaitingSince       *time.Time `json:"waiting_since,omitempty"`
	Scheduled          bool       `json:"scheduled"`
}

// PassResult is what one pass reports for its record.
type PassResult struct {
	Start, End time.Time
	Outcome    PassOutcome
	// Err is the pass's error for a failed or waiting pass; only its first line,
	// with control characters stripped, is kept.
	Err         error
	Staged      int
	Deferred    int
	HeldByLimit int
	// LaunchRefused and LaunchRetryWaiting are PassStatus's counts.
	LaunchRefused      int
	LaunchRetryWaiting int
	Scheduled          bool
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
		LastStart:          r.Start.UTC(),
		LastEnd:            r.End.UTC(),
		Outcome:            r.Outcome,
		Staged:             r.Staged,
		Deferred:           r.Deferred,
		HeldByLimit:        r.HeldByLimit,
		LaunchRefused:      r.LaunchRefused,
		LaunchRetryWaiting: r.LaunchRetryWaiting,
		Scheduled:          r.Scheduled,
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

// SanitizeErrorLine keeps the first line of s and makes it safe to print:
// text that came from outside (a GitHub error body, a command's stderr, the
// lock file's holder line) can't put terminal escapes, bidi overrides or
// zero-width marks in front of whoever reads the record or the pass's
// stderr. It is the one sanitizer for such text in a pass.
//
// It cuts at the first line break, then drops invalid UTF-8 and every
// control (C0, DEL, C1) and format character (bidi overrides, zero-width
// marks), the way filelock cleans a holder line, and hands the rest to
// scrub.StripControls, which turns any remaining white space into single
// spaces and trims the ends. Controls are dropped rather than turned into
// spaces so an escape sequence's leftover text stays joined as it was
// written; tabs, which are white space, still become a space.
func SanitizeErrorLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return r
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
	return scrub.StripControls(s)
}

// LoadPassStatus reads the workspace's outcome record. A missing record is
// (nil, nil): no pass has written one yet, which isn't an error.
func LoadPassStatus(home, workspaceRoot string) (*PassStatus, error) {
	return loadPassStatusFile(PassStatusPath(home, workspaceRoot))
}

// PassStatusName is the outcome record's file name in a workspace key
// directory.
const PassStatusName = passStatusName

// LoadPassStatusForKey is LoadPassStatus for the workspace whose key
// directory is ~/.niwa/<key>.
func LoadPassStatusForKey(home, key string) (*PassStatus, error) {
	return loadPassStatusFile(filepath.Join(home, ".niwa", key, passStatusName))
}

func loadPassStatusFile(path string) (*PassStatus, error) {
	data, err := os.ReadFile(path)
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
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding the pass outcome record: %w", err)
	}
	return writeHostFile(home, workspaceRoot, passStatusName, append(data, '\n'), "the pass outcome record")
}

// writeHostFile writes data to name in the workspace's host directory
// atomically: a 0600 temp file in that directory (created, or tightened, to
// a 0700 directory the user owns), synced and renamed over name. what names
// the file in errors.
func writeHostFile(home, workspaceRoot, name string, data []byte, what string) error {
	if err := os.MkdirAll(filepath.Join(home, ".niwa"), 0o700); err != nil {
		return fmt.Errorf("writing %s: %w", what, err)
	}
	dir := hostdir.WorkspaceDir(home, workspaceRoot)
	if err := hostdir.EnsurePrivateDir(dir); err != nil {
		return fmt.Errorf("writing %s: %w", what, err)
	}
	tmp, err := os.CreateTemp(dir, "."+strings.TrimSuffix(name, ".json")+"-*")
	if err != nil {
		return fmt.Errorf("writing %s: %w", what, err)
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
		return fmt.Errorf("writing %s: %w", what, err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing %s: %w", what, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing %s: %w", what, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing %s: %w", what, err)
	}
	if err := os.Rename(tmpName, filepath.Join(dir, name)); err != nil {
		return fmt.Errorf("writing %s: %w", what, err)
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
