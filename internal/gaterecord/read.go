package gaterecord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"

	"golang.org/x/sys/unix"
)

// Record is a session's entries, oldest first.
type Record struct {
	// Sessions are the session ids whose files were read together: the one
	// asked for first, then each other one with an entry of a dispatch the
	// first one's file names.
	Sessions []string
	Entries  []Read
	// Unread counts the lines that hold no entry this niwa can read, such as
	// one cut off by a full disk.
	Unread int
}

// Read is one entry as it was read.
type Read struct {
	// Entry is the entry with every string printable and short.
	Entry
	// Raw is the entry as stored, with whatever this niwa doesn't know.
	Raw json.RawMessage
	// Disagrees says what a step's session read otherwise than the last
	// answer before it: DisagreesState, DisagreesLevel, DisagreesAuthority.
	Disagrees []string
}

// ReadSession reads the record of sessionID in dir, with that of every
// session its dispatch also ran under, sorts them by time and marks each
// step that disagrees with the last answer before it. A session with no
// record gives an empty one. A record file that is there and can't be read is
// an error, so a caller never takes part of a record for all of it. What isn't
// niwa's own file at such a name, a link or a folder, reads as missing.
func ReadSession(ctx context.Context, dir, sessionID string) (Record, error) {
	if _, ok := fileName(sessionID); !ok {
		return Record{}, errSession
	}
	if dir == "" {
		return Record{}, errNoHome
	}
	rec := Record{Sessions: []string{sessionID}}
	d, err := openDir(dir, false)
	if errors.Is(err, os.ErrNotExist) {
		return rec, nil
	}
	if err != nil {
		return Record{}, err
	}
	defer unix.Close(d)

	own, err := readFiles(d, sessionID)
	if err != nil {
		return Record{}, err
	}
	rec.Entries, rec.Unread = parse(own, sessionID)
	var dispatches []string
	for _, e := range rec.Entries {
		if e.Dispatch != "" && !slices.Contains(dispatches, e.Dispatch) {
			dispatches = append(dispatches, e.Dispatch)
		}
	}
	if len(dispatches) > 0 {
		if err := rec.addSameDispatch(ctx, d, sessionID, dispatches); err != nil {
			return Record{}, err
		}
	}
	slices.SortStableFunc(rec.Entries, func(a, b Read) int { return a.Time.Compare(b.Time) })
	mark(rec.Entries)
	return rec, nil
}

// addSameDispatch adds the files of every other session with an entry of one
// of dispatches.
func (rec *Record) addSameDispatch(ctx context.Context, d int, sessionID string, dispatches []string) error {
	all, err := names(d)
	if err != nil {
		return err
	}
	slices.Sort(all)
	last := sessionID
	for _, name := range all {
		if err := ctx.Err(); err != nil {
			return err
		}
		// A session's two files sort next to each other and are read as one.
		id, ok := recordName(name)
		if !ok || id == sessionID || id == last {
			continue
		}
		last = id
		raw, err := readFiles(d, id)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(dispatches, func(x string) bool { return bytes.Contains(raw, []byte(x)) }) {
			continue
		}
		entries, unread := parse(raw, id)
		if !slices.ContainsFunc(entries, func(e Read) bool { return slices.Contains(dispatches, e.Dispatch) }) {
			continue
		}
		rec.Sessions = append(rec.Sessions, id)
		rec.Entries = append(rec.Entries, entries...)
		rec.Unread += unread
	}
	return nil
}

// readFiles returns the content of a session's two files, the older one
// first. It opens the newer first: a rotation between the two opens then
// shows as one file under both names, and both are opened again, so no entry
// is missed or read twice. A file that is missing, or that isn't one niwa
// wrote (a link, a folder), reads as empty.
func readFiles(d int, sessionID string) ([]byte, error) {
	name, _ := fileName(sessionID)
	for range maxReopen {
		cur, curSt, err := openRead(d, name)
		if err != nil {
			return nil, err
		}
		old, oldSt, err := openRead(d, name+oldSuffix)
		if err != nil {
			closeAll(cur)
			return nil, err
		}
		if cur != nil && old != nil && sameFile(curSt, oldSt) {
			closeAll(cur, old)
			continue
		}
		var out []byte
		for _, f := range []*os.File{old, cur} {
			if f == nil {
				continue
			}
			b, rerr := io.ReadAll(f)
			if rerr != nil && err == nil {
				err = fmt.Errorf("reading the gate record of %s: %w", sessionID, rerr)
			}
			out = append(append(out, b...), '\n')
		}
		closeAll(cur, old)
		return out, err
	}
	return nil, errMoving
}

func openRead(d int, name string) (*os.File, unix.Stat_t, error) {
	f, st, err := openFile(d, name, unix.O_RDONLY)
	switch {
	case errors.Is(err, unix.ENOENT), errors.Is(err, errNotOurs):
		return nil, st, nil
	case err != nil:
		return nil, st, fmt.Errorf("opening the gate record %s: %w", name, err)
	}
	return f, st, nil
}

func closeAll(files ...*os.File) {
	for _, f := range files {
		if f != nil {
			f.Close()
		}
	}
}

// parse reads the entries of sessionID in raw. A line that isn't one of its
// entries is counted, and an empty line, which every entry starts with, is
// not.
func parse(raw []byte, sessionID string) (entries []Read, unread int) {
	for line := range bytes.SplitSeq(raw, []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var e Entry
		if json.Unmarshal(line, &e) != nil || e.V < 1 || e.Kind == "" || e.Time.IsZero() || e.Session != sessionID {
			unread++
			continue
		}
		entries = append(entries, Read{Entry: e.printable(), Raw: bytes.Clone(line)})
	}
	return entries, unread
}
