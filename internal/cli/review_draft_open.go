package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tsukumogami/niwa/internal/watch"
)

// reviewDraftReadLimit is the most of a draft niwa reads. A draft is a page
// of review text, a few kilobytes. Of one larger than this, niwa watch draft
// shows the first reviewDraftReadLimit bytes, and captureReviewDraft refuses
// it, since a copy cut short isn't the draft.
const reviewDraftReadLimit = 1 << 20

// reviewDraft is what one open of a review's draft found.
type reviewDraft struct {
	// Present is true when the draft is a regular file, beneath the review's
	// instance with no link at any component, holding at least one byte.
	Present bool
	// Text is the draft's first reviewDraftReadLimit bytes, as read; it is
	// not cleaned. It is empty when Present is false, and when the open was
	// made with read false. A read that fails after the open gives no
	// reviewDraft at all but errDraftUnreadable, so Present is never true
	// with an empty Text from a failed read.
	Text []byte
	// ModTime is the file's modification time, read from the open handle.
	ModTime time.Time
	// Cut is true when the file holds more than Text.
	Cut bool
}

// errDraftNotBeneath is a draft path that isn't inside the review's
// instance.
var errDraftNotBeneath = errors.New("the draft path is not inside the review's instance")

// errDraftUnreadable is a draft that is there but can't be read: the open
// beneath the instance succeeded, and then fstat on the open handle, or the
// read from it, failed. It is never no draft and never an empty draft. The
// cause is wrapped, so errors.Is finds this sentinel; it names no file
// content.
var errDraftUnreadable = errors.New("the review's draft is there but can't be read")

// reviewDraftReader is the reader every read of an open draft goes through:
// niwa watch draft's text, the listing's probe, the pass's digest and the
// capture of a JSON draft. It is a seam, so a test can fail a read after a
// successful open.
var reviewDraftReader = func(f *os.File) io.Reader { return f }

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
// no draft: an empty reviewDraft and a nil error. It never follows a link,
// never writes and never blocks. A draft the open found but that can't be
// read (fstat on the handle failed, or the read did) is an error wrapping
// errDraftUnreadable, with an empty reviewDraft: never a present draft with
// empty text. A file emptied between the fstat and the read is no draft.
//
// With read false it reads at most one byte, through the same reader, and
// keeps none: all the listing's has_draft needs, and enough that the listing
// and niwa watch draft agree on a draft that can't be read.
func openReviewDraft(rec watch.StagedRecord, read bool) (reviewDraft, error) {
	f, fi, err := openReviewDraftFile(rec)
	if err != nil || f == nil {
		return reviewDraft{}, err
	}
	defer f.Close()
	d := reviewDraft{Present: true, ModTime: fi.ModTime()}
	limit := int64(reviewDraftReadLimit + 1)
	if !read {
		limit = 1
	}
	buf, err := io.ReadAll(io.LimitReader(reviewDraftReader(f), limit))
	if err != nil {
		return reviewDraft{}, fmt.Errorf("%w: %w", errDraftUnreadable, err)
	}
	if len(buf) == 0 {
		return reviewDraft{}, nil
	}
	if !read {
		return d, nil
	}
	if len(buf) > reviewDraftReadLimit {
		buf, d.Cut = buf[:reviewDraftReadLimit], true
	}
	d.Text = buf
	return d, nil
}

// openReviewDraftFile opens rec's draft as openReviewDraft describes and
// returns the open handle and what fstat said of it. A nil handle with a nil
// error is no draft: the open itself failed (no file, a link at any
// component, a FIFO or directory refused by the walk, a path outside the
// instance) or the handle isn't a regular, non-empty file. An fstat that
// fails on a handle the open did get is an error wrapping
// errDraftUnreadable. The caller closes the handle. It is the one open every
// reader of a review's draft goes through: the listing's has_draft, the
// pass's digest and niwa watch draft.
func openReviewDraftFile(rec watch.StagedRecord) (*os.File, os.FileInfo, error) {
	instance, rel, err := reviewDraftRelPath(rec)
	if err != nil {
		return nil, nil, nil
	}
	f, fi, err := openInstanceFile(instance, rel)
	if errors.Is(err, errDraftUnreadable) {
		return nil, nil, err
	}
	if err != nil {
		return nil, nil, nil
	}
	if !fi.Mode().IsRegular() || fi.Size() == 0 {
		f.Close()
		return nil, nil, nil
	}
	return f, fi, nil
}

// errInstanceDir is wrapped by openInstanceFile when the instance directory
// itself can't be opened, so its missing directory is never read as a missing
// file in it.
var errInstanceDir = errors.New("the review's instance can't be opened")

// openInstanceFile opens rel beneath instance with no link followed at the
// instance or at any component of rel, non-blocking, and returns the handle
// with what fstat said of it. Unlike openReviewDraftFile it keeps the cause
// of a failure and judges nothing about the file it opened: a FIFO or a
// directory is returned as it is. A failure to open the instance wraps
// errInstanceDir, and an fstat that fails wraps errDraftUnreadable. The
// caller closes the handle.
func openInstanceFile(instance, rel string) (*os.File, os.FileInfo, error) {
	dirfd, err := unix.Open(instance, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", errInstanceDir, err)
	}
	defer unix.Close(dirfd)
	fd, err := openDraftBeneath(dirfd, rel)
	if err != nil {
		return nil, nil, err
	}
	f := os.NewFile(uintptr(fd), filepath.Join(instance, rel))
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, fmt.Errorf("%w: %w", errDraftUnreadable, err)
	}
	return f, fi, nil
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
