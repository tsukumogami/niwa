// Package childoutput takes credentials out of what a child process printed, and
// keeps what a failed one printed apart from the message of the error that
// reports the failure.
//
// niwa's commands print git's own words, or a plugin installer's, or put them
// into the error a person reads. They go through Scrub first, or through a
// Writer when they are passed on while the child runs.
//
// A program that uses niwa as a library may log an
// error or send it somewhere, and what a child printed can hold a value the
// program's person never agreed to share. A caller of that kind marks its
// context with Apart: a place that puts a child's words into its error then
// returns a *Failure instead, whose message names the step, the program and its
// exit status, and whose Output is the one way to what was printed. Without the
// mark the error is the one niwa's commands print.
package childoutput

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/secret"
	"github.com/tsukumogami/niwa/internal/shownurl"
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
	words  func() string // what Output returns, not scrubbed, for Text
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
// without terminal escapes. It is untrusted text.
//
// It is scrubbed of what niwa resolved as a secret, what niwa hands a child as
// a credential (Hide, HideEnv), the inherited variables that hold one
// (credentialName and config.CredentialShapedName), the user information in a
// URL, and the user name and password of a clone or source URL (HideURL). It can
// hold a plain-text configuration value, a value shorter than the redactor's shortest
// fragment, one that a file format escaped, or a user name or password that git
// encoded and that stands outside a URL. A secret of several lines
// that starts before the part of the output niwa held, or ends after it, isn't
// recognised.
func (f *Failure) Output() string {
	if f.output == nil {
		return ""
	}
	return f.output()
}

// userInfo is the user information of a URL, whoever printed it: what stands
// between "://" and the last @ before the next slash or white space. It's found by
// that shape alone, since a child can encode it in more ways than one. When a URL
// has no slash after its host, ordinary text up to a later @ goes with it.
var userInfo = regexp.MustCompile(`://[^/\s]*@`)

type apartKey struct{}

// Apart marks ctx so that a failed child is reported with its output apart
// from the message. That holds for a create. It isn't promised for an Apply over
// an existing instance, where some children run without the mark. The mark also
// keeps variables' values out of messages, through internal/envtext.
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

// Hide registers values with ctx's redactor, and gives ctx one if it has none:
// what a child prints is shown without them (Scrub), and so is the output kept
// for a caller. A place that hands a child a credential calls it before the
// child runs. A value of fewer than minCredential bytes stays, or, with Apart's
// mark, one under the redactor's own minimum length.
func Hide(ctx context.Context, values ...string) context.Context {
	if IsApart(ctx) {
		return Register(ctx, values...)
	}
	ctx, red := redactorOf(ctx)
	for _, v := range values {
		red.RegisterMin([]byte(v), minCredential)
	}
	return ctx
}

// Register is Hide for a credential niwa resolved or made itself. Like any value
// a redactor knows from there, it goes from the redactor's own minimum length.
func Register(ctx context.Context, values ...string) context.Context {
	ctx, red := redactorOf(ctx)
	for _, v := range values {
		red.Register([]byte(v))
	}
	return ctx
}

// HideEnv is Hide for the credentials in env, the environment a child is given
// when it isn't this process's own.
func HideEnv(ctx context.Context, env []string) context.Context {
	ctx, red := redactorOf(ctx)
	learnEnv(red, env)
	return ctx
}

// redactorOf is ctx's redactor, and ctx with a new one if it has none.
func redactorOf(ctx context.Context) (context.Context, *secret.Redactor) {
	if red := secret.RedactorFrom(ctx); red != nil {
		return ctx, red
	}
	red := secret.NewRedactor()
	return secret.WithRedactor(ctx, red), red
}

// HideURL is Hide for the user name and password in a clone or source URL
// (logins). Without Apart's mark a user name alone counts only as credentials
// says. It also returns the URL to show in a message, as ShownURL
// writes it. Without Apart's mark it returns raw there, as it is: a message that
// a command can print takes its text from shownurl.
func HideURL(ctx context.Context, raw string) (context.Context, string) {
	ctx = hideLogin(ctx, raw)
	if !IsApart(ctx) {
		return ctx, raw
	}
	return ctx, ShownURL(ctx, shownurl.Source(raw))
}

// ShownURL returns shown, a URL as shownurl writes it, for a message under ctx.
// With Apart's mark an ssh URL loses the account name shownurl keeps; without
// it shown comes back as it is. git's short form user@host:path keeps the name
// in both.
func ShownURL(ctx context.Context, shown string) string {
	i := strings.Index(shown, "://")
	if i < 0 || !IsApart(ctx) {
		return shown
	}
	start := i + len("://")
	authority := shown[start:]
	if end := strings.IndexAny(authority, "/?#"); end >= 0 {
		authority = authority[:end]
	}
	return shown[:start] + shown[start+strings.LastIndex(authority, "@")+1:]
}

// Child describes a child process that failed.
type Child struct {
	Step, Program string
	// Err is what running it returned. The exit status is read from it, and
	// it's kept nowhere: an *exec.ExitError can hold what was printed.
	Err error
	// ExitStatus is used when Err is nil.
	ExitStatus int
	// Output is what it printed, not scrubbed beforehand:
	// secret.Redactor.ScrubCleaned has the reason.
	Output string
	// Sentinel is what errors.Is has to find through the failure. It must
	// hold nothing the child printed.
	Sentinel error
}

// Error returns today, the error niwa's commands print, unless ctx carries
// Apart's mark. What the child printed goes into today through Scrub. With the
// mark it returns a *Failure.
func Error(ctx context.Context, c Child, today error) error {
	if !IsApart(ctx) {
		return today
	}
	return failure(secret.RedactorFrom(ctx), c)
}

// Attached returns a *Failure whose Error is text, for a place that has no
// context to look at. A caller that has one passes the error through For. What
// the child printed goes into text through Scrub.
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
	if red == nil {
		red = secret.NewRedactor()
	}
	// The child inherited these. In the output kept for a caller, each value whose
	// name config.CredentialShapedName takes goes, from the redactor's own minimum.
	learnEnv(red, os.Environ())
	for _, kv := range os.Environ() {
		if name, value, _ := strings.Cut(kv, "="); config.CredentialShapedName(name) {
			red.Register([]byte(value))
		}
	}
	kept := tail(c.Output, keptOutput)
	end := func(text string) string {
		if len(c.Output) >= keptOutput {
			_, text, _ = strings.Cut(text, "\n")
		}
		return tail(text, MaxOutput)
	}
	return &Failure{
		Step: c.Step, Program: c.Program, ExitStatus: status, cause: c.Sentinel,
		output: func() string {
			return end(userInfo.ReplaceAllString(red.ScrubCleaned(kept, cleanLines), "://"))
		},
		words: func() string {
			text, _ := cleanLines(kept)
			return end(text)
		},
	}
}

// tail returns the last max bytes of s, starting at a whole character.
func tail(s string, max int) string {
	if len(s) <= max {
		return s
	}
	s = s[len(s)-max:]
	for i := 0; i < utf8.UTFMax-1 && s != "" && !utf8.RuneStart(s[0]); i++ {
		s = s[1:]
	}
	return s
}

// said is an error with the words of the child it's about. They are in a
// function, so that no way to print the error prints them.
type said struct {
	error
	words func() string
}

func (s *said) Unwrap() error { return s.error }

// Said returns err with what the child printed, not scrubbed, for Text to find.
// err's message stays as it is.
func Said(err error, output string) error {
	if err == nil {
		return nil
	}
	return &said{err, func() string { return output }}
}

// Text is err's message with what the child printed, for code that decides
// something by a child's words: a credential that Scrub takes out can hold one
// of them. The words are those of the Failure err wraps, or those Said was given.
// They aren't scrubbed, so the text must not be shown or kept.
func Text(err error) string {
	if err == nil {
		return ""
	}
	var f *Failure
	if errors.As(err, &f) && f.words != nil {
		return err.Error() + "\n" + f.words()
	}
	var s *said
	if errors.As(err, &s) {
		return err.Error() + "\n" + s.words()
	}
	return err.Error()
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
