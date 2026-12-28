package mirror

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// failedMirror is the error of a mirror cloned from url, and it fails the test
// if that or the mirror's log holds credential. git, when it isn't empty, is a
// folder to find git in once the fixture is made.
func failedMirror(t *testing.T, git, url, credential string) string {
	t.Helper()
	f := newFixture(t)
	f.borrow(t)
	for k, v := range map[string]string{"GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_NOSYSTEM": "1", "GIT_ASKPASS": "", "SSH_ASKPASS": "", "http_proxy": "", "HTTP_PROXY": ""} {
		t.Setenv(k, v)
	}
	if git != "" {
		t.Setenv("PATH", git+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	res := EnsureHealthy(context.Background(), f.opts(), []Repo{{ID: "app", URL: url}})
	if len(res) != 1 || res[0].Err == nil {
		t.Fatalf("result = %+v", res)
	}
	text := res[0].Err.Error()
	if strings.Contains(text, credential) {
		t.Errorf("the error is %q", text)
	}
	for _, l := range f.logLines(t) {
		if strings.Contains(fmt.Sprint(l), credential) {
			t.Errorf("the log has %v", l)
		}
	}
	return text
}

// The credentials here are made up, and no clone leaves the machine.

func TestMirrorErrorHoldsNoLogin(t *testing.T) {
	const url = "https://user:made-up-password@127.0.0.1:1/x/y.git"
	t.Run("git", func(t *testing.T) {
		if text := failedMirror(t, "", url, "made-up-password"); !strings.Contains(text, "fatal:") {
			t.Errorf("no words of git's in %q", text)
		}
	})
	t.Run("a git that prints its arguments", func(t *testing.T) {
		bin := t.TempDir()
		if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\necho \"fatal: ran $*\" >&2\nexit 128\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if text := failedMirror(t, bin, url, "made-up-password"); !strings.Contains(text, "fatal: ran") {
			t.Errorf("no words of git's in %q", text)
		}
	})
}

// A token in the place of the user name, at a server on this machine that asks
// for a login. git itself names the user then.
func TestMirrorErrorHoldsNoTokenAsUserName(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	failedMirror(t, "", "http://made-up-token@"+strings.TrimPrefix(srv.URL, "http://")+"/x/y.git", "made-up-token")
}
