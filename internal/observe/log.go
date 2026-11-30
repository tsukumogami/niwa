package observe

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// LogEntry is one rebuilt pass: its pass line and the reading of every
// session it watched, each the session's last session line at or before the
// pass.
type LogEntry struct {
	Pass     PassLine
	Readings []SessionLine
}

// matchSession reports whether id is selected by filter: every id when filter
// is empty, else the id itself or any id it is a leading part of.
func matchSession(id, filter string) bool {
	return filter == "" || strings.HasPrefix(id, filter)
}

// rebuild turns the record's lines, in the order they were written, into one
// entry per pass. A pass watched the sessions whose lines it wrote and those
// its pass line lists as unchanged; an unchanged short id stands for every
// session already in the record whose id starts with it. With a filter, only
// passes that watched a selected session are kept, each with the selected
// sessions' readings alone.
//
// Session lines a pass wrote with no pass line after them (a watcher killed
// mid-write) still count as those sessions' latest readings, but start no
// entry of their own.
func rebuild(lines []recordLine, filter string) []LogEntry {
	latest := map[string]SessionLine{}
	var pending []string
	var entries []LogEntry
	for _, l := range lines {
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
		ids := make([]string, 0, len(watched))
		for id := range watched {
			if matchSession(id, filter) {
				ids = append(ids, id)
			}
		}
		if filter != "" && len(ids) == 0 {
			continue
		}
		sort.Strings(ids)
		e := LogEntry{Pass: *l.pass}
		for _, id := range ids {
			e.Readings = append(e.Readings, latest[id])
		}
		entries = append(entries, e)
	}
	return entries
}

// ReadLog rebuilds every pass in the record under home's observer tree,
// filtered by session id (a full id or a leading part of one; empty for
// every session). The observer directory and the record must be private to
// the user, or it refuses. A host where no watcher has run yet has an empty
// log.
func ReadLog(home, session string) ([]LogEntry, error) {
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
	return rebuild(lines, session), nil
}

// WriteLog prints entries as JSON Lines: each pass line, then its readings.
func WriteLog(w io.Writer, entries []LogEntry) error {
	for _, e := range entries {
		values := make([]any, 0, len(e.Readings)+1)
		values = append(values, e.Pass)
		for _, r := range e.Readings {
			values = append(values, r)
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
