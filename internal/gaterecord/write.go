package gaterecord

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// Bounds on a session's files. An entry lands in a file under MaxFileSize;
// a full one is renamed to its rotated generation, replacing the one before,
// so a session has at most two files of that size.
const (
	MaxFileSize = 512 << 10
	// Keep is how long after its last entry a session's record is kept: long
	// enough to look into a session well after it ended, short enough that
	// the folder stays small.
	Keep = 14 * 24 * time.Hour
)

const (
	// lockWait is how long a writer tries for the file's lock before it
	// gives its entry up, and lockRetry the pause between two tries. It is
	// shorter than the limit the hook and the check give AppendWithin, so a
	// held lock ends inside that limit. lockRetry is also the pause after an
	// open that found no file.
	lockWait  = 60 * time.Millisecond
	lockRetry = time.Millisecond
	// maxReopen bounds the tries at a file: it is opened again when it was
	// rotated or removed after the open, or when a writer's open found none.
	maxReopen = 8
)

var (
	errSession = errors.New("gate record: the session id isn't a lowercase UUID")
	errNoHome  = errors.New("gate record: no home directory")
	errBusy    = errors.New("gate record: the file's lock is held")
	errMoving  = errors.New("gate record: the file kept being replaced")
	errNotOurs = errors.New("gate record: not a regular file the user owns")
)

// AppendWithin appends e to the record in dir and waits at most limit for
// it. Nothing is reported: the record never changes a verdict or an answer,
// and an entry that can't be written is lost. The caller has printed
// already, and a write still going when the process ends is dropped with it.
// The one wait the limit can't end is the process's own exit while a thread
// is stuck inside a disk call.
func AppendWithin(limit time.Duration, dir string, e Entry) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { _ = recover() }()
		if Append(dir, e) == nil {
			_ = removeExpired(dir, time.Now())
		}
	}()
	t := time.NewTimer(limit)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
	}
}

// DropOnFault, deferred, ends a panic of the function that builds *out for
// the record and sets *out to its zero value: that entry is lost, and what
// the caller decided or answers stands.
func DropOnFault[T any](out *T) {
	if recover() != nil {
		var none T
		*out = none
	}
}

// Append appends e to its session's file in dir, which is created 0700 when
// it is missing, and the file 0600. The entry is one write of a newline, the
// JSON object and a newline, so an entry cut off by a full disk never runs
// into the next one.
//
// Writers and the removal of expired files hold the same lock, on the file
// itself, and look under it whether the name still means the file they
// opened, so an entry never lands in a file that is gone.
func Append(dir string, e Entry) error { return appendWith(openFile, dir, e) }

// opener is openFile, or a test's stand-in for it.
type opener func(d int, name string, flags int) (*os.File, unix.Stat_t, error)

func appendWith(open opener, dir string, e Entry) error {
	name, ok := fileName(e.Session)
	if !ok {
		return errSession
	}
	if dir == "" {
		return errNoHome
	}
	b, err := json.Marshal(e.clean())
	if err != nil {
		return err
	}
	line := make([]byte, 0, len(b)+2)
	line = append(append(append(line, '\n'), b...), '\n')

	d, err := openDir(dir, true)
	if err != nil {
		return err
	}
	defer unix.Close(d)
	deadline := time.Now().Add(lockWait)
	var last error
	for range maxReopen {
		f, st, err := open(d, name, unix.O_WRONLY|unix.O_APPEND|unix.O_CREAT)
		if errors.Is(err, unix.ENOENT) {
			// macOS can answer this while another writer creates the file.
			// A folder that is gone answers it at every try.
			last = err
			time.Sleep(lockRetry)
			continue
		}
		if err != nil {
			return err
		}
		last = errMoving
		done, err := appendLocked(d, f, name, st, line, deadline)
		if cerr := f.Close(); done && err == nil {
			err = cerr
		}
		if done || err != nil {
			return err
		}
	}
	return last
}

// appendLocked writes line to f under f's lock. done is false when f isn't
// the file to write to: it was replaced after it was opened, or it is full
// and was rotated here. Closing f releases the lock.
func appendLocked(d int, f *os.File, name string, st unix.Stat_t, line []byte, deadline time.Time) (done bool, err error) {
	if err := lock(f, deadline); err != nil {
		return false, err
	}
	if !stillNamed(d, name, st) {
		return false, nil
	}
	// Read again: another writer may have added to it before the lock.
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return false, err
	}
	if st.Size > 0 && st.Size+int64(len(line)) > MaxFileSize {
		return false, unix.Renameat(d, name, d, name+oldSuffix)
	}
	_, err = f.Write(line)
	return true, err
}

// lock takes f's exclusive lock, trying until deadline and never waiting on
// the lock itself.
func lock(f *os.File, deadline time.Time) error {
	for {
		err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		switch {
		case err == nil:
			return nil
		case !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EINTR):
			return err
		case !time.Now().Before(deadline):
			return errBusy
		}
		time.Sleep(lockRetry)
	}
}

// openDir opens the record's folder, without following a link at it. The
// folder above it is followed, as it is for niwa's other state.
func openDir(dir string, create bool) (int, error) {
	if create {
		if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
			return -1, err
		}
		if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return -1, err
		}
	}
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, &os.PathError{Op: "open", Path: dir, Err: err}
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return -1, err
	}
	if int(st.Uid) != os.Getuid() {
		unix.Close(fd)
		return -1, fmt.Errorf("%s is not the user's folder", dir)
	}
	return fd, nil
}

// openFile opens name in the folder d. It never follows a link and never
// waits on a fifo, and refuses anything but a regular file the user owns.
func openFile(d int, name string, flags int) (*os.File, unix.Stat_t, error) {
	var st unix.Stat_t
	fd, err := unix.Openat(d, name, flags|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0o600)
	if err != nil {
		if errors.Is(err, unix.ELOOP) {
			err = errNotOurs
		}
		return nil, st, err
	}
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return nil, st, err
	}
	if !ours(st) {
		unix.Close(fd)
		return nil, st, errNotOurs
	}
	return os.NewFile(uintptr(fd), name), st, nil
}

func ours(st unix.Stat_t) bool {
	return st.Mode&unix.S_IFMT == unix.S_IFREG && int(st.Uid) == os.Getuid()
}

// stillNamed reports whether name in d is the file st describes.
func stillNamed(d int, name string, st unix.Stat_t) bool {
	var at unix.Stat_t
	err := unix.Fstatat(d, name, &at, unix.AT_SYMLINK_NOFOLLOW)
	return err == nil && sameFile(at, st)
}

func sameFile(a, b unix.Stat_t) bool { return a.Dev == b.Dev && a.Ino == b.Ino }

// names lists the folder d.
func names(d int) ([]string, error) {
	fd, err := unix.Openat(d, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), ".")
	defer f.Close()
	return f.Readdirnames(-1)
}
