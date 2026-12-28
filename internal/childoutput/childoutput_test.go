package childoutput

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/secret"
)

func failed(t *testing.T) error {
	t.Helper()
	_, err := exec.Command("sh", "-c", "echo planted >&2; exit 7").Output()
	if err == nil {
		t.Fatal("the child succeeded")
	}
	return err
}

func TestErrorIsTodaysWithoutTheMark(t *testing.T) {
	today := errors.New("today")
	if got := Error(context.Background(), Child{Err: failed(t)}, today); got != today {
		t.Errorf("Error = %v, want today's", got)
	}
}

func TestFailureShowsNoOutput(t *testing.T) {
	sentinel := errors.New("unreachable")
	err := Error(Apart(context.Background()), Child{Step: StepClone, Program: "git", Err: failed(t), Output: "planted", Sentinel: sentinel}, errors.New("today: planted"))
	wrapped := fmt.Errorf("creating: %w", err)
	var f *Failure
	if !errors.As(wrapped, &f) || f.Output() != "planted" || f.ExitStatus != 7 {
		t.Fatalf("the failure is %v", f)
	}
	if !errors.Is(wrapped, sentinel) {
		t.Error("the sentinel isn't found")
	}
	if want := "clone: git exited with status 7"; f.Error() != want {
		t.Errorf("Error = %q, want %q", f.Error(), want)
	}
	if !strings.Contains(Text(wrapped), "planted") {
		t.Errorf("Text = %q, want the output in it", Text(wrapped))
	}
	for _, v := range []any{wrapped, f, *f} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%d", "%x"} {
			if got := fmt.Sprintf(verb, v); strings.Contains(got, "planted") || strings.Contains(got, fmt.Sprintf("%x", "planted")) {
				t.Errorf("%s of %T shows the output: %s", verb, v, got)
			}
		}
		if data, _ := json.Marshal(v); strings.Contains(string(data), "planted") {
			t.Errorf("JSON of %T shows the output: %s", v, data)
		}
		var log bytes.Buffer
		slog.New(slog.NewJSONHandler(&log, nil)).Info("x", "v", v)
		slog.New(slog.NewTextHandler(&log, nil)).Info("x", "v", v)
		if strings.Contains(log.String(), "planted") {
			t.Errorf("a log of %T shows the output: %s", v, log.String())
		}
	}
}

func TestOutputIsScrubbedAndCut(t *testing.T) {
	red := secret.NewRedactor()
	red.Register([]byte("a-registered-secret"))
	ctx := secret.WithRedactor(Apart(context.Background()), red)
	var out Tail
	for range 40 {
		fmt.Fprintf(&out, "%s a-registered-secret\n", strings.Repeat("x", 10<<10))
	}
	var f *Failure
	if !errors.As(Error(ctx, Child{ExitStatus: 1, Output: out.String()}, nil), &f) {
		t.Fatal("no failure")
	}
	if got := f.Output(); len(got) != MaxOutput || strings.Contains(got, "a-registered-secret") {
		t.Errorf("Output has %d bytes, the secret in it: %v", len(got), strings.Contains(got, "a-registered-secret"))
	}
}

func TestAttachedKeepsItsTextAndAMessageWithoutIt(t *testing.T) {
	var f *Failure
	if !errors.As(Attached(Child{Step: StepGit, Program: "git", ExitStatus: 1, Output: "planted"}, "git: planted"), &f) {
		t.Fatal("no failure")
	}
	if f.Error() != "git: planted" || strings.Contains(f.Message(), "planted") {
		t.Errorf("Error = %q, Message = %q", f.Error(), f.Message())
	}
}

// For takes the text out for a marked context, whatever wrapped the failure,
// and returns the error it was given for any other.
func TestForTakesAnAttachedTextOut(t *testing.T) {
	red := secret.NewRedactor()
	red.Register([]byte("a-registered-secret"))
	ctx := secret.WithRedactor(context.Background(), red)
	sentinel := errors.New("exit status 1")
	err := fmt.Errorf("finding the folder: %w", Attached(Child{
		Step: StepGit, Program: "git", ExitStatus: 1, Output: "planted a-registered-secret", Sentinel: sentinel,
	}, "git: planted"))
	if got := For(ctx, err); got != err {
		t.Errorf("For without the mark = %v", got)
	}
	got := For(Apart(ctx), err)
	var f *Failure
	if got.Error() != "git: git exited with status 1" || !errors.Is(got, sentinel) || !errors.As(got, &f) {
		t.Fatalf("For = %v", got)
	}
	if out := f.Output(); !strings.Contains(out, "planted") || strings.Contains(out, "a-registered-secret") {
		t.Errorf("Output = %q", out)
	}
	other := errors.New("other")
	if got := For(Apart(ctx), other); got != other {
		t.Errorf("For of an error with no failure = %v", got)
	}
}

// An escape sequence inside a secret doesn't hide it from the redactor.
func TestOutputHasNoEscapes(t *testing.T) {
	red := secret.NewRedactor()
	red.Register([]byte("planted-secret"))
	ctx := secret.WithRedactor(Apart(context.Background()), red)
	err := Error(ctx, Child{Step: StepPlugins, Program: "claude", ExitStatus: 1, Output: "one\r\nplanted\x1b[31m-secret\x1b[0m\n"}, nil)
	var f *Failure
	if !errors.As(err, &f) {
		t.Fatalf("the error is %v", err)
	}
	if f.Output() != "one\n***\n" {
		t.Errorf("the output is %q", f.Output())
	}
}

// Text that was cut, and that is short once its escapes are out, doesn't start
// with the end of a secret.
func TestOutputDropsACutLine(t *testing.T) {
	red := secret.NewRedactor()
	red.Register([]byte("planted-secret"))
	ctx := secret.WithRedactor(Apart(context.Background()), red)
	const end = "-secret\nlast\n"
	said := "planted" + end[:len(end)-len("last\n")] + strings.Repeat("\x1b[0m", (keptOutput-len(end))/4) + "last\n"
	said = said[len(said)-keptOutput:]
	err := Error(ctx, Child{Step: StepPlugins, Program: "claude", ExitStatus: 1, Output: said}, nil)
	var f *Failure
	if !errors.As(err, &f) {
		t.Fatalf("the error is %v", err)
	}
	if strings.Contains(f.Output(), "secret") || !strings.HasSuffix(f.Output(), "last\n") {
		t.Errorf("the output is %q", f.Output())
	}
}

// What cleaning takes out of the output hides no secret: not one that holds
// carriage returns, not one an escape splits, and not one that holds another.
func TestOutputScrubsWhatCleaningChanges(t *testing.T) {
	const (
		crlf = "-----BEGIN KEY-----\r\nplanted-body\r\n-----END KEY-----\r\n"
		lf   = "-----BEGIN KEY-----\nplanted-body\n-----END KEY-----\n"
		url  = "postgres://app:hunter22@db.internal/x"
	)
	for name, c := range map[string]struct {
		secrets       []string
		printed, want string
	}{
		"holds carriage returns":             {[]string{crlf}, "before\r\n" + crlf + "after\r\n", "before\n***after\n"},
		"holds them and is split":            {[]string{crlf}, strings.Replace(crlf, "body", "bo\x1b[0mdy", 1) + "after\n", "***after\n"},
		"holds them, printed without":        {[]string{crlf}, lf + "after\n", "***after\n"},
		"printed with them":                  {[]string{lf, "planted-body"}, crlf + "after\n", "***after\n"},
		"holds another and is split":         {[]string{"hunter22", url}, "at postgres://app:hunter22@db\x1b[0m.internal/x\n", "at ***\n"},
		"holds another, split by a carriage": {[]string{"hunter22", url}, "at postgres://app:hunter22@db\r.internal/x\n", "at ***\n"},
		"after an unfinished escape":         {[]string{"hunter22"}, "at \x1b[hunter22, \x1b[0hunter22 and \x1b]hunter22\n", "at ***, *** and ***\n"},
		"digits after an unfinished escape":  {[]string{"123456789"}, "at \x1b[123456789 end\n", "at ***nd\n"},
		"two that overlap":                   {[]string{"planted-one", "one-planted"}, "at planted-one-planted.\n", "at ***.\n"},
		"shorter than six once cleaned":      {[]string{"\rtrue\r"}, "it's true\n", "it's true\n"},
		"on one line":                        {[]string{"a  planted\r\nvalue"}, "got a planted value\n", "got ***\n"},
	} {
		t.Run(name, func(t *testing.T) {
			red := secret.NewRedactor()
			for _, s := range c.secrets {
				red.Register([]byte(s))
			}
			err := Error(secret.WithRedactor(Apart(context.Background()), red), Child{Step: StepSetup, Program: "x", ExitStatus: 1, Output: c.printed}, nil)
			var f *Failure
			if !errors.As(err, &f) {
				t.Fatalf("the error is %v", err)
			}
			if f.Output() != c.want {
				t.Errorf("the output is %q, want %q", f.Output(), c.want)
			}
		})
	}
}

// cleanLines keeps what StripEscapes keeps of each line, and says where each
// byte was.
func TestCleanLinesSaysWhereEachByteWas(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	const from = "\x1b\x1b\x1b[]P\\0;3m\x07\r\n\n\tab \xc3\xa9"
	for range 5000 {
		b := make([]byte, random.IntN(60))
		for i := range b {
			b[i] = from[random.IntN(len(from))]
		}
		s := string(b)
		lines := strings.Split(s, "\n")
		for i := range lines {
			lines[i] = StripEscapes(lines[i])
		}
		text, at := cleanLines(s)
		if at == nil {
			if text != s {
				t.Fatalf("%q is cleaned to %q, and no places are given", s, text)
			}
			continue
		}
		if want := strings.Join(lines, "\n"); text != want {
			t.Fatalf("%q is cleaned to %q, want %q", s, text, want)
		}
		if len(at) != len(text) || !slices.IsSorted(at) {
			t.Fatalf("%q: the places are %v", s, at)
		}
		for i := range at {
			if s[at[i]] != text[i] {
				t.Fatalf("%q: byte %d of %q isn't at %d", s, i, text, at[i])
			}
		}
	}
}

// The output kept for the caller must not hold a credential the child inherited
// or was handed, whether or not the context came with a redactor.
func TestOutputHoldsNoCredential(t *testing.T) {
	bare := Apart(context.Background())
	contexts := map[string]context.Context{
		"a redactor":  secret.WithRedactor(bare, secret.NewRedactor()),
		"no redactor": bare,
	}
	output := func(err error) string {
		var f *Failure
		if !errors.As(err, &f) {
			t.Fatalf("no failure in %v", err)
		}
		return f.Output()
	}
	child := Child{ExitStatus: 1, Output: "said made-up-credential"}
	for name, ctx := range contexts {
		if got := output(Error(Hide(ctx, "made-up-credential"), child, nil)); got != "said ***" {
			t.Errorf("handed, %s: %q", name, got)
		}
	}
	for _, v := range []string{
		"GITHUB_TOKEN", "GH_TOKEN", "INFISICAL_TOKEN", "INFISICAL_UNIVERSAL_AUTH_ACCESS_TOKEN", "NIWA_INFISICAL_OPERATOR_TOKEN",
		"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "SOME_APIKEY", "SOME_SECRET", "SOME_PAT",
		"SOME_PASSWORD", "SOME_PASSWD", "SOME_CREDENTIALS", "AWS_SECRET_ACCESS_KEY", "AWS_ACCESS_KEY_ID", "AWS_SESSION_TOKEN", "AWS_BEARER_TOKEN_BEDROCK", "some_password",
		"SOME_PASSPHRASE", "SOME_CREDENTIAL", "SOME_PASS", "SOME_PWD", "SOME_COOKIE", "SOME_AUTH", "SOME_JWT",
		"TOKEN", "SECRET", "PASSWORD", "APIKEY", "JWT", "cookie", "PGPASSWORD", "MYTOKEN", "someapikey",
	} {
		t.Run(v, func(t *testing.T) {
			t.Setenv(v, "made-up-inherited")
			child := Child{ExitStatus: 1, Output: "said made-up-inherited"}
			for name, ctx := range contexts {
				if got := output(Error(ctx, child, nil)); got != "said ***" {
					t.Errorf("%s: %q", name, got)
				}
				if got := output(For(ctx, Attached(child, "text"))); got != "said ***" {
					t.Errorf("attached, %s: %q", name, got)
				}
			}
		})
	}
}

// The output kept for the caller holds no value that config.CredentialShapedName
// takes, and none that was registered, whatever else it looks like.
func TestOutputHoldsNoRegisteredPath(t *testing.T) {
	folder := t.TempDir()
	t.Setenv("DEPLOY_KEY", folder)
	t.Setenv("NIWA_REAP_KEY", "made-up-session")
	t.Setenv("AWS_REGION", "made-up-region")
	other := t.TempDir()
	var f *Failure
	child := Child{ExitStatus: 1, Output: "in " + folder + " and " + other + ": made-up-session made-up-region"}
	if !errors.As(Error(Hide(Apart(context.Background()), other), child, nil), &f) {
		t.Fatal("no failure")
	}
	if want := "in *** and ***: *** ***"; f.Output() != want {
		t.Errorf("the output is %q, want %q", f.Output(), want)
	}
}

// The output kept for the caller holds no login of six bytes, whichever way niwa
// knows it.
func TestOutputHoldsNoShortLogin(t *testing.T) {
	const login = "pw-six"
	apart := Apart(context.Background())
	byURL, _ := HideURL(apart, "https://app:"+login+"@host/r")
	for name, ctx := range map[string]context.Context{
		"Hide": Hide(apart, login), "HideURL": byURL, "Register": Register(apart, login), "inherited": apart,
	} {
		t.Run(name, func(t *testing.T) {
			if name == "inherited" {
				t.Setenv("SOME_TOKEN", login)
			}
			var f *Failure
			if !errors.As(Error(ctx, Child{ExitStatus: 1, Output: "said " + login}, nil), &f) {
				t.Fatal("no failure")
			}
			if f.Output() != "said ***" {
				t.Errorf("the output is %q", f.Output())
			}
		})
	}
	if got := Scrub(Register(context.Background(), login), "said "+login); got != "said ***" {
		t.Errorf("registered without the mark: %q", got)
	}
}

// A variable whose name isn't a credential's stays in the output.
func TestOutputKeepsOtherVariables(t *testing.T) {
	for _, name := range []string{"SOME_SETTING", "PWD", "KEY", "PASS", "KEYBOARD_LAYOUT", "TOKENS", "MONKEY", "COMPASS"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, "made-up-setting")
			var f *Failure
			if !errors.As(Error(Apart(context.Background()), Child{ExitStatus: 1, Output: "said made-up-setting"}, nil), &f) {
				t.Fatal("no failure")
			}
			if f.Output() != "said made-up-setting" {
				t.Errorf("the output is %q", f.Output())
			}
		})
	}
}

// HideURL takes the user information out of the URL for a message, and the
// output of a later child holds no credential of it, in any form git prints.
func TestHideURL(t *testing.T) {
	for name, c := range map[string]struct {
		url, shown    string
		printed, want string
	}{
		"a password":                     {"https://app:made-up-pw@host/o/r.git", "https://host/o/r.git", "at https://app:made-up-pw@host/", "at https://host/"},
		"with a port":                    {"ssh://app:made-up-pw@host:22/r", "ssh://host:22/r", "pw made-up-pw", "pw ***"},
		"escaped":                        {"https://app:made%2Dup%21pw@host/r", "https://host/r", "made%2Dup%21pw or made-up!pw", "*** or ***"},
		"holds an @":                     {"https://app:one@made-up@host/r", "https://host/r", "at https://made-up@host/", "at https://host/"},
		"holds a slash":                  {"https://app:made/up-pw@host/r", "the configured source", "pw made/up-pw", "pw ***"},
		"a token alone":                  {"https://made-up-token@host/r", "https://host/r", "as made-up-token", "as ***"},
		"a user name alone":              {"ssh://deploy-user@host/r", "ssh://host/r", "as deploy-user", "as deploy-user"},
		"a token beside a password":      {"https://made-up-token:x-oauth-basic@host/r", "https://host/r", "at made-up-token:x-oauth-basic@", "at ***:***@"},
		"a token with an empty password": {"https://made-up-token:@host/r", "https://host/r", "as made-up-token", "as ***"},
		"a token escaped in lower case":  {"https://made%2dup%2btok%3den@host/r", "https://host/r", "made%2dup%2btok%3den, made-up+tok=en", "***, ***"},
		"a % that starts no escape":      {"https://made-up%zz%2Btoken@host/r", "https://host/r", "made-up%zz%2Btoken, made-up%zz+token, https://made-up%25zz%2Btoken@host", "***, ***, https://host"},
		"a % beside an escape":           {"https://app:100%safe%40home@host/r", "https://host/r", "pw 100%safe%40home, 100%safe@home", "pw ***, ***"},
		"behind a helper's name":         {"https::https://made-up-token@host/r", "https::https://host/r", "as made-up-token", "as ***"},
		"a scheme in capitals":           {"HTTPS://made-up-token:@host/r", "HTTPS://host/r", "as made-up-token", "as ***"},
		"a user name beside a password":  {"ssh://deploy-user:made-up-pw@host/r", "ssh://host/r", "deploy-user made-up-pw", "deploy-user ***"},
		"an address in brackets":         {"https://[::1]:8443/o/r@v1", "https://[::1]:8443/o/r@v1", "at ::1", "at ::1"},
		"no user information":            {"https://host:8443/o/r@v1", "https://host:8443/o/r@v1", "at host", "at host"},
		"a ref after a wrong port":       {"https://github.com:org/repo@v1", "the configured source", "no org/repo at github.com", "no *** at ***"},
		"holds a slash, with no path":    {"https://app:made/up-pw@host", "the configured source", "pw made/up-pw", "pw ***"},
		"holds an escaped NUL":           {"https://app:made-up-pw%00another-end@host/r", "https://host/r", "pw made-up-pw, another-end", "pw ***, ***"},
		"a token in the query":           {"https://host/r?token=made-up", "https://host/r", "at host", "at host"},
		"a path":                         {"/some/folder@x", "/some/folder@x", "at x", "at x"},
		"git's short form":               {"git@host:o/r.git", "git@host:o/r.git", "at host", "at host"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, shown := HideURL(Apart(context.Background()), c.url)
			if shown != c.shown {
				t.Errorf("shown as %q, want %q", shown, c.shown)
			}
			var f *Failure
			if !errors.As(Error(ctx, Child{ExitStatus: 1, Output: c.printed}, nil), &f) {
				t.Fatal("no failure")
			}
			if f.Output() != c.want {
				t.Errorf("the output is %q, want %q", f.Output(), c.want)
			}
		})
	}
}

// With the mark an ssh URL is shown without its account name, and without the
// mark as it is.
func TestShownURL(t *testing.T) {
	for shown, apart := range map[string]string{
		"ssh://deploy-user@host:22/r":          "ssh://host:22/r",
		"git+ssh://deploy-user@host/o/r@v":     "git+ssh://host/o/r@v",
		"repo:ssh://deploy-user@host/r":        "repo:ssh://host/r",
		"ssh://deploy-user@host/a/https://x/r": "ssh://host/a/https://x/r",
		"https://host/o/r@v1":                  "https://host/o/r@v1",
		"deploy-user@host:o/r":                 "deploy-user@host:o/r",
		"org/repo@v1":                          "org/repo@v1",
		"the configured source":                "the configured source",
		"":                                     "",
	} {
		if got := ShownURL(context.Background(), shown); got != shown {
			t.Errorf("ShownURL(%q) = %q without the mark", shown, got)
		}
		if got := ShownURL(Apart(context.Background()), shown); got != apart {
			t.Errorf("ShownURL(%q) = %q with the mark, want %q", shown, got, apart)
		}
	}
}

// Without the mark the URL comes back as it is, and its login is known all the
// same.
func TestHideURLShowsTheURLWithoutTheMark(t *testing.T) {
	const raw = "https://app:made-up-pw@host/r"
	ctx, shown := HideURL(context.Background(), raw)
	if shown != raw {
		t.Errorf("shown as %q, want it as it is", shown)
	}
	if got := Scrub(ctx, "pw made-up-pw"); got != "pw ***" {
		t.Errorf("Scrub = %q", got)
	}
	// This can be a ref, which a command's output keeps.
	ctx, _ = HideURL(context.Background(), "https://github.com:org/repo@v1")
	if got := Scrub(ctx, "no org/repo at github.com"); got != "no org/repo at github.com" {
		t.Errorf("Scrub = %q", got)
	}
}

// The output holds no URL's user information. The first two texts are git's.
func TestOutputHoldsNoUserInformation(t *testing.T) {
	for printed, want := range map[string]string{
		"no Password for 'https://made-up%2Btok%3Den@host': terminal":                   "no Password for 'https://host': terminal",
		"URL 'https://made-up+tok%3Den:<redacted>@host/r' uses plaintext":               "URL 'https://host/r' uses plaintext",
		"origin\thttps://app:made-up-pw@host/r (fetch)\norigin":                         "origin\thttps://host/r (fetch)\norigin",
		"at https:/\x1b[1m/made-up\x1b[0m-token\x1b[1m@host/r":                          "at https://host/r",
		"https://made-up-1@one/r,ssh://made-up@2@two https://three for one@example.com": "https://one/r,ssh://two https://three for one@example.com",
		"ask someone@example.com, or see git@host:o/r":                                  "ask someone@example.com, or see git@host:o/r",
	} {
		var f *Failure
		if !errors.As(Error(Apart(context.Background()), Child{ExitStatus: 1, Output: printed}, nil), &f) || f.Output() != want {
			t.Errorf("the failure is %v with %q, want %q", f, f.Output(), want)
		}
	}
}

// Only a character cut at the start is taken off: a byte that is no character
// further on stays, so that it can't hide a secret from the scrubbing.
func TestTailTakesOffACutCharacterOnly(t *testing.T) {
	for _, c := range []struct {
		s    string
		max  int
		want string
	}{
		{"abc", 3, "abc"},
		{"abc", 2, "bc"},
		{"\u20acbc", 4, "bc"},
		{"abc\xffd", 3, "c\xffd"},
	} {
		if got := tail(c.s, c.max); got != c.want {
			t.Errorf("tail(%q, %d) = %q, want %q", c.s, c.max, got, c.want)
		}
	}
}

// Scrub replaces a registered value, split or not, and keeps every other byte.
func TestScrubKeepsEveryOtherByte(t *testing.T) {
	ctx := Register(context.Background(), "hunter22", "postgres://app:hunter22@db.internal/x")
	for printed, want := range map[string]string{
		"\x1b[1mhunter22\x1b[0m\r\n":                    "\x1b[1m***\x1b[0m\r\n",
		"a hun\rter22 b\r\n":                            "a *** b\r\n",
		"a hun\x1b[0mter22 b":                           "a *** b",
		"at postgres://app:hunter22@db\r.internal/x \r": "at *** \r",
		"hunter22hunter22":                              "******",
		"\x1b]0;title\x07nothing\r here\x1b[":           "\x1b]0;title\x07nothing\r here\x1b[",
	} {
		if got := Scrub(ctx, printed); got != want {
			t.Errorf("Scrub(%q) = %q, want %q", printed, got, want)
		}
	}
	if got := Scrub(context.Background(), "hunter22\r"); got != "hunter22\r" {
		t.Errorf("Scrub without a redactor = %q", got)
	}
}
