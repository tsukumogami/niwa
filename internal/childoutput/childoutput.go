// Package childoutput keeps what a failed child process printed apart from
// the message of the error that reports the failure.
//
// niwa's commands put git's own words, or a plugin installer's, into the
// error a person reads. A program that uses niwa as a library may log an
// error or send it somewhere, and what a child printed can hold a value the
// program's person never agreed to share. A caller of that kind marks its
// context with Apart: a place that puts a child's words into its error then
// returns a *Failure instead, whose message names the step, the program and its
// exit status, and whose Output is the one way to what was printed. Without the
// mark every error is the one niwa's commands have always printed.
package childoutput

import (
	"context"
	"errors"
	"fmt"
	"net/url"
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
// a credential (Hide), the inherited variables whose name has the shape of a
// credential's (config.CredentialShapedName), the user information in a URL, and
// the user name and password of a clone or source URL (HideURL). It can hold a
// plain-text configuration value, a value shorter than the redactor's shortest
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

// urlEscape is one escaped byte in a URL.
var urlEscape = regexp.MustCompile(`%[0-9A-Fa-f]{2}`)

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
// the output kept for the caller must not hold them. A place that hands a
// child a credential calls it before the child runs. Without Apart's mark it
// does nothing.
func Hide(ctx context.Context, values ...string) context.Context {
	if !IsApart(ctx) {
		return ctx
	}
	return Register(ctx, values...)
}

// Register is Hide with or without Apart's mark, for a place whose message
// takes the child's words through Scrub.
func Register(ctx context.Context, values ...string) context.Context {
	red := secret.RedactorFrom(ctx)
	if red == nil {
		red = secret.NewRedactor()
		ctx = secret.WithRedactor(ctx, red)
	}
	for _, v := range values {
		red.Register([]byte(v))
	}
	return ctx
}

// Scrub returns text, which a child printed, with "***" for each value that
// ctx's redactor knows, one that an escape sequence or a carriage return splits
// included. Every other byte stays. A value that is both split and partly
// taken, its first bytes being what cleaning takes for the end of a sequence,
// gets past, as one a command changed in any other way does.
func Scrub(ctx context.Context, text string) string {
	red := secret.RedactorFrom(ctx)
	if red == nil {
		return text
	}
	return red.ScrubInPlace(text, cleanLines)
}

// HideURL is Hide for the user name and password in a clone or source URL. It
// also returns the URL to show in a message, as ShownURL writes it.
// Without Apart's mark it does nothing, and returns raw as it is: a message
// that a command can print takes its text from shownurl.
//
// The user name counts in an http or https URL only, where a host can take a
// token there. In any other scheme it names an account.
//
// A user name or password with an @, a slash, a ? or a # that isn't escaped can
// be missed, or be hidden in part: where the host starts is a guess then. git
// can't log in with such a URL, since it takes a part of either for the host.
func HideURL(ctx context.Context, raw string) (context.Context, string) {
	if !IsApart(ctx) {
		return ctx, raw
	}
	shown, readable := shownurl.Show(raw)
	if !readable {
		shown = shownurl.ConfiguredSource
	}
	shown = ShownURL(ctx, shown)
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok {
		return ctx, shown
	}
	authority := rest
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		authority = rest[:i]
	}
	at := strings.LastIndex(authority, "@")
	if last := strings.LastIndex(rest, "@"); at < 0 && !readable {
		// The login holds one of the characters that end a host. With no path
		// after the @ it can't be told from a ref, as in https://host:org/repo@v1,
		// so it's hidden when what follows the first colon is no port.
		_, port, _ := strings.Cut(authority, ":")
		notPort := !strings.HasPrefix(authority, "[") && strings.Trim(port, "0123456789") != ""
		if notPort || strings.Contains(rest[last+1:], "/") {
			at = last
		}
	}
	if at < 0 {
		return ctx, shown
	}
	user, password, _ := strings.Cut(rest[:at], ":")
	values := []string{password}
	// git takes "https::https://host" too, the name of a helper before the URL.
	switch strings.ToLower(scheme[strings.LastIndex(scheme, ":")+1:]) {
	case "http", "https":
		values = append(values, user)
	}
	for _, v := range values {
		// One at a time, since git leaves a % that starts no escape as it is and
		// decodes the rest.
		decoded := urlEscape.ReplaceAllStringFunc(v, func(escape string) string {
			decoded, _ := url.PathUnescape(escape)
			return decoded
		})
		values = append(values, decoded)
		// A child's string ends at a NUL, so it prints a part of the value.
		if strings.Contains(decoded, "\x00") {
			values = append(values, strings.Split(decoded, "\x00")...)
		}
	}
	return Hide(ctx, values...), shown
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
	if red == nil {
		red = secret.NewRedactor()
	}
	// The child inherited these.
	for _, v := range os.Environ() {
		if name, value, _ := strings.Cut(v, "="); config.CredentialShapedName(name) {
			red.Register([]byte(value))
		}
	}
	kept := tail(c.Output, keptOutput)
	cut := len(c.Output) >= keptOutput
	return &Failure{
		Step: c.Step, Program: c.Program, ExitStatus: status, cause: c.Sentinel,
		output: func() string {
			text := userInfo.ReplaceAllString(red.ScrubCleaned(kept, cleanLines), "://")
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
	s = s[len(s)-max:]
	for i := 0; i < utf8.UTFMax-1 && s != "" && !utf8.RuneStart(s[0]); i++ {
		s = s[1:]
	}
	return s
}

// Text is err's message with the output of the Failure it wraps, for code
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
