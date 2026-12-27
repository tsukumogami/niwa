package workspace

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"golang.org/x/term"
)

// spinFrames is the braille spinner sequence used by the background tick goroutine.
var spinFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// Reporter writes progress and log output to an underlying writer. It
// supports two modes:
//
//   - TTY mode (isTTY == true): Status starts a background goroutine that
//     redraws the current status line with an advancing spinner at ~100 ms
//     intervals. Log/Warn stop the goroutine and clear the line before
//     appending a permanent line.
//   - Non-TTY mode (isTTY == false): Status is a no-op; Log/Warn append
//     lines directly with no ANSI sequences.
type Reporter struct {
	w          io.Writer
	isTTY      bool
	needsClear bool     // true while spinner goroutine is active
	deferred   []string // messages held for FlushDeferred
	// warningsOnly drops Log lines and Defer notices, keeping warnings
	// and deferred errors. See NewWarningReporter.
	warningsOnly bool
	// collected, when set, takes the warnings and errors, and nothing is
	// written. See NewCollectingReporter.
	collected *Collected

	mu        sync.Mutex
	spinMsg   string
	spinFrame int
	spinStop  chan struct{} // closed to signal goroutine to exit
	spinDone  chan struct{} // closed by goroutine on exit
}

// NewReporter constructs a Reporter whose TTY mode is detected from w.
// If w is an *os.File, term.IsTerminal is called on its file descriptor.
// Otherwise isTTY defaults to false.
func NewReporter(w io.Writer) *Reporter {
	isTTY := false
	if f, ok := w.(*os.File); ok {
		isTTY = term.IsTerminal(int(f.Fd()))
	}
	return &Reporter{w: w, isTTY: isTTY}
}

// NewReporterWithTTY constructs a Reporter with the given TTY flag,
// bypassing auto-detection. Used when the caller already knows the
// terminal state (e.g., after checking --no-progress or piping).
func NewReporterWithTTY(w io.Writer, isTTY bool) *Reporter {
	return &Reporter{w: w, isTTY: isTTY}
}

// NewWarningReporter constructs a non-TTY Reporter that keeps only warnings
// and errors. Warn writes to w at once. Log and Defer are dropped, and so is
// anything written to Writer(), which goes through Log. Status draws nothing,
// as on any non-TTY Reporter. DeferWarn and DeferError are queued as usual
// and reach w only if the caller calls FlushDeferred. It is for a caller that
// runs a step as a side effect, such as a reap or a cleanup, where the step's
// progress lines are noise but a warning must still surface.
func NewWarningReporter(w io.Writer) *Reporter {
	return &Reporter{w: w, warningsOnly: true}
}

// Collected is what a collecting Reporter kept.
type Collected struct {
	// Warnings are the warnings and errors, in the order they came, without
	// the "warning: " and "error: " a terminal gets.
	Warnings []string
	// Failures are the failed child processes that were given to a warning or
	// an error as they are. One already put into words, as a mirror's is, is
	// only in Warnings.
	Failures []*childoutput.Failure
}

// NewCollectingReporter constructs a Reporter that writes nothing and keeps
// every warning and error for Collected, along with what is written to
// Writer(). It is for a caller with no terminal and no log of its own to
// write to. Nothing a failed child process printed is in a warning when the
// run's context carries childoutput.Apart's mark, or when the failure itself
// is an argument of the warning.
func NewCollectingReporter() *Reporter {
	return &Reporter{w: io.Discard, collected: &Collected{}}
}

// Collected returns what a collecting Reporter has kept so far; nothing for
// any other.
func (r *Reporter) Collected() Collected {
	if r.collected == nil {
		return Collected{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return Collected{Warnings: slices.Clone(r.collected.Warnings), Failures: slices.Clone(r.collected.Failures)}
}

// collect keeps one warning and reports whether r is a collecting Reporter.
func (r *Reporter) collect(format string, a ...any) bool {
	if r.collected == nil {
		return false
	}
	a = slices.Clone(a)
	var failures []*childoutput.Failure
	for i, arg := range a {
		err, ok := arg.(error)
		var f *childoutput.Failure
		if !ok || !errors.As(err, &f) {
			continue
		}
		failures = append(failures, f)
		if f.Error() != f.Message() {
			a[i] = f.Message()
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.collected.Warnings = append(r.collected.Warnings, fmt.Sprintf(format, a...))
	r.collected.Failures = append(r.collected.Failures, failures...)
	return true
}

// Status updates the current transient status message and starts the
// spinner goroutine if not already running. The goroutine redraws the
// status line with an advancing spinner frame every ~100 ms so the
// display stays live even when no new Status calls arrive (e.g., during
// a long git clone where all output is discarded). On non-TTY output
// this method is a no-op.
func (r *Reporter) Status(msg string) {
	if !r.isTTY {
		return
	}
	r.mu.Lock()
	r.spinMsg = msg
	r.needsClear = true
	if r.spinStop == nil {
		stop := make(chan struct{})
		done := make(chan struct{})
		r.spinStop = stop
		r.spinDone = done
		go r.spinLoop(stop, done)
	}
	r.mu.Unlock()
}

// spinLoop is the background goroutine started by Status. stop and done are
// passed as parameters rather than read from r.spinStop/r.spinDone to avoid
// selecting on a nil channel after stopSpinner clears those fields. It ticks
// immediately on startup (so the status appears without waiting 100 ms), then
// ticks every ~100 ms until stop is closed.
func (r *Reporter) spinLoop(stop, done chan struct{}) {
	defer close(done)
	r.doTick() // immediate first render; no 100 ms delay on initial display
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			r.doTick()
		}
	}
}

// doTick writes one spinner frame for the current status message. It is
// called by the spinner goroutine and may be called directly from tests
// when no goroutine is running to verify the frame format without timing
// dependencies.
func (r *Reporter) doTick() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.spinMsg == "" {
		return
	}
	frame := spinFrames[r.spinFrame%len(spinFrames)]
	r.spinFrame++
	fmt.Fprintf(r.w, "\r\033[K%s %s", frame, r.spinMsg)
}

// stopSpinner stops the spinner goroutine and clears the spinner line.
// It is a no-op when no goroutine is running.
func (r *Reporter) stopSpinner() {
	r.mu.Lock()
	if r.spinStop == nil {
		r.mu.Unlock()
		return
	}
	stop := r.spinStop
	done := r.spinDone
	r.spinStop = nil
	r.spinDone = nil
	r.spinMsg = ""
	r.needsClear = false
	r.mu.Unlock()
	close(stop)
	<-done
	fmt.Fprint(r.w, "\r\033[K") // clear the last spinner line
}

// Log writes a permanent log line. On TTY output the spinner goroutine is
// stopped and its line cleared first. The format string follows
// fmt.Sprintf conventions; a newline is always appended.
func (r *Reporter) Log(format string, a ...any) {
	if r.warningsOnly {
		return
	}
	r.line(format, a...)
}

// line writes one permanent line, clearing the spinner first on TTY output.
func (r *Reporter) line(format string, a ...any) {
	if r.collected != nil {
		return
	}
	if r.isTTY {
		r.stopSpinner()
	}
	fmt.Fprintf(r.w, format+"\n", a...)
}

// Warn writes a permanent warning line. It behaves like Log but
// prepends "warning: " to the format string.
func (r *Reporter) Warn(format string, a ...any) {
	if r.collect(format, a...) {
		return
	}
	r.line("warning: "+format, a...)
}

// Defer queues an informational message to be printed by FlushDeferred.
// Use for notices and non-critical information that should appear after
// the operation summary rather than inline during execution.
func (r *Reporter) Defer(format string, a ...any) {
	if r.warningsOnly {
		return
	}
	r.deferred = append(r.deferred, fmt.Sprintf(format, a...))
}

// DeferWarn queues a warning message for FlushDeferred (prepends "warning: ").
func (r *Reporter) DeferWarn(format string, a ...any) {
	if r.collect(format, a...) {
		return
	}
	r.deferred = append(r.deferred, fmt.Sprintf("warning: "+format, a...))
}

// DeferError queues an error-level message for FlushDeferred (prepends
// "error: "). It is for an outcome the user must act on that does not fail the
// operation: the command still succeeds, but the line lands in the summary block
// at error level rather than as a warning that is easy to scroll past.
func (r *Reporter) DeferError(format string, a ...any) {
	if r.collect(format, a...) {
		return
	}
	r.deferred = append(r.deferred, fmt.Sprintf("error: "+format, a...))
}

// FlushDeferred prints all deferred messages in order and clears the buffer.
// Call after the operation summary line so messages appear as a clean block
// below the summary.
func (r *Reporter) FlushDeferred() {
	for _, msg := range r.deferred {
		r.line("%s", msg)
	}
	r.deferred = nil
}

// Writer returns an io.Writer whose Write calls are routed through Log.
// Each Write invocation is treated as a single log message (trailing
// newlines in the input are stripped to avoid double-newlines).
//
// Hand it to code that takes a plain io.Writer for warnings and
// diagnostics (the required-key check, the plaintext-secrets guardrail,
// fallback notices a caller didn't collect itself), so that output
// clears the spinner and lands in the same stream as the rest of the
// run's progress instead of writing over the spinner line. The bytes go
// to the writer the Reporter was built with: standard error for every
// Reporter the CLI commands and NewApplier construct, or whatever writer
// a caller passed to NewReporter or NewReporterWithTTY.
func (r *Reporter) Writer() io.Writer {
	return &logWriter{r: r}
}

// logWriter adapts io.Writer calls to Reporter.Log.
type logWriter struct {
	r *Reporter
}

func (lw *logWriter) Write(p []byte) (int, error) {
	// Strip a trailing newline to avoid double-newlines since Log appends one.
	s := string(p)
	if len(s) > 0 && s[len(s)-1] == '\n' {
		s = s[:len(s)-1]
	}
	if s != "" && !lw.r.collect("%s", s) {
		lw.r.Log("%s", s)
	}
	return len(p), nil
}
