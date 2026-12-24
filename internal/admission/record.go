package admission

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/hostlog"
)

// RecordFileName is the machine-local record of the check's refusals, bypasses,
// defers and warnings, kept under ~/.niwa/. It is one file per machine: the
// floor belongs to the machine, and some callers have no workspace yet.
const RecordFileName = "admission.log"

// recordMax is the size at which the record rotates: a line is never started in
// a file this big, so ~/.niwa/ holds at most admission.log and one older
// generation, admission.log.1, each about this size.
const recordMax = 1 << 20

// recordLineMax bounds each string in a line.
const recordLineMax = 256

// The commands a record line names.
const (
	CommandDispatch = "dispatch"
	CommandCreate   = "create"
	CommandWatch    = "watch"
	CommandHook     = "hook"
)

// The events a record line names.
const (
	EventRefused  = "refused"
	EventBypassed = "bypassed"
	EventDeferred = "deferred"
	EventWarned   = "warned"
)

// recordLine is one line of the record. It holds no path (never Verdict.At) and
// no session id: the line says what happened and to what resource, not where.
type recordLine struct {
	Time           string `json:"time"`
	Command        string `json:"command"`
	Event          string `json:"event"`
	Resource       string `json:"resource"`
	AvailableBytes uint64 `json:"available_bytes"`
	FloorGiB       int    `json:"floor_gib"`
	FloorFrom      string `json:"floor_from"`
}

// ownedByUser is a test seam: tests replace it to stand in for a file or
// directory another user owns.
var ownedByUser = hostdir.OwnedByUser

// RecordPath is ~/.niwa/admission.log, the home coming from os.UserHomeDir.
func RecordPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("admission record: finding the home directory: %w", err)
	}
	if home == "" {
		return "", errors.New("admission record: the home directory is empty")
	}
	return filepath.Join(home, ".niwa", RecordFileName), nil
}

// Record appends one line for v to the machine's admission record. A failure is
// returned for the caller to drop: a failed write never changes a verdict or a
// launch, so no caller acts on it or prints it.
func Record(command, event string, v Verdict) error {
	path, err := RecordPath()
	if err != nil {
		return err
	}
	return appendRecord(path, recordMax, time.Now(), command, event, v)
}

// cutLine returns s cut to printable ASCII on one line: each other byte, and
// the backslash, becomes \xNN, and the result stops before the escape or byte
// that would take it past recordLineMax bytes.
func cutLine(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		piece := string(rune(c))
		if c < 0x20 || c >= 0x7f || c == '\\' {
			piece = fmt.Sprintf(`\x%02x`, c)
		}
		if b.Len()+len(piece) > recordLineMax {
			break
		}
		b.WriteString(piece)
	}
	return b.String()
}

// recordTime formats an event's time for the record.
func recordTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// encodeRecord builds the line, one JSON object and a newline.
func encodeRecord(now time.Time, command, event string, v Verdict) ([]byte, error) {
	data, err := json.Marshal(recordLine{
		Time:           recordTime(now),
		Command:        cutLine(command),
		Event:          cutLine(event),
		Resource:       cutLine(v.Input),
		AvailableBytes: v.AvailableBytes,
		FloorGiB:       v.FloorGiB,
		FloorFrom:      cutLine(string(v.FloorFrom)),
	})
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// appendRecord writes one line to the record at path, rotating first once the
// file reaches limit (see hostlog.Append).
func appendRecord(path string, limit int64, now time.Time, command, event string, v Verdict) error {
	data, err := encodeRecord(now, command, event, v)
	if err != nil {
		return err
	}
	return hostlog.Append(path, limit, data, ownedByUser)
}
