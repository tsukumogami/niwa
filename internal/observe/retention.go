package observe

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

const (
	// DefaultRecordBound is the most the record directory may hold: the day
	// files, the corrections and the planted cases together.
	DefaultRecordBound int64 = 64 << 20

	// RetentionDays is how many days back from today a day file is kept.
	// A day file dated earlier than that is deleted at the next prune.
	RetentionDays = 30

	// compactPrefix starts the name of a compaction's temporary file. It is
	// never a day file's name, so readers skip one a killed watcher left, and
	// the next prune removes it.
	compactPrefix = ".compact-"
)

// createTemp makes a compaction's temporary file. A test replaces it to make
// the write fail.
var createTemp = os.CreateTemp

// Prune keeps the record directory within bound. It deletes the day files
// dated more than RetentionDays before now's UTC day, and any temporary file a
// killed compaction left. While the directory still holds more than bound
// bytes, it compacts the oldest day file that holds a line other than a
// session line, one at a time: the file is rewritten with its valid session
// lines alone, in order and byte for byte, through a temporary file renamed
// over it. Every stop, and the working line before each, is a session line, so
// compaction changes no stop count. The corrections and planted files count
// toward the bound and are never touched.
//
// A file that can't be deleted or compacted is left as it was, and the reason
// goes to log; the prune goes on with the next file. A missing record
// directory holds nothing to prune. Only the watcher holding the host's lock
// prunes, between passes, so nothing appends to a file while it is rewritten.
func Prune(recordDir string, now time.Time, bound int64, log io.Writer) error {
	if log == nil {
		log = io.Discard
	}
	if _, err := os.Lstat(recordDir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := hostdir.CheckPrivateDir(recordDir); err != nil {
		return err
	}
	entries, err := os.ReadDir(recordDir)
	if err != nil {
		return fmt.Errorf("listing the record %s: %w", recordDir, err)
	}
	cutoff := dayStart(now).AddDate(0, 0, -RetentionDays)
	var days []string
	for _, e := range entries {
		name := e.Name()
		path := filepath.Join(recordDir, name)
		switch {
		case strings.HasPrefix(name, compactPrefix):
			if err := os.Remove(path); err != nil {
				fmt.Fprintf(log, "niwa observe: a compaction's leftover %s couldn't be removed: %v\n", path, err)
			}
		case dayFileName.MatchString(name):
			day, err := time.ParseInLocation(dayLayout, strings.TrimSuffix(name, ".jsonl"), time.UTC)
			if err == nil && day.Before(cutoff) {
				if err := os.Remove(path); err != nil {
					fmt.Fprintf(log, "niwa observe: the day file %s, older than %d days, couldn't be removed: %v\n", path, RetentionDays, err)
					days = append(days, name)
				}
				continue
			}
			days = append(days, name)
		}
	}
	total, err := dirSize(recordDir)
	if err != nil {
		return err
	}
	sort.Strings(days)
	for _, name := range days {
		if total <= bound {
			break
		}
		path := filepath.Join(recordDir, name)
		before, after, err := compactDayFile(path)
		if err != nil {
			fmt.Fprintf(log, "niwa observe: the day file %s couldn't be compacted and is left as it was: %v\n", path, err)
			continue
		}
		total -= before - after
	}
	if total > bound {
		fmt.Fprintf(log, "niwa observe: the record holds %d bytes after compacting every day file, over its bound of %d\n", total, bound)
	}
	return nil
}

// dayStart is the start of t's UTC day.
func dayStart(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// dirSize totals the sizes of the regular files directly in dir.
func dirSize(dir string) (int64, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, fmt.Errorf("listing the record %s: %w", dir, err)
	}
	var total int64
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return 0, fmt.Errorf("inspecting %s: %w", filepath.Join(dir, e.Name()), err)
		}
		if info.Mode().IsRegular() {
			total += info.Size()
		}
	}
	return total, nil
}

// compactDayFile rewrites path with its valid session lines alone and returns
// its size before and after. A file that holds nothing but valid session
// lines is left alone. The new content goes to a private temporary file in
// the same directory, synced, then renamed over path; if any of that fails
// the temporary file is removed and path is as it was.
func compactDayFile(path string) (before, after int64, err error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return 0, 0, fmt.Errorf("opening it (only a regular file is read, never through a symlink): %w", err)
	}
	info, err := checkPrivateFile(f)
	if err != nil {
		f.Close()
		return 0, 0, err
	}
	before = info.Size()
	var kept []byte
	r := bufio.NewReaderSize(f, 64<<10)
	for {
		raw, rerr := readBoundedLine(r)
		if raw != nil {
			if l, ok := parseRecordLine(raw); ok && l.session != nil {
				kept = append(kept, raw...)
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			f.Close()
			return before, before, fmt.Errorf("reading it: %w", rerr)
		}
	}
	f.Close()
	if int64(len(kept)) == before {
		return before, before, nil
	}
	tmp, err := createTemp(filepath.Dir(path), compactPrefix+"*")
	if err != nil {
		return before, before, fmt.Errorf("making its temporary copy: %w", err)
	}
	name := tmp.Name()
	fail := func(what string, err error) (int64, int64, error) {
		tmp.Close()
		os.Remove(name)
		return before, before, fmt.Errorf("%s its temporary copy %s: %w", what, name, err)
	}
	if _, err := tmp.Write(kept); err != nil {
		return fail("writing", err)
	}
	if err := tmp.Sync(); err != nil {
		return fail("syncing", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return before, before, fmt.Errorf("closing its temporary copy %s: %w", name, err)
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return before, before, fmt.Errorf("renaming its temporary copy over it: %w", err)
	}
	return before, int64(len(kept)), nil
}
