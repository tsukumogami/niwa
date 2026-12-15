package runner

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
)

// DaemonLog is the runner's daemon log in Claude Code's config directory:
// $CLAUDE_CONFIG_DIR, read through getenv, when it is an absolute path, and
// home's .claude otherwise (claudeconfig.Dir). The watcher reads it, and this
// package is the one that names the runner's own files, so the file name is
// spelled here. It is "" when there is no directory to name it under.
func DaemonLog(home string, getenv func(string) string) string {
	dir := claudeconfig.Dir(home, getenv)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "daemon.log")
}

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
	// Cwd is the session's working directory, kept only when it is an
	// absolute, clean path of at most maxCwdLen bytes with no control
	// character; "" otherwise. The watcher names an undispatched session's
	// transcript from it and labels an alert with it. It never reaches the
	// record.
	Cwd string
	// Name is the session's launch name, at most maxNameLen bytes of valid
	// UTF-8; "" otherwise. It is session-shaped text, used only for an
	// alert's label after cleaning, and never reaches the record.
	Name string
	// Unusable is true when decode dropped a value of this row: an id or
	// sessionId that isn't a bare name, an id longer than maxIDLen, or a
	// status, state or waitingFor that isn't a short word (see wordValue).
	// The dropped field reads "", so nothing a worker can shape reaches the
	// record, and the row classifies as can't tell.
	Unusable bool
}

// maxIDLen and maxWordLen bound what the watcher keeps of a row. Real ids are
// a few dozen bytes and real status, state and waitingFor values a single
// word, so anything longer isn't one the classifier knows anyway.
const (
	maxIDLen   = 128
	maxWordLen = 64
	maxCwdLen  = 4096
	maxNameLen = 256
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

// DecodeListing decodes `claude agents --json --all` output through
// DecodeObjects, so it accepts and refuses exactly the listings niwa's other
// reader of that output does (destroy's, in package cli). Of each row only
// id, sessionId, pid, status, state, waitingFor, cwd and name are read, by
// their exact key; a classifier field of the wrong type is an error, a cwd or
// name of the wrong type is dropped, and a null or absent field is its zero
// value. Any error is recorded as an unreadable listing, never as an
// empty one.
//
// A value of the right type that the watcher won't keep fails only its own
// row, never the listing: see decodeRow.
//
// Error text names the row and the field but never quotes the output, which
// a worker can shape.
func DecodeListing(out []byte) (Listing, error) {
	objs, err := DecodeObjects(out)
	if err != nil {
		return Listing{}, err
	}
	rows := make([]Row, 0, len(objs))
	for i, o := range objs {
		row, err := decodeRow(o)
		if err != nil {
			return Listing{}, fmt.Errorf("reading claude agents output: row %d: %w", i, err)
		}
		rows = append(rows, row)
	}
	return Listing{Rows: rows}, nil
}

// decodeRow decodes one listing row. A field of the wrong type is an error;
// a value the watcher won't keep is dropped and the row marked Unusable.
//
// The rule for a kept value: id and sessionId must be bare names (a path
// would let a worker steer a later read), id at most maxIDLen bytes, and
// status, state and waitingFor short words. A value failing it is dropped
// here rather than failing the listing, because an error would make every
// session can't tell for the pass, and one worker could then blind the
// watcher to all the others. The row itself classifies as can't tell.
func decodeRow(o Object) (Row, error) {
	var row Row
	var err error
	if row.ID, err = o.String("id"); err != nil {
		return Row{}, err
	}
	if row.SessionID, err = o.String("sessionId"); err != nil {
		return Row{}, err
	}
	if row.Status, err = o.String("status"); err != nil {
		return Row{}, err
	}
	if row.State, err = o.String("state"); err != nil {
		return Row{}, err
	}
	if row.WaitingFor, err = o.String("waitingFor"); err != nil {
		return Row{}, err
	}
	if row.PID, err = o.Int("pid"); err != nil {
		return Row{}, err
	}
	// cwd and name are kept or dropped on their own: neither is a classifier
	// input, so a bad one, of the wrong type included, never fails the
	// listing or marks the row unusable. It only leaves the alert without a
	// label.
	if row.Cwd, err = o.String("cwd"); err != nil {
		row.Cwd = ""
	}
	if row.Name, err = o.String("name"); err != nil {
		row.Name = ""
	}
	if !cleanPath(row.Cwd) {
		row.Cwd = ""
	}
	if len(row.Name) > maxNameLen || !utf8.ValidString(row.Name) {
		row.Name = ""
	}
	if row.ID != "" && (!BareName(row.ID) || len(row.ID) > maxIDLen) {
		row.ID, row.Unusable = "", true
	}
	if row.SessionID != "" && !BareName(row.SessionID) {
		row.SessionID, row.Unusable = "", true
	}
	for _, v := range []*string{&row.Status, &row.State, &row.WaitingFor} {
		if !wordValue(*v) {
			*v, row.Unusable = "", true
		}
	}
	return row, nil
}

// Object is one row of the runner's listing, its keys not yet read. Its
// readers match a key exactly, unlike encoding/json's struct decode, which
// would also take "ID" or "PID".
type Object map[string]json.RawMessage

// DecodeObjects is the one strict reading of `claude agents --json --all`
// output that both of niwa's readers of it go through: one JSON array of
// objects, no null row, nothing after it. Anything else is an error, which no
// caller reads as an empty listing. An empty list decodes to an empty,
// non-nil slice.
func DecodeObjects(out []byte) ([]Object, error) {
	dec := json.NewDecoder(bytes.NewReader(out))
	var raw []json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return nil, errors.New("reading claude agents output: not a JSON list")
	}
	if raw == nil {
		return nil, errors.New("reading claude agents output: not a list")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("reading claude agents output: more after the list")
	}
	objs := make([]Object, 0, len(raw))
	for i, r := range raw {
		var o Object
		if t := bytes.TrimSpace(r); len(t) == 0 || t[0] != '{' || json.Unmarshal(r, &o) != nil {
			return nil, fmt.Errorf("reading claude agents output: row %d: not an object", i)
		}
		objs = append(objs, o)
	}
	return objs, nil
}

// String reads a string field; absent and null are "".
func (o Object) String(name string) (string, error) {
	v, ok := o[name]
	if !ok || isNull(v) {
		return "", nil
	}
	var s string
	if err := json.Unmarshal(v, &s); err != nil {
		return "", fmt.Errorf("%s is not a string", name)
	}
	return s, nil
}

// Int reads an integer field; absent and null are 0. A fraction, an exponent
// or a value past int's range is an error.
func (o Object) Int(name string) (int, error) {
	v, ok := o[name]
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

// cleanPath reports whether s is a path the watcher keeps from a row: absolute,
// clean, at most maxCwdLen bytes and free of control characters.
func cleanPath(s string) bool {
	if s == "" || len(s) > maxCwdLen || !filepath.IsAbs(s) || filepath.Clean(s) != s {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f })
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
