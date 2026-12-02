package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/clidoc"
)

// noProxy clears every proxy variable git and curl read, so a test's local
// server and its unreachable hosts are reached directly.
func noProxy(t *testing.T) {
	t.Helper()
	unsetEnv(t, "http_proxy", "https_proxy", "all_proxy", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY")
}

// statusServer answers every request with code.
func statusServer(t *testing.T, code int) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, http.StatusText(code), code)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// closedPort returns a loopback address nothing listens on.
func closedPort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

// The classifier's table against what real git prints, under the unattended
// mark make runs with: each failure gets the reason its cause calls for, and
// a detail that is one clean line.
func TestClassifyCloneFailure_RealGit(t *testing.T) {
	for _, bin := range []string{"git", "sh"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not on PATH", bin)
		}
	}
	hostileGitEnv(t)
	noProxy(t)
	bare := fixtureRepo(t)
	nothing := filepath.Join(t.TempDir(), "nothing.git")
	emptyDir := t.TempDir()
	files := httptest.NewServer(http.FileServer(http.Dir(filepath.Dir(bare))))
	t.Cleanup(files.Close)
	authURL := basicAuthServer(t, filepath.Dir(bare), "u", "s3cret") + filepath.Base(bare)
	wrongHelper := "[credential]\n\thelper = \"!f() { echo username=u; echo password=wrong; }; f\"\n"

	cases := []struct {
		name   string
		url    string
		config string
		want   string
	}{
		{name: "missing local path", url: nothing, want: clidoc.CloneReasonUnreachable},
		{name: "missing file URL", url: "file://" + nothing, want: clidoc.CloneReasonUnreachable},
		{name: "http 404", url: files.URL + "/nothing.git", want: clidoc.CloneReasonUnreachable},
		{name: "http 403", url: statusServer(t, http.StatusForbidden) + "/r.git", want: clidoc.CloneReasonUnreachable},
		{name: "http 401 with a helper that answers wrong", url: authURL, config: wrongHelper, want: clidoc.CloneReasonUnreachable},
		{name: "http 401 with the prompt cut off", url: authURL, want: clidoc.CloneReasonUnreachable},
		{name: "host that doesn't resolve", url: "http://nothing.invalid/r.git", want: clidoc.CloneReasonNetwork},
		{name: "port with no listener", url: "http://" + closedPort(t) + "/r.git", want: clidoc.CloneReasonNetwork},
		{name: "directory that isn't a repository", url: "file://" + emptyDir, want: clidoc.CloneReasonOther},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := emptyGitConfig(t)
			if c.config != "" {
				if err := os.WriteFile(cfg, []byte(c.config), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			ctx := WithUnattendedGit(WithDisposableGit(context.Background()))
			var cl Cloner
			_, err := cl.CloneWith(ctx, c.url, filepath.Join(t.TempDir(), "r"), CloneOptions{}, NewReporterWithTTY(io.Discard, false))
			if err == nil {
				t.Fatal("the clone succeeded")
			}
			reason, detail := classifyCloneFailure(err)
			if reason != c.want {
				t.Errorf("reason = %q, want %q; git said:\n%v", reason, c.want, err)
			}
			if detail == "" {
				t.Errorf("no detail; git said:\n%v", err)
			}
			if _, ok := clidoc.Clean(detail); !ok || strings.Contains(detail, "\n") || len(detail) > maxCloneDetail {
				t.Errorf("detail %q isn't one clean line of at most %d bytes", detail, maxCloneDetail)
			}
			if strings.Contains(detail, "s3cret") {
				t.Error("the password reached the detail")
			}
		})
	}
}

// The reason is matched case-insensitively, unreachable before network, and
// anything matching neither is other.
func TestCloneReasonOf(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nothing.git")
	present := t.TempDir()
	for i, c := range []struct {
		text string
		want string
	}{
		{"fatal: REPOSITORY NOT FOUND", clidoc.CloneReasonUnreachable},
		{"fatal: repository 'https://host/o/r.git/' not found", clidoc.CloneReasonUnreachable},
		{"git@host: Permission denied (publickey).", clidoc.CloneReasonUnreachable},
		{"fatal: could not read Password for 'https://host': terminal prompts disabled", clidoc.CloneReasonUnreachable},
		{fmt.Sprintf("fatal: '%s' does not appear to be a git repository", missing), clidoc.CloneReasonUnreachable},
		{fmt.Sprintf("fatal: '%s' does not appear to be a git repository", present), clidoc.CloneReasonOther},
		{"fatal: 'relative/path' does not appear to be a git repository", clidoc.CloneReasonOther},
		{"ssh: Could not resolve hostname host: nodename nor servname provided", clidoc.CloneReasonNetwork},
		{"ssh: connect to host h port 22: Connection timed out", clidoc.CloneReasonNetwork},
		{"fatal: unable to access 'https://h/': Failed to connect to h port 443: Connection refused", clidoc.CloneReasonNetwork},
		{"fatal: unable to access 'https://h/': The requested URL returned error: 401\nfatal: Could not resolve host", clidoc.CloneReasonUnreachable},
		{"error: RPC failed; curl 56 recv failure", clidoc.CloneReasonOther},
		{"", clidoc.CloneReasonOther},
	} {
		if got := cloneReasonOf(c.text); got != c.want {
			t.Errorf("case %d: cloneReasonOf(%q) = %q, want %q", i, c.text, got, c.want)
		}
	}
	if reason, detail := classifyCloneFailure(nil); reason != clidoc.CloneReasonOther || detail != "" {
		t.Errorf("classifyCloneFailure(nil) = %q, %q, want other and no detail", reason, detail)
	}
}

// The detail is the last kept line, with user information cut from every
// URL, escape sequences and format characters gone, at most 300 bytes on a
// rune boundary, and empty when what's left isn't clean display text.
func TestCloneDetailOf(t *testing.T) {
	long := "fatal: " + strings.Repeat("é", 400)
	for i, c := range []struct {
		text string
		want string
	}{
		{"cloning u: exit status 128\nfatal: first\nfatal: last\n\n", "fatal: last"},
		{"fatal: unable to access 'https://u:s3cret@host/o/r.git/': nope", "fatal: unable to access 'https://host/o/r.git/': nope"},
		{"fatal: a ssh://git:tok@h/r and http://tok@h/s", "fatal: a ssh://h/r and http://h/s"},
		{"fatal: \x1b[31mred\x1b[0m text", "fatal: red text"},
		{"fatal: a​b‮c", "fatal: abc"},
		{"fatal: tab\there", ""},
		{"fatal: c1\u0085here", ""},
		{"   ", ""},
	} {
		if got := cloneDetailOf(c.text); got != c.want {
			t.Errorf("case %d: cloneDetailOf(%q) = %q, want %q", i, c.text, got, c.want)
		}
	}

	got := cloneDetailOf(long)
	if len(got) > maxCloneDetail || !utf8.ValidString(got) || !strings.HasPrefix(long, got) {
		t.Errorf("the long line's detail is %d bytes, valid %v, a prefix %v", len(got), utf8.ValidString(got), strings.HasPrefix(long, got))
	}
	if len(got) < maxCloneDetail-1 {
		t.Errorf("the long line was cut to %d bytes, want it filled to the rune boundary below %d", len(got), maxCloneDetail)
	}

	_, detail := classifyCloneFailure(errors.New("cloning https://host/r: exit status 128\nfatal: unable to access 'https://u:s3cret@host/r/': x"))
	if strings.Contains(detail, "s3cret") || strings.Contains(detail, "u:") {
		t.Errorf("the user information reached the detail: %q", detail)
	}
}
