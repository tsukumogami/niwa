package cli

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tsukumogami/niwa/internal/watch"
)

// reviewDraftReadLimit is the most of a draft niwa reads. A draft is a page
// of review text, a few kilobytes; one larger than this is read no further,
// and the reader gets its first reviewDraftReadLimit bytes.
const reviewDraftReadLimit = 1 << 20

// reviewDraft is what one open of a review's draft found.
type reviewDraft struct {
	// Present is true when the draft is a regular file, beneath the review's
	// instance with no link at any component, holding at least one byte.
	Present bool
	// Text is the draft's first reviewDraftReadLimit bytes, as read; it is
	// not cleaned. It is empty when Present is false, and when the read
	// failed after the open.
	Text []byte
	// ModTime is the file's modification time, read from the open handle.
	ModTime time.Time
	// Cut is true when the file holds more than Text.
	Cut bool
}

// errDraftNotBeneath is a draft path that isn't inside the review's
// instance.
var errDraftNotBeneath = errors.New("the draft path is not inside the review's instance")

// reviewDraftRelPath is rec's draft file as a path relative to its instance,
// or an error when the record names no instance, or a draft outside it.
func reviewDraftRelPath(rec watch.StagedRecord) (instance, rel string, err error) {
	instance = filepath.Clean(rec.InstancePath)
	if rec.InstancePath == "" || !filepath.IsAbs(instance) {
		return "", "", errDraftNotBeneath
	}
	path := rec.DraftPath
	if path == "" {
		path = filepath.Join(instance, watch.DefaultDraftRelPath)
	}
	if !filepath.IsAbs(path) {
		return "", "", errDraftNotBeneath
	}
	rel, err = filepath.Rel(instance, filepath.Clean(path))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", "", errDraftNotBeneath
	}
	return instance, rel, nil
}

// openReviewDraft reads rec's draft. The instance directory is opened without
// following a link, and the draft beneath it is opened with no link followed
// at any component (openDraftBeneath), non-blocking, so a FIFO can't hold the
// read. The file type and size are taken from the open handle and the bytes
// are read from that same handle, so a draft swapped for a directory, a FIFO
// or a link between a check and the read gives nothing. At most
// reviewDraftReadLimit bytes are read.
//
// Anything that isn't a regular, non-empty file beneath the instance reads as
// no draft. It never follows a link, never writes and never blocks. With read
// false it stops after the checks on the handle and reads no bytes, which is
// all the listing's has_draft needs.
func openReviewDraft(rec watch.StagedRecord, read bool) reviewDraft {
	f, fi, ok := openReviewDraftFile(rec)
	if !ok {
		return reviewDraft{}
	}
	defer f.Close()
	d := reviewDraft{Present: true, ModTime: fi.ModTime()}
	if !read {
		return d
	}
	buf, err := io.ReadAll(io.LimitReader(f, reviewDraftReadLimit+1))
	if err != nil {
		return d
	}
	if len(buf) > reviewDraftReadLimit {
		buf, d.Cut = buf[:reviewDraftReadLimit], true
	}
	d.Text = buf
	return d
}

// openReviewDraftFile opens rec's draft as openReviewDraft describes and
// returns the open handle and what fstat said of it, with ok true only for a
// regular, non-empty file. The caller closes the handle. It is the one open
// every reader of a review's draft goes through: the listing's has_draft, the
// pass's digest and niwa watch draft.
func openReviewDraftFile(rec watch.StagedRecord) (*os.File, os.FileInfo, bool) {
	instance, rel, err := reviewDraftRelPath(rec)
	if err != nil {
		return nil, nil, false
	}
	dirfd, err := unix.Open(instance, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, false
	}
	defer unix.Close(dirfd)
	fd, err := openDraftBeneath(dirfd, rel)
	if err != nil {
		return nil, nil, false
	}
	f := os.NewFile(uintptr(fd), filepath.Join(instance, rel))
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
		f.Close()
		return nil, nil, false
	}
	return f, fi, true
}

// openDraftWalk opens rel beneath dirfd one component at a time, each with
// O_NOFOLLOW, every component but the last as a directory. The last is opened
// non-blocking. It is the open on a system with no openat2, and the fallback
// where openat2 is refused.
func openDraftWalk(dirfd int, rel string) (int, error) {
	parts := strings.Split(rel, string(filepath.Separator))
	cur := dirfd
	for i, p := range parts {
		if p == "" || p == "." || p == ".." {
			if cur != dirfd {
				unix.Close(cur)
			}
			return -1, errDraftNotBeneath
		}
		flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC
		if i < len(parts)-1 {
			flags |= unix.O_DIRECTORY
		} else {
			flags |= unix.O_NONBLOCK
		}
		next, err := unix.Openat(cur, p, flags, 0)
		if cur != dirfd {
			unix.Close(cur)
		}
		if err != nil {
			return -1, err
		}
		cur = next
	}
	return cur, nil
}
