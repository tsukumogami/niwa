package observe

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// The record is one JSON Lines file per UTC day under record/. Each pass
// appends the session lines for every session whose reading changed, then one
// pass line. A session's reading at any pass is its last session line at or
// before that pass, so readings that didn't change are stored once, as the
// short ids on the pass line, and every pass can still be rebuilt.

const (
	kindPass       = "pass"
	kindSession    = "session"
	kindDecision   = "decision"
	kindUnfinished = "unfinished-act"

	// shortIDLen is how much of a session id the pass line keeps for a
	// session whose reading didn't change.
	shortIDLen = 8

	// maxLine bounds one record line on read. A real pass line is about a
	// kilobyte; a longer line is skipped, never half-read.
	maxLine = 1 << 20

	dayLayout = "2006-01-02"
)

// dayFileName matches a day file's name.
var dayFileName = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}\.jsonl$`)

// PassLine is the line each pass ends with. Final marks the last line a
// watcher writes, once no session is left for it to watch: it reads nothing
// and records no session, and the watcher exits after it.
type PassLine struct {
	T          time.Time      `json:"t"`
	Kind       string         `json:"kind"`
	PID        int            `json:"pid"`
	Runner     string         `json:"runner"`
	RunnerPath string         `json:"runner_path"`
	Counts     map[string]int `json:"counts"`
	Unchanged  []string       `json:"unchanged"`
	Unreadable bool           `json:"unreadable,omitempty"`
	Final      bool           `json:"final,omitempty"`
}

// UnfinishedActLine is written by a watcher told to stop (SIGTERM, a replacement)
// that waited Waited for an act it was in the middle of and stopped it
// unfinished once ActDrain ran out. Session names the act's session. A
// reader that doesn't know the kind skips it.
type UnfinishedActLine struct {
	T       time.Time `json:"t"`
	Kind    string    `json:"kind"`
	PID     int       `json:"pid"`
	Session string    `json:"session"`
	Class   Class     `json:"class,omitempty"`
	Waited  string    `json:"waited"`
}

// SessionLine is one session's reading, written when its class, reason or
// sources changed since its last line. State and Would are the class's row
// of the class table (classes.go), written out so a reader of the record
// needs no table: State is the koto-derived state, "unknown" for can't tell.
//
// A session niwa dispatched has Watched true. On a host with an alert route
// the watcher also reads every other live session the listing shows; its
// line has Watched false and empty workspace and instance, and the summary
// passes over it (as it does an older watcher's line of that shape). WaitingOnPerson is the waiting-on-a-person
// rule at that pass, so a reader that wants every session waiting on a person
// selects kind == "session" and waiting_on_person, with no class table. A
// line written before either field existed is a dispatched session's, and
// reads as watched.
type SessionLine struct {
	T               time.Time `json:"t"`
	Kind            string    `json:"kind"`
	Session         string    `json:"session"`
	Workspace       string    `json:"workspace"`
	Instance        string    `json:"instance"`
	Watched         bool      `json:"watched"`
	WaitingOnPerson bool      `json:"waiting_on_person"`
	Sources         Sources   `json:"sources"`
	Class           Class     `json:"class"`
	State           string    `json:"state"`
	Reason          string    `json:"reason"`
	Would           Would     `json:"would"`
	// PreviousSession is the id the session was recorded under before
	// Session, on the first line under a new id: the lines under both ids are
	// one session's. It comes again until the move is finished and the marker
	// rewritten, and says no more then. Additive.
	PreviousSession string `json:"previous_session,omitempty"`
}

// DecisionLine is the observer's decision about one session standing on a
// dialog (decide.go), written by every pass that decides for it, or about one
// that stopped or stalled (bringback.go), written when that changes, before
// the pass line. Class is the dialog's or the stop's class, Attempts the
// session's attempt
// count after the decision, and Outcome, for an act, retask's state word. A
// disarmed line is about the host rather than a session: it has no Session
// or Class, and Condition names the condition that turned acting off. A
// reader that doesn't know the kind skips it, so the summary's counts and the
// session lines' change-only writing are unchanged by it. Session is the
// session's id, which the runner wrote; like every record value it is shown,
// never acted on.
type DecisionLine struct {
	T        time.Time      `json:"t"`
	Kind     string         `json:"kind"`
	Session  string         `json:"session,omitempty"`
	Class    Class          `json:"class,omitempty"`
	Decision Decision       `json:"decision"`
	Reason   DecisionReason `json:"reason"`
	// Would is the would-have action the line settles on. Only a line about
	// a permission prompt's owner (prompt-owned, prompt-owner-unreadable)
	// carries it, as leave-alone; it is additive, so a reader that doesn't
	// know it reads the line as before.
	Would     Would  `json:"would,omitempty"`
	Attempts  int    `json:"attempts"`
	Outcome   string `json:"outcome,omitempty"`
	Condition string `json:"condition,omitempty"`
	// Actor names the watcher that took an act and who armed the host. Only
	// the line of an act's outcome carries it.
	Actor *Actor `json:"actor,omitempty"`
	// Question and Command name the workspace answer that decided the line
	// (answers.go), and Detail quotes why: a command's reason, the last line
	// of a failure's stderr, or what couldn't be read. Answers lists every
	// answer word the decision consulted, as question=word pairs. A line no
	// command took part in carries none of them, but for a Detail that names a
	// turn in doubt (Doubt), which comes first where there is both.
	Question string   `json:"question,omitempty"`
	Command  string   `json:"command,omitempty"`
	Detail   string   `json:"detail,omitempty"`
	Answers  []string `json:"answers,omitempty"`
	// Basis and Holder are the optional fields of the answer the
	// workspace's mode command gave (ModeAnswer): why it answered so, and
	// who holds the session. Both are additive.
	Basis  string `json:"basis,omitempty"`
	Holder string `json:"holder,omitempty"`
	// ModeSource is where the mode came from, only where the workspace's
	// mode command has final_say: workspace when its answer decided, niwa
	// when niwa's own record did. Additive.
	ModeSource string `json:"mode_source,omitempty"`
	// Case is the dialog's case by the workspace's needs read (NeedsCase),
	// only where the workspace configures one and the read was made: never
	// on a line for a session that read interactive. Additive.
	Case NeedsCase `json:"case,omitempty"`
	// Parent, Message, Identities, Owners and Ancestor belong to an idle
	// worker's line (orphan.go): the parent niwa's lineage names, the name
	// of the message a would-send would carry, the questions the workspace's
	// question-owner command named, the sessions it said own them, and the
	// session above the parent that kept the worker waiting. All are
	// additive, so a reader that doesn't know them reads the line as before.
	Parent     string   `json:"parent,omitempty"`
	Message    string   `json:"message,omitempty"`
	Identities []string `json:"identities,omitempty"`
	Owners     []string `json:"owners,omitempty"`
	Ancestor   string   `json:"ancestor,omitempty"`
	// Cause, Settle, Resets and LimitType belong to a stopped or stalled
	// session's line (bringback.go), which is written only when its decision,
	// reason or reset time changed: what stopped it, the runner's word for
	// how its job ended where that leaves somebody's own stop possible, and
	// a usage limit's reset time and type. All are additive.
	Cause     Cause     `json:"cause,omitempty"`
	Settle    string    `json:"settle,omitempty"`
	Resets    time.Time `json:"resets,omitzero"`
	LimitType string    `json:"limit_type,omitempty"`
}

// sessionIDs gives, for every id a line's previous_session links to another,
// all the ids of that session. An id with no such link isn't in it.
func sessionIDs(lines []recordLine) map[string][]string {
	ids := map[string][]string{}
	group := func(id string) []string {
		if g := ids[id]; g != nil {
			return g
		}
		return []string{id}
	}
	for _, l := range lines {
		if l.session == nil || l.session.PreviousSession == "" {
			continue
		}
		before, after := l.session.PreviousSession, l.session.Session
		if slices.Contains(ids[before], after) {
			continue
		}
		all := slices.Concat(group(before), group(after))
		for _, id := range all {
			ids[id] = all
		}
	}
	return ids
}

// shortID is the part of a session id the pass line keeps.
func shortID(id string) string {
	if len(id) > shortIDLen {
		return id[:shortIDLen]
	}
	return id
}

// dayFile is the record file a line written at t goes into.
func dayFile(recordDir string, t time.Time) string {
	return filepath.Join(recordDir, t.UTC().Format(dayLayout)+".jsonl")
}

// encodeLines renders each value as one JSON line.
func encodeLines(values ...any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	for _, v := range values {
		if err := enc.Encode(v); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

// appendRecord appends data, whole lines, to the day file for t. The record
// directory is made a private directory of the user's again first, so a
// directory someone removed or widened between passes is put right or
// refused. The file is opened for appending without following a symlink and
// must be a regular file of the user's that no one else can reach. A file
// whose last line a killed watcher left torn gets a newline first, so the torn
// line stays one invalid line that readers skip, rather than swallowing the
// first line written after it.
func appendRecord(recordDir string, t time.Time, data []byte) error {
	return appendPrivate(recordDir, dayFile(recordDir, t), data)
}

// appendPrivate appends data, whole lines, to path in recordDir, under the
// rules appendRecord describes. The day files and the files beside them
// (corrections.go) are all written through it.
func appendPrivate(recordDir, path string, data []byte) error {
	if err := hostdir.EnsurePrivateDir(recordDir); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return fmt.Errorf("opening the record %s: %w", path, err)
	}
	defer f.Close()
	info, err := checkPrivateFile(f)
	if err != nil {
		return fmt.Errorf("the record %s: %w", path, err)
	}
	if size := info.Size(); size > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, size-1); err != nil {
			return fmt.Errorf("reading the end of the record %s: %w", path, err)
		}
		if last[0] != '\n' {
			data = append([]byte{'\n'}, data...)
		}
	}
	if _, err := f.Write(data); err != nil {
		return fmt.Errorf("appending to the record %s: %w", path, err)
	}
	return nil
}

// recordLine is one valid line of the record: a pass line, a session line or
// a decision line.
// day is the day file it was read from: a pass writes all its lines to one day
// file, so a session line never belongs to a pass in another file.
type recordLine struct {
	pass     *PassLine
	session  *SessionLine
	decision *DecisionLine
	day      string
}

// readRecord reads every valid line of every day file under recordDir, day
// files in name order (which is time order) and lines in file order (which is
// the order the single lock holder wrote them). The directory and every day
// file must be private to the user, or the read fails: the record names
// projects and paths, and a reader that found it reachable by others refuses
// to treat it as the user's own. A missing directory holds no lines. A torn,
// overlong or invalid line is skipped.
func readRecord(recordDir string) ([]recordLine, error) {
	if _, err := os.Lstat(recordDir); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err := hostdir.CheckPrivateDir(recordDir); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(recordDir)
	if err != nil {
		return nil, fmt.Errorf("listing the record %s: %w", recordDir, err)
	}
	var names []string
	for _, e := range entries {
		if dayFileName.MatchString(e.Name()) {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	var lines []recordLine
	for _, name := range names {
		got, err := readDayFile(filepath.Join(recordDir, name))
		if err != nil {
			return nil, err
		}
		for i := range got {
			got[i].day = name
		}
		lines = append(lines, got...)
	}
	return lines, nil
}

func readDayFile(path string) ([]recordLine, error) {
	var lines []recordLine
	err := readPrivateLines(path, func(raw []byte) {
		if l, ok := parseRecordLine(raw); ok {
			lines = append(lines, l)
		}
	})
	return lines, err
}

// readPrivateLines calls each with every whole line of path, a regular file of
// the user's that no one else can reach, opened without following a symlink.
// A torn or overlong line is skipped.
func readPrivateLines(path string, each func(raw []byte)) error {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("opening the record %s (only a regular file is read, never through a symlink): %w", path, err)
	}
	defer f.Close()
	if _, err := checkPrivateFile(f); err != nil {
		return fmt.Errorf("the record %s: %w", path, err)
	}
	r := bufio.NewReaderSize(f, 64<<10)
	for {
		raw, err := readBoundedLine(r)
		if raw != nil {
			each(raw)
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading the record %s: %w", path, err)
		}
	}
}

// readBoundedLine reads one newline-terminated line. A line longer than
// maxLine is consumed and returned as nil; a final line with no newline is
// torn and also returned as nil.
func readBoundedLine(r *bufio.Reader) ([]byte, error) {
	var line []byte
	overlong := false
	for {
		chunk, err := r.ReadSlice('\n')
		if !overlong {
			if len(line)+len(chunk) > maxLine+1 {
				overlong, line = true, nil
			} else {
				line = append(line, chunk...)
			}
		}
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case err != nil:
			// EOF before a newline: whatever was read is a torn line.
			return nil, err
		}
		if overlong {
			return nil, nil
		}
		return line, nil
	}
}

// parseRecordLine decodes one line and keeps it only when it is a pass line,
// a session line or a decision line with the fields a rebuild needs.
func parseRecordLine(raw []byte) (recordLine, bool) {
	var head struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return recordLine{}, false
	}
	switch head.Kind {
	case kindPass:
		var p PassLine
		if err := json.Unmarshal(raw, &p); err != nil || p.T.IsZero() {
			return recordLine{}, false
		}
		return recordLine{pass: &p}, true
	case kindSession:
		s := SessionLine{Watched: true}
		if err := json.Unmarshal(raw, &s); err != nil || s.T.IsZero() || !runner.BareName(s.Session) || s.Class == "" {
			return recordLine{}, false
		}
		if !runner.BareName(s.PreviousSession) || s.PreviousSession == s.Session {
			s.PreviousSession = ""
		}
		return recordLine{session: &s}, true
	case kindDecision:
		var d DecisionLine
		if err := json.Unmarshal(raw, &d); err != nil || d.T.IsZero() || d.Decision == "" {
			return recordLine{}, false
		}
		// Only a disarmed line, which is about the host, has no session.
		if hostLine := d.Session == "" && d.Reason == WhyDisarmed; !hostLine && !runner.BareName(d.Session) {
			return recordLine{}, false
		}
		return recordLine{decision: &d}, true
	}
	return recordLine{}, false
}
