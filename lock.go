package niwa

import (
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// ErrLockHeld matches, with errors.Is, the error LockInstance, RegisterSession
// and EndHold return while another holder has the instance's lock, and the one
// RegisterSession returns while another has the lock on the session's id. That
// error is a *LockHeldError, and its Holder says who has the lock.
var ErrLockHeld = errors.New("niwa: the lock on the instance or the session is held")

// ErrLockUnsupported matches the error the same calls return on a platform niwa
// has no lock for. niwa's commands run unlocked there.
var ErrLockUnsupported = errors.New("niwa: locking an instance isn't supported on this platform")

// LockHeldError is the error of a call that needs the lock on an instance or a
// session while another holder has it.
type LockHeldError struct {
	// Holder is the line the holder wrote in the lock file: for a niwa
	// command, "niwa resume (pid 123)". It is at most 256 bytes, with any
	// control character replaced. It is empty when the holder has written
	// none yet. Any program of the same account can write the line, so show
	// it to a person and don't act on it.
	Holder string
}

func (e *LockHeldError) Error() string {
	if e.Holder == "" {
		return ErrLockHeld.Error()
	}
	return ErrLockHeld.Error() + " by " + e.Holder
}

// Unwrap returns ErrLockHeld.
func (e *LockHeldError) Unwrap() error { return ErrLockHeld }

// InstanceLock is the lock niwa's commands take on an instance before they
// act on it, held by this process until Release. LockInstance makes one.
//
// Several goroutines may use one InstanceLock. Verdicts asked under it run
// one after another.
type InstanceLock struct {
	instance string // canonical
	// turn holds the function that releases the lock. Whoever takes it out
	// has the lock to itself, and Release closes the channel.
	turn chan func()
}

const (
	maxHolderName = 64  // bytes of the name LockInstance takes
	maxHolderLine = 256 // bytes of the line LockHeldError gives
)

// LockInstance takes the lock on the instance whose root is instancePath, an
// absolute path. While it is held, niwa's commands that resume, change or
// remove the instance are refused, or leave it alone, and their messages name
// the holder: holderName with this process's id after it. holderName is 1 to
// 64 printable ASCII characters and can't start with niwa, in any letter
// case, since niwa's own commands do.
//
// It tries once and never waits. A lock another holder has gives a
// *LockHeldError, and so does one this process already holds. Any other
// failure is an *Error or ErrLockUnsupported.
//
// The lock ends with Release or with the process. It keeps other niwa
// commands off the instance; it doesn't stop a session running in it.
//
// Several goroutines may call it at once.
func LockInstance(instancePath, holderName string) (*InstanceLock, error) {
	if err := checkHolderName(holderName); err != nil {
		return nil, newError(err)
	}
	found, err := workspace.InstanceRoot(instancePath)
	if err != nil {
		return nil, newError(err)
	}
	release, err := instancelock.TryFunc(found.Instance, instancelock.HolderLine(holderName))
	if err != nil {
		return nil, lockError(err)
	}
	l := &InstanceLock{instance: found.Instance, turn: make(chan func(), 1)}
	l.turn <- release
	return l, nil
}

// lockError is a call's error for err: an instance's lock another holder has or
// this platform hasn't got, and otherwise an *Error.
func lockError(err error) error {
	var held *filelock.HeldError
	switch {
	case errors.As(err, &held):
		return &LockHeldError{Holder: holderLine(held.Line)}
	case errors.Is(err, filelock.ErrLockUnsupported):
		return ErrLockUnsupported
	}
	return newError(err)
}

// checkHolderName refuses a name that niwa's messages couldn't show, or
// would show as a niwa command's.
func checkHolderName(name string) error {
	refuse := func(why string) error {
		return enginebase.Refuse(clidoc.ReasonHolderNameInvalid, "the holder's name %q %s", name, why)
	}
	// The lock file keeps the name without the spaces around it.
	trimmed := strings.TrimSpace(name)
	switch {
	case trimmed == "":
		return refuse("is empty")
	case len(name) > maxHolderName:
		return refuse("is longer than 64 bytes")
	case strings.ContainsFunc(name, func(r rune) bool { return r < ' ' || r > '~' }):
		return refuse("holds something other than printable ASCII")
	case strings.HasPrefix(strings.ToLower(trimmed), "niwa"):
		return refuse("starts with niwa, as only niwa's own commands may")
	}
	return nil
}

// holderLine is a line read from a lock file, fit to show.
func holderLine(line string) string {
	line = enginebase.Text(strings.Map(func(r rune) rune {
		if r == utf8.RuneError || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return '?'
		}
		return r
	}, line))
	if len(line) > maxHolderLine {
		line = strings.ToValidUTF8(line[:maxHolderLine], "")
	}
	return line
}

// Release gives the lock up. It first waits for a verdict asked under the
// lock to finish; one still waiting its turn then gets an error whose reason
// is lock-released. A second call does nothing, whoever holds the lock by
// then.
func (l *InstanceLock) Release() {
	if l == nil || l.turn == nil {
		return
	}
	if release, ok := <-l.turn; ok {
		release()
		close(l.turn)
	}
}

// take waits for l's turn, for a call on instance. The caller calls done when
// it is finished.
func (l *InstanceLock) take(ctx context.Context, instance string) (done func(), err error) {
	if l.instance != instance {
		return nil, enginebase.Refuse(clidoc.ReasonLockOtherInstance, "the lock is on %q, not on %s", l.instance, instance)
	}
	select {
	case release, ok := <-l.turn:
		if !ok {
			return nil, enginebase.Refuse(clidoc.ReasonLockReleased, "the lock on %s has been released", instance)
		}
		return func() { l.turn <- release }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
