package removal

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/shellword"
	"github.com/tsukumogami/niwa/internal/watch"
)

// blockerKind is what a refused entry inside a job directory is, as far as
// its way out goes.
type blockerKind int

const (
	// blockerOther: not an entry with a way out of its own kind.
	blockerOther blockerKind = iota
	// blockerEntry: a pipe, a socket or a symbolic link. Unlinking it
	// touches nothing else.
	blockerEntry
	// blockerUnknown: a device or an irregular file.
	blockerUnknown
	// blockerMount: an entry on another filesystem.
	blockerMount
)

// clearEntry is an entry of a job directory that niwa cleanup may unlink, as
// the vet read it.
type clearEntry struct {
	// rel is the entry's path from the job directory.
	rel string
	// info is what the vet's Lstat gave.
	info os.FileInfo
}

// what is the entry in a message: its kind, then its path.
func (e clearEntry) what(jobDir string) string {
	return entryKind(e.info.Mode()) + " " + watch.ShowPath(filepath.Join(jobDir, e.rel))
}

// scratchDir is the directory of a job directory that its worker owns: Claude
// Code tells the worker to put its temporary files there.
const scratchDir = "tmp"

// refuseEntry adds err, the refusal of the pipe, socket, link or other entry
// at p, and marks the ones niwa cleanup can clear: a pipe, a socket or a
// link under the job directory's own tmp directory, owned by the person and
// on the jobs root's device. The walk never goes through a link, so when tmp
// is one, nothing is under it.
func (w *jobWalk) refuseEntry(err error, p string, info os.FileInfo) {
	var ve *VetError
	if !errors.As(err, &ve) {
		return
	}
	ve.kind = blockerUnknown
	if info.Mode()&(fs.ModeSymlink|fs.ModeNamedPipe|fs.ModeSocket) != 0 {
		ve.kind = blockerEntry
		uid, dev, ok := w.v.ids(info)
		rel, rerr := filepath.Rel(w.jobDir, p)
		if ok && uid == w.v.uid && dev == w.rootDev && rerr == nil && strings.HasPrefix(rel, scratchDir+string(filepath.Separator)) {
			ve.clear = &clearEntry{rel: rel, info: info}
		}
	}
	w.found = append(w.found, ve)
}

// joinBlockers is the failure of a vet that refused found, or nil when it
// refused nothing. It names the first one that was found rather than one that
// couldn't be read, so it is a check that couldn't run only when nothing was
// found at all.
func joinBlockers(found []*VetError) error {
	if len(found) == 0 {
		return nil
	}
	first := found[0]
	for _, ve := range found {
		if !ve.unreadable {
			first = ve
			break
		}
	}
	if len(found) == 1 {
		one := *first
		one.blockers = found
		return &one
	}
	return &VetError{
		Path:       first.Path,
		Reason:     fmt.Sprintf("%s (and %d more)", first.Reason, len(found)-1),
		unreadable: first.unreadable,
		blockers:   found,
	}
}

// maxListedBlockers bounds how many entries one message lists.
const maxListedBlockers = 100

// wayOut is the way out of the refusal ve: its own, or, when several entries
// were refused, each one with its own. byHand leaves niwa cleanup out.
func wayOut(ve *VetError, rmID string, byHand bool) string {
	if len(ve.blockers) < 2 {
		return oneWayOut(ve, rmID, byHand)
	}
	clears := !byHand
	for _, b := range ve.blockers {
		clears = clears && b.clear != nil
	}
	var out strings.Builder
	fmt.Fprintf(&out, "%d entries block it: ", len(ve.blockers))
	for i, b := range ve.blockers {
		if i == maxListedBlockers {
			fmt.Fprintf(&out, "; and %d more", len(ve.blockers)-i)
			break
		}
		if i > 0 {
			out.WriteString("; ")
		}
		fmt.Fprintf(&out, "(%d) %s: %s", i+1, b.Reason, listedWayOut(b, rmID, byHand, clears))
	}
	out.WriteString(".")
	if !clears {
		out.WriteString(" Then run this again.")
	}
	return out.String()
}

// oneWayOut is the way out of a refusal of one thing, as sentences.
func oneWayOut(ve *VetError, rmID string, byHand bool) string {
	switch {
	case ve.Remedy != "":
		return ve.Remedy
	case ve.link == linkOnTheWay:
		return onTheWayRemedy(rmID)
	case ve.writable:
		return writableRemedy(ve.Path)
	case ve.unreadable:
		return unreadableRemedy
	case ve.kind == blockerOther:
		return ""
	}
	way := listedWayOut(ve, rmID, byHand, true)
	way = strings.ToUpper(way[:1]) + way[1:] + "."
	if ve.clear == nil || byHand {
		way += " Then run this again."
	}
	return way
}

// listedWayOut is the way out of one refused entry in a list of them.
// clears is set when niwa cleanup can clear every entry listed.
func listedWayOut(ve *VetError, rmID string, byHand, clears bool) string {
	switch {
	case ve.clear != nil && !byHand:
		cleanup := "`niwa cleanup`"
		if watch.ShowsAsIs(rmID) && shellword.Quote(rmID) == rmID {
			cleanup = "`niwa cleanup " + rmID + "`"
		}
		if clears {
			return "run " + cleanup + ", which removes it itself, without opening or following it"
		}
		return "leave it to " + cleanup + ", which removes it itself, without opening or following it, once nothing else blocks it"
	case ve.kind == blockerEntry:
		if ve.link != noLink {
			return entryCommand("rm", "remove it by hand", ve.Path) + ", which removes only the link, not what it points to"
		}
		return entryCommand("rm", "remove it by hand", ve.Path)
	case ve.kind == blockerUnknown:
		return "check what it is first, then " + entryCommand("rm", "remove it by hand", ve.Path)
	case ve.kind == blockerMount:
		return entryCommand("umount", "unmount it by hand", ve.Path)
	case ve.writable:
		return "if nobody else has written to it, " + entryCommand("chmod go-w", "remove that write from it", ve.Path)
	case ve.unreadable:
		return "niwa couldn't check it"
	}
	return "a person settles it"
}

// entryCommand names command on the entry at path, or says to do byHand when
// path can't be shown exactly.
func entryCommand(command, byHand, path string) string {
	if watch.ShowsAsIs(path) {
		return watch.PathCommand(command, path)
	}
	return byHand + " (" + watch.PathCommand(command, path) + ")"
}

// VetClearable reports whether everything a failed job-directory vet refused
// is an entry niwa cleanup can clear with ClearJobDir.
func VetClearable(err error) bool {
	var ve *VetError
	if !errors.As(err, &ve) || len(ve.blockers) == 0 {
		return false
	}
	for _, b := range ve.blockers {
		if b.clear == nil {
			return false
		}
	}
	return true
}

// VetRemedyByHand is VetRemedy for a command whose session niwa cleanup
// refuses, a niwa watch review's: it names no niwa cleanup.
func VetRemedyByHand(err error) string {
	var ve *VetError
	if errors.As(err, &ve) && ve.byHand != "" {
		return ve.byHand
	}
	return VetRemedy(err)
}
