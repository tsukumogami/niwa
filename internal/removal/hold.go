package removal

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"strings"
)

// DispatchRetainMarker is the marker niwa drops in an instance whose worker
// finished and whose instance a person asked to keep. Its presence holds the
// instance whatever the marker holds; its content, when readable, is the
// recorded reason.
const DispatchRetainMarker = ".niwa/dispatch-retain"

// maxReasonBytes bounds how much of a hold's recorded reason is read.
const maxReasonBytes = 1024

// checkHold keeps a unit carrying the dispatch-retain marker, a unit for
// each keep its sessions' facts give (sessionKeeps), and a unit its keep
// record holds, in that order. The marker's own early returns end only the
// marker part: a unit with no .niwa still gets its session keeps.
func checkHold(_ context.Context, u Unit, p Policy, s *evalState) []Check {
	keeps := append(markerHold(s), sessionKeeps(u, p)...)
	return append(keeps, keepHoldChecks(u, p, s.keepRead(u))...)
}

// markerHold keeps a unit carrying the dispatch-retain marker. The marker is
// present when anything is at its path, readable or not, so a marker the
// rule can't read still holds: a link, a FIFO, another user's file or one
// over its cap is present but unreadable. A .niwa that isn't a real
// directory of the user's keeps too: the rule won't look for a hold through
// a link. Every read is made relative to the .niwa the evaluation opened.
func markerHold(s *evalState) []Check {
	if s.niwa.absent {
		return nil
	}
	if err := s.niwa.usable(); err != nil {
		return []Check{{Paths: []string{niwaDirName}, Class: readClass(err), Evidence: "hold could not be read: " + errText(err)}}
	}
	name := path.Base(DispatchRetainMarker)
	present, err := s.niwa.present(name)
	switch {
	case !present:
		return nil
	case err != nil:
		return []Check{{Paths: []string{DispatchRetainMarker}, Class: readClass(err), Evidence: "hold could not be read: " + errText(err)}}
	}
	b, err := s.niwa.read(name, maxReasonBytes)
	if err != nil {
		return []Check{{Paths: []string{DispatchRetainMarker}, Class: KeepHeld, Evidence: "held by " + DispatchRetainMarker + " (its reason could not be read)"}}
	}
	reason := strings.TrimSpace(string(b))
	if reason == "" {
		return []Check{{Paths: []string{DispatchRetainMarker}, Class: KeepHeld, Evidence: "held by " + DispatchRetainMarker}}
	}
	return []Check{{Paths: []string{DispatchRetainMarker}, Class: KeepHeld, Evidence: "held by " + DispatchRetainMarker + ": " + reason}}
}

// errText is an error's message without the path a *PathError carries, so
// evidence names a path once, relative to the instance.
func errText(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// DispatchRetained reports whether the dispatch-retain marker holds the
// instance, read as checkHold reads it: anything at the marker's path holds,
// and so does a .niwa the rule can't use. The reason says which.
func DispatchRetained(instancePath string) (bool, string) {
	d := openNiwaDir(instancePath)
	defer d.close()
	if d.absent {
		return false, ""
	}
	if err := d.usable(); err != nil {
		return true, "hold could not be read: " + errText(err)
	}
	present, err := d.present(path.Base(DispatchRetainMarker))
	switch {
	case !present:
		return false, ""
	case err != nil:
		return true, "hold could not be read: " + errText(err)
	}
	return true, "held by " + DispatchRetainMarker
}
