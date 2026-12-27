// Package childoutput keeps what a failed child process printed apart from
// the message of the error that reports the failure.
//
// niwa's commands put git's own words, or a plugin installer's, into the
// error a person reads. A program that uses niwa as a library may log an
// error or send it somewhere, and what a child printed can hold a value the
// program's person never agreed to share. A caller of that kind marks its
// context with Apart: each place that runs a child then returns a *Failure,
// whose message names the step, the program and its exit status, and whose
// Output is the one way to what was printed. Without the mark every error is
// the one niwa's commands have always printed.
package childoutput

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/tsukumogami/niwa/internal/secret"
)

// MaxOutput is how much of the end of a child's output Output returns.
const MaxOutput = 64 << 10

// keptOutput is how much a Failure and a Tail hold. It's more than MaxOutput so
// that a secret cut in two where the holding starts is outside what Output
// returns. Taking escapes and secrets out can shorten the text to less than
// MaxOutput, so failure also drops the first line of text that was cut. That
// leaves nothing of a text that is one long line, and the later lines of a
// secret of several lines that was cut.
const keptOutput = 4 * MaxOutput

// The steps a Failure can name.
const (
	StepConfig  = "configuration"
	StepClone   = "clone"
	StepSecrets = "secret store"
	StepPlugins = "plugins"
	StepSetup   = "setup script"
	StepGit     = "git"
)

// Failure is a child process that failed. Nothing it formats, encodes or
// logs holds what the child printed: the field behind Output is a function
// value, not the text.
type Failure struct {
	// Step is what niwa was doing, and Program what it ran.
	Step, Program string
	// ExitStatus is the child's exit status, or -1 when it was killed or
	// never started.
	ExitStatus int

	cause  error
	text   string
	apart  func(context.Context) *Failure // set by Attached, for For
	output func() string
}

// Error names the step, the program and its exit status. A Failure made by
// Attached gives the text it was given instead.
func (f *Failure) Error() string {
	if f.text != "" {
		return f.text
	}
	return f.Message()
}

// Message is what Error says without anything the child printed.
func (f *Failure) Message() string {
	if f.ExitStatus < 0 {
		return fmt.Sprintf("%s: %s didn't finish", f.Step, f.Program)
	}
	if f.ExitStatus == 0 {
		return fmt.Sprintf("%s: niwa couldn't use what %s printed", f.Step, f.Program)
	}
	return fmt.Sprintf("%s: %s exited with status %d", f.Step, f.Program, f.ExitStatus)
}

// Unwrap returns the sentinel the failure was made with, if any.
func (f *Failure) Unwrap() error { return f.cause }

// Output returns the end of what the child printed, at most MaxOutput bytes,
// without terminal escapes and with the run's registered secrets scrubbed. A
// secret of several lines that starts before the part of the output niwa held
// isn't recognised. It is untrusted text.
func (f *Failure) Output() string {
	if f.output == nil {
		return ""
	}
	return f.output()
}

type apartKey struct{}

// Apart marks ctx so that a failed child is reported with its output apart
// from the message.
func Apart(ctx context.Context) context.Context {
	return context.WithValue(ctx, apartKey{}, true)
}

// IsApart reports whether ctx carries Apart's mark.
func IsApart(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	on, _ := ctx.Value(apartKey{}).(bool)
	return on
}

// Child describes a child process that failed.
type Child struct {
	Step, Program string
	// Err is what running it returned. The exit status is read from it, and
	// it's kept nowhere: an *exec.ExitError can hold what was printed.
	Err error
	// ExitStatus is used when Err is nil.
	ExitStatus int
	// Output is what it printed, not scrubbed beforehand: failure has the
	// reason.
	Output string
	// Sentinel is what errors.Is has to find through the failure. It must
	// hold nothing the child printed.
	Sentinel error
}

// Error returns today, the error niwa's commands print, unless ctx carries
// Apart's mark. With the mark it returns a *Failure.
func Error(ctx context.Context, c Child, today error) error {
	if !IsApart(ctx) {
		return today
	}
	return failure(secret.RedactorFrom(ctx), c)
}

// Attached returns a *Failure whose Error is text, for a place that has no
// context to look at. A caller that has one passes the error through For.
func Attached(c Child, text string) error {
	f := failure(nil, c)
	f.text = text
	f.apart = func(ctx context.Context) *Failure { return failure(secret.RedactorFrom(ctx), c) }
	return f
}

// For returns err, unless ctx carries Apart's mark and err wraps a *Failure
// made by Attached: then it returns that failure with Message as its Error.
// What wrapped it is dropped, since a wrapper's message holds the text.
func For(ctx context.Context, err error) error {
	var f *Failure
	if !IsApart(ctx) || !errors.As(err, &f) || f.apart == nil {
		return err
	}
	return f.apart(ctx)
}

func failure(red *secret.Redactor, c Child) *Failure {
	status := c.ExitStatus
	if c.Err != nil {
		status = -1
		var exit *exec.ExitError
		if errors.As(c.Err, &exit) {
			status = exit.ExitCode()
		}
	}
	kept := tail(c.Output, keptOutput)
	cut := len(c.Output) >= keptOutput
	return &Failure{
		Step: c.Step, Program: c.Program, ExitStatus: status, cause: c.Sentinel,
		output: func() string {
			// The text is scrubbed once, cleaned, against secrets cleaned the
			// same way. Scrubbing it as printed first would replace a short
			// secret inside a longer one that an escape splits, and the rest
			// of the longer one would no longer be found.
			var text string
			if red != nil {
				text = red.ScrubCleaned(kept, cleanLines)
			} else {
				text = cleanLines(kept)
			}
			if cut {
				_, text, _ = strings.Cut(text, "\n")
			}
			return tail(text, MaxOutput)
		},
	}
}

// tail returns the last max bytes of s, starting at a whole character.
func tail(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return strings.ToValidUTF8(s[len(s)-max:], "")
}

// Text is err's message with the output of every Failure it wraps, for code
// that decides something by a child's words. It must not be shown or kept.
func Text(err error) string {
	if err == nil {
		return ""
	}
	var f *Failure
	if !errors.As(err, &f) || f.text != "" {
		return err.Error()
	}
	return err.Error() + "\n" + f.Output()
}

// Tail is a writer that keeps the end of what's written to it.
type Tail struct{ buf []byte }

// Write implements io.Writer. It never fails.
func (t *Tail) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > 2*keptOutput {
		t.buf = append(t.buf[:0], t.buf[len(t.buf)-keptOutput:]...)
	}
	return len(p), nil
}

// String returns what was kept.
func (t *Tail) String() string { return string(t.buf) }
