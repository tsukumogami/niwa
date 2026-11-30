package runner

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Row is one session of the runner's listing, reduced to the fields the
// classifier uses. Every other field of the runner's row is dropped at decode,
// so nothing the watcher doesn't read can reach its record.
type Row struct {
	// ID names the session's job directory under ~/.claude/jobs/.
	ID string
	// SessionID is the session's full id, the one dispatch records.
	SessionID string
	// PID is the session's process while one lives; zero otherwise.
	PID int
	// Status is busy, idle or waiting while a process lives; empty
	// otherwise.
	Status string
	// State is the job's lifecycle (done, stopped, working, blocked).
	State string
	// WaitingFor names the dialog that stands, while one does.
	WaitingFor string
	// Unusable names the first field whose value was dropped at decode
	// because it isn't a short word (see wordValue), or is "" when every
	// field was kept. The field's value is then "", so nothing a worker can
	// shape at length reaches the record.
	Unusable string
}

// maxIDLen and maxWordLen bound what the watcher keeps of a row. Real ids are
// a few dozen bytes and real status, state and waitingFor values a single
// word, so anything longer isn't one the classifier knows anyway.
const (
	maxIDLen   = 128
	maxWordLen = 64
)

// wordValue reports whether s is a value the watcher keeps from a word field:
// at most maxWordLen bytes of ASCII letters, digits, spaces, '.', '_', ':'
// and '-'. Spaces stay because waitingFor names a dialog in words.
func wordValue(s string) bool {
	if len(s) > maxWordLen {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
			r == ' ' || r == '.' || r == '_' || r == ':' || r == '-')
	})
}

// Listing is one read of the runner's session listing.
type Listing struct {
	Rows []Row
}

// Matching returns the listing's rows whose session id is sessionID, in
// listing order.
func (l Listing) Matching(sessionID string) []Row {
	var rows []Row
	for _, r := range l.Rows {
		if r.SessionID == sessionID {
			rows = append(rows, r)
		}
	}
	return rows
}

// DecodeListing decodes `claude agents --json --all` output strictly: one
// JSON array of objects, no null row, nothing after it. Of each row only id,
// sessionId, pid, status, state and waitingFor are read, by their exact key;
// a used field of the wrong type is an error, and a null or absent one is its
// zero value. id and sessionId are accepted only as bare names, never as
// paths. Anything else is an error, which the watcher records as an
// unreadable listing, never as an empty one.
//
// Error text names the row and the field but never quotes the output, which
// a worker can shape.
func DecodeListing(out []byte) (Listing, error) {
	dec := json.NewDecoder(bytes.NewReader(out))
	var raw []json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return Listing{}, errors.New("reading claude agents output: not a JSON list")
	}
	if raw == nil {
		return Listing{}, errors.New("reading claude agents output: not a list")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Listing{}, errors.New("reading claude agents output: more after the list")
	}
	rows := make([]Row, 0, len(raw))
	for i, r := range raw {
		row, err := decodeRow(r)
		if err != nil {
			return Listing{}, fmt.Errorf("reading claude agents output: row %d: %w", i, err)
		}
		rows = append(rows, row)
	}
	return Listing{Rows: rows}, nil
}

// decodeRow decodes one listing row. Keys are matched exactly, unlike
// encoding/json's struct decode, which would also take "ID" or "PID".
func decodeRow(r json.RawMessage) (Row, error) {
	if t := bytes.TrimSpace(r); len(t) == 0 || t[0] != '{' {
		return Row{}, errors.New("not an object")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(r, &fields); err != nil {
		return Row{}, errors.New("not an object")
	}
	var row Row
	var err error
	if row.ID, err = stringField(fields, "id"); err != nil {
		return Row{}, err
	}
	if row.SessionID, err = stringField(fields, "sessionId"); err != nil {
		return Row{}, err
	}
	if row.Status, err = stringField(fields, "status"); err != nil {
		return Row{}, err
	}
	if row.State, err = stringField(fields, "state"); err != nil {
		return Row{}, err
	}
	if row.WaitingFor, err = stringField(fields, "waitingFor"); err != nil {
		return Row{}, err
	}
	if row.PID, err = intField(fields, "pid"); err != nil {
		return Row{}, err
	}
	for _, f := range []struct{ name, value string }{{"id", row.ID}, {"sessionId", row.SessionID}} {
		if f.value != "" && !BareName(f.value) {
			return Row{}, fmt.Errorf("%s is not a bare name", f.name)
		}
	}
	// A value too long or odd to be one the classifier knows is dropped here
	// rather than failing the listing: an error would make every session
	// can't tell for the pass, so one worker could blind the watcher to all
	// the others. The row itself reads can't tell, through Unusable.
	if len(row.ID) > maxIDLen {
		row.ID, row.Unusable = "", "id"
	}
	for _, f := range []struct {
		name  string
		value *string
	}{{"status", &row.Status}, {"state", &row.State}, {"waitingFor", &row.WaitingFor}} {
		if !wordValue(*f.value) {
			*f.value = ""
			if row.Unusable == "" {
				row.Unusable = f.name
			}
		}
	}
	return row, nil
}

// stringField reads a string field; absent and null are "".
func stringField(fields map[string]json.RawMessage, name string) (string, error) {
	v, ok := fields[name]
	if !ok || isNull(v) {
		return "", nil
	}
	var s string
	if err := json.Unmarshal(v, &s); err != nil {
		return "", fmt.Errorf("%s is not a string", name)
	}
	return s, nil
}

// intField reads an integer field; absent and null are 0. A fraction, an
// exponent or a value past int's range is an error.
func intField(fields map[string]json.RawMessage, name string) (int, error) {
	v, ok := fields[name]
	if !ok || isNull(v) {
		return 0, nil
	}
	var n int
	if err := json.Unmarshal(v, &n); err != nil {
		return 0, fmt.Errorf("%s is not an integer", name)
	}
	return n, nil
}

func isNull(v json.RawMessage) bool {
	return string(bytes.TrimSpace(v)) == "null"
}

// BareName reports whether s can be used as a single path element: non-empty,
// not "." or "..", and free of path separators, NUL and every other control
// character.
func BareName(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool {
		return r == '/' || r == '\\' || r < 0x20 || r == 0x7f
	})
}
