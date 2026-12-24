package removal

import (
	"path"
	"strings"
	"time"
)

// DispatchPendingMarker is the marker niwa dispatch drops in an instance it
// creates, holding the creation time as RFC3339 on its first line. The age
// backstop ages an unmapped dispatch instance by it.
const DispatchPendingMarker = ".niwa/dispatch-pending"

// ReadDispatchPending reads an instance's dispatch-pending marker through
// the shared reader (opened without following a link, owned by the user, a
// regular file no larger than its cap, read relative to the instance's
// .niwa opened the same way) and returns the time on its first line. ok is
// false for a marker that isn't there, can't be read that way or doesn't
// parse: the caller then ages the instance another way.
func ReadDispatchPending(instancePath string) (time.Time, bool) {
	at, _, ok := readPending(instancePath)
	return at, ok
}

// preparedPrefix starts the marker's second line in an instance a program
// that hosts Claude Code had prepared; the dispatch id follows it.
const preparedPrefix = "prepared "

// PendingText is the marker's content for an instance made at the given time.
// dispatchID is empty for a dispatch's own, and the id made with the instance
// for one a program had prepared.
func PendingText(at time.Time, dispatchID string) string {
	text := at.UTC().Format(time.RFC3339) + "\n"
	if dispatchID != "" {
		text += preparedPrefix + dispatchID + "\n"
	}
	return text
}

// ReadPrepared is ReadDispatchPending for an instance a program had prepared
// and hasn't registered a session in: it also returns the dispatch id made
// with it. ok is false for a dispatch's marker.
func ReadPrepared(instancePath string) (at time.Time, dispatchID string, ok bool) {
	at, rest, ok := readPending(instancePath)
	line, _, _ := strings.Cut(rest, "\n")
	dispatchID, prepared := strings.CutPrefix(line, preparedPrefix)
	if !ok || !prepared || dispatchID == "" {
		return time.Time{}, "", false
	}
	return at, dispatchID, true
}

func readPending(instancePath string) (at time.Time, rest string, ok bool) {
	d := openNiwaDir(instancePath)
	defer d.close()
	b, err := d.read(path.Base(DispatchPendingMarker), maxRecordBytes)
	if err != nil {
		return time.Time{}, "", false
	}
	line, rest, _ := strings.Cut(string(b), "\n")
	at, err = time.Parse(time.RFC3339, strings.TrimSpace(line))
	if err != nil {
		return time.Time{}, "", false
	}
	return at, rest, true
}
