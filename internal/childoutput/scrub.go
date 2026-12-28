package childoutput

import (
	"context"
	"io"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/scrub"
	"github.com/tsukumogami/niwa/internal/secret"
	"github.com/tsukumogami/niwa/internal/shownurl"
)

// minCredential is the length, in bytes, under which a value that niwa only
// takes for a credential stays in a child's output. A value niwa resolved as a
// secret has the redactor's own, lower minimum.
const minCredential = 8

// Scrub returns text, which a child printed, as niwa may show it: "***" stands
// for each credential in it, and a URL has no login. Every other byte stays.
//
// The credentials are what ctx's redactor knows (vault values, and what Hide,
// HideURL and HideEnv registered), and the values this process's environment
// holds, which a child inherits: a variable whose name credentialName takes for
// a credential's, and the login in one that is a URL. A value that a child
// encoded, or printed in part, isn't recognised.
//
// text has to be all that niwa kept of the output: a credential that was cut
// isn't recognised either.
func Scrub(ctx context.Context, text string) string {
	return DropLogins(known(ctx).Matcher(cleanLines).Replace(text))
}

// Handed is HideEnv and HideURL for all that cmd is given: its environment, when
// that isn't this process's own, and each argument that is a URL.
func Handed(ctx context.Context, cmd *exec.Cmd) context.Context {
	ctx = HideEnv(ctx, cmd.Env)
	for _, arg := range cmd.Args {
		if urlValue.MatchString(arg) {
			ctx = hideLogin(ctx, arg)
		}
	}
	return ctx
}

// known is a redactor of its own with everything Scrub looks for.
func known(ctx context.Context) *secret.Redactor {
	red := secret.RedactorFrom(ctx).Clone()
	learnEnv(red, os.Environ())
	return red
}

// Writer is Scrub for output that is passed on while the child runs. It replaces
// a credential however the child's writes cut it, and holds back only an end
// that could be the start of one, until more output or Close settles it. A
// finished line whose end could be passes on at once, unless secret.Stream holds
// it, and then after lineWait. It leaves the login of a URL to DropLogins, on the
// whole lines, unless the login is known by its value.
//
// It knows what ctx's redactor held when NewWriter was called.
type Writer struct {
	mu   sync.Mutex
	to   io.Writer
	text *secret.Stream
	late *time.Timer // set while a finished line is held back
	err  error       // what writing a late line returned
}

// lineWait is how long a finished line is held back at most.
const lineWait = 200 * time.Millisecond

// NewWriter returns a Writer that passes on to to.
func NewWriter(ctx context.Context, to io.Writer) *Writer {
	return &Writer{to: to, text: known(ctx).Matcher(cleanLines).Stream()}
}

// Write implements io.Writer.
func (w *Writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err != nil {
		return 0, w.err
	}
	if err := w.pass(w.text.Add(string(p))); err != nil {
		return 0, err
	}
	switch holds := w.text.HoldsLine(); {
	case holds && w.late == nil:
		w.late = time.AfterFunc(lineWait, w.passLines)
	case !holds:
		w.stop()
	}
	return len(p), nil
}

// passLines passes on the finished lines that are held back.
func (w *Writer) passLines() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.late = nil
	if err := w.pass(w.text.Lines()); err != nil && w.err == nil {
		w.err = err
	}
}

func (w *Writer) stop() {
	if w.late != nil {
		w.late.Stop()
		w.late = nil
	}
}

// Close passes on what is held back. It doesn't close the writer behind.
func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stop()
	if w.err != nil {
		return w.err
	}
	return w.pass(w.text.Rest())
}

func (w *Writer) pass(text string) error {
	if text == "" {
		return nil
	}
	_, err := io.WriteString(w.to, text)
	return err
}

// printedLogin is the login of a URL in a text. It ends at the last @ before
// what ends a host, or what ends a URL in ordinary text.
var printedLogin = regexp.MustCompile("([A-Za-z][A-Za-z0-9+.-]*)://([^\\s/?#\"'<>`\\\\]*)@")

// DropLogins returns text without the login of any URL in it, as shownurl shows
// one: over ssh the user name stays, since it names an account there.
func DropLogins(text string) string {
	return printedLogin.ReplaceAllStringFunc(text, func(found string) string {
		m := printedLogin.FindStringSubmatch(found)
		user, _, _ := strings.Cut(m[2], ":")
		if user != "" && slices.Contains([]string{"ssh", "git+ssh", "ssh+git"}, strings.ToLower(m[1])) {
			return m[1] + "://" + user + "@"
		}
		return m[1] + "://"
	})
}

// credentialWords end the names credentialName adds to the ones
// config.CredentialShapedName takes.
var credentialWords = []string{"_PASSPHRASE", "_CREDENTIAL", "_PASS", "_PWD", "_COOKIE", "_AUTH", "_JWT", "PASSWORD", "TOKEN", "APIKEY"}

// credentialName reports whether an inherited variable called name counts as a
// credential, in any letter case: its name ends as config.CredentialShapedName
// or credentialWords say, or is one of those words alone. PWD, KEY and PASS
// alone don't count, and NIWA_REAP_KEY doesn't, which names a session.
//
// Of the names that start AWS_, these count: AWS_ACCESS_KEY_ID,
// AWS_BEARER_TOKEN_BEDROCK, and each that ends like any other credential's:
// AWS_SECRET_ACCESS_KEY, AWS_SESSION_TOKEN, AWS_SECURITY_TOKEN and
// AWS_CONTAINER_AUTHORIZATION_TOKEN, for example. The rest, such as AWS_REGION and
// AWS_PROFILE, are settings.
func credentialName(name string) bool {
	name = strings.ToUpper(name)
	switch name {
	case "PWD", "KEY", "PASS", config.ReapKeyEnv:
		return false
	case "AWS_ACCESS_KEY_ID", "AWS_BEARER_TOKEN_BEDROCK":
		return true
	}
	// With the underscore a word alone ends like the longer names, and no name
	// starts AWS_.
	name = "_" + name
	return config.CredentialShapedName(name) ||
		slices.ContainsFunc(credentialWords, func(end string) bool { return strings.HasSuffix(name, end) })
}

// urlValue matches a value that is a URL.
var urlValue = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.:-]*://\S+$`)

// learnEnv registers the credentials in env, a list of NAME=value. A value that
// is the path of an existing file or folder is none.
func learnEnv(red *secret.Redactor, env []string) {
	register := func(values ...string) {
		for _, v := range values {
			if !secret.ExistingPath(v) {
				red.RegisterMin([]byte(v), minCredential)
			}
		}
	}
	headers := map[string]bool{}
	for _, kv := range env {
		// git's configuration in variables, GIT_CONFIG_KEY_<n> beside
		// GIT_CONFIG_VALUE_<n>, can hold a header with a login.
		name, key, _ := strings.Cut(kv, "=")
		if n, ok := strings.CutPrefix(name, "GIT_CONFIG_KEY_"); ok && strings.HasSuffix(strings.ToLower(key), ".extraheader") {
			headers["GIT_CONFIG_VALUE_"+n] = true
		}
	}
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		if credentialName(name) {
			register(value)
		}
		if urlValue.MatchString(value) {
			register(credentials(value)...)
		}
		if headers[name] {
			register(value)
			if words := strings.Fields(value); len(words) > 0 {
				register(words[len(words)-1])
			}
		}
	}
}

// urlEscape is one escaped byte in a URL.
var urlEscape = regexp.MustCompile(`%[0-9A-Fa-f]{2}`)

// logins returns the password in raw, a URL, and the user name of an http or
// https one, where a host can take a token there. In any other scheme it names
// an account. Each is given as it stands and with its escapes decoded.
//
// A user name or password with an @, a slash, a ? or a # that isn't escaped can
// be missed, or be given in part: where the host starts is a guess then. git
// can't log in with such a URL, since it takes a part of either for the host.
//
// With no path after the @, a login that holds a slash can't be told from a ref,
// as in https://host:org/repo@v1. It's given when what follows the first colon is
// no port, so a ref of that form is too.
func logins(raw string) []string {
	user, password := login(raw, true)
	return append(decoded(password), decoded(user)...)
}

// credentials is logins without a user name that has no password beside it,
// unless it has the shape of a token. An account's name can be the name of a
// folder in the same URL, too. What can be a ref isn't given either.
func credentials(raw string) []string {
	user, password := login(raw, false)
	if password == "" && !slices.ContainsFunc(decoded(user), scrub.TokenShaped) {
		return nil
	}
	return append(decoded(password), decoded(user)...)
}

// hideLogin is Hide for the login in raw, a URL: its credentials, or, with
// Apart's mark, its logins.
func hideLogin(ctx context.Context, raw string) context.Context {
	if IsApart(ctx) {
		return Hide(ctx, logins(raw)...)
	}
	return Hide(ctx, credentials(raw)...)
}

// login is the user name and password in raw, as they stand there. With orRef one
// that can be a ref counts, as logins says.
func login(raw string, orRef bool) (user, password string) {
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok {
		return "", ""
	}
	authority := rest
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		authority = rest[:i]
	}
	at := strings.LastIndex(authority, "@")
	_, readable := shownurl.Show(raw)
	if last := strings.LastIndex(rest, "@"); at < 0 && !readable {
		// The login holds one of the characters that end a host.
		_, port, _ := strings.Cut(authority, ":")
		notPort := !strings.HasPrefix(authority, "[") && strings.Trim(port, "0123456789") != ""
		if strings.Contains(rest[last+1:], "/") || orRef && notPort {
			at = last
		}
	}
	if at < 0 {
		return "", ""
	}
	user, password, _ = strings.Cut(rest[:at], ":")
	// git takes "https::https://host" too, the name of a helper before the URL.
	switch strings.ToLower(scheme[strings.LastIndex(scheme, ":")+1:]) {
	case "http", "https":
		return user, password
	}
	return "", password
}

// decoded is v and what it is with its escapes decoded.
func decoded(v string) []string {
	// One at a time, since git leaves a % that starts no escape as it is and
	// decodes the rest.
	plain := urlEscape.ReplaceAllStringFunc(v, func(escape string) string {
		plain, _ := url.PathUnescape(escape)
		return plain
	})
	values := []string{v, plain}
	// A child's string ends at a NUL, so it prints a part of the value.
	if strings.Contains(plain, "\x00") {
		values = append(values, strings.Split(plain, "\x00")...)
	}
	return values
}
