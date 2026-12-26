package removal

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"syscall"
	"time"
)

// A check that runs out of time keeps the unit, and its reason says that the
// time ran out and how long it was. git killed at a deadline says only
// "signal: killed", and an ended context only "context deadline exceeded", so
// a limit is set with itself as the context's cause, and the step it ends
// reads it back from there. The cause changes words only: ctx.Err() is what it
// is without one, and every decision is made on that. The limits on listing
// processes, on reading the credential helpers and on Claude Code's own
// commands aren't set this way, and keep their older words.

// TimeLimit is a time limit as the cause of the context it bounds. It reads
// as the end of a sentence that names the step: "reading the index" + " " +
// "timed out after 10s".
type TimeLimit struct {
	D     time.Duration
	Scope LimitScope
}

// LimitScope says what has a TimeLimit. A step that starts late in a limit
// others share had less than the whole of it, so "timed out after" would be
// wrong there.
type LimitScope int

const (
	// LimitStep is a limit one step has to itself.
	LimitStep LimitScope = iota
	// LimitInstance is the time all the checks of one instance have.
	LimitInstance
	// LimitPass is the time a whole pass has for all its instances.
	LimitPass
)

func (l *TimeLimit) Error() string {
	switch l.Scope {
	case LimitInstance:
		return fmt.Sprintf("timed out: the checks of this instance have %s together", l.D)
	case LimitPass:
		return fmt.Sprintf("timed out: the pass's %s ran out", l.D)
	}
	return "timed out after " + l.D.String()
}

// limitWords matches what TimeLimit.Error says, in a sentence that was stored.
// The time is written as Go writes one, so curl's "Connection timed out after
// 10001 milliseconds" isn't taken for a limit of niwa's.
var limitWords = regexp.MustCompile(` timed out(?: after|: the checks of this instance have|: the pass's) (?:[0-9.]+(?:h|ms|m|s|µs|ns))+(?:[^a-z0-9]|$)`)

// WithLimit is context.WithTimeout with the limit as the cause, so a step
// under it says how long it had when it runs out.
func WithLimit(ctx context.Context, d time.Duration, scope LimitScope) (context.Context, context.CancelFunc) {
	return context.WithTimeoutCause(ctx, d, &TimeLimit{D: d, Scope: scope})
}

// withLimit is WithLimit for a step's own limit.
func withLimit(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return WithLimit(ctx, d, LimitStep)
}

// LimitThatEnded is the limit ctx ended by, or nil when ctx is live, was
// cancelled, or had a deadline set without one.
func LimitThatEnded(ctx context.Context) *TimeLimit {
	var l *TimeLimit
	if errors.Is(ctx.Err(), context.DeadlineExceeded) && errors.As(context.Cause(ctx), &l) {
		return l
	}
	return nil
}

// TimedOut says how ctx's time ran out, as "timed out after 10s", and is ""
// when it didn't: ctx is live, or was cancelled. A deadline set without a
// TimeLimit reads "timed out".
func TimedOut(ctx context.Context) string {
	if l := LimitThatEnded(ctx); l != nil {
		return l.Error()
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "timed out"
	}
	return ""
}

// StepTimedOut is the error of a step that ctx's end cut off: "<step> timed
// out after 10s", or "<step> was cut short: <err>" when ctx was cancelled. It
// unwraps to ctx's own error.
func StepTimedOut(ctx context.Context, step string) error {
	text := step + " was cut short"
	if how := TimedOut(ctx); how != "" {
		text = step + " " + how
	} else if err := ctx.Err(); err != nil {
		text += ": " + err.Error()
	}
	return &stepTimedOut{text: text, err: ctx.Err()}
}

type stepTimedOut struct {
	text string
	err  error
}

func (e *stepTimedOut) Error() string { return e.text }
func (e *stepTimedOut) Unwrap() error { return e.err }

// cutOffError is a step its time limit ended. It doesn't unwrap to
// context.DeadlineExceeded, as the errors it stands for never did, so nothing
// that asks for that decides differently.
type cutOffError struct {
	step string // what was being done, "" until a caller names it
	how  string // the limit's words
	own  bool   // the limit was the step's own
}

func (e *cutOffError) Error() string {
	if e.step == "" {
		return e.how
	}
	return e.step + " " + e.how
}

// cutOff is err as a cutOffError when ctx's deadline is what ended the call
// or walk that returned it, and nil otherwise. A git that wrote its refusal
// and exited by itself, however late, isn't cut off: what it said is the
// reason.
func cutOff(ctx context.Context, err error) *cutOffError {
	var c *cutOffError
	if errors.As(err, &c) {
		return c
	}
	if err == nil || !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil
	}
	var exit *exec.ExitError
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, exec.ErrWaitDelay):
	case errors.As(err, &exit) && killed(exit):
	default:
		return nil
	}
	l := LimitThatEnded(ctx)
	return &cutOffError{how: TimedOut(ctx), own: l != nil && l.Scope == LimitStep}
}

// killed reports whether the process ended by SIGKILL, as groupKill ends it.
func killed(exit *exec.ExitError) bool {
	ws, ok := exit.Sys().(syscall.WaitStatus)
	return ok && ws.Signaled() && ws.Signal() == syscall.SIGKILL
}

// stepErr is err with the step it ended named: "<step> timed out after 10s"
// for one its limit cut off, "<step>: <err>" for any other.
func stepErr(step string, err error) error {
	var c *cutOffError
	if !errors.As(err, &c) {
		return fmt.Errorf("%s: %w", step, err)
	}
	named := *c
	if c.step != "" {
		step += ": " + c.step
	}
	named.step = step
	return &named
}

// stoppedText says why a walk under ctx ended early: "<walk> timed out after
// 10s", or "<walk> stopped: <err>".
func stoppedText(ctx context.Context, walk string, err error) string {
	if c := cutOff(ctx, err); c != nil {
		return stepErr(walk, c).Error()
	}
	return walk + " stopped: " + err.Error()
}

// storeText words an error of the scratch store: one that can't be used, or
// one that wasn't read because the time ran out, which says nothing against
// the store.
func storeText(err error) string {
	var c *cutOffError
	if errors.As(err, &c) {
		return "scratch store not read: " + c.Error()
	}
	return "scratch store unusable: " + err.Error()
}
