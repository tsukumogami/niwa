package cli

import (
	"os"

	"github.com/tsukumogami/niwa/internal/activity"
)

// transcriptMemory keeps what the observer read from each stopped or stalled
// session's transcript, so a pass doesn't read up to activity.MaxRead of a
// file again that hasn't changed since the last one. Only the decisions the
// observer records about such a session read through it. For a dialog, who was
// active and whether a niwa stop stands are scanned each time; its pending
// calls come from a memory of their own while the file is unchanged
// (sources.PendingReader). Right before an act all of these are read again.
//
// It holds the scan's result, which is times and flags and none of the
// transcript's text, and nothing outlives the process. What a time means now
// (whether a person was there lately, say) is never kept: callers judge the
// result at their own now.
//
// A nil transcriptMemory keeps nothing, and its scan is activity.Scan. It
// isn't safe for concurrent use; the observer decides one session at a time.
type transcriptMemory struct {
	kept map[string]*keptScan
	// scanFile is activity.Scan, but for tests.
	scanFile func(path string, maxBytes int64) (activity.Result, error)
}

// keptScan is one transcript's result with the file it was read from.
type keptScan struct {
	file  os.FileInfo
	res   activity.Result
	asked bool // since the last endPass
}

func newTranscriptMemory() *transcriptMemory {
	return &transcriptMemory{kept: map[string]*keptScan{}, scanFile: activity.Scan}
}

// scan is activity.Scan of the last activity.MaxRead of path, or the result
// kept from an earlier one while path is still the same, unchanged file
// (sameTranscript).
//
// A result is kept only when the file looked the same before and after the
// read. A read that failed is never kept, and it drops what was: the caller
// sees the failure, and the next pass reads again.
func (m *transcriptMemory) scan(path string) (activity.Result, error) {
	if m == nil {
		return activity.Scan(path, activity.MaxRead)
	}
	before, statErr := os.Lstat(path)
	if k := m.kept[path]; k != nil && statErr == nil && sameTranscript(k.file, before) {
		k.asked = true
		return k.res, nil
	}
	delete(m.kept, path)
	res, err := m.scanFile(path, activity.MaxRead)
	if err != nil || statErr != nil {
		return res, err
	}
	if after, err := os.Lstat(path); err == nil && sameTranscript(before, after) {
		m.kept[path] = &keptScan{file: after, res: res, asked: true}
	}
	return res, nil
}

// endPass drops every result no scan asked for since the last endPass: its
// session is gone from the listing, or runs again.
func (m *transcriptMemory) endPass() {
	for path, k := range m.kept {
		if !k.asked {
			delete(m.kept, path)
		}
		k.asked = false
	}
}

// sameTranscript reports whether a and b are the same file, unchanged as far
// as its size and modification time tell. The mode counts too: taking away
// the permission to read a file changes neither of them.
func sameTranscript(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Mode() == b.Mode() && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}
