package callerplace

import (
	"errors"
	"syscall"
)

// ErrNoProcess is the error ReadProc's error matches when the system says
// that no process has the id asked about, and at no other time: a read that
// failed for any other reason doesn't match it.
var ErrNoProcess = errors.New("no such process")

// ErrUnsupported is the error ReadProc's error matches on a system whose
// processes niwa can't read.
var ErrUnsupported = errors.New("this platform's process information isn't read")

// noProcess returns err, matching ErrNoProcess as well when the system says
// that no process has the id pid. A process table that can't be read, or that
// hides a process, fails the same way as one without the process, so the
// failed read alone doesn't say it: signal 0, which sends nothing, does.
func noProcess(pid int, err error) error {
	if pid > 0 && syscall.Kill(pid, 0) == syscall.ESRCH {
		return &goneError{err}
	}
	return err
}

// goneError is a failed read of a process that doesn't exist. It reads as the
// error it holds.
type goneError struct{ error }

func (e *goneError) Is(target error) bool { return target == ErrNoProcess }

func (e *goneError) Unwrap() error { return e.error }
