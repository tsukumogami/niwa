package observe

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// LogEntry is one rebuilt pass: its pass line, the reading of every session
// it watched, each the session's last session line at or before the pass, and
// the decision lines the pass wrote.
type LogEntry struct {
	Pass      PassLine
	Readings  []SessionLine
	Decisions []DecisionLine
}

// LogFilter selects what ReadLog prints. Session is a full session id or a
// leading part of one, empty for every session; it selects a session's lines
// under every id the record gives it. Since and Until bound the
// passes by their time, each end included; a zero time leaves that end open.
type LogFilter struct {
	Session string
	Since   time.Time
	Until   time.Time
}

// inSpan reports whether t is inside the filter's span.
func (f LogFilter) inSpan(t time.Time) bool {
	if !f.Since.IsZero() && t.Before(f.Since) {
		return false
	}
	if !f.Until.IsZero() && t.After(f.Until) {
		return false
	}
	return true
}

// The forms --since and --until accept: an RFC 3339 time, or a date, which
// is a UTC day.
const (
	timeForms = "an RFC 3339 time such as 2026-12-03T14:05:00Z, or a date such as 2026-12-03 (a UTC day)"
)

// ParseLogTime parses a --since or --until value. A date is the start of its
// UTC day, or, when end is set, the last instant of it, so --until with a
// date takes in the whole day. Anything else is refused with a message
// naming the forms accepted.
func ParseLogTime(value string, end bool) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return t.UTC(), nil
	}
	if d, err := time.ParseInLocation(dayLayout, value, time.UTC); err == nil {
		if end {
			return d.AddDate(0, 0, 1).Add(-time.Nanosecond), nil
		}
		return d, nil
	}
	return time.Time{}, fmt.Errorf("%q isn't a time niwa reads: give %s", value, timeForms)
}

// matchSession reports whether id is selected by filter: every id when filter
// is empty, else the id itself or any id it is a leading part of.
func matchSession(id, filter string) bool {
	return filter == "" || strings.HasPrefix(id, filter)
}

// matchAny is matchSession for a session the record may give several ids: id
// itself, or any of ids.
func matchAny(id string, ids []string, filter string) bool {
	return matchSession(id, filter) || slices.ContainsFunc(ids, func(o string) bool { return matchSession(o, filter) })
}

// rebuild turns the record's lines, in the order they were written, into one
// entry per pass. A pass watched the sessions whose lines it wrote and those
// its pass line lists as unchanged; an unchanged short id stands for every
// session already in the record whose id starts with it. With a filter, only
// passes that watched a selected session are kept, each with the selected
// sessions' readings alone. The decision lines written before a pass line
// belong to that pass, and a filter keeps only the selected sessions' ones.
//
// Session lines a pass wrote with no pass line after them in the same day file
// (a watcher killed mid-write, or a day file compacted to its session lines)
// still count as those sessions' latest readings, but start no entry of their
// own and are never taken as watched by a pass in a later file.
func rebuild(lines []recordLine, filter LogFilter) []LogEntry {
	latest := map[string]SessionLine{}
	ids := sessionIDs(lines)
	var pending []string
	var decisions []DecisionLine
	var entries []LogEntry
	day := ""
	for _, l := range lines {
		if l.day != day {
			day, pending, decisions = l.day, nil, nil
		}
		if l.decision != nil {
			decisions = append(decisions, *l.decision)
			continue
		}
		if l.session != nil {
			latest[l.session.Session] = *l.session
			pending = append(pending, l.session.Session)
			continue
		}
		watched := map[string]bool{}
		for _, id := range pending {
			watched[id] = true
		}
		pending = nil
		decided := decisions
		decisions = nil
		for _, short := range l.pass.Unchanged {
			if short == "" {
				continue
			}
			for id := range latest {
				if strings.HasPrefix(id, short) {
					watched[id] = true
				}
			}
		}
		if !filter.inSpan(l.pass.T) {
			continue
		}
		read := make([]string, 0, len(watched))
		for id := range watched {
			if matchAny(id, ids[id], filter.Session) {
				read = append(read, id)
			}
		}
		if filter.Session != "" && len(read) == 0 {
			continue
		}
		sort.Strings(read)
		e := LogEntry{Pass: *l.pass}
		for _, id := range read {
			e.Readings = append(e.Readings, latest[id])
		}
		for _, d := range decided {
			if matchAny(d.Session, ids[d.Session], filter.Session) {
				e.Decisions = append(e.Decisions, d)
			}
		}
		entries = append(entries, e)
	}
	return entries
}

// ReadLog rebuilds every pass in the record under home's observer tree that
// filter selects. The observer directory and the record must be private to
// the user, or it refuses. A host where no watcher has run yet has an empty
// log.
func ReadLog(home string, filter LogFilter) ([]LogEntry, error) {
	lines, err := readHostRecord(home)
	if err != nil {
		return nil, err
	}
	return rebuild(lines, filter), nil
}

// readHostRecord reads every valid line of home's record after checking the
// observer directory is private to the user. A host where no watcher has run
// yet has no lines.
func readHostRecord(home string) ([]recordLine, error) {
	dir := hostdir.ObserverDir(home)
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err := hostdir.CheckPrivateDir(dir); err != nil {
		return nil, fmt.Errorf("refusing to read the session watcher's record: %w", err)
	}
	lines, err := readRecord(hostdir.ObserverRecordDir(home))
	if err != nil {
		return nil, fmt.Errorf("refusing to read the session watcher's record: %w", err)
	}
	return lines, nil
}

// WriteLog prints entries as JSON Lines: each pass line, then its readings,
// then its decision lines.
func WriteLog(w io.Writer, entries []LogEntry) error {
	for _, e := range entries {
		values := make([]any, 0, len(e.Readings)+len(e.Decisions)+1)
		values = append(values, e.Pass)
		for _, r := range e.Readings {
			values = append(values, r)
		}
		for _, d := range e.Decisions {
			values = append(values, d)
		}
		data, err := encodeLines(values...)
		if err != nil {
			return err
		}
		if _, err := w.Write(data); err != nil {
			return err
		}
	}
	return nil
}
