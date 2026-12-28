package childoutput

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/secret"
)

// Every credential here is made up.

// Each source of a credential is known without Apart's mark.
func TestScrubKnowsEachSource(t *testing.T) {
	vault := secret.NewRedactor()
	vault.Register([]byte("vault6"))
	bare := context.Background()
	const basic = "bWFkZS11cDpiYXNpYw=="
	for name, c := range map[string]struct {
		env           map[string]string
		ctx           func() context.Context
		printed, want string
	}{
		"a vault value": {
			ctx:     func() context.Context { return secret.WithRedactor(bare, vault) },
			printed: "got vault6", want: "got ***",
		},
		"a token given to the child": {
			ctx:     func() context.Context { return Hide(bare, "made-up-token") },
			printed: "got made-up-token", want: "got ***",
		},
		"a variable given to the child": {
			ctx:     func() context.Context { return HideEnv(bare, []string{"SOME_TOKEN=made-up-token"}) },
			printed: "got made-up-token", want: "got ***",
		},
		"a URL among the arguments": {
			ctx: func() context.Context {
				return Handed(bare, exec.Command("git", "clone", "https://app:made%2Dup%21pw@host/r"))
			},
			printed: "made%2Dup%21pw, made-up!pw", want: "***, ***",
		},
		"the login of any URL, by its shape": {
			printed: "at https://app:made-up-pw@host/r and ssh://git@host/r", want: "at https://host/r and ssh://git@host/r",
		},
		"an inherited token": {
			env:     map[string]string{"SOME_TOKEN": "made-up-token"},
			printed: "got made-up-token", want: "got ***",
		},
		"the login in an inherited URL": {
			env:     map[string]string{"SOME_DATABASE": "postgres://app:made-up%21pw@db/x"},
			printed: "pw made-up%21pw, made-up!pw at db", want: "pw ***, *** at db",
		},
		"a header in git's variables": {
			env:     map[string]string{"GIT_CONFIG_KEY_0": "http.https://host/.extraHeader", "GIT_CONFIG_VALUE_0": "Authorization: Basic " + basic},
			printed: "sent " + basic, want: "sent ***",
		},
		"another setting in git's variables": {
			env:     map[string]string{"GIT_CONFIG_KEY_0": "init.defaultBranch", "GIT_CONFIG_VALUE_0": "made-up-branch"},
			printed: "on made-up-branch", want: "on made-up-branch",
		},
	} {
		t.Run(name, func(t *testing.T) {
			for k, v := range c.env {
				t.Setenv(k, v)
			}
			ctx := bare
			if c.ctx != nil {
				ctx = c.ctx()
			}
			if got := Scrub(ctx, c.printed); got != c.want {
				t.Errorf("Scrub = %q, want %q", got, c.want)
			}
		})
	}
}

func TestScrubKeepsShortValuesAndPaths(t *testing.T) {
	folder := t.TempDir()
	t.Setenv("ONE_TOKEN", "seven77")
	t.Setenv("TWO_TOKEN", "eight888")
	t.Setenv("DEPLOY_KEY", folder)
	t.Setenv("OTHER_KEY", filepath.Join(folder, "nothing-here"))
	vault := secret.NewRedactor()
	vault.Register([]byte("five5"))
	vault.Register([]byte("six666"))
	ctx := secret.WithRedactor(context.Background(), vault)
	got := Scrub(ctx, "seven77 eight888 five5 six666 "+folder+" "+folder+"/nothing-here")
	if want := "seven77 *** five5 *** " + folder + " ***"; got != want {
		t.Errorf("Scrub = %q, want %q", got, want)
	}
}

// A value of several lines is replaced line by line, each under the minimum of
// the whole.
func TestScrubReplacesAValuesLines(t *testing.T) {
	t.Setenv("SOME_KEY", "-----BEGIN-----\nmade-up-body-one\nshort\nmade-up-body-two\n-----END-----\n")
	got := Scrub(context.Background(), "2: made-up-body-two\n1: made-up-body-one\nshort\n")
	if want := "2: ***\n1: ***\nshort\n"; got != want {
		t.Errorf("Scrub = %q, want %q", got, want)
	}
}

// ordinary is what a child prints about the machine it runs on, with bytes that
// a line reader would change.
const ordinary = "PATH=/usr/bin:/bin HOME=/home/someone PWD=/home/someone/work LANG=en_US.UTF-8\r\n" +
	"SSH_AUTH_SOCK=/private/tmp/agent.123/Listeners KEYBOARD_LAYOUT=us-international\r50%\r100%\n" +
	"\x1b[1mbold\x1b[0m \xff\xfe\ttab\n\n  no newline at the end"

func setOrdinary(t *testing.T) {
	t.Helper()
	for k, v := range map[string]string{
		"HOME": "/home/someone", "PWD": "/home/someone/work", "LANG": "en_US.UTF-8",
		"PATH": "/usr/bin:/bin", "SSH_AUTH_SOCK": "/private/tmp/agent.123/Listeners", "KEYBOARD_LAYOUT": "us-international",
	} {
		t.Setenv(k, v)
	}
}

func TestScrubKeepsOrdinaryOutputByteForByte(t *testing.T) {
	setOrdinary(t)
	// With a credential to look for too, which the output doesn't hold.
	ctx := Hide(context.Background(), "made-up-token")
	if got := Scrub(ctx, ordinary); got != ordinary {
		t.Errorf("Scrub = %q, want %q", got, ordinary)
	}
	for size := 1; size <= len(ordinary); size++ {
		if got := written(t, ctx, pieces(ordinary, size)...); got != ordinary {
			t.Fatalf("written %d bytes at a time: %q, want %q", size, got, ordinary)
		}
	}
}

func pieces(s string, size int) []string {
	var out []string
	for len(s) > size {
		out, s = append(out, s[:size]), s[size:]
	}
	return append(out, s)
}

// written is what a Writer passes on of the writes, once it is closed.
func written(t *testing.T, ctx context.Context, writes ...string) string {
	t.Helper()
	var to bytes.Buffer
	w := NewWriter(ctx, &to)
	for _, s := range writes {
		if n, err := w.Write([]byte(s)); n != len(s) || err != nil {
			t.Fatalf("Write = %d, %v", n, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return to.String()
}

func TestWriterReplacesASplitValue(t *testing.T) {
	const token = "made-up-token"
	ctx := Hide(context.Background(), token)
	for name, c := range map[string]struct{ printed, want string }{
		"whole":                {"got " + token + " here\n", "got *** here\n"},
		"over two lines":       {"got made-up-\ntoken here\n", "got *** here\n"},
		"over two CRLF lines":  {"got made-up-\r\ntoken here\r\n", "got *** here\r\n"},
		"by an escape":         {"got made\x1b[31m-up-token here\n", "got *** here\n"},
		"at the end":           {"got " + token, "got ***"},
		"a false start before": {"made-up-made-up-token", "made-up-***"},
		"only its start":       {"got made-up-tok", "got made-up-tok"},
		"twice":                {token + token, "******"},
	} {
		t.Run(name, func(t *testing.T) {
			for size := 1; size <= len(c.printed); size++ {
				if got := written(t, ctx, pieces(c.printed, size)...); got != c.want {
					t.Errorf("%d bytes at a time: %q, want %q", size, got, c.want)
				}
			}
			if got := Scrub(ctx, c.printed); got != c.want {
				t.Errorf("Scrub = %q, want %q", got, c.want)
			}
		})
	}
}

// Nothing is held back but what could be the start of a credential, and that
// only until the next output shows it isn't.
func TestWriterPassesOutputOnAtOnce(t *testing.T) {
	var to bytes.Buffer
	w := NewWriter(Hide(context.Background(), "made-up-token"), &to)
	for _, step := range []struct{ write, want string }{
		{"Password: ", "Password: "},
		{"50%\r", "50%\r"},
		{"see made-up", "see "},
		{"-tokyo", "made-up-tokyo"},
		{" and made-up-tok", " and "},
		{"en.", "***."},
	} {
		to.Reset()
		if _, err := w.Write([]byte(step.write)); err != nil {
			t.Fatal(err)
		}
		if to.String() != step.want {
			t.Errorf("after %q: %q, want %q", step.write, to.String(), step.want)
		}
	}
}

// With no credential around, a Writer holds nothing back at all.
func TestWriterHoldsNothingWithoutACredential(t *testing.T) {
	var to bytes.Buffer
	w := &Writer{to: &to, text: secret.NewRedactor().Matcher(cleanLines).Stream()}
	n := 0
	for _, s := range pieces(ordinary, 1) {
		if _, err := w.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
		if n += len(s); to.Len() != n {
			t.Fatalf("%q is held back", ordinary[to.Len():n])
		}
	}
	if to.String() != ordinary {
		t.Errorf("passed on %q", to.String())
	}
}

// lockedBuffer is a buffer that a Writer can write to while a test reads it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// A finished line is passed on at once when only a few bytes at its end could
// start a credential, and else after a short time without more output.
func TestWriterPassesAFinishedLineOn(t *testing.T) {
	ctx := Hide(context.Background(), "sk-made-up-value")
	for _, line := range []string{"confirm the access\n", "at sk-made\n", "at \x1b[1msk-made\x1b[0m\r\n"} {
		var to bytes.Buffer
		w := NewWriter(ctx, &to)
		if _, err := w.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
		if to.String() != line {
			t.Errorf("after %q: %q", line, to.String())
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
	}

	to := &lockedBuffer{}
	w := NewWriter(ctx, to)
	const long = "at sk-made-up\n"
	if _, err := w.Write([]byte(long)); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(20 * time.Second); to.String() != long; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the line is held back: %q", to.String())
		}
	}
	if _, err := w.Write([]byte("sk-made-up-value\n")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if want := long + "***\n"; to.String() != want {
		t.Errorf("passed on %q, want %q", to.String(), want)
	}
}

// The user name of an https URL is looked for outside the URL only when a
// password stands beside it, or it has the shape of a token, or it's registered.
func TestScrubKeepsAnAccountName(t *testing.T) {
	const url = "https://made-up-team@host.example/made-up-team/app"
	bare := context.Background()
	byURL := func(url string) context.Context {
		ctx, _ := HideURL(bare, url)
		return ctx
	}
	token := "ghp_" + strings.Repeat("made0up1", 4)
	plain := strings.Repeat("made0up1", 5)
	for name, c := range map[string]struct {
		ctx           context.Context
		printed, want string
	}{
		"a URL niwa was given":  {byURL(url), "at " + url, "at https://host.example/made-up-team/app"},
		"a URL among arguments": {Handed(bare, exec.Command("git", "clone", url)), "at " + url, "at https://host.example/made-up-team/app"},
		"a URL in a variable":   {HideEnv(bare, []string{"SOME_URL=" + url}), "at " + url, "at https://host.example/made-up-team/app"},
		"a registered name":     {Register(byURL(url), "made-up-team"), "as made-up-team", "as ***"},
		"a name and a password": {byURL("https://made-up-team:made-up-pw@host.example/r"), "as made-up-team made-up-pw", "as *** ***"},
		"a known token":         {byURL("https://" + token + "@host.example/r"), "as " + token, "as ***"},
		"a long run":            {byURL("https://" + plain + "@host.example/r"), "as " + plain, "as ***"},
		"a token, escaped":      {byURL("https://" + strings.Replace(token, "_", "%5F", 1) + ":@host.example/r"), "as " + token, "as ***"},
	} {
		if got := Scrub(c.ctx, c.printed); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	apart, _ := HideURL(Apart(bare), url)
	var f *Failure
	if !errors.As(Error(apart, Child{ExitStatus: 1, Output: "as made-up-team"}, nil), &f) || f.Output() != "as ***" {
		t.Errorf("kept for a caller: %q", f.Output())
	}
}

// Of the variables niwa sets for a child, those that name something stay, and
// those that let it in somewhere don't.
func TestScrubKeepsNiwasIdentifiers(t *testing.T) {
	const value = "made-up-value"
	for _, name := range []string{
		"NIWA_REAP_KEY", "NIWA_SESSION_ID", "NIWA_SESSION_IDS", "NIWA_DISPATCH_ID", "NIWA_DISPATCH_MODE", "NIWA_DISPATCH_PROFILE",
		"NIWA_DISPATCH_PURPOSE", "NIWA_INSTANCE_ROOT", "NIWA_INSTANCE_PATH", "NIWA_WORKSPACE", "NIWA_STAGED_SESSION", "NIWA_RESUMED_FROM",
		"NIWA_BIN", "KOTO_HOME", "KOTO_ANCHOR", "KOTO_DISPATCHER_ANCHOR", "KOTO_DISPATCHER_PREFIX", "KOTO_WAKE_WATCHER", "KOTO_WAKE_WATCHER_ON",
		"KOTO_SESSION_BACKEND", "KOTO_SESSION_CLOUD_BUCKET", "KOTO_WORKFLOWS_DIR", "AWS_REGION", "AWS_PROFILE",
	} {
		if got := Scrub(HideEnv(context.Background(), []string{name + "=" + value}), value); got != value {
			t.Errorf("%s is replaced", name)
		}
	}
	for _, name := range []string{
		"NIWA_CALLER_KEY", "NIWA_INFISICAL_OPERATOR_TOKEN", "KOTO_DECIDER_API_KEY", "KOTO_SESSION_CLOUD_ACCESS_KEY", "KOTO_SESSION_CLOUD_SECRET_KEY",
		"MADE_UP_NIWA_REAP_KEY", "OTHER_REAP_KEY",
	} {
		if got := Scrub(HideEnv(context.Background(), []string{name + "=" + value}), value); got != "***" {
			t.Errorf("%s stays", name)
		}
	}
}

// Scrub needs a few times the size of a plain text, not many times.
func TestScrubAllocatesLittle(t *testing.T) {
	ctx := Hide(context.Background(), "made-up-token")
	text := strings.Repeat("an ordinary line of output, neither long nor short\n", 20<<10)
	got := testing.Benchmark(func(b *testing.B) {
		for range b.N {
			Scrub(ctx, text)
		}
	})
	if perByte := got.AllocedBytesPerOp() / int64(len(text)); perByte > 20 {
		t.Errorf("%d bytes for each byte of text", perByte)
	}
}

// What stays uncaught: a value the child encoded, or printed in part.
func TestScrubDoesNotKnowAChangedValue(t *testing.T) {
	ctx := Hide(context.Background(), "made-up-token")
	for _, printed := range []string{base64.StdEncoding.EncodeToString([]byte("made-up-token")), strings.ToUpper("made-up-token"), "made-up-to"} {
		if got := Scrub(ctx, printed); got != printed {
			t.Errorf("Scrub(%q) = %q", printed, got)
		}
	}
}

// Code that decides by a child's words has them all in Text, and in nothing that
// prints the error.
func TestTextHasTheWordsScrubTakesOut(t *testing.T) {
	const token = "made-up-token"
	t.Setenv("MADE_UP_TOKEN", token)
	exit := errors.New("exit status 1")
	child := Child{Step: StepClone, Program: "git", ExitStatus: 1, Output: "fatal: " + token + "\n"}
	for name, err := range map[string]error{
		"beside a message": Said(fmt.Errorf("%w: %s", exit, Scrub(context.Background(), child.Output)), child.Output),
		"apart from it":    Error(Apart(context.Background()), child, exit),
	} {
		err = fmt.Errorf("cloning: %w", err)
		if got := Text(err); !strings.HasPrefix(got, err.Error()+"\n") || !strings.Contains(got, "fatal: "+token) {
			t.Errorf("%s: the text is %q", name, got)
		}
		for _, form := range []string{"%v", "%+v", "%#v", "%q"} {
			if got := fmt.Sprintf(form, err); strings.Contains(got, token) {
				t.Errorf("%s: %s prints %s", name, form, got)
			}
		}
	}
	if Said(nil, "x") != nil {
		t.Error("Said makes an error of none")
	}
	if err := Said(exit, "x"); !errors.Is(err, exit) || err.Error() != exit.Error() {
		t.Errorf("Said changes the error to %v", err)
	}
}
