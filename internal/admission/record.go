package admission

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tsukumogami/niwa/internal/hostdir"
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
// file reaches limit. The line is one write to a file opened O_APPEND, so it
// lands whole beside another command's lines. Nothing is written unless the
// directory holding the file is a real directory the user owns; it is created
// 0700 when missing, so no line is ever written through a link to somewhere
// else.
func appendRecord(path string, limit int64, now time.Time, command, event string, v Verdict) error {
	data, err := encodeRecord(now, command, event, v)
	if err != nil {
		return err
	}
	if err := ensureRecordDir(filepath.Dir(path)); err != nil {
		return err
	}
	f, err := openRecord(path)
	if err != nil {
		return err
	}
	defer func() { f.Close() }()
	// A file reopened because another command rotated first is checked again;
	// that it's full too takes several commands rotating at once, so a few
	// tries bound the loop.
	var rotateErr error
	for try := 0; try < 3; try++ {
		next, err := rotateRecord(f, path, limit)
		if err != nil && rotateErr == nil {
			rotateErr = err
		}
		if next == f {
			break
		}
		f = next
	}
	if _, err := f.Write(data); err != nil {
		return fmt.Errorf("writing the admission record: %w", err)
	}
	return rotateErr
}

// ensureRecordDir makes dir a real directory the user owns, creating it 0700
// when it is missing. A link, a file or another user's directory is refused.
func ensureRecordDir(dir string) error {
	if err := os.Mkdir(dir, 0o700); err != nil && !os.IsExist(err) {
		return fmt.Errorf("creating %s: %w", dir, err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("inspecting %s: %w", dir, err)
	}
	if !info.IsDir() || !ownedByUser(info) {
		return fmt.Errorf("admission record: %s is not a directory the user owns", dir)
	}
	return nil
}

// openRecord opens the record at path for appending, creating it 0600. It
// never follows a link at path and never waits on a fifo there, and it refuses
// anything that, once open, isn't a regular file the user owns.
func openRecord(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening the admission record: %w", err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("inspecting the admission record: %w", err)
	}
	if !info.Mode().IsRegular() || !ownedByUser(info) {
		f.Close()
		return nil, fmt.Errorf("the admission record %s is not a regular file the user owns", path)
	}
	return f, nil
}

// rotateRecord returns the file the next line goes to. While f is smaller than
// limit, or isn't a regular file, that's f. Once it's full, and the path still
// names it, admission.log is renamed over admission.log.1 and a new
// admission.log is opened; when the path names another file, another command
// rotated first, and that file is opened instead. f is closed whenever another
// file is returned.
//
// The check and the rename run under an exclusive flock on the full file: two
// commands that both find it full take turns, and the second finds the path
// naming the first one's new file and reopens it, rather than renaming that new
// file over the generation just kept. A failure leaves the line going to f, the
// full file, and is returned to be reported.
func rotateRecord(f *os.File, path string, limit int64) (*os.File, error) {
	info, err := f.Stat()
	if err != nil {
		return f, fmt.Errorf("inspecting the admission record: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() < limit {
		return f, nil
	}
	fd := int(f.Fd())
	if err := unix.Flock(fd, unix.LOCK_EX); err != nil {
		return f, fmt.Errorf("locking the admission record to rotate it: %w", err)
	}
	next, err := rotateRecordLocked(info, path)
	if err != nil {
		_ = unix.Flock(fd, unix.LOCK_UN)
		return f, err
	}
	// Closing the full file's descriptor releases its lock.
	f.Close()
	return next, nil
}

// rotateRecordLocked is rotateRecord's work once it holds the full file's lock:
// info is that file's. It renames path over path.1 when path still names that
// file, then opens path. path.1 is never opened: the rename replaces whatever
// is there, a link included, rather than following it.
func rotateRecordLocked(info os.FileInfo, path string) (*os.File, error) {
	named, err := os.Lstat(path)
	switch {
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return nil, fmt.Errorf("inspecting the admission record: %w", err)
	case err == nil && os.SameFile(info, named):
		if err := os.Rename(path, path+".1"); err != nil {
			return nil, fmt.Errorf("rotating the admission record: %w", err)
		}
	}
	return openRecord(path)
}
