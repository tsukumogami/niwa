package niwa

import (
	"context"
	"errors"
	"fmt"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Error is a refusal or a failure of one of this package's calls.
type Error struct {
	// Reason is the reason value the matching command's JSON output gives
	// for the same refusal, such as workspace-unknown or
	// global-config-invalid. It is failed for an error the command has no
	// value for.
	//
	// Some reasons are the library's own, and no command prints them. The
	// library guide has all of them. Those of the calls that don't start a
	// session are:
	//   - not-instance-root: the path isn't the absolute path of an
	//     instance's root
	//   - session-id-invalid: the session id isn't a lowercase UUID
	//   - holder-name-invalid: LockInstance doesn't take the holder's name
	//   - lock-other-instance: VerdictOptions.Lock is another instance's lock
	//   - lock-released: VerdictOptions.Lock has been released
	Reason string
	// Err says what went wrong, with credentials and terminal escapes
	// removed. It is the context's error when the context ended the call, or
	// wraps it when there is something left to name.
	Err error
}

func (e *Error) Error() string { return "niwa: " + e.Err.Error() }

// Unwrap returns Err.
func (e *Error) Unwrap() error { return e.Err }

// LowDiskError refuses to create an instance on a volume with too little room.
// Its reason is disk-floor.
type LowDiskError struct {
	// Path is where the room was measured.
	Path string
	// AvailableBytes is what's free there, and NeededBytes what has to be.
	AvailableBytes, NeededBytes uint64
}

func (e *LowDiskError) Error() string {
	const gib = 1 << 30
	return fmt.Sprintf("%.1f GiB is free on %s and an instance needs %.1f GiB",
		float64(e.AvailableBytes)/gib, enginebase.Text(e.Path), float64(e.NeededBytes)/gib)
}

// VariableError names a variable that isn't the same in Env and in the calling
// process, though it has to be. Its reason is environment-mismatch. No value is
// in it.
type VariableError struct {
	Name string
}

func (e *VariableError) Error() string {
	return enginebase.Text(e.Name) + " isn't the same in Env and in this process"
}

// PermissionModeError refuses a launch's permission mode. Its reason is
// permission-mode-unsupported or permission-mode-too-loose.
type PermissionModeError struct {
	// Allowed is the modes a request may name in this workspace, strictest
	// first. It's empty when there are none.
	Allowed []string

	detail string
}

func (e *PermissionModeError) Error() string { return e.detail }

// StepError is a step whose child process failed. Its reason is failed.
type StepError struct {
	// Step is what niwa was doing and Program what it ran.
	Step, Program string
	// ExitStatus is the program's, or -1 when it was killed or never started.
	ExitStatus int

	output func() string
}

func (e *StepError) Error() string {
	switch {
	case e.ExitStatus < 0:
		return fmt.Sprintf("%s: %s didn't finish", e.Step, e.Program)
	case e.ExitStatus == 0:
		return fmt.Sprintf("%s: niwa couldn't use what %s printed", e.Step, e.Program)
	}
	return fmt.Sprintf("%s: %s exited with status %d", e.Step, e.Program, e.ExitStatus)
}

// Output returns the last 64 KiB of what the program printed, after niwa's own
// redaction, and only what it wrote to standard error for a secret store's
// command. It can still hold the person's secrets and is untrusted text: show
// it to the person with control sequences removed, and don't log, store or
// send it. It's in no message or encoding of the error.
func (e *StepError) Output() string {
	if e.output == nil {
		return ""
	}
	return e.output()
}

func newStepError(f *childoutput.Failure) *StepError {
	return &StepError{
		Step:       enginebase.Text(f.Step),
		Program:    enginebase.Text(f.Program),
		ExitStatus: f.ExitStatus,
		output:     f.Output,
	}
}

// explained is a typed error inside a longer message.
type explained struct {
	message string
	cause   error
}

func (e *explained) Error() string { return e.message }
func (e *explained) Unwrap() error { return e.cause }

// newError is the *Error for an engine's error. The engine's own error may
// hold text from a file, so only its cleaned message is kept, or the typed
// error a caller can read fields from.
func newError(err error) error {
	for _, end := range []error{context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, end) {
			var left *workspace.LeftoverError
			if errors.As(err, &left) {
				return &Error{Reason: enginebase.Reason(err), Err: &explained{enginebase.Message(err), end}}
			}
			return &Error{Reason: enginebase.Reason(err), Err: end}
		}
	}
	reason, message := enginebase.Reason(err), enginebase.Message(err)
	var (
		disk     *LowDiskError
		variable *VariableError
		mode     *launchplan.ProgramModeError
		step     *childoutput.Failure
	)
	switch {
	case errors.As(err, &disk):
		return &Error{Reason: clidoc.ReasonDiskFloor, Err: disk}
	case errors.As(err, &variable):
		return &Error{Reason: clidoc.ReasonEnvironmentMismatch, Err: variable}
	case errors.As(err, &mode):
		if mode.Reason != clidoc.ReasonPermissionModeUnsupported && mode.Reason != clidoc.ReasonPermissionModeTooLoose {
			return &Error{Reason: clidoc.LibraryReasonWord(mode.Reason), Err: errors.New(message)}
		}
		return &Error{Reason: mode.Reason, Err: &PermissionModeError{Allowed: mode.Allowed, detail: message}}
	case errors.As(err, &step):
		return &Error{Reason: clidoc.ReasonFailed, Err: &explained{message, newStepError(step)}}
	}
	return &Error{Reason: reason, Err: errors.New(message)}
}
