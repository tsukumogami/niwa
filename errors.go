package niwa

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/envtext"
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
	// documentation of PrepareInstance, RegisterSession, EndHold,
	// ComposeLaunch and ConfirmHooks lists the ones each gives. The others are:
	//   - not-instance-root: the path isn't the absolute path of an
	//     instance's root
	//   - session-id-invalid: the session id isn't a lowercase UUID
	//   - holder-name-invalid: LockInstance doesn't take the holder's name
	//   - lock-other-instance: VerdictOptions.Lock is another instance's lock
	//   - lock-released: VerdictOptions.Lock has been released
	Reason string
	// Err says what went wrong, with credentials and terminal escapes
	// removed. It is the context's error when the context ended the call, or
	// wraps it when PrepareInstance has something left to name or ConfirmHooks
	// says which hook didn't report.
	Err error
}

func (e *Error) Error() string { return "niwa: " + e.Err.Error() }

// Unwrap returns Err.
func (e *Error) Unwrap() error { return e.Err }

// newError is the *Error for an engine's error. The engine's own error may
// hold text from a file, so only its cleaned message is kept.
func newError(err error) error {
	for _, end := range []error{context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, end) {
			return &Error{Reason: enginebase.Reason(err), Err: end}
		}
	}
	return &Error{Reason: enginebase.Reason(err), Err: errors.New(enginebase.Message(err))}
}

// LowDiskError refuses to create an instance on a volume with too little room.
// Its reason is disk-floor.
type LowDiskError struct {
	// Path is where the room was measured.
	Path string
	// AvailableBytes is what's free there, and NeededBytes what has to be.
	AvailableBytes, NeededBytes uint64

	shown string // Path as the message has it
}

func (e *LowDiskError) Error() string {
	const gib = 1 << 30
	at := e.shown
	if at == "" {
		at = enginebase.Text(e.Path)
	}
	return fmt.Sprintf("%.1f GiB is free on %s and an instance needs %.1f GiB",
		float64(e.AvailableBytes)/gib, at, float64(e.NeededBytes)/gib)
}

// VariableError is a variable that isn't the same in PrepareOptions.Env and in
// the calling process, though it has to be. Its reason is environment-mismatch.
// No value is in it.
type VariableError struct {
	// Name is the variable's name. It's empty for an entry of Env whose name
	// the calling process doesn't have: such a name can be a piece of another
	// variable's value, when that value was split at its line breaks.
	Name string
	// Entry is the index in Env of the entry that differs, or -1 when Env
	// lacks the variable.
	Entry int
}

func (e *VariableError) Error() string {
	switch {
	case e.Entry < 0:
		return enginebase.Text(e.Name) + " is set in this process and missing from Env"
	case e.Name == "":
		return fmt.Sprintf("entry %d of Env names a variable that isn't set in this process", e.Entry)
	}
	return fmt.Sprintf("%s, entry %d of Env, isn't the same in this process", enginebase.Text(e.Name), e.Entry)
}

// PermissionModeError refuses a session's permission mode. Its reason is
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
	return (&childoutput.Failure{Step: e.Step, Program: e.Program, ExitStatus: e.ExitStatus}).Message()
}

// Output returns the last 64 KiB of what the program printed, after niwa's own
// redaction. It can still hold the person's secrets and is untrusted text: show
// it to the person with control sequences removed, and don't log, store or
// send it. It's in no message or encoding of the error.
func (e *StepError) Output() string {
	if e.output == nil {
		return ""
	}
	return e.output()
}

// clean makes a text of PrepareInstance safe to return. Every message, warning
// and step failure of that call goes through the one its guard makes.
type clean func(string) string

// guardOf makes the guard for an environment. A test replaces it.
var guardOf = envtext.NewGuard

// cleanFor is the clean of a call with the variables of env whose messages can
// name folders. The guard comes first: a value cut to a length isn't one it
// knows. The paths in left, of what a failed call left, stay exact:
// enginebase.Text can take a long name for a secret, and makes one space of two.
func cleanFor(env, folders, left []string) clean {
	guard := guardOf(env, folders...)
	// A path that is the start of another comes after it.
	left = slices.SortedFunc(slices.Values(left), func(a, b string) int { return len(b) - len(a) })
	return func(s string) string {
		s = guard.Text(s)
		var back []string
		for i, path := range left {
			mark := "/" + string(rune(0xF0000+i)) // a character nobody writes
			s = strings.ReplaceAll(s, path, mark)
			written := writtenPath(path)
			if written != path {
				written = written[1 : len(written)-1] // the text around it has its own quotes
			}
			back = append(back, mark, written)
		}
		s = strings.NewReplacer(back...).Replace(enginebase.Text(s))
		if r := []rune(s); len(r) > longest {
			s = string(r[:longest-len("...")]) + "..."
		}
		return s
	}
}

// longest is the most characters enginebase.Text leaves, and so a text with the
// paths back in it.
const longest = 2048

// writtenPath is path as a message has it: as it is, or quoted when it holds
// something a terminal could act on or that no text can show.
func writtenPath(path string) string {
	if !utf8.ValidString(path) || strings.ContainsFunc(path, func(r rune) bool { return !unicode.IsPrint(r) && !unicode.Is(unicode.Zs, r) }) {
		return strconv.Quote(path)
	}
	return path
}

// throughFolder is a refusal that names a folder the caller may not know, such
// as one a link of the caller's leads through.
type throughFolder struct {
	error
	folder string
}

func (e *throughFolder) Unwrap() error { return e.error }

// errorsOf is the errors of type T in err, the innermost first.
func errorsOf[T error](err error) []T {
	var found []T
	switch e := err.(type) {
	case interface{ Unwrap() error }:
		found = errorsOf[T](e.Unwrap())
	case interface{ Unwrap() []error }:
		for _, one := range e.Unwrap() {
			found = append(found, errorsOf[T](one)...)
		}
	}
	if e, ok := err.(T); ok {
		found = append(found, e)
	}
	return found
}

// leftIn is the paths of what a failed call left.
func leftIn(err error) []string {
	var left []string
	for _, e := range errorsOf[*workspace.LeftoverError](err) {
		left = append(left, e.Path)
	}
	return left
}

func newStepError(text clean, f *childoutput.Failure) *StepError {
	return &StepError{
		Step:       text(f.Step),
		Program:    text(f.Program),
		ExitStatus: f.ExitStatus,
		output:     f.Output,
	}
}

// explained is an error a caller can look for, under a longer message.
type explained struct {
	message string
	cause   error
}

func (e *explained) Error() string { return e.message }
func (e *explained) Unwrap() error { return e.cause }

// prepareError is the *Error for an error of prepareInstance, with the typed
// error a caller can read fields from. When ctx ended the call, what a step
// said about being stopped gives way to ctx's error. What was left on disk is
// named whichever it is.
func prepareError(ctx context.Context, text clean, err error) error {
	why, left := splitLeft(text, err)
	e := typedError(text, why)
	if end := ctx.Err(); end != nil && e.Reason == clidoc.ReasonFailed {
		e.Err = end
	}
	if len(left) > 0 {
		e.Err = &explained{e.Err.Error() + "; " + strings.Join(left, "; "), e.Err}
	}
	return e
}

// splitLeft is the failure in err and what it left behind. The two are cleaned
// and cut to length apart, so a long failure can't push out what was left. The
// path of what was left isn't cleaned or cut: a person has to find it.
func splitLeft(text clean, err error) (why error, left []string) {
	for _, l := range errorsOf[*workspace.LeftoverError](err) {
		said := workspace.LeftoverError{What: l.What, Path: writtenPath(l.Path), Kept: text(l.Kept)}
		if l.Remove != nil {
			said.Remove = errors.New(text(l.Remove.Error()))
		}
		left = append(left, said.Left())
	}
	for l := (*workspace.LeftoverError)(nil); errors.As(err, &l); {
		err = l.Err
	}
	return err, left
}

func typedError(text clean, err error) *Error {
	message := text(enginebase.Detail(err))
	var (
		disk     *LowDiskError
		variable *VariableError
		mode     *launchplan.ProgramModeError
		step     *childoutput.Failure
	)
	switch {
	case errors.As(err, &disk):
		at := *disk
		// Path stays the folder it names. Only the message is cleaned.
		at.shown = text(at.Path)
		return &Error{Reason: clidoc.ReasonDiskFloor, Err: &at}
	case errors.As(err, &variable):
		differs := *variable
		differs.Name = text(differs.Name)
		return &Error{Reason: clidoc.ReasonEnvironmentMismatch, Err: &differs}
	case errors.As(err, &mode):
		if mode.Reason == clidoc.ReasonRequestInvalid {
			return &Error{Reason: mode.Reason, Err: errors.New(message)}
		}
		return &Error{Reason: clidoc.LibraryReasonWord(mode.Reason), Err: &PermissionModeError{Allowed: mode.Allowed, detail: message}}
	case errors.As(err, &step):
		return &Error{Reason: clidoc.ReasonFailed, Err: &explained{message, newStepError(text, step)}}
	}
	return &Error{Reason: enginebase.Reason(err), Err: errors.New(message)}
}
