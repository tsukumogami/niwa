package observe

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// Corrections and planted cases are kept beside the record, in the record
// directory, one append-only JSON Lines file each. Only a person's niwa
// observe correct and niwa observe plant write them; the watcher's pass never
// opens either (TestOnlyPeopleWriteSideFiles holds that). They count toward
// the record's size bound and are never pruned or compacted. A planted case
// is taken back by appending a retired line to the planted file, so the
// file stays append-only.

const (
	correctionsFile = "corrections.jsonl"
	plantedFile     = "planted.jsonl"

	kindCorrection = "correction"
	kindPlanted    = "planted"
	kindRetired    = "retired"
)

// CorrectionLine is a person's mark that one stop was wrongly classed: the
// stop is named by its session and the time of the session line that started
// it, beside the class it was recorded with and the class the person says is
// right. Note is the person's own word on why, empty when none is given.
type CorrectionLine struct {
	T        time.Time `json:"t"`
	Kind     string    `json:"kind"`
	Session  string    `json:"session"`
	At       time.Time `json:"at"`
	Recorded Class     `json:"recorded"`
	Class    Class     `json:"class"`
	Note     string    `json:"note,omitempty"`
}

// MaxNoteBytes bounds a correction's note, so a side file line stays far
// below the readers' line cap.
const MaxNoteBytes = 1024

// PlantedLine is one line of the planted file. A line of kind "planted"
// registers a planted case: a session a reviewer ran into a known stop, and
// the Class its first stop should get. A line of kind "retired" takes the
// session's case out of the planted condition, with the person's Reason for
// it; the case's next planted line, if any, puts it back.
type PlantedLine struct {
	T       time.Time `json:"t"`
	Kind    string    `json:"kind"`
	Session string    `json:"session"`
	Class   Class     `json:"class,omitempty"`
	Reason  string    `json:"reason,omitempty"`
}

func correctionsPath(home string) string {
	return filepath.Join(hostdir.ObserverRecordDir(home), correctionsFile)
}

func plantedPath(home string) string {
	return filepath.Join(hostdir.ObserverRecordDir(home), plantedFile)
}

// knownClass refuses a class outside the class table, naming the ones a
// stop can have.
func knownClass(c Class) error {
	classes := Classes()
	names := make([]string, 0, len(classes))
	for _, k := range classes {
		if k == c {
			return nil
		}
		names = append(names, fmt.Sprintf("%q", k))
	}
	return fmt.Errorf("%q isn't a class the watcher records; the classes are %s", c, strings.Join(names, ", "))
}

// Correct marks the stop of session that started at at as wrongly classed,
// with class the one the person says is right, and returns the line it
// appended. session is a full id or a leading part of one that names one
// session with a stop at that time. It refuses, writing nothing, a class
// outside the table, a time that starts no stop of the session, a part of an
// id that names more than one such session, a class the stop already has,
// and a note longer than MaxNoteBytes or not valid UTF-8. note may be empty.
func Correct(home, session string, at time.Time, class Class, note string, now time.Time) (CorrectionLine, error) {
	if err := knownClass(class); err != nil {
		return CorrectionLine{}, err
	}
	if len(note) > MaxNoteBytes || !utf8.ValidString(note) {
		return CorrectionLine{}, fmt.Errorf("the note must be valid UTF-8 of at most %d bytes", MaxNoteBytes)
	}
	if session == "" {
		return CorrectionLine{}, errors.New("name the session whose stop you are correcting")
	}
	lines, err := readHostRecord(home)
	if err != nil {
		return CorrectionLine{}, err
	}
	var found []Stop
	for _, s := range stopsOf(lines) {
		named := slices.ContainsFunc(s.under(), func(id string) bool { return strings.HasPrefix(id, session) })
		if named && s.T.Equal(at) {
			found = append(found, s)
		}
	}
	switch {
	case len(found) == 0:
		return CorrectionLine{}, fmt.Errorf("no stop of session %s starts at %s in the record; niwa observe log --session %s shows its lines, and a stop is named by the t of the line that started it", session, at.UTC().Format(time.RFC3339Nano), session)
	case len(found) > 1:
		return CorrectionLine{}, fmt.Errorf("%s names more than one session with a stop at %s; give more of the session id", session, at.UTC().Format(time.RFC3339Nano))
	case found[0].Class == class:
		return CorrectionLine{}, fmt.Errorf("the stop of session %s at %s is already recorded as %q", found[0].Session, at.UTC().Format(time.RFC3339Nano), class)
	}
	line := CorrectionLine{T: now.UTC(), Kind: kindCorrection, Session: found[0].Session, At: found[0].T, Recorded: found[0].Class, Class: class, Note: note}
	return line, appendSideLine(home, correctionsPath(home), line)
}

// Plant registers session as a planted case whose first stop should get
// class, and returns the line it appended. The session needn't be in the
// record yet: a case may be planted before its session runs. It refuses,
// writing nothing, a class outside the table and a session id that isn't a
// bare name.
func Plant(home, session string, class Class, now time.Time) (PlantedLine, error) {
	if err := knownClass(class); err != nil {
		return PlantedLine{}, err
	}
	if !runner.BareName(session) {
		return PlantedLine{}, fmt.Errorf("%q isn't a session id: give the planted session's full id", session)
	}
	line := PlantedLine{T: now.UTC(), Kind: kindPlanted, Session: session, Class: class}
	return line, appendSideLine(home, plantedPath(home), line)
}

// Retire takes the planted case of session out of the planted condition,
// with reason the person's word on why, and returns the line it appended.
// session is a full id or a leading part of one that names one case planted
// and not retired. It refuses, writing nothing, an empty reason, one longer
// than MaxNoteBytes or not valid UTF-8, a session with no such case, and a
// part of an id that names more than one.
func Retire(home, session, reason string, now time.Time) (PlantedLine, error) {
	if strings.TrimSpace(reason) == "" {
		return PlantedLine{}, errors.New("give the reason the case is retired")
	}
	if len(reason) > MaxNoteBytes || !utf8.ValidString(reason) {
		return PlantedLine{}, fmt.Errorf("the reason must be valid UTF-8 of at most %d bytes", MaxNoteBytes)
	}
	if session == "" {
		return PlantedLine{}, errors.New("name the planted session whose case you are retiring")
	}
	lines, err := readPlanted(home)
	if err != nil {
		return PlantedLine{}, err
	}
	cases := plantedCases(lines)
	var found []string
	retired := ""
	for _, c := range cases {
		if !strings.HasPrefix(c.session, session) {
			continue
		}
		if c.retired {
			retired = c.session
			continue
		}
		found = append(found, c.session)
	}
	switch {
	case len(found) == 0 && retired != "":
		return PlantedLine{}, fmt.Errorf("the planted case of session %s is already retired", retired)
	case len(found) == 0:
		return PlantedLine{}, fmt.Errorf("no planted case names session %s; niwa observe summary lists the planted cases", session)
	case len(found) > 1:
		return PlantedLine{}, fmt.Errorf("%s names more than one planted case; give more of the session id", session)
	}
	line := PlantedLine{T: now.UTC(), Kind: kindRetired, Session: found[0], Reason: reason}
	return line, appendSideLine(home, plantedPath(home), line)
}

// plantedCase is a session's planted case as its planted lines leave it: the
// class its latest planted line gives, and whether a retired line came after
// that, with the retired line's reason.
type plantedCase struct {
	session string
	want    Class
	retired bool
	reason  string
}

// plantedCases folds the planted file's lines, in file order, into one case
// per planted session, sorted by session id. A retired line before any
// planted line of its session names no case and is ignored.
func plantedCases(lines []PlantedLine) []plantedCase {
	byID := map[string]*plantedCase{}
	for _, l := range lines {
		switch l.Kind {
		case kindPlanted:
			byID[l.Session] = &plantedCase{session: l.Session, want: l.Class}
		case kindRetired:
			if c, ok := byID[l.Session]; ok {
				c.retired, c.reason = true, l.Reason
			}
		}
	}
	out := make([]plantedCase, 0, len(byID))
	for _, c := range byID {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].session < out[j].session })
	return out
}

// appendSideLine appends one line to a file beside the record, after checking
// the observer directory is private to the user and making the record
// directory one if it isn't yet.
func appendSideLine(home, path string, v any) error {
	if err := hostdir.EnsureObserverTree(home); err != nil {
		return err
	}
	data, err := encodeLines(v)
	if err != nil {
		return err
	}
	return appendPrivate(hostdir.ObserverRecordDir(home), path, data)
}

// readCorrections reads every valid correction line. A missing file holds
// none.
func readCorrections(home string) ([]CorrectionLine, error) {
	var out []CorrectionLine
	err := readSideLines(correctionsPath(home), func(raw []byte) {
		var c CorrectionLine
		if json.Unmarshal(raw, &c) == nil && c.Kind == kindCorrection && runner.BareName(c.Session) && !c.At.IsZero() && c.Class != "" {
			out = append(out, c)
		}
	})
	return out, err
}

// readPlanted reads every valid line of the planted file, planted and
// retired, in file order. A missing file holds none.
func readPlanted(home string) ([]PlantedLine, error) {
	var out []PlantedLine
	err := readSideLines(plantedPath(home), func(raw []byte) {
		var p PlantedLine
		if json.Unmarshal(raw, &p) != nil || !runner.BareName(p.Session) {
			return
		}
		if (p.Kind == kindPlanted && p.Class != "") || (p.Kind == kindRetired && p.Reason != "") {
			out = append(out, p)
		}
	})
	return out, err
}

// readSideLines reads a file beside the record line by line; a missing file
// holds no lines.
func readSideLines(path string, each func(raw []byte)) error {
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := readPrivateLines(path, each); err != nil {
		return fmt.Errorf("refusing to read the session watcher's record: %w", err)
	}
	return nil
}
